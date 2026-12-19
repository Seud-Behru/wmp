package rbac

import (
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// RequirePermission enforces server-side deny-by-default authorization on every protected route (FR-RBAC-04).
func RequirePermission(svc *Service, action, resource string, scopeType string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFromContext(r.Context())
			if !ok {
				helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
				return
			}
			allowed, err := svc.Can(r.Context(), p.UserID, action, resource, Scope{
				OrgID: p.OrgID,
				Type:  scopeType,
			})
			if err != nil {
				helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Permission check failed.")
				return
			}
			if !allowed {
				helpers.WriteProblem(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireOrganizationOwnerOrAdmin gates organization provisioning operations by assigned role.
func RequireOrganizationOwnerOrAdmin(svc *Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFromContext(r.Context())
			if !ok {
				helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
				return
			}
			allowed, err := svc.IsOrganizationOwnerOrAdmin(r.Context(), p.OrgID, p.UserID)
			if err != nil {
				helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Role check failed.")
				return
			}
			if !allowed {
				helpers.WriteProblem(w, http.StatusForbidden, "FORBIDDEN", "You do not have permission to perform this action.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
