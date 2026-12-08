package collaboration

import (
	"errors"
	"net/http"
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
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to access this task."}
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

type Comment struct {
	ID         string    `json:"id"`
	OrgID      string    `json:"orgId"`
	TaskID     string    `json:"taskId"`
	UserID     string    `json:"userId"`
	AuthorName string    `json:"authorName,omitempty"`
	ParentID   *string   `json:"parentId,omitempty"`
	Body       string    `json:"body"`
	Mentions   []string  `json:"mentions"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type CreateCommentInput struct {
	Body     string   `json:"body"`
	ParentID *string  `json:"parentId,omitempty"`
	Mentions []string `json:"mentions,omitempty"`
}

type ActivityItem struct {
	Source    string    `json:"source"` // HISTORY | COMMENT
	ActorID   *string   `json:"actorId,omitempty"`
	ActorName string    `json:"actorName,omitempty"`
	Action    string    `json:"action"`
	Summary   string    `json:"summary"`
	CreatedAt time.Time `json:"createdAt"`
}

type RequestMeta struct {
	IP        string
	RequestID string
	Channel   string
}
