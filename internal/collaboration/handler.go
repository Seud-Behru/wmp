package collaboration

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var feedSorts = map[string]string{"createdAt": "created_at"}

type CommentsPage struct {
	Items    []Comment `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"pageSize"`
}

type ActivityPage struct {
	Items    []ActivityItem `json:"items"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"pageSize"`
}

// ListComments godoc
// @Summary      List comments on a task
// @Tags         Collaboration
// @Security     BearerAuth
// @Produce      json
// @Param        id        path      string  true   "Task UUID"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Success      200       {object}  CommentsPage
// @Router       /tasks/{id}/comments [get]
func (h *Handler) ListComments(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListComments(r.Context(), p.OrgID, p.UserID, id, helpers.ParseListParams(r, feedSorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreateComment godoc
// @Summary      Post a comment with optional @mentions on a task
// @Tags         Collaboration
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "Task UUID"
// @Param        request  body      CreateCommentInput  true  "Comment payload"
// @Success      201      {object}  Comment
// @Router       /tasks/{id}/comments [post]
func (h *Handler) CreateComment(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in CreateCommentInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreateComment(r.Context(), p.OrgID, p.UserID, id, in, RequestMeta{
		IP: helpers.ClientIP(r), RequestID: helpers.RequestIDFromContext(r.Context()), Channel: "web",
	})
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// ListActivity godoc
// @Summary      List combined task history and comment activity feed
// @Tags         Collaboration
// @Security     BearerAuth
// @Produce      json
// @Param        id        path      string  true   "Task UUID"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Success      200       {object}  ActivityPage
// @Router       /tasks/{id}/activity [get]
func (h *Handler) ListActivity(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ListActivity(r.Context(), p.OrgID, p.UserID, id, helpers.ParseListParams(r, feedSorts, "createdAt"))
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
		h.logger.Error("collaboration_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}
