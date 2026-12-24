package ai

import (
	"log/slog"
	"net/http"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

// Handler exposes HTTP endpoints for the AI assistant.
type Handler struct {
	service *Service
	logger  *slog.Logger
}

// NewHandler creates an AI HTTP handler.
func NewHandler(service *Service, logger *slog.Logger) *Handler {
	return &Handler{service: service, logger: logger}
}

// Status godoc
// @Summary     AI assistant availability status
// @Tags        AI
// @Produce     json
// @Security    BearerAuth
// @Success     200  {object}  StatusOutput
// @Failure     401  {object}  helpers.ProblemDetail
// @Router      /ai/status [get]
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	out, err := h.service.Status(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, out)
}

// Chat godoc
// @Summary     Chat with the AI assistant
// @Tags        AI
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body  body      ChatInput  true  "Chat prompt and optional project context"
// @Success     200   {object}  ChatOutput
// @Failure     400   {object}  helpers.ProblemDetail
// @Failure     403   {object}  helpers.ProblemDetail
// @Failure     404   {object}  helpers.ProblemDetail
// @Failure     422   {object}  helpers.ProblemDetail
// @Failure     429   {object}  helpers.ProblemDetail
// @Router      /ai/chat [post]
func (h *Handler) Chat(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in ChatInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	out, err := h.service.Chat(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, out)
}

// GetSettings godoc
// @Summary     Get organization AI settings
// @Tags        AI
// @Produce     json
// @Security    BearerAuth
// @Success     200  {object}  Settings
// @Failure     401  {object}  helpers.ProblemDetail
// @Failure     403  {object}  helpers.ProblemDetail
// @Router      /ai/settings [get]
func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	out, err := h.service.GetSettings(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, out)
}

// UpdateSettings godoc
// @Summary     Update organization AI settings
// @Tags        AI
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body  body      UpdateSettingsInput  true  "AI settings update"
// @Success     200   {object}  Settings
// @Failure     400   {object}  helpers.ProblemDetail
// @Failure     403   {object}  helpers.ProblemDetail
// @Failure     422   {object}  helpers.ProblemDetail
// @Router      /ai/settings [patch]
func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpdateSettingsInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	out, err := h.service.UpdateSettings(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, out)
}

// GetUsage godoc
// @Summary     Get organization AI usage report
// @Tags        AI
// @Produce     json
// @Security    BearerAuth
// @Success     200  {object}  UsageReport
// @Failure     401  {object}  helpers.ProblemDetail
// @Failure     403  {object}  helpers.ProblemDetail
// @Router      /ai/usage [get]
func (h *Handler) GetUsage(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	out, err := h.service.GetUsage(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, out)
}

// SubmitFeedback godoc
// @Summary     Submit feedback for an AI chat response
// @Tags        AI
// @Accept      json
// @Produce     json
// @Security    BearerAuth
// @Param       body  body  FeedbackInput  true  "Feedback payload"
// @Success     204
// @Failure     400  {object}  helpers.ProblemDetail
// @Failure     404  {object}  helpers.ProblemDetail
// @Failure     422  {object}  helpers.ProblemDetail
// @Router      /ai/feedback [post]
func (h *Handler) SubmitFeedback(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in FeedbackInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if err := h.service.SubmitFeedback(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r)); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ConfirmProposal godoc
// @Summary     Confirm and execute an AI proposal
// @Tags        AI
// @Produce     json
// @Security    BearerAuth
// @Param       id   path      string  true  "Proposal UUID"
// @Success     200  {object}  ProposalResult
// @Failure     403  {object}  helpers.ProblemDetail
// @Failure     404  {object}  helpers.ProblemDetail
// @Failure     409  {object}  helpers.ProblemDetail
// @Router      /ai/proposals/{id}/confirm [post]
func (h *Handler) ConfirmProposal(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.service.ConfirmProposal(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// RejectProposal godoc
// @Summary     Reject an AI proposal
// @Tags        AI
// @Produce     json
// @Security    BearerAuth
// @Param       id   path      string  true  "Proposal UUID"
// @Success     200  {object}  ProposalResult
// @Failure     404  {object}  helpers.ProblemDetail
// @Failure     409  {object}  helpers.ProblemDetail
// @Router      /ai/proposals/{id}/reject [post]
func (h *Handler) RejectProposal(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.service.RejectProposal(r.Context(), p.OrgID, p.UserID, r.PathValue("id"), metaFromRequest(r))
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
		h.logger.Error("ai_handler_error", "request_id", helpers.RequestIDFromContext(r.Context()), "error", err)
	}
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:        helpers.ClientIP(r),
		RequestID: helpers.RequestIDFromContext(r.Context()),
	}
}
