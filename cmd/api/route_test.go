package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wmp/internal/config"
)

func testRouter() http.Handler {
	cfg := &config.Config{
		Env:             "test",
		JWTSecret:       "test-secret-that-is-at-least-32-characters-long",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		CORSOrigins:     []string{"http://localhost:3000"},
		SwaggerEnabled:  true,
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	return newRouter(RouterDeps{
		Config: cfg,
		Logger: logger,
		Pool:   nil,
	})
}

func TestSystemAndSwaggerRoutes(t *testing.T) {
	router := testRouter()

	// /health returns 200 liveness even without DB
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /health, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected application/json Content-Type on /health")
	}

	// /ready returns 503 with application/json header when DB pool is nil
	req = httptest.NewRequest(http.MethodGet, "/ready", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for /ready without db, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected application/json Content-Type on 503 /ready, got %q", rec.Header().Get("Content-Type"))
	}

	// /swagger UI and generated OpenAPI JSON/YAML
	req = httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SwaggerUIBundle") {
		t.Fatalf("expected Swagger UI 200, got %d", rec.Code)
	}

	for _, path := range []string{"/swagger/doc.json", "/api/v1/openapi.json", "/api/v1/openapi.yaml"} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "/auth/register") {
			t.Fatalf("expected /auth/register documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/permissions") {
			t.Fatalf("expected /me/permissions documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/departments") {
			t.Fatalf("expected /departments documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/projects") {
			t.Fatalf("expected /projects documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/tasks") {
			t.Fatalf("expected /tasks documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/tasks") {
			t.Fatalf("expected /me/tasks documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/penalty-policies") {
			t.Fatalf("expected /penalty-policies documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/penalties") {
			t.Fatalf("expected /penalties documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/penalties") {
			t.Fatalf("expected /me/penalties documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/evaluations/scores") ||
			!strings.Contains(rec.Body.String(), "/evaluations/period") ||
			!strings.Contains(rec.Body.String(), "/evaluations/models") ||
			!strings.Contains(rec.Body.String(), "/evaluations/reports") {
			t.Fatalf("expected evaluation routes documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/work-logs") {
			t.Fatalf("expected /work-logs documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/missing-logs") {
			t.Fatalf("expected /me/missing-logs documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/work-periods") {
			t.Fatalf("expected /work-periods documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/audit") {
			t.Fatalf("expected /audit documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/comments") {
			t.Fatalf("expected /comments documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/dashboards/me") {
			t.Fatalf("expected /dashboards/me documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/notifications") {
			t.Fatalf("expected /me/notifications documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/me/notification-prefs") {
			t.Fatalf("expected /me/notification-prefs documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/imports") {
			t.Fatalf("expected /imports documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/invitations") || !strings.Contains(rec.Body.String(), "/auth/accept-invite") {
			t.Fatalf("expected invitation routes documented in %s", path)
		}
		if !strings.Contains(rec.Body.String(), "/work-logs/review-queue") || !strings.Contains(rec.Body.String(), "/work-logs/{id}/approve") || !strings.Contains(rec.Body.String(), "/work-logs/{id}/reject") {
			t.Fatalf("expected work-log approval routes documented in %s", path)
		}
	}
}

func TestProductionDisablesSwaggerAndEnforcesStrictCORS(t *testing.T) {
	cfg := &config.Config{
		Env:            "production",
		JWTSecret:      "test-secret-that-is-at-least-32-characters-long",
		CORSOrigins:    []string{"https://wmp.example.com"},
		SwaggerEnabled: false,
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	router := newRouter(RouterDeps{Config: cfg, Logger: logger})

	for _, path := range []string{"/swagger/index.html", "/api/v1/openapi.json", "/api/v1/openapi.yaml"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 when swagger disabled for %s, got %d", path, rec.Code)
		}
	}

	// Disallowed origin must not get Access-Control-Allow-Origin
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected empty ACAO for disallowed origin, got %q", got)
	}

	// Allowed origin gets exact ACAO + credentials + HSTS
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "https://wmp.example.com")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://wmp.example.com" {
		t.Fatalf("expected exact allowed origin header, got %q", got)
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("expected HSTS header in production mode")
	}
}

func TestRouteGroupRateLimitsAndHealthExemption(t *testing.T) {
	router := testRouter()

	// Burn through the 120 req/min general /api/v1/ rate limit from a single IP
	got429 := false
	for i := 0; i < 125; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nonexistent", nil)
		req.RemoteAddr = "198.51.100.77:54321"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			got429 = true
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429")
			}
			break
		}
	}
	if !got429 {
		t.Fatalf("expected /api/v1/* rate limit to trigger 429 on burst")
	}

	// /health must remain unthrottled for load balancer / container healthchecks
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "198.51.100.77:54321"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /health exempt from /api/v1/ rate limit, got %d", rec.Code)
	}
}
