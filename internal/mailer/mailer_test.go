package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAppsScriptMailerContract(t *testing.T) {
	const token = "shared-relay-token"
	msg := Message{
		To:       "admin@example.com",
		Subject:  "Password reset",
		TextBody: "Your reset code is 123456",
	}

	tests := []struct {
		name       string
		status     int
		response   string
		wantErr    bool
		errContain string
	}{
		{
			name:     "success",
			status:   http.StatusOK,
			response: `{"status":"success"}`,
		},
		{
			name:       "script error",
			status:     http.StatusOK,
			response:   `{"status":"error","message":"token rejected"}`,
			wantErr:    true,
			errContain: "token rejected",
		},
		{
			name:       "non-json response",
			status:     http.StatusOK,
			response:   "<html>Sign in</html>",
			wantErr:    true,
			errContain: "non-JSON response",
		},
		{
			name:       "http error",
			status:     http.StatusForbidden,
			response:   `{"status":"error"}`,
			wantErr:    true,
			errContain: "status 403",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("expected POST, got %s", r.Method)
				}
				if r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("expected application/json content type, got %q", r.Header.Get("Content-Type"))
				}
				var request appsScriptRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode relay request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if request.Token != token || request.To != msg.To || request.Subject != msg.Subject || request.Body != msg.TextBody {
					t.Errorf("unexpected relay request: %+v", request)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.response)
			}))
			defer srv.Close()

			mailer := &AppsScriptMailer{
				Endpoint: srv.URL,
				Token:    token,
				Client:   srv.Client(),
			}
			err := mailer.Send(context.Background(), msg)
			if tt.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.errContain != "" && (err == nil || !strings.Contains(err.Error(), tt.errContain)) {
				t.Fatalf("expected error containing %q, got %v", tt.errContain, err)
			}
			if err != nil {
				for _, secret := range []string{token, msg.To, msg.TextBody} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("error leaked sensitive value %q: %v", secret, err)
					}
				}
			}
		})
	}
}

func TestAsyncMailerRetriesAndDrains(t *testing.T) {
	attempts := 0
	flaky := &flakyMailer{
		failUntil: 2,
		onAttempt: func() { attempts++ },
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	am := NewAsyncMailer(flaky, logger, 4)

	if err := am.Send(context.Background(), Message{
		To:       "test@simbatech.et",
		Subject:  "Verify",
		TextBody: "Code: 123456",
	}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	am.Close()

	if attempts != 2 {
		t.Fatalf("expected 2 attempts before success, got %d", attempts)
	}
	if len(flaky.sent) != 1 {
		t.Fatalf("expected 1 delivered message, got %d", len(flaky.sent))
	}
}

type flakyMailer struct {
	failUntil int
	count     int
	onAttempt func()
	sent      []Message
}

func (f *flakyMailer) Send(_ context.Context, msg Message) error {
	f.count++
	if f.onAttempt != nil {
		f.onAttempt()
	}
	if f.count < f.failUntil {
		return errors.New("temporary smtp failure")
	}
	f.sent = append(f.sent, msg)
	return nil
}

func TestBrevoMailerTableDriven(t *testing.T) {
	const secretKey = "xkeysib-test-secret-key-never-leak"
	msg := Message{
		To:       "intern@simbatech.et",
		Subject:  "Your OTP",
		TextBody: "Your verification code is 654321",
	}

	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantErr    bool
		errContain string
		checkReq   func(t *testing.T, r *http.Request, body string)
	}{
		{
			name: "success_201",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"messageId":"abc"}`))
			},
			wantErr: false,
			checkReq: func(t *testing.T, r *http.Request, body string) {
				if r.Header.Get("api-key") != secretKey {
					t.Fatalf("expected api-key header")
				}
				if r.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("expected application/json content-type")
				}
				if !strings.Contains(body, `"textContent"`) || !strings.Contains(body, "654321") {
					t.Fatalf("expected textContent with body in request JSON")
				}
				if !strings.Contains(body, `"email":"no-reply@wmp.local"`) {
					t.Fatalf("expected sender email in request")
				}
			},
		},
		{
			name: "unauthorized_401",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Key not found","code":"unauthorized"}`))
			},
			wantErr:    true,
			errContain: "status 401",
		},
		{
			name: "rate_limited_429",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"message":"Rate limit"}`))
			},
			wantErr:    true,
			errContain: "status 429",
		},
		{
			name: "server_error_500",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"boom"}`))
			},
			wantErr:    true,
			errContain: "status 500",
		},
		{
			name: "malformed_json_still_ok_on_2xx",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`not-json{{{`))
			},
			wantErr: false,
		},
		{
			name: "timeout",
			handler: func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(200 * time.Millisecond)
				w.WriteHeader(http.StatusOK)
			},
			wantErr:    true,
			errContain: "timed out",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sawReq *http.Request
			var sawBody string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				sawBody = string(b)
				sawReq = r
				tt.handler(w, r)
			}))
			defer srv.Close()

			client := srv.Client()
			if tt.name == "timeout" {
				client = &http.Client{Timeout: 50 * time.Millisecond}
			}

			m := &BrevoMailer{
				APIKey:   secretKey,
				From:     "no-reply@wmp.local",
				FromName: "WMP",
				Endpoint: srv.URL,
				Client:   client,
			}

			err := m.Send(context.Background(), msg)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.errContain != "" && (err == nil || !strings.Contains(err.Error(), tt.errContain)) {
				t.Fatalf("expected error containing %q, got %v", tt.errContain, err)
			}
			if err != nil {
				es := err.Error()
				if strings.Contains(es, secretKey) {
					t.Fatalf("API key leaked into error: %s", es)
				}
				if strings.Contains(es, msg.To) {
					t.Fatalf("recipient leaked into error: %s", es)
				}
				if strings.Contains(es, "654321") || strings.Contains(es, msg.TextBody) {
					t.Fatalf("message body/OTP leaked into error: %s", es)
				}
			}
			if tt.checkReq != nil && sawReq != nil {
				tt.checkReq(t, sawReq, sawBody)
			}
		})
	}
}

func TestBrevoMailerErrorNeverContainsAPIKey(t *testing.T) {
	const secretKey = "xkeysib-super-secret-should-never-appear"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"forbidden"}`)
	}))
	defer srv.Close()

	m := &BrevoMailer{
		APIKey:   secretKey,
		From:     "no-reply@wmp.local",
		FromName: "WMP",
		Endpoint: srv.URL,
		Client:   srv.Client(),
	}
	err := m.Send(context.Background(), Message{
		To:       "victim@example.com",
		Subject:  "OTP",
		TextBody: "Code: 111222",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	es := err.Error()
	for _, leak := range []string{secretKey, "victim@example.com", "111222", "Code:"} {
		if strings.Contains(es, leak) {
			t.Fatalf("error must not contain %q; got %q", leak, es)
		}
	}
}

func TestBrevoMailerHonorsContextCancel(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(2 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	m := &BrevoMailer{
		APIKey:   "key",
		From:     "no-reply@wmp.local",
		Endpoint: srv.URL,
		Client:   srv.Client(),
	}
	err := m.Send(ctx, Message{To: "a@b.c", Subject: "s", TextBody: "t"})
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if strings.Contains(err.Error(), "key") {
		t.Fatalf("must not leak key: %v", err)
	}
}
