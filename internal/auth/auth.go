package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"wmp/internal/helpers"
)

type ctxKey string

const principalCtxKey ctxKey = "auth_principal"

// Principal represents the authenticated caller extracted strictly from a verified JWT.
type Principal struct {
	UserID string
	OrgID  string
}

// PrincipalFromContext retrieves the verified Principal attached by RequireAuth.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalCtxKey).(*Principal)
	return p, ok && p != nil
}

// ContextWithPrincipal returns a copy of ctx carrying the given Principal.
func ContextWithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey, p)
}

// RequireAuth rejects requests lacking a valid, unexpired JWT so org_id and user_id never come from request bodies.
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := extractAccessToken(r)
		if raw == "" {
			helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
			return
		}

		nowFn := func() time.Time { return time.Now().UTC() }
		if h != nil && h.svc != nil && h.svc.nowFn != nil {
			nowFn = h.svc.nowFn
		}
		claims, err := VerifyAccessToken(h.cfg.JWTSecret, raw, nowFn)
		if err != nil {
			writeAppError(w, err)
			return
		}

		if h == nil || h.svc == nil || h.svc.store == nil {
			helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
			return
		}
		user, err := h.svc.store.GetUserByID(r.Context(), claims.Subject)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
			} else {
				h.handleError(w, r, err)
			}
			return
		}
		if user.MustChangePassword && !isAllowedDuringPasswordChange(r.Method, r.URL.Path) {
			writeAppError(w, ErrPasswordChangeRequired)
			return
		}

		ctx := context.WithValue(r.Context(), principalCtxKey, &Principal{
			UserID: claims.Subject,
			OrgID:  claims.OrgID,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func isAllowedDuringPasswordChange(method, path string) bool {
	if method == http.MethodPost && path == "/api/v1/auth/change-password" {
		return true
	}
	if method == http.MethodGet && path == "/api/v1/me" {
		return true
	}
	if method == http.MethodPost && path == "/api/v1/auth/logout" {
		return true
	}
	return false
}

func extractAccessToken(r *http.Request) string {
	if authz := r.Header.Get("Authorization"); authz != "" {
		if len(authz) >= 7 && strings.EqualFold(authz[:7], "bearer ") {
			return strings.TrimSpace(authz[7:])
		}
	}
	if c, err := r.Cookie(AccessCookieName); err == nil {
		return c.Value
	}
	return ""
}
