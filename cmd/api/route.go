package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	httpSwagger "github.com/swaggo/http-swagger/v2"
	"wmp/cmd/api/docs"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/helpers"
)

// RouterDeps bundles dependencies needed by HTTP routes and middleware.
type RouterDeps struct {
	Config      *config.Config
	Logger      *slog.Logger
	Pool        *pgxpool.Pool
	AuthHandler *auth.Handler
}

// newRouter wires all routes, Swagger UI, and the middleware chain in one organized location.
func newRouter(deps RouterDeps) http.Handler {
	mux := http.NewServeMux()

	registerSystemRoutes(mux, deps)
	registerSwaggerRoutes(mux)
	registerAuthRoutes(mux, deps.AuthHandler)

	var handler http.Handler = mux
	handler = helpers.CORS(deps.Config.CORSOrigins)(handler)
	handler = helpers.SecurityHeaders(!deps.Config.IsDevelopment())(handler)
	handler = helpers.BodyLimit(1 << 20)(handler)
	handler = helpers.StructuredLogger(deps.Logger)(handler)
	handler = helpers.Recover(deps.Logger)(handler)
	handler = helpers.RequestID(handler)
	return handler
}

func registerSystemRoutes(mux *http.ServeMux, deps RouterDeps) {
	mux.HandleFunc("GET /health", healthHandler())
	mux.HandleFunc("GET /ready", readyHandler(deps.Pool, deps.Logger))
}

func registerSwaggerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
	})
	mux.Handle("GET /swagger/{path...}", httpSwagger.Handler(
		httpSwagger.URL("/swagger/doc.json"),
	))
	mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(docs.SwaggerInfo.ReadDoc()))
	})
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(generatedSwaggerYAML)
	})
}

func registerAuthRoutes(mux *http.ServeMux, h *auth.Handler) {
	if h == nil {
		return
	}
	authRL := h.AuthIPRateLimit()
	otpRL := h.OTPIPRateLimit()

	mux.Handle("POST /api/v1/auth/register", authRL(http.HandlerFunc(h.Register)))
	mux.Handle("POST /api/v1/auth/verify-otp", otpRL(http.HandlerFunc(h.VerifyOTP)))
	mux.Handle("POST /api/v1/auth/resend-otp", otpRL(http.HandlerFunc(h.ResendOTP)))
	mux.Handle("POST /api/v1/auth/login", authRL(http.HandlerFunc(h.Login)))
	mux.Handle("POST /api/v1/auth/refresh", authRL(http.HandlerFunc(h.Refresh)))
	mux.Handle("POST /api/v1/auth/logout", http.HandlerFunc(h.Logout))
	mux.Handle("POST /api/v1/auth/forgot-password", otpRL(http.HandlerFunc(h.ForgotPassword)))
	mux.Handle("POST /api/v1/auth/reset-password", otpRL(http.HandlerFunc(h.ResetPassword)))

	mux.Handle("GET /api/v1/me", h.RequireAuth(http.HandlerFunc(h.Me)))
}

func healthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func readyHandler(pool *pgxpool.Pool, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			helpers.WriteProblem(w, http.StatusServiceUnavailable, "NOT_READY", "Database pool is not initialized")
			return
		}
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(pingCtx); err != nil {
			if logger != nil {
				logger.Warn("readiness_db_unavailable", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
			}
			helpers.WriteProblem(w, http.StatusServiceUnavailable, "NOT_READY", "Database connection unavailable")
			return
		}
		_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
