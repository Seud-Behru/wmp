package penalties

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

type AppError struct {
	HTTPStatus  int
	Code        string
	Title       string
	FieldErrors map[string]string
}

func NewFieldValidationError(field, message string) *AppError {
	err := NewValidationError("One or more policy fields are invalid.")
	err.FieldErrors = map[string]string{field: message}
	return err
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to access or modify this penalty resource."}
	ErrConflict  = &AppError{HTTPStatus: http.StatusConflict, Code: "CONFLICT", Title: "State conflict while updating penalty resource."}
)

func NewValidationError(title string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusUnprocessableEntity,
		Code:       "VALIDATION_ERROR",
		Title:      title,
	}
}

func NewConflictError(code, title string) *AppError {
	return &AppError{
		HTTPStatus: http.StatusConflict,
		Code:       code,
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
	ModeFixedPerDay   = "FIXED_PER_DAY"
	ModePercentPerDay = "PERCENT_PER_DAY"

	AppliesToOrg        = "ORG"
	AppliesToDepartment = "DEPARTMENT"
	AppliesToTeam       = "TEAM"
	AppliesToUser       = "USER"
	AppliesToProject    = "PROJECT"
	AppliesToTask       = "TASK"
	AppliesToActivity   = "ACTIVITY"

	KindLatePenalty = "LATE_PENALTY"

	StatusProposed = "PROPOSED"
	StatusApplied  = "APPLIED"
	StatusWaived   = "WAIVED"

	VisibilityHidden      = "HIDDEN"
	VisibilityRemarksOnly = "REMARKS_ONLY"
	VisibilityTotalsOnly  = "TOTALS_ONLY"
	VisibilityFull        = "FULL"

	ExemptDueDateExtended    = "DUE_DATE_EXTENDED_BEFORE_EXPIRY"
	ExemptApprovedExtension  = "APPROVED_EXTENSION"
	ExemptBlockedDependency  = "BLOCKED_BY_DEPENDENCY"
	ExemptPlannedAbsence     = "PLANNED_ABSENCE"
	NotificationDueSoonKind  = "TASK_DUE_SOON_REMINDER"
	NotificationProposedKind = "PENALTY_PROPOSED_NOTICE"
)

// PenaltyPolicy is a configured late-submission penalty and its resolved display target.
type PenaltyPolicy struct {
	ID            string    `json:"id"`
	OrgID         string    `json:"orgId"`
	Name          string    `json:"name" minLength:"2"`
	Mode          string    `json:"mode" enums:"FIXED_PER_DAY,PERCENT_PER_DAY"`
	Amount        float64   `json:"amount" minimum:"0"`
	GraceHours    int       `json:"graceHours" minimum:"0"`
	MaxPenalty    *float64  `json:"maxPenalty" minimum:"0" extensions:"x-nullable"`
	AppliesToType string    `json:"appliesToType" enums:"ORG,DEPARTMENT,TEAM,USER,PROJECT,TASK,ACTIVITY"`
	AppliesToID   *string   `json:"appliesToId,omitempty"`
	TargetUserID  *string   `json:"targetUserId,omitempty"`
	TargetName    *string   `json:"targetName,omitempty"`
	ProjectID     *string   `json:"projectId,omitempty"`
	ProjectName   *string   `json:"projectName,omitempty"`
	TaskID        *string   `json:"taskId,omitempty"`
	TaskTitle     *string   `json:"taskTitle,omitempty"`
	Active        bool      `json:"active"`
	IsDefault     bool      `json:"isDefault"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// CreatePolicyInput contains the target scope for a new penalty policy.
type CreatePolicyInput struct {
	Name          string   `json:"name" minLength:"2" binding:"required"`
	Mode          string   `json:"mode" enums:"FLAT,PER_DAY,PERCENT,FIXED,FIXED_PER_DAY,PERCENT_PER_DAY" binding:"required"`
	Amount        float64  `json:"amount" minimum:"0" binding:"required"`
	GraceHours    int      `json:"graceHours" minimum:"0" binding:"required"`
	MaxPenalty    *float64 `json:"maxPenalty,omitempty" minimum:"0" extensions:"x-nullable"`
	AppliesToType string   `json:"appliesToType" enums:"ORG,DEPARTMENT,TEAM,USER,PROJECT,TASK,ACTIVITY" binding:"required"`
	AppliesTo     string   `json:"appliesTo,omitempty"`
	AppliesToID   *string  `json:"appliesToId,omitempty"`
	TargetUserID  *string  `json:"targetUserId,omitempty"`
	ProjectID     *string  `json:"projectId,omitempty"`
	TaskID        *string  `json:"taskId,omitempty"`
	TargetID      *string  `json:"targetId,omitempty"`
	Active        bool     `json:"active"`
}

// UpdatePolicyInput contains a partial policy update and its required optimistic version.
type UpdatePolicyInput struct {
	Name          *string  `json:"name,omitempty"`
	Mode          *string  `json:"mode,omitempty" enums:"FLAT,PER_DAY,PERCENT,FIXED,FIXED_PER_DAY,PERCENT_PER_DAY"`
	Amount        *float64 `json:"amount,omitempty" minimum:"0"`
	GraceHours    *int     `json:"graceHours,omitempty" minimum:"0"`
	MaxPenalty    *float64 `json:"maxPenalty,omitempty" minimum:"0" extensions:"x-nullable"`
	AppliesToType *string  `json:"appliesToType,omitempty" enums:"ORG,DEPARTMENT,TEAM,USER,PROJECT,TASK,ACTIVITY"`
	AppliesTo     *string  `json:"appliesTo,omitempty"`
	AppliesToID   *string  `json:"appliesToId,omitempty"`
	TargetUserID  *string  `json:"targetUserId,omitempty"`
	ProjectID     *string  `json:"projectId,omitempty"`
	TaskID        *string  `json:"taskId,omitempty"`
	TargetID      *string  `json:"targetId,omitempty"`
	Active        *bool    `json:"active,omitempty"`
	Version       int      `json:"version" binding:"required"`

	maxPenaltySet   bool
	appliesToIDSet  bool
	targetUserIDSet bool
	projectIDSet    bool
	taskIDSet       bool
}

func (in *UpdatePolicyInput) UnmarshalJSON(data []byte) error {
	type updatePolicyAlias UpdatePolicyInput
	var decoded updatePolicyAlias
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*in = UpdatePolicyInput(decoded)
	_, in.maxPenaltySet = fields["maxPenalty"]
	_, in.appliesToIDSet = fields["appliesToId"]
	_, in.targetUserIDSet = fields["targetUserId"]
	_, in.projectIDSet = fields["projectId"]
	_, in.taskIDSet = fields["taskId"]
	return nil
}

type ScoreAdjustment struct {
	ID              string     `json:"id"`
	OrgID           string     `json:"orgId"`
	TaskID          string     `json:"taskId"`
	TaskKey         string     `json:"taskKey,omitempty"`
	TaskTitle       string     `json:"taskTitle,omitempty"`
	ProjectID       string     `json:"projectId,omitempty"`
	UserID          string     `json:"userId"`
	UserName        string     `json:"userName,omitempty"`
	PolicyID        *string    `json:"policyId,omitempty"`
	ModelID         *string    `json:"modelId,omitempty"`
	Kind            string     `json:"kind"`
	DaysLate        int        `json:"daysLate"`
	Amount          float64    `json:"amount"`
	Status          string     `json:"status"`
	IsProvisional   bool       `json:"isProvisional"`
	ExemptionReason *string    `json:"exemptionReason,omitempty"`
	AppliedBy       *string    `json:"appliedBy,omitempty"`
	AppliedAt       *time.Time `json:"appliedAt,omitempty"`
	WaivedBy        *string    `json:"waivedBy,omitempty"`
	WaivedAt        *time.Time `json:"waivedAt,omitempty"`
	WaiveReason     *string    `json:"waiveReason,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

type WaivePenaltyInput struct {
	Reason string `json:"reason"`
}

// MyPenalty masks confidential fields according to FR-EVL-11 visibility policy.
type MyPenalty struct {
	ID              string    `json:"id"`
	TaskID          string    `json:"taskId"`
	TaskKey         string    `json:"taskKey,omitempty"`
	TaskTitle       string    `json:"taskTitle,omitempty"`
	Kind            string    `json:"kind"`
	Status          string    `json:"status"`
	IsProvisional   bool      `json:"isProvisional"`
	DaysLate        *int      `json:"daysLate,omitempty"`
	Amount          *float64  `json:"amount,omitempty"`
	ExemptionReason *string   `json:"exemptionReason,omitempty"`
	WaiveReason     *string   `json:"waiveReason,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type MyPenaltiesPage struct {
	Visibility string      `json:"visibility"`
	Items      []MyPenalty `json:"items"`
	Total      int         `json:"total"`
	Page       int         `json:"page"`
	PageSize   int         `json:"pageSize"`
}

type EvaluationCandidate struct {
	OrgID          string
	OrgTimezone    string
	TaskID         string
	TaskKey        string
	TaskTitle      string
	ProjectID      string
	ActivityID     *string
	DepartmentID   *string
	TeamID         *string
	UserID         string
	DueDate        string // YYYY-MM-DD
	AssigneeStatus string
	CompletedAt    *time.Time
	ModelID        *string
	ModelPolicyID  *string
	ModelMax       float64
	RawTaskScore   *float64
	ExistingStatus *string
}

type PenaltyJobResult struct {
	OrgID             string `json:"orgId"`
	Evaluated         int    `json:"evaluated"`
	ProposedCreated   int    `json:"proposedCreated"`
	ProposedUpdated   int    `json:"proposedUpdated"`
	ExemptCount       int    `json:"exemptCount"`
	RemindersSent     int    `json:"remindersSent"`
	EvaluatorNotices  int    `json:"evaluatorNotices"`
	SkippedUnmodified int    `json:"skippedUnmodified"`
}

type AdjustmentAccessRef struct {
	Adjustment   *ScoreAdjustment
	DepartmentID *string
	OwnerID      *string
}

type RequestMeta struct {
	IP        string
	RequestID string
	Channel   string
}
