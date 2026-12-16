package auth

import (
	"errors"
	"net/http"
	"time"
)

const (
	UserStatusInvited     = "INVITED"
	UserStatusActive      = "ACTIVE"
	UserStatusOnLeave     = "ON_LEAVE"
	UserStatusDeactivated = "DEACTIVATED"

	PurposeVerifyEmail   = "VERIFY_EMAIL"
	PurposeResetPassword = "RESET_PASSWORD"

	RefreshCookieName = "wmp_refresh_token"
	AccessCookieName  = "wmp_access_token"
)

// AppError maps domain rule violations to SRS Section 8.1 error envelopes.
type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrInvalidCredentials = &AppError{HTTPStatus: http.StatusUnauthorized, Code: "INVALID_CREDENTIALS", Title: "Invalid email or password."}
	ErrAccountLocked      = &AppError{HTTPStatus: http.StatusTooManyRequests, Code: "ACCOUNT_LOCKED", Title: "Too many failed sign-in attempts. Please try again later."}
	ErrInvalidOTP         = &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "INVALID_OTP", Title: "Verification code is invalid."}
	ErrOTPExpired         = &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "OTP_EXPIRED", Title: "Verification code has expired."}
	ErrOTPMaxAttempts     = &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "OTP_MAX_ATTEMPTS", Title: "Verification code invalidated after too many wrong attempts."}
	ErrRateLimited        = &AppError{HTTPStatus: http.StatusTooManyRequests, Code: "RATE_LIMITED", Title: "Please wait before trying again."}
	ErrInvalidToken       = &AppError{HTTPStatus: http.StatusUnauthorized, Code: "INVALID_TOKEN", Title: "Authentication token is invalid."}
	ErrTokenExpired       = &AppError{HTTPStatus: http.StatusUnauthorized, Code: "TOKEN_EXPIRED", Title: "Authentication token has expired."}
	ErrTokenReuse         = &AppError{HTTPStatus: http.StatusUnauthorized, Code: "TOKEN_REUSE_DETECTED", Title: "Refresh token reuse detected; session family revoked."}
	ErrInvitationRequired     = &AppError{HTTPStatus: http.StatusForbidden, Code: "INVITATION_REQUIRED", Title: "invitation required"}
	ErrPasswordChangeRequired = &AppError{HTTPStatus: http.StatusForbidden, Code: "PASSWORD_CHANGE_REQUIRED", Title: "Password change is required before accessing other endpoints."}
	ErrNotFound               = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
)

// NewValidationError creates a 422 SRS error for input and password policy violations.
func NewValidationError(title string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusUnprocessableEntity,
		Code:       "VALIDATION_ERROR",
		Title:      title,
	}
}

// AsAppError extracts a typed AppError when present in err's chain.
func AsAppError(err error) (*AppError, bool) {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

type User struct {
	ID                string
	OrgID             string
	Email             string
	FullName          string
	PasswordHash      string
	Status            string
	EmailVerifiedAt    *time.Time
	FailedLoginCount   int
	FailedWindowStart  *time.Time
	LockedUntil        *time.Time
	MustChangePassword bool
	CreatedAt          time.Time
}

type OTPCode struct {
	ID            string
	OrgID         string
	UserID        string
	Purpose       string
	CodeHash      string
	ExpiresAt     time.Time
	Attempts      int
	UsedAt        *time.Time
	InvalidatedAt *time.Time
	CreatedAt     time.Time
}

type RefreshToken struct {
	ID         string
	OrgID      string
	UserID     string
	FamilyID   string
	TokenHash  string
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	ReplacedBy *string
	CreatedAt  time.Time
	UserAgent  string
	IP         string
}

type RequestMeta struct {
	IP        string
	UserAgent string
	RequestID string
	Channel   string
}

type RegisterInput struct {
	Email    string `json:"email"`
	FullName string `json:"fullName"`
	Password string `json:"password"`
}

type MessageResponse struct {
	Message string `json:"message"`
}

type VerifyOTPInput struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type ResendOTPInput struct {
	Email string `json:"email"`
}

type LoginInput struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type ForgotPasswordInput struct {
	Email string `json:"email"`
}

type ResetPasswordInput struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"newPassword"`
}

type ChangePasswordInput struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
	ConfirmPassword string `json:"confirmPassword"`
}

type UserProfile struct {
	ID                 string     `json:"id"`
	OrgID              string     `json:"orgId"`
	Email              string     `json:"email"`
	FullName           string     `json:"fullName"`
	Status             string     `json:"status"`
	EmailVerifiedAt    *time.Time `json:"emailVerifiedAt,omitempty"`
	MustChangePassword bool       `json:"mustChangePassword"`
}

type AuthTokensResponse struct {
	AccessToken  string       `json:"accessToken"`
	TokenType    string       `json:"tokenType"`
	ExpiresIn    int          `json:"expiresIn"`
	User         *UserProfile `json:"user,omitempty"`
	RefreshToken string       `json:"-"`
}
