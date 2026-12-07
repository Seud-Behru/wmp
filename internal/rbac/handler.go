package rbac

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler exposes RBAC endpoints for caller permissions, roles, and user role assignments.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

// MePermissions godoc
// @Summary      Get caller's effective permissions
// @Description  Returns the signed-in user's scoped role grants and deduplicated permissions.
// @Tags         RBAC
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  EffectivePermissions
// @Failure      401  {object}  helpers.ProblemDetail
// @Router       /me/permissions [get]
func (h *Handler) MePermissions(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		helpers.WriteProblem(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}
	res, err := h.svc.GetEffectivePermissions(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RolesListResponse wraps role list with total count (FR-GEN-01).
type RolesListResponse struct {
	Items []Role `json:"items"`
	Total int    `json:"total"`
}

// ListRoles godoc
// @Summary      List roles
// @Description  Lists system and organization custom roles with permissions.
// @Tags         RBAC
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  RolesListResponse
// @Failure      401  {object}  helpers.ProblemDetail
// @Failure      403  {object}  helpers.ProblemDetail
// @Router       /roles [get]
func (h *Handler) ListRoles(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	roles, err := h.svc.ListRoles(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, RolesListResponse{Items: roles, Total: len(roles)})
}

// CreateRole godoc
// @Summary      Create a custom role
// @Description  Creates an organization-scoped custom role with permission mappings.
// @Tags         RBAC
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateRoleInput  true  "Role payload"
// @Success      201      {object}  Role
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /roles [post]
func (h *Handler) CreateRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateRoleInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	role, err := h.svc.CreateRole(r.Context(), p.OrgID, p.UserID, in, helpers.ClientIP(r), helpers.RequestIDFromContext(r.Context()))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, role)
}

// GetRole godoc
// @Summary      Get role by ID
// @Tags         RBAC
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Role UUID"
// @Success      200  {object}  Role
// @Failure      403  {object}  helpers.ProblemDetail
// @Failure      404  {object}  helpers.ProblemDetail
// @Router       /roles/{id} [get]
func (h *Handler) GetRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	role, err := h.svc.GetRole(r.Context(), p.OrgID, r.PathValue("id"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, role)
}

// UpdateRole godoc
// @Summary      Update custom role
// @Tags         RBAC
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "Role UUID"
// @Param        request  body      UpdateRoleInput  true  "Updated fields"
// @Success      200      {object}  Role
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /roles/{id} [patch]
func (h *Handler) UpdateRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpdateRoleInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	role, err := h.svc.UpdateRole(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), in, helpers.ClientIP(r), helpers.RequestIDFromContext(r.Context()))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, role)
}

// UserRolesResponse wraps a user's scoped role grants.
type UserRolesResponse struct {
	Items []UserRoleAssignment `json:"items"`
	Total int                  `json:"total"`
}

// ListUserRoles godoc
// @Summary      List user role assignments
// @Tags         RBAC
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "User UUID"
// @Success      200  {object}  UserRolesResponse
// @Failure      403  {object}  helpers.ProblemDetail
// @Failure      404  {object}  helpers.ProblemDetail
// @Router       /users/{id}/roles [get]
func (h *Handler) ListUserRoles(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	items, err := h.svc.ListUserRoles(r.Context(), p.OrgID, r.PathValue("id"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, UserRolesResponse{Items: items, Total: len(items)})
}

// AssignUserRole godoc
// @Summary      Assign a scoped role to a user
// @Tags         RBAC
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "User UUID"
// @Param        request  body      AssignUserRoleInput  true  "Role assignment"
// @Success      200      {object}  UserRoleAssignment
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /users/{id}/roles [put]
func (h *Handler) AssignUserRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in AssignUserRoleInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.AssignUserRole(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), in, helpers.ClientIP(r), helpers.RequestIDFromContext(r.Context()))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RemoveUserRole godoc
// @Summary      Remove a user role assignment
// @Tags         RBAC
// @Security     BearerAuth
// @Produce      json
// @Param        id            path      string  true  "User UUID"
// @Param        assignmentId  path      string  true  "Assignment UUID"
// @Success      200           {object}  map[string]string
// @Failure      403           {object}  helpers.ProblemDetail
// @Failure      404           {object}  helpers.ProblemDetail
// @Router       /users/{id}/roles/{assignmentId} [delete]
func (h *Handler) RemoveUserRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	if err := h.svc.RemoveUserRole(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), r.PathValue("assignmentId"), helpers.ClientIP(r), helpers.RequestIDFromContext(r.Context())); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Role assignment removed."})
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("rbac_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}
