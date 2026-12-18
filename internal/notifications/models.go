package notifications

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to perform this action."}
)

func NewValidationError(title string) *AppError {
	return &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "VALIDATION_ERROR", Title: title}
}

func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

const (
	ChannelInApp    = "in_app"
	ChannelEmail    = "email"
	ChannelTelegram = "telegram"

	EventTaskAssigned    = "TASK_ASSIGNED"
	EventCommentMention  = "COMMENT_MENTION"
	EventTaskDueSoon     = "TASK_DUE_SOON"
	EventWorkLogReviewed = "WORK_LOG_REVIEWED"
	EventTaskOverdue     = "TASK_OVERDUE"
	EventPenaltyProposed = "PENALTY_PROPOSED"
	EventMissingWorkLog  = "MISSING_WORK_LOG"
	EventWorkLogBlocked  = "WORK_LOG_BLOCKED"
	EventDailyDigest     = "DAILY_DIGEST"
	EventAuthOTP         = "AUTH_OTP"
	EventPasswordReset   = "PASSWORD_RESET"
	EventAccountLocked   = "ACCOUNT_LOCKED"
	EventSecurityAlert   = "SECURITY_ALERT"

	DigestNone   = "NONE"
	DigestDaily  = "DAILY"
	DigestWeekly = "WEEKLY"

	OutboxPending    = "PENDING"
	OutboxProcessing = "PROCESSING"
	OutboxSent       = "SENT"
	OutboxFailed     = "FAILED"
	OutboxDead       = "DEAD"
	OutboxSkipped    = "SKIPPED"
)

// IsSecurityEvent returns true for mandatory security notifications that users cannot opt out of (M7 rule).
func IsSecurityEvent(eventType string) bool {
	switch strings.ToUpper(strings.TrimSpace(eventType)) {
	case EventAuthOTP, EventPasswordReset, EventAccountLocked, EventSecurityAlert:
		return true
	default:
		return false
	}
}

type NotificationItem struct {
	ID         string          `json:"id"`
	OrgID      string          `json:"orgId"`
	UserID     string          `json:"userId"`
	Kind       string          `json:"kind"`
	EventType  string          `json:"eventType"`
	Channel    string          `json:"channel"`
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	EntityType string          `json:"entityType,omitempty"`
	EntityID   string          `json:"entityId,omitempty"`
	IsSecurity bool            `json:"isSecurity"`
	Metadata   json.RawMessage `json:"metadata,omitempty" swaggertype:"object"`
	ReadAt     *time.Time      `json:"readAt,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
}

type NotificationsPage struct {
	Items       []NotificationItem `json:"items"`
	Total       int                `json:"total"`
	UnreadCount int                `json:"unreadCount"`
	Page        int                `json:"page"`
	PageSize    int                `json:"pageSize"`
}

type NotificationPref struct {
	ID              string    `json:"id"`
	OrgID           string    `json:"orgId"`
	UserID          string    `json:"userId"`
	EventType       string    `json:"eventType"`
	Channel         string    `json:"channel"`
	Enabled         bool      `json:"enabled"`
	DigestFrequency string    `json:"digestFrequency"`
	QuietStart      *string   `json:"quietStart,omitempty"` // HH:MM
	QuietEnd        *string   `json:"quietEnd,omitempty"`   // HH:MM
	UpdatedAt       time.Time `json:"updatedAt"`
}

type UpsertPrefInput struct {
	EventType       string  `json:"eventType"`
	Channel         string  `json:"channel"`
	Enabled         bool    `json:"enabled"`
	DigestFrequency string  `json:"digestFrequency,omitempty"`
	QuietStart      *string `json:"quietStart,omitempty"`
	QuietEnd        *string `json:"quietEnd,omitempty"`
}

type OutboxMessage struct {
	ID              string
	OrgID           string
	OrgTimezone     string
	RecipientUserID string
	RecipientEmail  string
	RecipientName   string
	TelegramChatID  *int64
	EventType       string
	Channel         string
	Subject         string
	Body            string
	EntityType      string
	EntityID        string
	DedupeKey       *string
	IsSecurity      bool
	Status          string
	Attempts        int
	MaxAttempts     int
	QuietStart      *string
	QuietEnd        *string
}

type DispatchInput struct {
	RecipientUserID string
	EventType       string
	Channels        []string // defaults to ["in_app", "email"] if empty
	Title           string
	Body            string
	EntityType      string
	EntityID        string
	DedupeKey       string
	Metadata        map[string]any
}

type DigestCandidate struct {
	OrgID        string
	OrgTimezone  string
	UserID       string
	Email        string
	FullName     string
	OpenCount    int
	OverdueCount int
}
