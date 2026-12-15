package rbac

import (
	"errors"
	"net/http"
	"time"
)

const (
	ScopeOrganization = "ORGANIZATION"
	ScopeDepartment   = "DEPARTMENT"
	ScopeTeam         = "TEAM"
	ScopeProject      = "PROJECT"
	ScopeOwn          = "OWN"
)

// AppError maps RBAC errors to SRS 8.1 error envelopes.
type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to perform this action."}
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrConflict  = &AppError{HTTPStatus: http.StatusConflict, Code: "CONFLICT", Title: "Role already exists."}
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

// Scope identifies the target boundary for a permission check in Can(...).
type Scope struct {
	OrgID   string
	Type    string // ORGANIZATION | DEPARTMENT | TEAM | PROJECT | OWN
	ScopeID string // optional department/team/project/owner UUID
}

type Role struct {
	ID          string           `json:"id"`
	OrgID       *string          `json:"orgId,omitempty"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	IsSystem    bool             `json:"isSystem"`
	CreatedAt   time.Time        `json:"createdAt"`
	Permissions []RolePermission `json:"permissions,omitempty"`
}

type RolePermission struct {
	Resource string `json:"resource"`
	Action   string `json:"action"`
	Scope    string `json:"scope"`
}

type UserRoleAssignment struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"orgId"`
	UserID    string    `json:"userId"`
	RoleID    string    `json:"roleId"`
	RoleName  string    `json:"roleName"`
	ScopeType string    `json:"scopeType"`
	ScopeID   *string   `json:"scopeId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type EffectivePermissions struct {
	UserID      string               `json:"userId"`
	OrgID       string               `json:"orgId"`
	Role        string               `json:"role"`
	Roles       []UserRoleAssignment `json:"roles"`
	Permissions []RolePermission     `json:"permissions"`
}

type CreateRoleInput struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Permissions []RolePermission `json:"permissions"`
}

type UpdateRoleInput struct {
	Name        *string          `json:"name,omitempty"`
	Description *string          `json:"description,omitempty"`
	Permissions []RolePermission `json:"permissions,omitempty"`
}

type AssignUserRoleInput struct {
	RoleID    string  `json:"roleId,omitempty"`
	RoleName  string  `json:"roleName,omitempty"`
	ScopeType string  `json:"scopeType,omitempty"`
	ScopeID   *string `json:"scopeId,omitempty"`
}

type GrantRow struct {
	RoleName  string
	ScopeType string
	ScopeID   *string
	Resource  string
	Action    string
	PermScope string
}
