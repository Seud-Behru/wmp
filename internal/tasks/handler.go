package tasks

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests for tasks, assignees, checklists, and history into Service calls.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var (
	taskSorts = map[string]string{
		"createdAt": "t.created_at",
		"updatedAt": "t.updated_at",
		"dueDate":   "COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))",
		"priority":  "t.priority",
		"status":    "t.status",
		"title":     "t.title",
		"seq":       "t.seq",
	}
	historySorts = map[string]string{
		"createdAt": "created_at",
	}
)

type TasksPage struct {
	Items    []Task `json:"items"`
	Total    int    `json:"total"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
}

type TaskHistoryPage struct {
	Items    []TaskHistoryEntry `json:"items"`
	Total    int                `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"pageSize"`
}

// ListTasks godoc
// @Summary      List tasks
// @Tags         Tasks
// @Security     BearerAuth
// @Produce      json
// @Param        projectId  query     string  false  "Filter by project UUID"
// @Param        status     query     string  false  "Filter by status (TODO, IN_PROGRESS, BLOCKED, DONE)"
// @Param        priority   query     string  false  "Filter by priority (CRITICAL, HIGH, MEDIUM, LOW)"
// @Param        q          query     string  false  "Search by title or task key"
// @Param        page       query     int     false  "Page number"
// @Param        pageSize   query     int     false  "Items per page"
// @Param        sort       query     string  false  "Sort column (createdAt, updatedAt, dueDate, priority, status, title, seq)"
// @Param        dir        query     string  false  "Sort direction (asc, desc)"
// @Success      200        {object}  TasksPage
// @Router       /tasks [get]
func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListTasks(
		r.Context(),
		p.OrgID,
		p.UserID,
		q.Get("projectId"),
		q.Get("status"),
		q.Get("priority"),
		helpers.ParseListParams(r, taskSorts, "createdAt"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListMyTasks godoc
// @Summary      List tasks assigned to the current user
// @Tags         Tasks
// @Security     BearerAuth
// @Produce      json
// @Param        view      query     string  false  "View filter (all, today, week, overdue)"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Param        sort      query     string  false  "Sort column (dueDate, priority, status, createdAt)"
// @Param        dir       query     string  false  "Sort direction (asc, desc)"
// @Success      200       {object}  TasksPage
// @Router       /me/tasks [get]
func (h *Handler) ListMyTasks(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	view := r.URL.Query().Get("view")
	res, err := h.svc.ListMyTasks(
		r.Context(),
		p.OrgID,
		p.UserID,
		view,
		helpers.ParseListParams(r, taskSorts, "dueDate"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateTask godoc
// @Summary      Create task or subtask
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateTaskInput  true  "Task payload"
// @Success      201      {object}  Task
// @Router       /tasks [post]
func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateTaskInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateTask(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// GetTask godoc
// @Summary      Get task details
// @Tags         Tasks
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Task UUID"
// @Success      200  {object}  Task
// @Router       /tasks/{id} [get]
func (h *Handler) GetTask(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetTask(r.Context(), p.OrgID, p.UserID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateTask godoc
// @Summary      Update task
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "Task UUID"
// @Param        request  body      UpdateTaskInput  true  "Task update payload (version required)"
// @Success      200      {object}  Task
// @Router       /tasks/{id} [patch]
func (h *Handler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateTaskInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateTask(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ArchiveTask godoc
// @Summary      Archive task
// @Tags         Tasks
// @Security     BearerAuth
// @Param        id   path  string  true  "Task UUID"
// @Success      204
// @Router       /tasks/{id} [delete]
func (h *Handler) ArchiveTask(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.ArchiveTask(r.Context(), p.OrgID, p.UserID, id, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// BulkUpdate godoc
// @Summary      Bulk update tasks
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      BulkUpdateTasksInput  true  "Bulk update payload"
// @Success      200      {object}  BulkUpdateResult
// @Router       /tasks/bulk [patch]
func (h *Handler) BulkUpdate(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in BulkUpdateTasksInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.BulkUpdate(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AssignTask godoc
// @Summary      Assign users to a task using one of the 7 assignment modes
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "Task UUID"
// @Param        request  body      AssignTaskInput  true  "Assignment payload"
// @Success      200      {array}   TaskAssignee
// @Router       /tasks/{id}/assignees [put]
func (h *Handler) AssignTask(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in AssignTaskInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.AssignTask(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateAssigneeProgress godoc
// @Summary      Update an assignee's status or progress on a task
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                     true  "Task UUID"
// @Param        userId   path      string                     true  "Assignee User UUID"
// @Param        request  body      UpdateAssigneeStatusInput  true  "Assignee status/progress"
// @Success      200      {object}  Task
// @Router       /tasks/{id}/assignees/{userId} [patch]
func (h *Handler) UpdateAssigneeProgress(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateAssigneeStatusInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateAssigneeProgress(r.Context(), p.OrgID, p.UserID, id, uid, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RemoveAssignee godoc
// @Summary      Remove or withdraw an assignee from a task
// @Tags         Tasks
// @Security     BearerAuth
// @Param        id      path  string  true  "Task UUID"
// @Param        userId  path  string  true  "Assignee User UUID"
// @Success      204
// @Router       /tasks/{id}/assignees/{userId} [delete]
func (h *Handler) RemoveAssignee(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, uid := r.PathValue("id"), r.PathValue("userId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(uid) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.RemoveAssignee(r.Context(), p.OrgID, p.UserID, id, uid, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListChecklists godoc
// @Summary      List checklist items for a task
// @Tags         Tasks
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Task UUID"
// @Success      200  {array}   ChecklistItem
// @Router       /tasks/{id}/checklists [get]
func (h *Handler) ListChecklists(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListChecklists(r.Context(), p.OrgID, p.UserID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateChecklist godoc
// @Summary      Create checklist item
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Task UUID"
// @Param        request  body      CreateChecklistInput  true  "Checklist item payload"
// @Success      201      {object}  ChecklistItem
// @Router       /tasks/{id}/checklists [post]
func (h *Handler) CreateChecklist(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in CreateChecklistInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateChecklist(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateChecklist godoc
// @Summary      Update checklist item
// @Tags         Tasks
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Task UUID"
// @Param        itemId   path      string                true  "Checklist Item UUID"
// @Param        request  body      UpdateChecklistInput  true  "Checklist item update"
// @Success      200      {object}  ChecklistItem
// @Router       /tasks/{id}/checklists/{itemId} [patch]
func (h *Handler) UpdateChecklist(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, itemID := r.PathValue("id"), r.PathValue("itemId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(itemID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateChecklistInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateChecklist(r.Context(), p.OrgID, p.UserID, id, itemID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// DeleteChecklist godoc
// @Summary      Delete checklist item
// @Tags         Tasks
// @Security     BearerAuth
// @Param        id      path  string  true  "Task UUID"
// @Param        itemId  path  string  true  "Checklist Item UUID"
// @Success      204
// @Router       /tasks/{id}/checklists/{itemId} [delete]
func (h *Handler) DeleteChecklist(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id, itemID := r.PathValue("id"), r.PathValue("itemId")
	if !helpers.IsValidUUID(id) || !helpers.IsValidUUID(itemID) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	if err := h.svc.DeleteChecklist(r.Context(), p.OrgID, p.UserID, id, itemID, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListHistory godoc
// @Summary      List task change history
// @Tags         Tasks
// @Security     BearerAuth
// @Produce      json
// @Param        id        path      string  true   "Task UUID"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Success      200       {object}  TaskHistoryPage
// @Router       /tasks/{id}/history [get]
func (h *Handler) ListHistory(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListHistory(r.Context(), p.OrgID, p.UserID, id, helpers.ParseListParams(r, historySorts, "createdAt"))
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
		h.logger.Error("tasks_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		RequestID: helpers.RequestIDFromContext(r.Context()),
	}
}
