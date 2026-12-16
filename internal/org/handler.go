package org

import (
	"log/slog"
	"net/http"
	"strings"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests for organization units and users into Service calls.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var (
	deptSorts    = map[string]string{"name": "name", "createdAt": "created_at"}
	teamSorts    = map[string]string{"name": "name", "createdAt": "created_at"}
	groupSorts   = map[string]string{"name": "name", "createdAt": "created_at"}
	programSorts = map[string]string{"name": "name", "startDate": "start_date", "endDate": "end_date", "createdAt": "created_at"}
	userSorts    = map[string]string{"fullName": "full_name", "email": "email", "createdAt": "created_at", "status": "status"}
)

// --- Swagger DTO wrappers (swaggo renders concrete structs cleanly) ---

type DepartmentsPage struct {
	Items    []Department `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

type TeamsPage struct {
	Items    []Team `json:"items"`
	Total    int    `json:"total"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
}

type GroupsPage struct {
	Items    []Group `json:"items"`
	Total    int     `json:"total"`
	Page     int     `json:"page"`
	PageSize int     `json:"pageSize"`
}

type ProgramsPage struct {
	Items    []Program `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"pageSize"`
}

type MembersPage struct {
	Items    []MemberSummary `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

type UsersPage struct {
	Items    []UserRecord `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

// --- Departments ---

// ListDepartments godoc
// @Summary      List departments
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Page size"
// @Param        sort      query     string  false  "Sort field (name, -name, createdAt, -createdAt)"
// @Param        q         query     string  false  "Search by name"
// @Param        parentId  query     string  false  "Filter by parent department UUID"
// @Success      200       {object}  DepartmentsPage
// @Router       /departments [get]
func (h *Handler) ListDepartments(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	lp := helpers.ParseListParams(r, deptSorts, "name")
	var parentID *string
	if raw := r.URL.Query().Get("parentId"); raw != "" {
		if !helpers.IsValidUUID(raw) {
			helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "parentId must be a valid UUID.")
			return
		}
		parentID = &raw
	}
	res, err := h.svc.ListDepartmentsForViewer(r.Context(), p.OrgID, p.UserID, parentID, lp)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateDepartment godoc
// @Summary      Create department
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateDepartmentInput  true  "Department payload"
// @Success      201      {object}  Department
// @Router       /departments [post]
func (h *Handler) CreateDepartment(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateDepartmentInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateDepartment(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetDepartment godoc
// @Summary      Get department by ID
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Department UUID"
// @Success      200  {object}  Department
// @Router       /departments/{id} [get]
func (h *Handler) GetDepartment(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetDepartment(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateDepartment godoc
// @Summary      Update department
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                 true  "Department UUID"
// @Param        request  body      UpdateDepartmentInput  true  "Department update"
// @Success      200      {object}  Department
// @Router       /departments/{id} [patch]
func (h *Handler) UpdateDepartment(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateDepartmentInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateDepartment(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListDepartmentMembers godoc
// @Summary      List department members
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Department UUID"
// @Success      200  {object}  MembersPage
// @Router       /departments/{id}/members [get]
func (h *Handler) ListDepartmentMembers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListDepartmentMembers(r.Context(), p.OrgID, id, helpers.ParseListParams(r, userSorts, "fullName"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AddDepartmentMember godoc
// @Summary      Add member to department
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "Department UUID"
// @Param        request  body      AddMemberInput  true  "User UUID"
// @Success      201      {object}  map[string]string
// @Router       /departments/{id}/members [post]
func (h *Handler) AddDepartmentMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	var in AddMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(in.UserID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.AddDepartmentMember(r.Context(), p.OrgID, p.UserID, id, in.UserID, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, map[string]string{"message": "Member added."})
}

// RemoveDepartmentMember godoc
// @Summary      Remove member from department
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id      path      string  true  "Department UUID"
// @Param        userId  path      string  true  "User UUID"
// @Success      200     {object}  map[string]string
// @Router       /departments/{id}/members/{userId} [delete]
func (h *Handler) RemoveDepartmentMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveDepartmentMember(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Member removed."})
}

// --- Teams ---

// ListTeams godoc
// @Summary      List teams
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        page          query     int     false  "Page number"
// @Param        pageSize      query     int     false  "Page size"
// @Param        sort          query     string  false  "Sort field"
// @Param        q             query     string  false  "Search by name"
// @Param        departmentId  query     string  false  "Filter by department UUID"
// @Success      200           {object}  TeamsPage
// @Router       /teams [get]
func (h *Handler) ListTeams(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	lp := helpers.ParseListParams(r, teamSorts, "name")
	var deptID *string
	if raw := r.URL.Query().Get("departmentId"); raw != "" {
		if !helpers.IsValidUUID(raw) {
			helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "departmentId must be a valid UUID.")
			return
		}
		deptID = &raw
	}
	res, err := h.svc.ListTeamsForViewer(r.Context(), p.OrgID, p.UserID, deptID, lp)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateTeam godoc
// @Summary      Create team
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateTeamInput  true  "Team payload"
// @Success      201      {object}  Team
// @Router       /teams [post]
func (h *Handler) CreateTeam(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateTeamInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateTeam(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetTeam godoc
// @Summary      Get team by ID
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Team UUID"
// @Success      200  {object}  Team
// @Router       /teams/{id} [get]
func (h *Handler) GetTeam(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetTeam(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateTeam godoc
// @Summary      Update team
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "Team UUID"
// @Param        request  body      UpdateTeamInput  true  "Team update"
// @Success      200      {object}  Team
// @Router       /teams/{id} [patch]
func (h *Handler) UpdateTeam(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateTeamInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateTeam(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListTeamMembers godoc
// @Summary      List team members
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Team UUID"
// @Success      200  {object}  MembersPage
// @Router       /teams/{id}/members [get]
func (h *Handler) ListTeamMembers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListTeamMembers(r.Context(), p.OrgID, id, helpers.ParseListParams(r, userSorts, "fullName"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AddTeamMember godoc
// @Summary      Add member to team
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "Team UUID"
// @Param        request  body      AddMemberInput  true  "User UUID"
// @Success      201      {object}  map[string]string
// @Router       /teams/{id}/members [post]
func (h *Handler) AddTeamMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	var in AddMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(in.UserID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.AddTeamMember(r.Context(), p.OrgID, p.UserID, id, in.UserID, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, map[string]string{"message": "Member added."})
}

// RemoveTeamMember godoc
// @Summary      Remove member from team
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id      path      string  true  "Team UUID"
// @Param        userId  path      string  true  "User UUID"
// @Success      200     {object}  map[string]string
// @Router       /teams/{id}/members/{userId} [delete]
func (h *Handler) RemoveTeamMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveTeamMember(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Member removed."})
}

// --- Groups ---

// ListGroups godoc
// @Summary      List groups
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Page size"
// @Param        sort      query     string  false  "Sort field"
// @Param        q         query     string  false  "Search by name"
// @Success      200       {object}  GroupsPage
// @Router       /groups [get]
func (h *Handler) ListGroups(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListGroups(r.Context(), p.OrgID, helpers.ParseListParams(r, groupSorts, "name"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateGroup godoc
// @Summary      Create group
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateGroupInput  true  "Group payload"
// @Success      201      {object}  Group
// @Router       /groups [post]
func (h *Handler) CreateGroup(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateGroupInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateGroup(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetGroup godoc
// @Summary      Get group by ID
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Group UUID"
// @Success      200  {object}  Group
// @Router       /groups/{id} [get]
func (h *Handler) GetGroup(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetGroup(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateGroup godoc
// @Summary      Update group
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string            true  "Group UUID"
// @Param        request  body      UpdateGroupInput  true  "Group update"
// @Success      200      {object}  Group
// @Router       /groups/{id} [patch]
func (h *Handler) UpdateGroup(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateGroupInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateGroup(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListGroupMembers godoc
// @Summary      List group members
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Group UUID"
// @Success      200  {object}  MembersPage
// @Router       /groups/{id}/members [get]
func (h *Handler) ListGroupMembers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListGroupMembers(r.Context(), p.OrgID, id, helpers.ParseListParams(r, userSorts, "fullName"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AddGroupMember godoc
// @Summary      Add member to group
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "Group UUID"
// @Param        request  body      AddMemberInput  true  "User UUID"
// @Success      201      {object}  map[string]string
// @Router       /groups/{id}/members [post]
func (h *Handler) AddGroupMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	var in AddMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(in.UserID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.AddGroupMember(r.Context(), p.OrgID, p.UserID, id, in.UserID, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, map[string]string{"message": "Member added."})
}

// RemoveGroupMember godoc
// @Summary      Remove member from group
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id      path      string  true  "Group UUID"
// @Param        userId  path      string  true  "User UUID"
// @Success      200     {object}  map[string]string
// @Router       /groups/{id}/members/{userId} [delete]
func (h *Handler) RemoveGroupMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveGroupMember(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Member removed."})
}

// --- Programs ---

// ListPrograms godoc
// @Summary      List programs
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Page size"
// @Param        sort      query     string  false  "Sort field"
// @Param        q         query     string  false  "Search by name"
// @Param        status    query     string  false  "Filter by status"
// @Success      200       {object}  ProgramsPage
// @Router       /programs [get]
func (h *Handler) ListPrograms(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListPrograms(r.Context(), p.OrgID, r.URL.Query().Get("status"), helpers.ParseListParams(r, programSorts, "startDate"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateProgram godoc
// @Summary      Create program
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateProgramInput  true  "Program payload"
// @Success      201      {object}  Program
// @Router       /programs [post]
func (h *Handler) CreateProgram(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateProgramInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateProgram(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetProgram godoc
// @Summary      Get program by ID
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Program UUID"
// @Success      200  {object}  Program
// @Router       /programs/{id} [get]
func (h *Handler) GetProgram(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetProgram(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateProgram godoc
// @Summary      Update program
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "Program UUID"
// @Param        request  body      UpdateProgramInput  true  "Program update"
// @Success      200      {object}  Program
// @Router       /programs/{id} [patch]
func (h *Handler) UpdateProgram(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateProgramInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateProgram(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListProgramMembers godoc
// @Summary      List program members
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Program UUID"
// @Success      200  {object}  MembersPage
// @Router       /programs/{id}/members [get]
func (h *Handler) ListProgramMembers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListProgramMembers(r.Context(), p.OrgID, id, helpers.ParseListParams(r, userSorts, "fullName"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AddProgramMember godoc
// @Summary      Add member to program
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "Program UUID"
// @Param        request  body      AddMemberInput  true  "User UUID"
// @Success      201      {object}  map[string]string
// @Router       /programs/{id}/members [post]
func (h *Handler) AddProgramMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	var in AddMemberInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(in.UserID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.AddProgramMember(r.Context(), p.OrgID, p.UserID, id, in.UserID, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, map[string]string{"message": "Member added."})
}

// RemoveProgramMember godoc
// @Summary      Remove member from program
// @Tags         Organization
// @Security     BearerAuth
// @Produce      json
// @Param        id      path      string  true  "Program UUID"
// @Param        userId  path      string  true  "User UUID"
// @Success      200     {object}  map[string]string
// @Router       /programs/{id}/members/{userId} [delete]
func (h *Handler) RemoveProgramMember(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveProgramMember(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]string{"message": "Member removed."})
}

// --- People Directory & User Lifecycle ---

// ListUsers godoc
// @Summary      People directory
// @Description  Lists organization users respecting RBAC visibility rules (guests denied; team leads scoped to teammates).
// @Tags         Users
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Page size"
// @Param        sort      query     string  false  "Sort field (fullName, email, status, createdAt)"
// @Param        q         query     string  false  "Search name, email, or job title"
// @Param        status    query     string  false  "Filter by status (INVITED, ACTIVE, ON_LEAVE, DEACTIVATED)"
// @Success      200       {object}  UsersPage
// @Failure      403       {object}  helpers.ProblemDetail
// @Router       /users [get]
func (h *Handler) ListUsers(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListUsers(r.Context(), p.OrgID, p.UserID, r.URL.Query().Get("status"), helpers.ParseListParams(r, userSorts, "fullName"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// GetUser godoc
// @Summary      Get user by ID
// @Tags         Users
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "User UUID"
// @Success      200  {object}  UserRecord
// @Router       /users/{id} [get]
func (h *Handler) GetUser(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetUser(r.Context(), p.OrgID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateUser godoc
// @Summary      Update user profile or status
// @Tags         Users
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "User UUID"
// @Param        request  body      UpdateUserInput  true  "User update"
// @Success      200      {object}  UserRecord
// @Router       /users/{id} [patch]
func (h *Handler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateUserInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateUser(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// DeactivateUser godoc
// @Summary      Deactivate user
// @Description  Marks user DEACTIVATED and revokes active refresh sessions without deleting history (FR-ORG-08).
// @Tags         Users
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "User UUID"
// @Success      200  {object}  UserRecord
// @Router       /users/{id}/deactivate [post]
func (h *Handler) DeactivateUser(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.DeactivateUser(r.Context(), p.OrgID, p.UserID, id, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// SetDepartmentHead godoc
// @Summary      Assign a department head
// @Description  Assigns an ACTIVE user as the department head.
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "Department UUID"
// @Param        request  body      org.SetDepartmentHeadInput  true  "Department head user"
// @Success      200      {object}  org.Department
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /departments/{id}/head [put]
func (h *Handler) SetDepartmentHead(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in SetDepartmentHeadInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.SetDepartmentHead(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), strings.TrimSpace(in.UserID), metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// SetTeamLead godoc
// @Summary      Assign a team lead
// @Description  Assigns an ACTIVE member of the team's department as team lead.
// @Tags         Organization
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "Team UUID"
// @Param        request  body      org.SetTeamLeadInput  true  "Team lead user"
// @Success      200      {object}  org.Team
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /teams/{id}/lead [put]
func (h *Handler) SetTeamLead(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in SetTeamLeadInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.SetTeamLead(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), strings.TrimSpace(in.UserID), metaFromRequest(r))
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
		h.logger.Error("org_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		RequestID: helpers.RequestIDFromContext(r.Context()),
	}
}
