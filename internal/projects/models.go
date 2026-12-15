package projects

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
	ErrNotFound        = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden       = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have access to this project."}
	ErrConflict        = &AppError{HTTPStatus: http.StatusConflict, Code: "CONFLICT", Title: "A project or category with this key/name already exists."}
	ErrVersionConflict = &AppError{HTTPStatus: http.StatusConflict, Code: "VERSION_CONFLICT", Title: "Project was modified by another request; reload and retry."}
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

type Category struct {
	ID          string    `json:"id"`
	OrgID       string    `json:"orgId"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"createdAt"`
}

type CreateCategoryInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateCategoryInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

type Project struct {
	ID                 string     `json:"id"`
	OrgID              string     `json:"orgId"`
	Key                string     `json:"key"`
	Name               string     `json:"name"`
	Description        string     `json:"description"`
	CategoryID         *string    `json:"categoryId,omitempty"`
	DepartmentID       *string    `json:"departmentId,omitempty"`
	TeamID             *string    `json:"teamId,omitempty"`
	OwnerID            *string    `json:"ownerId,omitempty"`
	Visibility         string     `json:"visibility"`
	CompletionRule     string     `json:"completionRule"`
	Status             string     `json:"status"`
	StartAt            *time.Time `json:"startAt,omitempty"`
	DueAt              *time.Time `json:"dueAt,omitempty"`
	StartDate          *string    `json:"startDate,omitempty"` // Deprecated: read-only, use startAt
	EndDate            *string    `json:"endDate,omitempty"`   // Deprecated: read-only, use dueAt
	TaskCount          int        `json:"taskCount"`
	CompletedTaskCount int        `json:"completedTaskCount"`
	PercentComplete    float64    `json:"percentComplete"`
	Version            int        `json:"version"`
	ArchivedAt         *time.Time `json:"archivedAt,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

type CreateProjectInput struct {
	Key            string  `json:"key"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	CategoryID     *string `json:"categoryId,omitempty"`
	DepartmentID   *string `json:"departmentId,omitempty"`
	TeamID         *string `json:"teamId,omitempty"`
	OwnerID        *string `json:"ownerId,omitempty"`
	Visibility     string  `json:"visibility,omitempty"`
	CompletionRule string  `json:"completionRule,omitempty"`
	Status         string     `json:"status,omitempty"`
	StartAt        *time.Time `json:"startAt,omitempty"`
	DueAt          *time.Time `json:"dueAt,omitempty"`
	StartDate      *string    `json:"startDate,omitempty"` // Deprecated
	EndDate        *string    `json:"endDate,omitempty"`   // Deprecated
}

type UpdateProjectInput struct {
	Name           *string    `json:"name,omitempty"`
	Description    *string    `json:"description,omitempty"`
	CategoryID     *string    `json:"categoryId,omitempty"`
	DepartmentID   *string    `json:"departmentId,omitempty"`
	TeamID         *string    `json:"teamId,omitempty"`
	OwnerID        *string    `json:"ownerId,omitempty"`
	Visibility     *string    `json:"visibility,omitempty"`
	CompletionRule *string    `json:"completionRule,omitempty"`
	Status         *string    `json:"status,omitempty"`
	StartAt        *time.Time `json:"startAt,omitempty"`
	DueAt          *time.Time `json:"dueAt,omitempty"`
	StartDate      *string    `json:"startDate,omitempty"` // Deprecated
	EndDate        *string    `json:"endDate,omitempty"`   // Deprecated
	Version        *int       `json:"version,omitempty"`
}

type DeleteProjectResult struct {
	Archived bool   `json:"archived"`
	Deleted  bool   `json:"deleted"`
	Status   string `json:"status"`
}

type ProjectMember struct {
	ProjectID string    `json:"projectId"`
	OrgID     string    `json:"orgId"`
	UserID    string    `json:"userId"`
	Email     string    `json:"email"`
	FullName  string    `json:"fullName"`
	RoleID    string    `json:"roleId"`
	RoleName  string    `json:"roleName"`
	AddedAt   time.Time `json:"addedAt"`
}

type AddProjectMemberInput struct {
	UserID   string `json:"userId"`
	RoleID   string `json:"roleId,omitempty"`
	RoleName string `json:"roleName,omitempty"`
}

type UpdateProjectMemberInput struct {
	RoleID   string `json:"roleId,omitempty"`
	RoleName string `json:"roleName,omitempty"`
}

type Milestone struct {
	ID                 string    `json:"id"`
	OrgID              string    `json:"orgId"`
	ProjectID          string    `json:"projectId"`
	Name               string    `json:"name"`
	Description        string    `json:"description"`
	DueDate            *string   `json:"dueDate,omitempty"`
	Status             string    `json:"status"`
	TaskCount          int       `json:"taskCount"`
	CompletedTaskCount int       `json:"completedTaskCount"`
	PercentComplete    float64   `json:"percentComplete"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type CreateMilestoneInput struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	DueDate     *string `json:"dueDate,omitempty"`
	Status      string  `json:"status,omitempty"`
}

type UpdateMilestoneInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	DueDate     *string `json:"dueDate,omitempty"`
	Status      *string `json:"status,omitempty"`
}

type RequestMeta struct {
	IP        string
	RequestID string
}
