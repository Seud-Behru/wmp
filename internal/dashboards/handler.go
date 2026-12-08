package dashboards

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

// GetMyDashboard godoc
// @Summary      Get personal dashboard (tasks, due soon, overdue, missing logs, notifications, KPIs)
// @Tags         Dashboards
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  PersonalDashboard
// @Router       /dashboards/me [get]
func (h *Handler) GetMyDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.GetMyDashboard(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// GetProjectDashboard godoc
// @Summary      Get project KPIs (on-time delivery, cycle time, throughput, overdue & blocked ratios)
// @Tags         Dashboards
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Project UUID"
// @Success      200  {object}  ProjectKPIs
// @Router       /dashboards/projects/{id} [get]
func (h *Handler) GetProjectDashboard(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.GetProjectDashboard(r.Context(), p.OrgID, p.UserID, id)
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
		h.logger.Error("dashboards_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}
