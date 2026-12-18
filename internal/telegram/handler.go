package telegram

import (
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

func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	provided := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if h.webhookSecret == "" || len(provided) != len(h.webhookSecret) ||
		subtle.ConstantTimeCompare([]byte(provided), []byte(h.webhookSecret)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var update telegramUpdate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&update); err != nil {
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	if update.Message != nil {
		if err := h.handleMessage(r, update.Message); err != nil {
			h.logError("telegram_webhook_processing_failed", err)
			http.Error(w, "webhook processing failed", http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) handleMessage(r *http.Request, message *telegramMessage) error {
	if message.Chat.Type != "private" || message.Chat.ID <= 0 || message.From.ID <= 0 {
		return nil
	}
	fields := strings.Fields(message.Text)
	if len(fields) == 0 {
		return nil
	}
	command := strings.ToLower(strings.SplitN(fields[0], "@", 2)[0])
	switch command {
	case "/start":
		if len(fields) != 2 {
			return h.reply(r, message.Chat.ID, "To link your account, create a Telegram link from your WMP notification settings, then open it here.")
		}
		if err := h.service.CompleteLink(r.Context(), fields[1], message.From.ID, message.Chat.ID); err != nil {
			if errors.Is(err, ErrInvalidLink) {
				return h.reply(r, message.Chat.ID, "This link is invalid, expired, or already used. Create a new link from WMP notification settings.")
			}
			if errors.Is(err, ErrAlreadyLinked) {
				return h.reply(r, message.Chat.ID, "This Telegram account is already linked to another WMP account.")
			}
			return err
		}
		return h.reply(r, message.Chat.ID, "Your WMP account is linked. You can now enable Telegram in notification preferences.")
	case "/help":
		return h.reply(r, message.Chat.ID, "WMP Telegram delivers notifications to your private chat. Link your account from WMP notification settings.")
	}
	return nil
}

func (h *Handler) reply(r *http.Request, chatID int64, text string) error {
	return h.messenger.SendText(r.Context(), chatID, text)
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
