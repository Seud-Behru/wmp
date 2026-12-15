package org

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
	ErrConflict  = &AppError{HTTPStatus: http.StatusConflict, Code: "CONFLICT", Title: "A record with this name already exists."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to perform this action."}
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

type MemberSummary struct {
	UserID   string    `json:"userId"`
	OrgID    string    `json:"orgId"`
	Email    string    `json:"email"`
	FullName string    `json:"fullName"`
	JobTitle string    `json:"jobTitle,omitempty"`
	Status   string    `json:"status"`
	AddedAt  time.Time `json:"addedAt"`
}

type AddMemberInput struct {
	UserID string `json:"userId"`
}

type Department struct {
	ID          string     `json:"id"`
	OrgID       string     `json:"orgId"`
	ParentID    *string    `json:"parentId,omitempty"`
	Name        string     `json:"name"`
	HeadID      *string    `json:"headId,omitempty"`
	HeadName    *string    `json:"headName,omitempty"`
	MemberCount int        `json:"memberCount"`
	ArchivedAt  *time.Time `json:"archivedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type CreateDepartmentInput struct {
	Name     string  `json:"name"`
	ParentID *string `json:"parentId,omitempty"`
	HeadID   *string `json:"headId,omitempty"`
}

type UpdateDepartmentInput struct {
	Name     *string `json:"name,omitempty"`
	ParentID *string `json:"parentId,omitempty"`
	HeadID   *string `json:"headId,omitempty"`
	Archive  *bool   `json:"archive,omitempty"`
}

type Team struct {
	ID           string     `json:"id"`
	OrgID        string     `json:"orgId"`
	DepartmentID *string    `json:"departmentId,omitempty"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	LeadID       *string    `json:"leadId,omitempty"`
	LeadName     *string    `json:"leadName,omitempty"`
	MemberCount  int        `json:"memberCount"`
	ArchivedAt   *time.Time `json:"archivedAt,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

type CreateTeamInput struct {
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	DepartmentID *string `json:"departmentId,omitempty"`
	LeadID       *string `json:"leadId,omitempty"`
}

type UpdateTeamInput struct {
	Name         *string `json:"name,omitempty"`
	Description  *string `json:"description,omitempty"`
	DepartmentID *string `json:"departmentId,omitempty"`
	LeadID       *string `json:"leadId,omitempty"`
	Archive      *bool   `json:"archive,omitempty"`
}

type SetDepartmentHeadInput struct {
	UserID string `json:"userId"`
}

type SetTeamLeadInput struct {
	UserID string `json:"userId"`
}

type Group struct {
	ID          string     `json:"id"`
	OrgID       string     `json:"orgId"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	MemberCount int        `json:"memberCount"`
	ArchivedAt  *time.Time `json:"archivedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type CreateGroupInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateGroupInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Archive     *bool   `json:"archive,omitempty"`
}

type Program struct {
	ID          string     `json:"id"`
	OrgID       string     `json:"orgId"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	StartDate   string     `json:"startDate"` // YYYY-MM-DD
	EndDate     string     `json:"endDate"`   // YYYY-MM-DD
	Status      string     `json:"status"`
	MemberCount int        `json:"memberCount"`
	ArchivedAt  *time.Time `json:"archivedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type CreateProgramInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	StartDate   string `json:"startDate"`
	EndDate     string `json:"endDate"`
	Status      string `json:"status,omitempty"`
}

type UpdateProgramInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	StartDate   *string `json:"startDate,omitempty"`
	EndDate     *string `json:"endDate,omitempty"`
	Status      *string `json:"status,omitempty"`
	Archive     *bool   `json:"archive,omitempty"`
}

type UserRecord struct {
	ID              string     `json:"id"`
	OrgID           string     `json:"orgId"`
	Email           string     `json:"email"`
	FullName        string     `json:"fullName"`
	Status          string     `json:"status"`
	Phone           string     `json:"phone,omitempty"`
	JobTitle        string     `json:"jobTitle,omitempty"`
	Locale          string     `json:"locale"`
	ManagerID       *string    `json:"managerId,omitempty"`
	EmailVerifiedAt *time.Time `json:"emailVerifiedAt,omitempty"`
	DeactivatedAt   *time.Time `json:"deactivatedAt,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
}

type UpdateUserInput struct {
	FullName  *string `json:"fullName,omitempty"`
	Phone     *string `json:"phone,omitempty"`
	JobTitle  *string `json:"jobTitle,omitempty"`
	Locale    *string `json:"locale,omitempty"`
	ManagerID *string `json:"managerId,omitempty"`
	Status    *string `json:"status,omitempty"`
}

type RequestMeta struct {
	IP        string
	RequestID string
}
