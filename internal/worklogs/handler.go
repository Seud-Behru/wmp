package worklogs

import (
	"log/slog"
	"net/http"
	"strconv"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests for work_logs, time_entries, missing logs, and work_periods.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var (
	workLogSorts = map[string]string{
		"logDate":   "wl.log_date",
		"hours":     "wl.hours",
		"status":    "wl.status",
		"createdAt": "wl.created_at",
	}
	periodSorts = map[string]string{
		"startDate": "start_date",
		"endDate":   "end_date",
		"status":    "status",
	}
)

type WorkLogsPage struct {
	Items    []WorkLog `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"pageSize"`
}

type TimeEntriesPage struct {
	Items    []TimeEntry `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

type WorkPeriodsPage struct {
	Items    []WorkPeriod `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

// ListWorkLogs godoc
// @Summary      List scoped work logs
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        taskId    query     string  false  "Filter by task UUID"
// @Param        userId    query     string  false  "Filter by user UUID"
// @Param        from      query     string  false  "Start date (YYYY-MM-DD)"
// @Param        to        query     string  false  "End date (YYYY-MM-DD)"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Param        sort      query     string  false  "Sort column (logDate, hours, status, createdAt)"
// @Param        dir       query     string  false  "Sort direction (asc, desc)"
// @Success      200       {object}  WorkLogsPage
// @Router       /work-logs [get]
func (h *Handler) ListWorkLogs(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListWorkLogs(
		r.Context(), p.OrgID, p.UserID,
		q.Get("taskId"), q.Get("userId"), q.Get("from"), q.Get("to"),
		helpers.ParseListParams(r, workLogSorts, "logDate"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListMyWorkLogs godoc
// @Summary      List caller's own work logs
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        taskId    query     string  false  "Filter by task UUID"
// @Param        from      query     string  false  "Start date (YYYY-MM-DD)"
// @Param        to        query     string  false  "End date (YYYY-MM-DD)"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Success      200       {object}  WorkLogsPage
// @Router       /me/work-logs [get]
func (h *Handler) ListMyWorkLogs(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListMyWorkLogs(
		r.Context(), p.OrgID, p.UserID,
		q.Get("taskId"), q.Get("from"), q.Get("to"),
		helpers.ParseListParams(r, workLogSorts, "logDate"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListMyMissingLogs godoc
// @Summary      Detect missing daily work logs on working days (FR-LOG-05)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        from  query     string  false  "Start date (YYYY-MM-DD)"
// @Param        to    query     string  false  "End date (YYYY-MM-DD)"
// @Success      200   {object}  MissingLogsResponse
// @Router       /me/missing-logs [get]
func (h *Handler) ListMyMissingLogs(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListMyMissingLogs(r.Context(), p.OrgID, p.UserID, q.Get("from"), q.Get("to"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateWorkLog godoc
// @Summary      Create daily work log (assign-only BR-05, 0.25h steps, <=24h/day)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateWorkLogInput  true  "Work log payload"
// @Success      201      {object}  WorkLog
// @Router       /work-logs [post]
func (h *Handler) CreateWorkLog(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateWorkLogInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateWorkLog(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateWorkLog godoc
// @Summary      Update existing work log within edit window and open work period
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "Work Log UUID"
// @Param        request  body      UpdateWorkLogInput  true  "Work log update payload (version required)"
// @Success      200      {object}  WorkLog
// @Router       /work-logs/{id} [patch]
func (h *Handler) UpdateWorkLog(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateWorkLogInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateWorkLog(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// DeleteWorkLog godoc
// @Summary      Delete a work log (interns may only delete PENDING_REVIEW or REJECTED logs)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Param        id       path  string  true  "Work Log UUID"
// @Param        version  query int     true  "Expected work log version"
// @Success      204
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /work-logs/{id} [delete]
func (h *Handler) DeleteWorkLog(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var version int
	if rawVer := r.URL.Query().Get("version"); rawVer != "" {
		v, err := strconv.Atoi(rawVer)
		if err != nil {
			helpers.WriteProblem(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "version must be an integer.")
			return
		}
		version = v
	} else if r.ContentLength > 0 {
		var body struct {
			Version int `json:"version"`
		}
		if err := helpers.DecodeJSON(w, r, &body); err != nil {
			helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		version = body.Version
	}
	if err := h.svc.DeleteWorkLog(r.Context(), p.OrgID, p.UserID, id, version, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListReviewQueue godoc
// @Summary      List intern work logs awaiting review (scoped by team/department/all)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        status        query     string  false  "PENDING_REVIEW | APPROVED | REJECTED (default PENDING_REVIEW)"
// @Param        teamId        query     string  false  "Filter by team UUID"
// @Param        departmentId  query     string  false  "Filter by department UUID"
// @Param        userId        query     string  false  "Filter by intern user UUID"
// @Param        from          query     string  false  "Start date (YYYY-MM-DD)"
// @Param        to            query     string  false  "End date (YYYY-MM-DD)"
// @Param        page          query     int     false  "Page number"
// @Param        pageSize      query     int     false  "Items per page"
// @Success      200           {object}  WorkLogsPage
// @Failure      403           {object}  helpers.ProblemDetail
// @Router       /work-logs/review-queue [get]
func (h *Handler) ListReviewQueue(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListReviewQueue(
		r.Context(), p.OrgID, p.UserID,
		q.Get("status"), q.Get("teamId"), q.Get("departmentId"), q.Get("userId"), q.Get("from"), q.Get("to"),
		helpers.ParseListParams(r, workLogSorts, "logDate"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ApproveWorkLog godoc
// @Summary      Approve an intern work log
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string               true   "Work Log UUID"
// @Param        request  body      ApproveWorkLogInput  false  "Optional review note and version"
// @Success      200      {object}  WorkLog
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Router       /work-logs/{id}/approve [post]
func (h *Handler) ApproveWorkLog(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in ApproveWorkLogInput
	if r.ContentLength > 0 {
		if err := helpers.DecodeJSON(w, r, &in); err != nil {
			helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
	}
	res, err := h.svc.ApproveWorkLog(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RejectWorkLog godoc
// @Summary      Reject an intern work log (note required)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "Work Log UUID"
// @Param        request  body      RejectWorkLogInput  true  "Rejection note (required) and optional version"
// @Success      200      {object}  WorkLog
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /work-logs/{id}/reject [post]
func (h *Handler) RejectWorkLog(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in RejectWorkLogInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.RejectWorkLog(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListTimeEntries godoc
// @Summary      List scoped time entries
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        taskId    query     string  false  "Filter by task UUID"
// @Param        userId    query     string  false  "Filter by user UUID"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Success      200       {object}  TimeEntriesPage
// @Router       /time-entries [get]
func (h *Handler) ListTimeEntries(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListTimeEntries(r.Context(), p.OrgID, p.UserID, q.Get("taskId"), q.Get("userId"), helpers.ParseListParams(r, workLogSorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateTimeEntry godoc
// @Summary      Start a timer time entry for an assigned task
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateTimeEntryInput  true  "Time entry start payload"
// @Success      201      {object}  TimeEntry
// @Router       /time-entries [post]
func (h *Handler) CreateTimeEntry(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateTimeEntryInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateTimeEntry(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateTimeEntry godoc
// @Summary      Stop or update a time entry
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                true  "Time Entry UUID"
// @Param        request  body      UpdateTimeEntryInput  true  "Time entry update payload"
// @Success      200      {object}  TimeEntry
// @Router       /time-entries/{id} [patch]
func (h *Handler) UpdateTimeEntry(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateTimeEntryInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateTimeEntry(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListWorkPeriods godoc
// @Summary      List work periods (OPEN, IN_REVIEW, FINALIZED)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int  false  "Page number"
// @Param        pageSize  query     int  false  "Items per page"
// @Success      200       {object}  WorkPeriodsPage
// @Router       /work-periods [get]
func (h *Handler) ListWorkPeriods(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListWorkPeriods(r.Context(), p.OrgID, helpers.ParseListParams(r, periodSorts, "startDate"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateWorkPeriod godoc
// @Summary      Create lockable work period
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateWorkPeriodInput  true  "Work period payload"
// @Success      201      {object}  WorkPeriod
// @Router       /work-periods [post]
func (h *Handler) CreateWorkPeriod(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateWorkPeriodInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateWorkPeriod(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdateWorkPeriod godoc
// @Summary      Finalize or reopen a work period (reopen requires written reason)
// @Tags         WorkLogs
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                 true  "Work Period UUID"
// @Param        request  body      UpdateWorkPeriodInput  true  "Work period state transition"
// @Success      200      {object}  WorkPeriod
// @Router       /work-periods/{id} [patch]
func (h *Handler) UpdateWorkPeriod(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdateWorkPeriodInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateWorkPeriod(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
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
		h.logger.Error("worklogs_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		RequestID: helpers.RequestIDFromContext(r.Context()),
		Channel:   "web",
	}
}
