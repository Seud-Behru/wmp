package telegram

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"wmp/internal/auth"
	"wmp/internal/helpers"
)

type Handler struct {
	service       *Service
	messenger     Messenger
	webhookSecret string
	logger        *slog.Logger
}

func NewHandler(service *Service, messenger Messenger, webhookSecret string, logger *slog.Logger) *Handler {
	return &Handler{
		service:       service,
		messenger:     messenger,
		webhookSecret: webhookSecret,
		logger:        logger,
	}
}

func (h *Handler) LinkStatus(w http.ResponseWriter, r *http.Request) {
	principal, _ := auth.PrincipalFromContext(r.Context())
	status, err := h.service.LinkStatus(r.Context(), principal.OrgID, principal.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, status)
}

func (h *Handler) StartLink(w http.ResponseWriter, r *http.Request) {
	principal, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.service.StartLink(r.Context(), principal.OrgID, principal.UserID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = helpers.WriteJSON(w, http.StatusCreated, res)
}

func (h *Handler) Unlink(w http.ResponseWriter, r *http.Request) {
	principal, _ := auth.PrincipalFromContext(r.Context())
	if err := h.service.Unlink(r.Context(), principal.OrgID, principal.UserID); err != nil {
		h.handleErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetAdminConfig godoc
// @Summary      Get organization Telegram bot configuration
// @Tags         TelegramAdmin
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  AdminTelegramConfig
// @Router       /admin/integrations/telegram [get]
func (h *Handler) GetAdminConfig(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.service.GetAdminConfig(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// UpdateAdminConfig godoc
// @Summary      Update organization Telegram bot configuration
// @Tags         TelegramAdmin
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request  body      UpdateAdminTelegramConfigInput  true  "Telegram config"
// @Success      200      {object}  AdminTelegramConfig
// @Router       /admin/integrations/telegram [put]
func (h *Handler) UpdateAdminConfig(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	var in UpdateAdminTelegramConfigInput
	if err := helpers.DecodeJSON(w, r, &in); err != nil {
		helpers.WriteProblem(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	res, err := h.service.UpdateAdminConfig(r.Context(), p.OrgID, p.UserID, in, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// VerifyAdminConfig godoc
// @Summary      Verify Telegram bot token and webhook status
// @Tags         TelegramAdmin
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  AdminTelegramConfig
// @Router       /admin/integrations/telegram/verify [post]
func (h *Handler) VerifyAdminConfig(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	res, err := h.service.VerifyAdminConfig(r.Context(), p.OrgID, p.UserID, metaFromRequest(r))
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	_ = helpers.WriteJSON(w, http.StatusOK, res)
}

// ListLinks godoc
// @Summary      List active Telegram-linked organization members
// @Tags         TelegramAdmin
// @Security     BearerAuth
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Router       /admin/integrations/telegram/links [get]
func (h *Handler) ListLinks(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFromContext(r.Context())
	links, err := h.service.ListLinkedMembers(r.Context(), p.OrgID)
	if err != nil {
		h.handleErr(w, r, err)
		return
	}
	if links == nil {
		links = []LinkedMember{}
	}
	_ = helpers.WriteJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	provided := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	var rt RuntimeConfig
	matched := false

	if h.webhookSecret != "" {
		if len(provided) == len(h.webhookSecret) &&
			subtle.ConstantTimeCompare([]byte(provided), []byte(h.webhookSecret)) == 1 {
			matched = true
			rt = RuntimeConfig{
				Enabled:            true,
				RateLimitPerMinute: DefaultRateLimitPerMinute,
				AllowedCommands:    DefaultAllowedCommands(),
			}
		}
	} else if h.service != nil {
		resolved, anyEnabled, err := h.service.ResolveWebhookRuntime(r.Context(), provided)
		if err != nil {
			h.logError("telegram_webhook_config_error", err)
			http.Error(w, "telegram unavailable", http.StatusServiceUnavailable)
			return
		}
		if !anyEnabled {
			h.logWarn("telegram_webhook_rejected", "reason", "integration_disabled", "remote_ip", helpers.ClientIP(r), "request_id", helpers.RequestIDFromContext(r.Context()))
			http.Error(w, "telegram integration disabled", http.StatusServiceUnavailable)
			return
		}
		if resolved.Enabled {
			matched = true
			rt = resolved
		}
	}

	if !matched {
		reason := "invalid_secret_token"
		if provided == "" {
			reason = "missing_secret_token"
		}
		h.logWarn("telegram_webhook_verification_failed",
			"reason", reason,
			"provided_len", len(provided),
			"remote_ip", helpers.ClientIP(r),
			"request_id", helpers.RequestIDFromContext(r.Context()),
		)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.service != nil && !h.service.AllowWebhookCall(rt.OrgID, rt.RateLimitPerMinute) {
		h.logWarn("telegram_webhook_rate_limited", "org_id", rt.OrgID, "remote_ip", helpers.ClientIP(r))
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	var update telegramUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&update); err != nil {
		h.logWarn("telegram_webhook_invalid_payload", "error", err, "remote_ip", helpers.ClientIP(r))
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	if update.Message != nil {
		if err := h.handleMessage(r, rt, update.Message); err != nil {
			h.logError("telegram_webhook_processing_failed", err)
			http.Error(w, "webhook processing failed", http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) handleMessage(r *http.Request, rt RuntimeConfig, message *telegramMessage) error {
	if message.Chat.Type != "private" || message.Chat.ID <= 0 || message.From.ID <= 0 {
		return nil
	}
	fields := strings.Fields(message.Text)
	if len(fields) == 0 {
		return nil
	}
	command := strings.ToLower(strings.SplitN(fields[0], "@", 2)[0])
	if !isCommandAllowed(rt.AllowedCommands, command) {
		return nil
	}

	switch command {
	case "/start":
		if len(fields) != 2 {
			return h.reply(r.Context(), rt, message.Chat.ID, "To link your account, create a Telegram link from your WMP notification settings, then open it here.")
		}
		if err := h.service.CompleteLink(r.Context(), fields[1], message.From.ID, message.Chat.ID, message.From.Username); err != nil {
			if errors.Is(err, ErrInvalidLink) {
				h.logWarn("telegram_link_token_rejected", "reason", "invalid_expired_or_used", "chat_id", message.Chat.ID, "telegram_user_id", message.From.ID)
				return h.reply(r.Context(), rt, message.Chat.ID, "This link is invalid, expired, or already used. Create a new link from WMP notification settings.")
			}
			if errors.Is(err, ErrAlreadyLinked) {
				h.logWarn("telegram_link_conflict", "reason", "telegram_account_already_linked", "chat_id", message.Chat.ID, "telegram_user_id", message.From.ID)
				return h.reply(r.Context(), rt, message.Chat.ID, "This Telegram account is already linked to another WMP account.")
			}
			return err
		}
		return h.reply(r.Context(), rt, message.Chat.ID, "Your WMP account is linked. You can now enable Telegram in notification preferences.")
	case "/help":
		return h.reply(r.Context(), rt, message.Chat.ID, "WMP Telegram delivers notifications to your private chat. Link your account from WMP notification settings.")
	case "/mytasks":
		if rt.OrgID == "" {
			return nil
		}
		tasks, err := h.service.ListOpenTasksByChat(r.Context(), rt.OrgID, message.From.ID, message.Chat.ID)
		if err != nil {
			return err
		}
		if len(tasks) == 0 {
			return h.reply(r.Context(), rt, message.Chat.ID, "You have no open assigned tasks.")
		}
		return h.reply(r.Context(), rt, message.Chat.ID, "Your open tasks:\n"+strings.Join(tasks, "\n"))
	}
	return nil
}

func isCommandAllowed(cmds []AllowedCommand, cmd string) bool {
	if len(cmds) == 0 {
		return true
	}
	for _, c := range cmds {
		if strings.EqualFold(strings.TrimSpace(c.Command), cmd) {
			return c.Enabled
		}
	}
	// /start and /help are allowed unless explicitly disabled in allowedCommands.
	return cmd == "/start" || cmd == "/help"
}

func (h *Handler) reply(ctx context.Context, rt RuntimeConfig, chatID int64, text string) error {
	if rt.BotToken != "" && h.service != nil && h.service.botAPI != nil {
		return h.service.SendTextForRuntime(ctx, rt, chatID, text)
	}
	if h.messenger != nil {
		return h.messenger.SendText(ctx, chatID, text)
	}
	return nil
}

func (h *Handler) handleErr(w http.ResponseWriter, r *http.Request, err error) {
	var appErr *AppError
	if errors.As(err, &appErr) {
		helpers.WriteProblem(w, appErr.HTTPStatus, appErr.Code, appErr.Title)
		return
	}
	h.logError("telegram_internal_error", err)
	helpers.WriteProblem(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
}

func (h *Handler) logError(event string, err error) {
	if h.logger != nil {
		h.logger.Error(event, "error", err)
	}
}

func (h *Handler) logWarn(event string, args ...any) {
	if h.logger != nil {
		h.logger.Warn(event, args...)
	}
}

func metaFromRequest(r *http.Request) RequestMeta {
	return RequestMeta{
		IP:            helpers.ClientIP(r),
		RequestID:     helpers.RequestIDFromContext(r.Context()),
		PublicBaseURL: publicBaseURLFromRequest(r),
	}
}

func publicBaseURLFromRequest(r *http.Request) string {
	if r == nil || r.Host == "" {
		return ""
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if strings.EqualFold(proto, "https") || r.TLS != nil {
		return "https://" + r.Host
	}
	return ""
}
