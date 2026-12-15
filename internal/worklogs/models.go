package worklogs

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
	ErrNotFound           = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden          = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to perform this action."}
	ErrNotAssigned        = &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "NOT_ASSIGNED", Title: "Work logs and time entries may only be recorded by active assignees of the task."}
	ErrDuplicateLog       = &AppError{HTTPStatus: http.StatusConflict, Code: "DUPLICATE_WORK_LOG", Title: "A work log already exists for this user, task, and date."}
	ErrDailyHoursExceeded = &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "DAILY_HOURS_EXCEEDED", Title: "Total work log hours for a single day cannot exceed 24."}
	ErrPeriodFinalized    = &AppError{HTTPStatus: http.StatusConflict, Code: "PERIOD_FINALIZED", Title: "This date falls inside a finalized work period and cannot be modified until reopened."}
	ErrVersionConflict    = &AppError{HTTPStatus: http.StatusConflict, Code: "VERSION_CONFLICT", Title: "Record was modified by another request; reload and retry."}
	ErrRunningTimerExists = &AppError{HTTPStatus: http.StatusConflict, Code: "TIMER_ALREADY_RUNNING", Title: "Stop your active timer before starting a new one."}
	ErrWorkLogLocked      = &AppError{HTTPStatus: http.StatusConflict, Code: "WORK_LOG_LOCKED", Title: "Approved work logs are locked and cannot be edited or deleted."}
)

func NewValidationError(title string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusUnprocessableEntity,
		Code:       "VALIDATION_ERROR",
		Title:      title,
	}
}

func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

const (
	PeriodOpen      = "OPEN"
	PeriodInReview  = "IN_REVIEW"
	PeriodFinalized = "FINALIZED"

	ApprovalPending  = "PENDING_REVIEW"
	ApprovalApproved = "APPROVED"
	ApprovalRejected = "REJECTED"
)

type WorkLog struct {
	ID             string     `json:"id"`
	OrgID          string     `json:"orgId"`
	TaskID         string     `json:"taskId"`
	TaskKey        string     `json:"taskKey,omitempty"`
	TaskTitle      string     `json:"taskTitle,omitempty"`
	UserID         string     `json:"userId"`
	UserName       string     `json:"userName,omitempty"`
	LogDate        string     `json:"logDate"` // YYYY-MM-DD
	Activity       string     `json:"activity"`
	Hours          float64    `json:"hours"`
	Status         string     `json:"status"`
	ApprovalStatus string     `json:"approvalStatus"`
	ReviewedBy     *string    `json:"reviewedBy,omitempty"`
	ReviewedAt     *time.Time `json:"reviewedAt,omitempty"`
	ReviewNote     string     `json:"reviewNote,omitempty"`
	Blockers       string     `json:"blockers"`
	Links          []string   `json:"links"`
	Version        int        `json:"version"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type ApproveWorkLogInput struct {
	Note    string `json:"note,omitempty"`
	Version int    `json:"version,omitempty"`
}

type RejectWorkLogInput struct {
	Note    string `json:"note"`
	Version int    `json:"version,omitempty"`
}

type CreateWorkLogInput struct {
	TaskID   string   `json:"taskId"`
	LogDate  string   `json:"logDate"`
	Activity string   `json:"activity"`
	Hours    float64  `json:"hours"`
	Status   string   `json:"status"`
	Blockers string   `json:"blockers,omitempty"`
	Links    []string `json:"links,omitempty"`
}

type UpdateWorkLogInput struct {
	Activity *string  `json:"activity,omitempty"`
	Hours    *float64 `json:"hours,omitempty"`
	Status   *string  `json:"status,omitempty"`
	Blockers *string  `json:"blockers,omitempty"`
	Links    []string `json:"links,omitempty"`
	Version  int      `json:"version"`
}

type TimeEntry struct {
	ID              string     `json:"id"`
	OrgID           string     `json:"orgId"`
	TaskID          string     `json:"taskId"`
	TaskKey         string     `json:"taskKey,omitempty"`
	UserID          string     `json:"userId"`
	StartedAt       time.Time  `json:"startedAt"`
	EndedAt         *time.Time `json:"endedAt,omitempty"`
	DurationMinutes int        `json:"durationMinutes"`
	Note            string     `json:"note"`
	Billable        bool       `json:"billable"`
	Version         int        `json:"version"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

type CreateTimeEntryInput struct {
	TaskID   string `json:"taskId"`
	Note     string `json:"note,omitempty"`
	Billable bool   `json:"billable,omitempty"`
}

type UpdateTimeEntryInput struct {
	Stop     bool    `json:"stop,omitempty"`
	Note     *string `json:"note,omitempty"`
	Billable *bool   `json:"billable,omitempty"`
	Version  int     `json:"version"`
}

type WorkPeriod struct {
	ID           string     `json:"id"`
	OrgID        string     `json:"orgId"`
	Name         string     `json:"name"`
	StartDate    string     `json:"startDate"`
	EndDate      string     `json:"endDate"`
	Status       string     `json:"status"`
	ReopenReason *string    `json:"reopenReason,omitempty"`
	LockedBy     *string    `json:"lockedBy,omitempty"`
	LockedAt     *time.Time `json:"lockedAt,omitempty"`
	Version      int        `json:"version"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

type CreateWorkPeriodInput struct {
	Name      string `json:"name"`
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
}

type UpdateWorkPeriodInput struct {
	Status       string  `json:"status"`
	ReopenReason *string `json:"reopenReason,omitempty"`
	Version      int     `json:"version"`
}

type MissingTaskRef struct {
	TaskID    string `json:"taskId"`
	TaskKey   string `json:"taskKey"`
	TaskTitle string `json:"taskTitle"`
	DueDate   string `json:"dueDate,omitempty"`
	CreatedOn string `json:"-"`
}

type MissingLogDay struct {
	Date          string           `json:"date"`
	AssignedTasks []MissingTaskRef `json:"assignedTasks"`
}

type MissingLogsResponse struct {
	From  string          `json:"from"`
	To    string          `json:"to"`
	Days  []MissingLogDay `json:"days"`
	Total int             `json:"total"`
}

type OrgLogSettings struct {
	Timezone       string
	WorkDays       []int
	Holidays       map[string]bool
	EditWindowDays int
	BackfillDays   int
}

type RequestMeta struct {
	IP        string
	RequestID string
	Channel   string
}
