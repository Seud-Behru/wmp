package helpers

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWriteProblemSetsHeaderBeforeStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteProblem(rec, http.StatusServiceUnavailable, "DB_UNAVAILABLE", "Database unavailable")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("expected application/json Content-Type, got %q", ct)
	}
	if !strings.Contains(rec.Body.String(), `"code":"DB_UNAVAILABLE"`) {
		t.Fatalf("unexpected problem body: %s", rec.Body.String())
	}
}

func TestDecodeJSONRejectsOversizeAndUnknownFields(t *testing.T) {
	var payload struct {
		Email string `json:"email"`
	}

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"email":"a@b.com","extra":1}`))
	rec := httptest.NewRecorder()
	if err := DecodeJSON(rec, req, &payload); err == nil {
		t.Fatal("expected unknown field error")
	}

	big := `{"email":"` + strings.Repeat("a", 2<<20) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(big))
	rec = httptest.NewRecorder()
	if err := DecodeJSON(rec, req, &payload); err == nil {
		t.Fatal("expected max body size error")
	}
}

func TestMiddlewareRequestIDRecoverAndRateLimit(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	rl := NewRateLimiter(2, time.Minute)

	h := RequestID(Recover(logger)(SecurityHeaders(false)(rl.Middleware("test")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			panic("boom")
		}
		_ = WriteJSON(w, http.StatusOK, map[string]string{"rid": RequestIDFromContext(r.Context())})
	})))))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		req.RemoteAddr = "192.0.2.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Fatal("expected X-Request-Id header")
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal("expected X-Content-Type-Options: nosniff")
		}
	}

	// 3rd request from same IP hits rate limit
	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	req.RemoteAddr = "192.0.2.1:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}

	// Different IP triggers panic recovery
	req = httptest.NewRequest(http.MethodGet, "/panic", nil)
	req.RemoteAddr = "192.0.2.2:1234"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 from panic recovery, got %d", rec.Code)
	}
}
