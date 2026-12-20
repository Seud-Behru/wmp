package evaluations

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

// ListScores godoc
// @Summary List authorized evaluation scores
// @Tags Evaluations
// @Security BearerAuth
// @Produce json
// @Param modelId query string false "Scoring model UUID"
// @Param projectId query string false "Project UUID"
// @Param scoreDate query string false "Score date (YYYY-MM-DD)"
// @Param userId query string false "User UUID"
// @Success 200 {object} ScoreList
// @Router /evaluations/scores [get]
func (h *Handler) ListScores(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListScores(r.Context(), p.OrgID, p.UserID, q.Get("modelId"), q.Get("projectId"), q.Get("scoreDate"), q.Get("userId"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpsertScore godoc
// @Summary Create or update an evaluation score
// @Tags Evaluations
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param request body CreateScoreInput true "Score payload"
// @Success 200 {object} Score
// @Router /evaluations/scores [post]
func (h *Handler) UpsertScore(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateScoreInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpsertScore(r.Context(), p.OrgID, p.UserID, in, requestMeta(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// GetPeriod godoc
// @Summary Get evaluation period state
// @Tags Evaluations
// @Security BearerAuth
// @Produce json
// @Success 200 {object} PeriodState
// @Router /evaluations/period [get]
func (h *Handler) GetPeriod(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.GetPeriod(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdatePeriod godoc
// @Summary Change evaluation period state
// @Tags Evaluations
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param request body UpdatePeriodInput true "Period state"
// @Success 200 {object} PeriodState
// @Router /evaluations/period [patch]
func (h *Handler) UpdatePeriod(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpdatePeriodInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdatePeriod(r.Context(), p.OrgID, p.UserID, in, requestMeta(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListModels godoc
// @Summary List scoring models
// @Tags Evaluations
// @Security BearerAuth
// @Produce json
// @Success 200 {object} ModelList
// @Router /evaluations/models [get]
func (h *Handler) ListModels(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListModels(r.Context(), p.OrgID, p.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateModel godoc
// @Summary Update a scoring model
// @Tags Evaluations
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Scoring model UUID"
// @Param request body UpdateModelInput true "Partial model update"
// @Success 200 {object} ScoringModel
// @Router /evaluations/models/{id} [patch]
func (h *Handler) UpdateModel(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpdateModelInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdateModel(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), in, requestMeta(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// Reports godoc
// @Summary Get authorized evaluation reports
// @Tags Evaluations
// @Security BearerAuth
// @Produce json
// @Param date query string false "Anchor date (YYYY-MM-DD)"
// @Param period query string false "Report period: day, week, month, or all"
// @Success 200 {object} ReportsResponse
// @Router /evaluations/reports [get]
func (h *Handler) Reports(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.Reports(r.Context(), p.OrgID, p.UserID, ScoreReportInput{Date: r.URL.Query().Get("date"), Period: r.URL.Query().Get("period")})
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if appErr, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, appErr.HTTPStatus, appErr.Code, appErr.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("evaluations_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func requestMeta(r *http.Request) RequestMeta {
	return RequestMeta{IP: helpers.ClientIP(r), RequestID: helpers.RequestIDFromContext(r.Context()), Channel: "web"}
}
