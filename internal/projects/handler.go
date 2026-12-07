package projects

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests for categories, projects, members, and milestones into Service calls.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var (
	catSorts       = map[string]string{"name": "name", "createdAt": "created_at"}
	projectSorts   = map[string]string{"name": "name", "key": "key", "status": "status", "createdAt": "created_at"}
	milestoneSorts = map[string]string{"dueDate": "due_date", "name": "name", "createdAt": "created_at"}
)

type CategoriesPage struct {
	Items    []Category `json:"items"`
	Total    int        `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"pageSize"`
}

type ProjectsPage struct {
	Items    []Project `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"pageSize"`
}

type ProjectMembersPage struct {
	Items    []ProjectMember `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

type MilestonesPage struct {
	Items    []Milestone `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

// --- Categories ---

// ListCategories godoc
// @Summary      List project categories
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  CategoriesPage
// @Router       /project-categories [get]
func (h *Handler) ListCategories(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListCategories(r.Context(), p.OrgID, helpers.ParseListParams(r, catSorts, "name"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateCategory godoc
// @Summary      Create project category
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateCategoryInput  true  "Category payload"
// @Success      201      {object}  Category
// @Router       /project-categories [post]
func (h *Handler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateCategoryInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateCategory(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateCategory godoc
// @Summary      Update project category
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "Category UUID"
// @Param        request  body      UpdateCategoryInput  true  "Category update"
// @Success      200      {object}  Category
// @Router       /project-categories/{id} [patch]
func (h *Handler) UpdateCategory(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateCategoryInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateCategory(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// --- Projects ---

// ListProjects godoc
// @Summary      List accessible projects
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        page        query     int     false  "Page number"
// @Param        pageSize    query     int     false  "Page size"
// @Param        sort        query     string  false  "Sort field (name, key, status, createdAt)"
// @Param        q           query     string  false  "Search by name or key"
// @Param        status      query     string  false  "Filter by status"
// @Param        categoryId  query     string  false  "Filter by category UUID"
// @Success      200         {object}  ProjectsPage
// @Router       /projects [get]
func (h *Handler) ListProjects(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	catID := r.URL.Query().Get("categoryId")
	if catID != "" && !helpers.IsValidUUID(catID) {
		helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "categoryId must be a valid UUID.")
		return
	}
	res, err := h.svc.ListProjects(r.Context(), p.OrgID, p.UserID, r.URL.Query().Get("status"), catID, helpers.ParseListParams(r, projectSorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateProject godoc
// @Summary      Create project
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateProjectInput  true  "Project payload"
// @Success      201      {object}  Project
// @Router       /projects [post]
func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateProjectInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateProject(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetProject godoc
// @Summary      Get project by ID
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Project UUID"
// @Success      200  {object}  Project
// @Failure      403  {object}  helpers.ProblemDetail
// @Failure      404  {object}  helpers.ProblemDetail
// @Router       /projects/{id} [get]
func (h *Handler) GetProject(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetProject(r.Context(), p.OrgID, p.UserID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateProject godoc
// @Summary      Update project
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "Project UUID"
// @Param        request  body      UpdateProjectInput  true  "Project update"
// @Success      200      {object}  Project
// @Failure      409      {object}  helpers.ProblemDetail
// @Router       /projects/{id} [patch]
func (h *Handler) UpdateProject(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateProjectInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateProject(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// DeleteProject godoc
// @Summary      Archive or delete project
// @Description  Archives the project instead of deleting once it has tasks (FR-PRJ-10).
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Project UUID"
// @Success      200  {object}  DeleteProjectResult
// @Router       /projects/{id} [delete]
func (h *Handler) DeleteProject(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.DeleteProject(r.Context(), p.OrgID, p.UserID, id, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// --- Members ---

// ListMembers godoc
// @Summary      List project members
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Project UUID"
// @Success      200  {object}  ProjectMembersPage
// @Router       /projects/{id}/members [get]
func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListMembers(r.Context(), p.OrgID, p.UserID, id, helpers.ParseListParams(r, catSorts, "name"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AddMember godoc
// @Summary      Add project member with project role
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "Project UUID"
// @Param        request  body      AddProjectMemberInput   true  "Member and role"
// @Success      201      {object}  ProjectMember
// @Router       /projects/{id}/members [post]
func (h *Handler) AddMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	var in AddProjectMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(in.UserID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.AddMember(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateMemberRole godoc
// @Summary      Update project member role
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                    true  "Project UUID"
// @Param        userId   path      string                    true  "User UUID"
// @Param        request  body      UpdateProjectMemberInput  true  "Role update"
// @Success      200      {object}  ProjectMember
// @Router       /projects/{id}/members/{userId} [patch]
func (h *Handler) UpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateProjectMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateMemberRole(r.Context(), p.OrgID, p.UserID, id, uid, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RemoveMember godoc
// @Summary      Remove member from project
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        id      path      string  true  "Project UUID"
// @Param        userId  path      string  true  "User UUID"
// @Success      200     {object}  map[string]string
// @Router       /projects/{id}/members/{userId} [delete]
func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveMember(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Member removed."})
}

// --- Milestones ---

// ListMilestones godoc
// @Summary      List project milestones
// @Tags         Projects
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Project UUID"
// @Success      200  {object}  MilestonesPage
// @Router       /projects/{id}/milestones [get]
func (h *Handler) ListMilestones(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListMilestones(r.Context(), p.OrgID, p.UserID, id, helpers.ParseListParams(r, milestoneSorts, "dueDate"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateMilestone godoc
// @Summary      Create milestone
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Project UUID"
// @Param        request  body      CreateMilestoneInput  true  "Milestone payload"
// @Success      201      {object}  Milestone
// @Router       /projects/{id}/milestones [post]
func (h *Handler) CreateMilestone(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in CreateMilestoneInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateMilestone(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateMilestone godoc
// @Summary      Update milestone
// @Tags         Projects
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id           path      string                true  "Project UUID"
// @Param        milestoneId  path      string                true  "Milestone UUID"
// @Param        request      body      UpdateMilestoneInput  true  "Milestone update"
// @Success      200          {object}  Milestone
// @Router       /projects/{id}/milestones/{milestoneId} [patch]
func (h *Handler) UpdateMilestone(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, mid := r.PathValue("id"), r.PathValue("milestoneId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(mid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateMilestoneInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateMilestone(r.Context(), p.OrgID, p.UserID, id, mid, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("projects_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		RequestID: helpers.RequestIDFromContext(r.Context()),
	}
}
