package invitations

import (
	"log/slog"
	"net/http"
	"time"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

type Handler struct {
	svc     *Service
	authH   *auth.Handler
	logger  *slog.Logger
	pubIPRL *helpers.RateLimiter
}

func NewHandler(svc *Service, authH *auth.Handler, logger *slog.Logger) *Handler {
	return &Handler{
		svc:     svc,
		authH:   authH,
		logger:  logger,
		pubIPRL: helpers.NewRateLimiter(20, time.Minute),
	}
}

func (h *Handler) PublicIPRateLimit() func(http.Handler) http.Handler {
	return h.pubIPRL.Middleware("invite_public_ip")
}

// Create godoc
// @Summary      Create and email an organization invitation
// @Tags         Invitations
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      CreateInvitationInput  true  "Invitation details"
// @Success      201      {object}  Invitation
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /invitations [post]
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in CreateInvitationInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	inv, err := h.svc.Create(r.Context(), p.OrgID, p.UserID, in, metaFromReq(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusCreated, inv)
}

// List godoc
// @Summary      List invitations (filtered by computed status)
// @Tags         Invitations
// @Security     BearerAuth
// @Produce      json
// @Param        status    query     string  false  "PENDING | ACCEPTED | EXPIRED | REVOKED"
// @Param        q         query     string  false  "Email search"
// @Param        page      query     int     false  "Page number"
// @Param        pageSize  query     int     false  "Page size"
// @Success      200       {object}  PagedInvitations
// @Failure      403       {object}  helpers.ProblemDetail
// @Router       /invitations [get]
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	lp := helpers.ParseListParams(r, map[string]string{
		"createdAt": "i.created_at",
		"expiresAt": "i.expires_at",
		"email":     "lower(i.email)",
	}, "-createdAt")
	res, err := h.svc.List(r.Context(), p.OrgID, p.UserID, r.URL.Query().Get("status"), lp)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// Resend godoc
// @Summary      Resend an invitation with a new token and expiry
// @Tags         Invitations
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id       path      string                 true  "Invitation UUID"
// @Param        request  body      ResendInvitationInput  true  "New expiry timestamp"
// @Success      200      {object}  Invitation
// @Failure      403      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Router       /invitations/{id}/resend [post]
func (h *Handler) Resend(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in ResendInvitationInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	inv, err := h.svc.Resend(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), in, metaFromReq(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, inv)
}

// Revoke godoc
// @Summary      Revoke a pending or expired invitation
// @Tags         Invitations
// @Security     BearerAuth
// @Produce      json
// @Param        id   path      string  true  "Invitation UUID"
// @Success      200  {object}  Invitation
// @Failure      403  {object}  helpers.ProblemDetail
// @Failure      404  {object}  helpers.ProblemDetail
// @Failure      409  {object}  helpers.ProblemDetail
// @Router       /invitations/{id} [delete]
func (h *Handler) Revoke(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	inv, err := h.svc.Revoke(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), metaFromReq(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, inv)
}

// Validate godoc
// @Summary      Validate an invitation token
// @Tags         Invitations
// @Produce      json
// @Param        token  query     string  true  "Raw invitation token"
// @Success      200    {object}  ValidateInvitationResponse
// @Failure      404    {object}  helpers.ProblemDetail
// @Failure      409    {object}  helpers.ProblemDetail
// @Failure      410    {object}  helpers.ProblemDetail
// @Failure      429    {object}  helpers.ProblemDetail
// @Router       /invitations/validate [get]
func (h *Handler) Validate(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.ValidateToken(r.Context(), r.URL.Query().Get("token"))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// AcceptInvite godoc
// @Summary      Accept an invitation, activate account, and issue session
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Param        request  body      AcceptInviteInput  true  "Invite acceptance payload"
// @Success      200      {object}  auth.AuthTokensResponse
// @Failure      400      {object}  helpers.ProblemDetail
// @Failure      404      {object}  helpers.ProblemDetail
// @Failure      409      {object}  helpers.ProblemDetail
// @Failure      410      {object}  helpers.ProblemDetail
// @Failure      422      {object}  helpers.ProblemDetail
// @Failure      429      {object}  helpers.ProblemDetail
// @Router       /auth/accept-invite [post]
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	var in AcceptInviteInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.svc.AcceptInvite(r.Context(), in, metaFromReq(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	if h.authH != nil {
		h.authH.SetAuthCookies(w, res)
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	if ae, ok := AsAppError(err); ok {
		helpers.WriteProblem(w, ae.HTTPStatus, ae.Code, ae.Title)
		return
	}
	if h.logger != nil {
		h.logger.Error("invitations_internal_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromReq(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		UserAgent: r.UserAgent(),
		RequestID: helpers.RequestIDFromContext(r.Context()),
		Channel:   "web",
	}
}
