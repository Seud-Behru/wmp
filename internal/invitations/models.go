package invitations

import (
	"errors"
	"net/http"
	"time"
)

const (
	RoleOwner          = "OWNER"
	RoleAdmin          = "ADMIN"
	RoleManager        = "MANAGER"
	RoleDepartmentHead = "DEPARTMENT_HEAD"
	RoleTeamLead       = "TEAM_LEAD"
	RoleTeamLeader     = "TEAM_LEADER"
	RoleMember         = "MEMBER"
	RoleEmployee       = "EMPLOYEE"
	RoleIntern         = "INTERN"
	RoleGuest          = "GUEST"
	RoleViewer         = "VIEWER"

	StatusPending  = "PENDING"
	StatusAccepted = "ACCEPTED"
	StatusExpired  = "EXPIRED"
	StatusRevoked  = "REVOKED"
)

type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string { return e.Code + ": " + e.Title }

var (
	ErrNotFound              = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Invitation not found."}
	ErrInviteRevoked         = &AppError{HTTPStatus: http.StatusGone, Code: "INVITE_REVOKED", Title: "This invitation has been revoked. Ask your admin for a new invitation."}
	ErrInviteAlreadyAccepted = &AppError{HTTPStatus: http.StatusConflict, Code: "INVITE_ALREADY_ACCEPTED", Title: "This invitation has already been used. Ask your admin for a new invitation."}
	ErrInviteExpired         = &AppError{HTTPStatus: http.StatusGone, Code: "INVITE_EXPIRED", Title: "This invitation has expired. Ask your admin for a new invitation."}
	ErrForbidden             = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to perform this action."}
	ErrRateLimited           = &AppError{HTTPStatus: http.StatusTooManyRequests, Code: "RATE_LIMITED", Title: "Too many requests. Please try again shortly."}
)

func invitationStateError(inv Invitation, now time.Time) *AppError {
	if inv.RevokedAt != nil {
		return ErrInviteRevoked
	}
	if inv.AcceptedAt != nil {
		return ErrInviteAlreadyAccepted
	}
	if !inv.ExpiresAt.After(now) {
		return ErrInviteExpired
	}
	return nil
}

func NewValidationError(title string) *AppError {
	return &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "VALIDATION_ERROR", Title: title}
}

func NewConflictError(code, title string) *AppError {
	return &AppError{HTTPStatus: http.StatusConflict, Code: code, Title: title}
}

func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

type Invitation struct {
	ID             string     `json:"id"`
	OrgID          string     `json:"orgId"`
	Email          string     `json:"email"`
	Role           string     `json:"role"`
	DepartmentID   string     `json:"departmentId,omitempty"`
	DepartmentName string     `json:"departmentName,omitempty"`
	TeamID         *string    `json:"teamId,omitempty"`
	TeamName       *string    `json:"teamName,omitempty"`
	InvitedBy      string     `json:"invitedBy"`
	ExpiresAt      time.Time  `json:"expiresAt"`
	AcceptedAt     *time.Time `json:"acceptedAt,omitempty"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type ValidateInvitationResponse struct {
	Email          string    `json:"email"`
	Role           string    `json:"role"`
	DepartmentName string    `json:"departmentName,omitempty"`
	TeamName       *string   `json:"teamName,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type CreateInvitationInput struct {
	Email        string    `json:"email"`
	Role         string    `json:"role"`
	DepartmentID string    `json:"departmentId"`
	TeamID       *string   `json:"teamId,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

type ResendInvitationInput struct {
	ExpiresAt time.Time `json:"expiresAt"`
}

type AcceptInviteInput struct {
	Token           string `json:"token"`
	FullName        string `json:"fullName"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirmPassword"`
}

type PagedInvitations struct {
	Items    []Invitation `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

type RequestMeta struct {
	IP        string
	UserAgent string
	RequestID string
	Channel   string
}
