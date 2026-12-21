package telegram

import (
	"errors"
	"net/http"
	"time"
)

const (
	WebhookStatusVerified   = "VERIFIED"
	WebhookStatusUnverified = "UNVERIFIED"
	WebhookStatusError      = "ERROR"
	WebhookStatusDisabled   = "DISABLED"

	DefaultWebhookURL           = "/api/v1/telegram/webhook"
	DefaultRateLimitPerMinute   = 30
	DefaultLinkCodeExpiryMinute = 10
)

type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

func NewValidationError(title string) *AppError {
	return &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "VALIDATION_ERROR", Title: title}
}

var (
	ErrAccountUnavailable = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Account not found."}
	ErrAlreadyLinked      = &AppError{HTTPStatus: http.StatusConflict, Code: "TELEGRAM_ALREADY_LINKED", Title: "This Telegram account is already linked to another WMP account."}
	ErrDisabled           = &AppError{HTTPStatus: http.StatusServiceUnavailable, Code: "TELEGRAM_DISABLED", Title: "Telegram integration is disabled or not configured."}
	ErrRateLimited        = &AppError{HTTPStatus: http.StatusTooManyRequests, Code: "RATE_LIMITED", Title: "Telegram rate limit exceeded."}
	ErrInvalidLink        = errors.New("Telegram link is invalid, expired, or already used")
)

type LinkStatus struct {
	Linked   bool       `json:"linked"`
	Username *string    `json:"telegramUsername,omitempty"`
	LinkedAt *time.Time `json:"telegramLinkedAt,omitempty"`
}

type LinkResponse struct {
	LinkURL   string `json:"linkUrl"`
	ExpiresIn int    `json:"expiresInSeconds"`
}

type WebhookInfo struct {
	URL                  string `json:"url"`
	HasCustomCertificate bool   `json:"has_custom_certificate"`
	PendingUpdateCount   int    `json:"pending_update_count"`
	LastErrorDate        int64  `json:"last_error_date,omitempty"`
	LastErrorMessage     string `json:"last_error_message,omitempty"`
}

type LinkedMember struct {
	UserID           string     `json:"userId"`
	FullName         string     `json:"fullName"`
	Email            string     `json:"email"`
	TelegramUsername *string    `json:"telegramUsername,omitempty"`
	TelegramChatID   int64      `json:"telegramChatId"`
	TelegramLinkedAt *time.Time `json:"telegramLinkedAt,omitempty"`
}

type AllowedCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

func DefaultAllowedCommands() []AllowedCommand {
	return []AllowedCommand{
		{Command: "/mytasks", Description: "List open assigned tasks", Enabled: true},
		{Command: "/help", Description: "Show available bot commands", Enabled: true},
		{Command: "/start", Description: "Link your WMP account", Enabled: true},
	}
}

type AdminTelegramConfig struct {
	Enabled                      bool             `json:"enabled"`
	BotUsername                  string           `json:"botUsername"`
	HasBotToken                  bool             `json:"hasBotToken"`
	BotTokenMasked               string           `json:"botTokenMasked"`
	HasWebhookSecret             bool             `json:"hasWebhookSecret"`
	WebhookSecretMasked          string           `json:"webhookSecretMasked"`
	WebhookURL                   string           `json:"webhookUrl"`
	WebhookStatus                string           `json:"webhookStatus"`
	LastVerifiedAt               *time.Time       `json:"lastVerifiedAt"`
	LastError                    *string          `json:"lastError"`
	RateLimitPerMinute           int              `json:"rateLimitPerMinute"`
	LinkCodeExpiryMinutes        int              `json:"linkCodeExpiryMinutes"`
	BlockConfidentialEvaluations bool             `json:"blockConfidentialEvaluations"`
	AuditChannelTag              string           `json:"auditChannelTag"`
	NotifyTaskAssigned           bool             `json:"notifyTaskAssigned"`
	NotifyTaskOverdue            bool             `json:"notifyTaskOverdue"`
	NotifyWorkLogReview          bool             `json:"notifyWorkLogReview"`
	NotifyPenaltyApplied         bool             `json:"notifyPenaltyApplied"`
	AllowedCommands              []AllowedCommand `json:"allowedCommands"`
	LinkedMembersCount           int              `json:"linkedMembersCount"`
	UpdatedAt                    *time.Time       `json:"updatedAt,omitempty"`
	UpdatedByName                *string          `json:"updatedByName,omitempty"`
}

type UpdateAdminTelegramConfigInput struct {
	Enabled               *bool            `json:"enabled,omitempty"`
	BotUsername           *string          `json:"botUsername,omitempty"`
	BotToken              *string          `json:"botToken,omitempty"`
	WebhookSecret         *string          `json:"webhookSecret,omitempty"`
	WebhookURL            *string          `json:"webhookUrl,omitempty"`
	RateLimitPerMinute    *int             `json:"rateLimitPerMinute,omitempty"`
	LinkCodeExpiryMinutes *int             `json:"linkCodeExpiryMinutes,omitempty"`
	NotifyTaskAssigned    *bool            `json:"notifyTaskAssigned,omitempty"`
	NotifyTaskOverdue     *bool            `json:"notifyTaskOverdue,omitempty"`
	NotifyWorkLogReview   *bool            `json:"notifyWorkLogReview,omitempty"`
	NotifyPenaltyApplied  *bool            `json:"notifyPenaltyApplied,omitempty"`
	AllowedCommands       []AllowedCommand `json:"allowedCommands,omitempty"`
}

type TelegramConfigRecord struct {
	OrgID                 string
	Enabled               bool
	BotUsername           string
	BotTokenEnc           string
	WebhookSecretEnc      string
	WebhookURL            string
	WebhookStatus         string
	LastVerifiedAt        *time.Time
	LastError             *string
	RateLimitPerMinute    int
	LinkCodeExpiryMinutes int
	NotifyTaskAssigned    bool
	NotifyTaskOverdue     bool
	NotifyWorkLogReview   bool
	NotifyPenaltyApplied  bool
	AllowedCommands       []AllowedCommand
	LinkedMembersCount    int
	UpdatedAt             time.Time
	UpdatedBy             *string
	UpdatedByName         *string
}

type RequestMeta struct {
	IP            string
	RequestID     string
	PublicBaseURL string
}

type telegramUpdate struct {
	Message *telegramMessage `json:"message"`
}

type telegramMessage struct {
	From telegramUser `json:"from"`
	Chat telegramChat `json:"chat"`
	Text string       `json:"text"`
}

type telegramUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username,omitempty"`
}

type telegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}
