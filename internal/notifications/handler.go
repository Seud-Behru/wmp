package notifications

import (
	"log/slog"
	"net/http"
	"strings"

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

var notifSorts = map[string]string{"createdAt": "created_at"}

// ListMyNotifications godoc
// @Summary      List caller's in-app notifications with unread count
// @Tags         Notifications
// @Security     BearerAuth
// @Produce      json
// @Param        unreadOnly  query     bool  false  "Return only unread notifications"
// @Param        page        query     int   false  "Page number"
// @Param        pageSize    query     int   false  "Items per page"
// @Success      200         {object}  NotificationsPage
// @Router       /me/notifications [get]
func (h *Handler) ListMyNotifications(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	unreadOnly := strings.EqualFold(r.URL.Query().Get("unreadOnly"), "true")
	res, err := h.svc.ListMyNotifications(r.Context(), p.OrgID, p.UserID, unreadOnly, helpers.ParseListParams(r, notifSorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// MarkRead godoc
// @Summary      Mark a notification as read
// @Tags         Notifications
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Notification UUID"
// @Success      200  {object}  NotificationItem
// @Router       /me/notifications/{id}/read [patch]
func (h *Handler) MarkRead(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.MarkRead(r.Context(), p.OrgID, p.UserID, id)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// MarkAllRead godoc
// @Summary      Mark all caller notifications as read
// @Tags         Notifications
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  map[string]int64
// @Router       /me/notifications/read-all [post]
func (h *Handler) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	cnt, err := h.svc.MarkAllRead(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]int64{"updatedCount": cnt})
}

// ListPrefs godoc
// @Summary      List caller's notification preferences per channel and event
// @Tags         Notifications
// @Security     BearerAuth
// @Produce      json
// @Success      200  {array}   NotificationPref
// @Router       /me/notification-prefs [get]
func (h *Handler) ListPrefs(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListPrefs(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpsertPref godoc
// @Summary      Set notification preference for an event and channel (security notices locked ON)
// @Tags         Notifications
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      UpsertPrefInput  true  "Notification preference payload"
// @Success      200      {object}  NotificationPref
// @Router       /me/notification-prefs [put]
func (h *Handler) UpsertPref(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpsertPrefInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpsertPref(r.Context(), p.OrgID, p.UserID, in, helpers.ClientIP(r), helpers.RequestIDFromContext(r.Context()))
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
		h.logger.Error("notifications_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}
