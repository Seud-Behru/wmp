package penalties

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler translates HTTP requests for penalty policies, evaluator adjustments, and member penalties into Service calls.
type Handler struct {
	svc    *Service
	logger *slog.Logger
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

var (
	policySorts = map[string]string{
		"name":      "name",
		"createdAt": "created_at",
		"updatedAt": "updated_at",
		"active":    "active",
	}
	penaltySorts = map[string]string{
		"createdAt": "sa.created_at",
		"updatedAt": "sa.updated_at",
		"daysLate":  "sa.days_late",
		"amount":    "sa.amount",
		"status":    "sa.status",
	}
)

type PenaltyPoliciesPage struct {
	Items    []PenaltyPolicy `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

type ScoreAdjustmentsPage struct {
	Items    []ScoreAdjustment `json:"items"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"pageSize"`
}

// ListPolicies godoc
// @Summary      List late-submission penalty policies (admin only)
// @Tags         Penalties
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Items per page"
// @Param        sort      query     string  false  "Sort column (name, createdAt, updatedAt, active)"
// @Param        dir       query     string  false  "Sort direction (asc, desc)"
// @Success      200       {object}  PenaltyPoliciesPage
// @Router       /penalty-policies [get]
func (h *Handler) ListPolicies(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListPoliciesForActor(r.Context(), p.OrgID, p.UserID, helpers.ParseListParams(r, policySorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// CreatePolicy godoc
// @Summary      Create late-submission penalty policy (admin only)
// @Tags         Penalties
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreatePolicyInput  true  "Penalty policy payload"
// @Success      201      {object}  PenaltyPolicy
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /penalty-policies [post]
func (h *Handler) CreatePolicy(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreatePolicyInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.CreatePolicy(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

// UpdatePolicy godoc
// @Summary      Update late-submission penalty policy (admin only)
// @Tags         Penalties
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string             true  "Policy UUID"
// @Param        request  body      UpdatePolicyInput  true  "Policy update payload (version required)"
// @Success      200      {object}  PenaltyPolicy
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /penalty-policies/{id} [patch]
func (h *Handler) UpdatePolicy(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in UpdatePolicyInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.UpdatePolicy(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListPenalties godoc
// @Summary      List scoped late-submission penalties (evaluator only)
// @Tags         Penalties
// @Security     BearerAuth
// @Produce      json
// @Param        projectId  query     string  false  "Filter by project UUID"
// @Param        userId     query     string  false  "Filter by assignee user UUID"
// @Param        status     query     string  false  "Filter by status (PROPOSED, APPLIED, WAIVED)"
// @Param        page       query     int     false  "Page number"
// @Param        pageSize   query     int     false  "Items per page"
// @Param        sort       query     string  false  "Sort column (createdAt, updatedAt, daysLate, amount, status)"
// @Param        dir        query     string  false  "Sort direction (asc, desc)"
// @Success      200        {object}  ScoreAdjustmentsPage
// @Router       /penalties [get]
func (h *Handler) ListPenalties(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	q := r.URL.Query()
	res, err := h.svc.ListPenalties(
		r.Context(),
		p.OrgID,
		p.UserID,
		q.Get("projectId"),
		q.Get("userId"),
		q.Get("status"),
		helpers.ParseListParams(r, penaltySorts, "createdAt"),
	)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ApplyPenalty godoc
// @Summary      Apply a proposed late-submission penalty (evaluator only)
// @Tags         Penalties
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Score Adjustment UUID"
// @Success      200  {object}  ScoreAdjustment
// @Router       /penalties/{id}/apply [post]
func (h *Handler) ApplyPenalty(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	res, err := h.svc.ApplyPenalty(r.Context(), p.OrgID, p.UserID, id, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// WaivePenalty godoc
// @Summary      Waive a late-submission penalty with a written reason (evaluator only)
// @Tags         Penalties
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string             true  "Score Adjustment UUID"
// @Param        request  body      WaivePenaltyInput  true  "Written waive reason"
// @Success      200      {object}  ScoreAdjustment
// @Router       /penalties/{id}/waive [post]
func (h *Handler) WaivePenalty(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	id := r.PathValue("id")
	if !helpers.IsValidUUID(id) {
		helpers.WriteProblem(w, http.StatusNotFound, "NOT_FOUND", "Resource not found.")
		return
	}
	var in WaivePenaltyInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.WaivePenalty(r.Context(), p.OrgID, p.UserID, id, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListMyPenalties godoc
// @Summary      List caller's own penalties subject to evaluation visibility policy (FR-EVL-11)
// @Tags         Penalties
// @Security     BearerAuth
// @Produce      json
// @Param        page      query     int  false  "Page number"
// @Param        pageSize  query     int  false  "Items per page"
// @Success      200       {object}  MyPenaltiesPage
// @Router       /me/penalties [get]
func (h *Handler) ListMyPenalties(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.svc.ListMyPenalties(r.Context(), p.OrgID, p.UserID, helpers.ParseListParams(r, penaltySorts, "createdAt"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		if len(ae.FieldErrors) > 0 {
			helpers.WriteProblemWithFields(w, ae.HTTPStatus, ae.Code, ae.Title, ae.FieldErrors)
			return
		}
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("penalties_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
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
