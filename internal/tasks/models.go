package tasks

import (
	"encoding/json"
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
	ErrNotFound        = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden       = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to access or modify this task."}
	ErrVersionConflict = &AppError{HTTPStatus: http.StatusConflict, Code: "VERSION_CONFLICT", Title: "Task was modified by another request; reload and retry."}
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

type TaskAssignee struct {
	TaskID      string     `json:"taskId"`
	OrgID       string     `json:"orgId"`
	UserID      string     `json:"userId"`
	Email       string     `json:"email"`
	FullName    string     `json:"fullName"`
	Status      string     `json:"status"`
	Progress    int        `json:"progress"`
	Source      string     `json:"source"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	WithdrawnAt *time.Time `json:"withdrawnAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type Task struct {
	ID                 string         `json:"id"`
	OrgID              string         `json:"orgId"`
	ProjectID          string         `json:"projectId"`
	ProjectKey         string         `json:"projectKey"`
	Seq                int            `json:"seq"`
	Key                string         `json:"key"`
	ParentID           *string        `json:"parentId,omitempty"`
	Depth              int            `json:"depth"`
	MilestoneID        *string        `json:"milestoneId,omitempty"`
	Title              string         `json:"title"`
	Description        string         `json:"description"`
	Priority           string         `json:"priority"`
	Status             string         `json:"status"`
	StartAt            *time.Time     `json:"startAt,omitempty"`
	DueAt              *time.Time     `json:"dueAt,omitempty"`
	StartDate          *string        `json:"startDate,omitempty"`
	DueDate            *string        `json:"dueDate,omitempty"`
	EstimateHours      *float64       `json:"estimateHours,omitempty"`
	AssignMode         string         `json:"assignMode"`
	SourceRefID        *string        `json:"sourceRefId,omitempty"`
	IncludeLateJoiners bool           `json:"includeLateJoiners"`
	CreatedBy          string         `json:"createdBy"`
	Progress           float64        `json:"progress"`
	IsOverdue          bool           `json:"isOverdue"`
	Version            int            `json:"version"`
	ArchivedAt         *time.Time     `json:"archivedAt,omitempty"`
	CreatedAt          time.Time      `json:"createdAt"`
	UpdatedAt          time.Time      `json:"updatedAt"`
	Assignees          []TaskAssignee `json:"assignees,omitempty"`
}

type AssignTaskInput struct {
	Mode               string   `json:"mode"` // ONE | SELECTED | TEAM | GROUP | PROGRAM | ROLE | PROJECT
	UserID             string   `json:"userId,omitempty"`
	UserIds            []string `json:"userIds,omitempty"`
	TargetID           string   `json:"targetId,omitempty"`
	IncludeLateJoiners *bool    `json:"includeLateJoiners,omitempty"`
}

type CreateTaskInput struct {
	ProjectID     string           `json:"projectId"`
	ParentID      *string          `json:"parentId,omitempty"`
	MilestoneID   *string          `json:"milestoneId,omitempty"`
	Title         string           `json:"title"`
	Description   string           `json:"description"`
	Priority      string           `json:"priority,omitempty"`
	Status        string           `json:"status,omitempty"`
	StartAt       *time.Time       `json:"startAt,omitempty"`
	DueAt         *time.Time       `json:"dueAt,omitempty"`
	StartDate     *string          `json:"startDate,omitempty"`
	DueDate       *string          `json:"dueDate,omitempty"`
	EstimateHours *float64         `json:"estimateHours,omitempty"`
	Assign        *AssignTaskInput `json:"assign,omitempty"`
}

type UpdateTaskInput struct {
	Title         *string    `json:"title,omitempty"`
	Description   *string    `json:"description,omitempty"`
	Priority      *string    `json:"priority,omitempty"`
	Status        *string    `json:"status,omitempty"`
	MilestoneID   *string    `json:"milestoneId,omitempty"`
	StartAt       *time.Time `json:"startAt,omitempty"`
	DueAt         *time.Time `json:"dueAt,omitempty"`
	StartDate     *string    `json:"startDate,omitempty"`
	DueDate       *string    `json:"dueDate,omitempty"`
	EstimateHours *float64   `json:"estimateHours,omitempty"`
	Version       int        `json:"version"`
}

type UpdateAssigneeStatusInput struct {
	Status   *string `json:"status,omitempty"`
	Progress *int    `json:"progress,omitempty"`
}

type BulkUpdateTasksInput struct {
	TaskIDs   []string         `json:"taskIds"`
	Status    *string          `json:"status,omitempty"`
	Priority  *string          `json:"priority,omitempty"`
	DueDate   *string          `json:"dueDate,omitempty"`
	ProjectID *string          `json:"projectId,omitempty"`
	Assign    *AssignTaskInput `json:"assign,omitempty"`
}

type BulkUpdateResult struct {
	UpdatedCount int      `json:"updatedCount"`
	TaskIDs      []string `json:"taskIds"`
}

type ChecklistItem struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"orgId"`
	TaskID    string    `json:"taskId"`
	Title     string    `json:"title"`
	IsDone    bool      `json:"isDone"`
	Position  int       `json:"position"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type CreateChecklistInput struct {
	Title    string `json:"title"`
	Position int    `json:"position,omitempty"`
}

type UpdateChecklistInput struct {
	Title    *string `json:"title,omitempty"`
	IsDone   *bool   `json:"isDone,omitempty"`
	Position *int    `json:"position,omitempty"`
}

type TaskHistoryEntry struct {
	ID        int64           `json:"id"`
	OrgID     string          `json:"orgId"`
	TaskID    string          `json:"taskId"`
	ActorID   *string         `json:"actorId,omitempty"`
	Action    string          `json:"action"`
	Changes   json.RawMessage `json:"changes" swaggertype:"object"`
	CreatedAt time.Time       `json:"createdAt"`
}

type RequestMeta struct {
	IP        string
	RequestID string
	Channel   string
}

type ProjectRef struct {
	ID             string
	Key            string
	CompletionRule string
	Visibility     string
	DepartmentID   *string
	TeamID         *string
	OwnerID        *string
	StartAt        *time.Time
	DueAt          *time.Time
}
