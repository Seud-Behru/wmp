package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/config"
	"wmp/internal/helpers"
	"wmp/internal/mailer"
)

func connectTestPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://wmp:simba-tech@127.0.0.1:5433/wmp?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("skipping postgres integration test: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("skipping postgres integration test (unreachable): %v", err)
	}
	return pool
}

func fetchCodeFromMailpit(t *testing.T, recipient string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}

	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:8025/api/v1/messages")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var list struct {
				Messages []struct {
					ID string `json:"ID"`
					To []struct {
						Address string `json:"Address"`
					} `json:"To"`
				} `json:"messages"`
			}
			if json.Unmarshal(body, &list) == nil {
				for _, m := range list.Messages {
					for _, to := range m.To {
						if strings.EqualFold(to.Address, recipient) {
							detailResp, err := client.Get("http://127.0.0.1:8025/api/v1/message/" + m.ID)
							if err == nil {
								dBody, _ := io.ReadAll(detailResp.Body)
								_ = detailResp.Body.Close()
								var detail struct {
									Text string `json:"Text"`
								}
								if json.Unmarshal(dBody, &detail) == nil {
									if match := sixDigitRe.FindStringSubmatch(detail.Text); len(match) >= 2 {
										return match[1]
									}
								}
							}
						}
					}
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for Mailpit email to %s", recipient)
	return ""
}

func TestAuthEndToEndPostgresAndMailpit(t *testing.T) {
	pool := connectTestPostgres(t)
	defer pool.Close()

	// Check Mailpit reachability (if Docker mailpit is running on 8025)
	if resp, err := (&http.Client{Timeout: time.Second}).Get("http://127.0.0.1:8025/api/v1/messages"); err != nil {
		t.Skipf("skipping Mailpit E2E test (Mailpit unreachable on 8025): %v", err)
	} else {
		_ = resp.Body.Close()
	}

	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	cfg := &config.Config{
		Env:             "test",
		JWTSecret:       "integration-test-secret-at-least-32-chars",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		SMTPHost:        "127.0.0.1",
		SMTPPort:        1025,
		SMTPFrom:        "no-reply@wmp.local",
		DefaultOrgName:  "Simbatech Trading PLC",
		DefaultTimezone: "Africa/Addis_Ababa",
	}

	email := fmt.Sprintf("e2e-%d@simbatech.et", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE user_id IN (SELECT id FROM users WHERE lower(email) = lower($1))`, email)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE lower(email) = lower($1)`, email)
	})

	smtpMailer := &mailer.SMTPMailer{Host: cfg.SMTPHost, Port: cfg.SMTPPort, From: cfg.SMTPFrom}
	asyncMailer := mailer.NewAsyncMailer(smtpMailer, logger, 16)
	defer asyncMailer.Close()

	store := NewPostgresStore(pool)
	aud := &audit.Store{DB: pool, Logger: logger}
	svc := NewService(store, asyncMailer, aud, cfg)
	h := NewHandler(svc, cfg, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/register", h.Register)
	mux.HandleFunc("POST /api/v1/auth/verify-otp", h.VerifyOTP)
	mux.HandleFunc("POST /api/v1/auth/login", h.Login)
	mux.HandleFunc("POST /api/v1/auth/refresh", h.Refresh)
	mux.HandleFunc("POST /api/v1/auth/logout", h.Logout)
	mux.Handle("GET /api/v1/me", h.RequireAuth(http.HandlerFunc(h.Me)))
	root := helpers.RequestID(mux)

	// 1. Public /auth/register is disabled -> 403 invitation required
	regBody := fmt.Sprintf(`{"email":%q,"fullName":"Integration Intern","password":"StrongPassword#2026"}`, email)
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewBufferString(regBody)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "invitation required") {
		t.Fatalf("expected 403 invitation required on /auth/register, got %d: %s", rec.Code, rec.Body.String())
	}

	// Seed an INVITED user + VERIFY_EMAIL OTP and trigger resend via Mailpit to test E2E OTP + login flow
	orgID, err := store.EnsureDefaultOrg(context.Background(), cfg.DefaultOrgName, cfg.DefaultTimezone)
	if err != nil {
		t.Fatal(err)
	}
	pwHash, err := HashPassword("StrongPassword#2026")
	if err != nil {
		t.Fatal(err)
	}
	oldCode, err := GenerateOTPCode()
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-2 * time.Minute)
	if err := store.CreateUserWithOTP(context.Background(), &User{
		OrgID: orgID, Email: email, FullName: "Integration Intern", PasswordHash: pwHash, Status: UserStatusInvited,
	}, &OTPCode{
		OrgID: orgID, Purpose: PurposeVerifyEmail, CodeHash: HashSecret(oldCode), ExpiresAt: past.Add(10 * time.Minute), CreatedAt: past,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResendOTP(context.Background(), ResendOTPInput{Email: email}, RequestMeta{IP: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}

	otpCode := fetchCodeFromMailpit(t, email)

	// 2. Verify OTP -> user becomes ACTIVE
	verBody := fmt.Sprintf(`{"email":%q,"code":%q}`, email, otpCode)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/verify-otp", bytes.NewBufferString(verBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on verify-otp, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Protected /me without token -> 401
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /me without token, got %d", rec.Code)
	}

	// 4. Protected /me with tampered token -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer invalid.jwt.token")
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /me with tampered token, got %d", rec.Code)
	}

	// 5. Login -> 200 + accessToken + httpOnly refresh cookie
	loginBody := fmt.Sprintf(`{"email":%q,"password":"StrongPassword#2026"}`, email)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(loginBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d: %s", rec.Code, rec.Body.String())
	}
	var tokRes AuthTokensResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tokRes); err != nil || tokRes.AccessToken == "" {
		t.Fatalf("expected accessToken on login: %s", rec.Body.String())
	}
	var refreshCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == RefreshCookieName {
			refreshCookie = c
		}
	}
	if refreshCookie == nil || !refreshCookie.HttpOnly {
		t.Fatalf("expected httpOnly refresh cookie, got %+v", rec.Result().Cookies())
	}

	// 6. GET /api/v1/me with valid Bearer token
	req = httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+tokRes.AccessToken)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /me, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Refresh rotates cookie, and reusing old cookie revokes family
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	req.AddCookie(refreshCookie)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on refresh, got %d: %s", rec.Code, rec.Body.String())
	}
	var rotatedCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == RefreshCookieName {
			rotatedCookie = c
		}
	}
	if rotatedCookie == nil || rotatedCookie.Value == refreshCookie.Value {
		t.Fatal("expected rotated refresh cookie value")
	}

	// Reuse old refreshCookie -> 401 TOKEN_REUSE_DETECTED
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	req.AddCookie(refreshCookie)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on refresh reuse, got %d", rec.Code)
	}

	// Rotated token was also revoked with family
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	req.AddCookie(rotatedCookie)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after family revocation, got %d", rec.Code)
	}

	// 8. Logout revokes active session
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(loginBody)))
	var logoutCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == RefreshCookieName {
			logoutCookie = c
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	req.AddCookie(logoutCookie)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	req.AddCookie(logoutCookie)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 refreshing logged-out token, got %d", rec.Code)
	}
}
