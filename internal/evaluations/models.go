package evaluations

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

func (e *AppError) Error() string { return e.Code + ": " + e.Title }

var (
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Resource not found."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "You do not have permission to access or modify this evaluation resource."}
	ErrConflict  = &AppError{HTTPStatus: http.StatusConflict, Code: "CONFLICT", Title: "Evaluation state conflict."}
)

func NewValidationError(title string) *AppError {
	return &AppError{HTTPStatus: http.StatusUnprocessableEntity, Code: "VALIDATION_ERROR", Title: title}
}

func NewConflictError(code, title string) *AppError {
	return &AppError{HTTPStatus: http.StatusConflict, Code: code, Title: title}
}

func AsAppError(err error) (*AppError, bool) {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr, true
	}
	return nil, false
}

type Score struct {
	ID          string    `json:"id"`
	ModelID     string    `json:"modelId"`
	TaskID      string    `json:"taskId"`
	UserID      string    `json:"userId"`
	ScoreDate   string    `json:"scoreDate"`
	Score       float64   `json:"score"`
	Remark      *string   `json:"remark,omitempty"`
	IsEstimated bool      `json:"isEstimated"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type ScoreList struct {
	Items []Score `json:"items"`
}

type CreateScoreInput struct {
	ModelID   string  `json:"modelId"`
	TaskID    string  `json:"taskId"`
	UserID    string  `json:"userId"`
	ScoreDate string  `json:"scoreDate"`
	Score     float64 `json:"score"`
	Remark    *string `json:"remark,omitempty"`
}

type ScoringModel struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	Min          float64 `json:"min"`
	Max          float64 `json:"max"`
	CapPerDay    float64 `json:"capPerDay"`
	MaxPerPeriod float64 `json:"maxPerPeriod"`
	CapPolicy    string  `json:"capPolicy"`
	Period       string  `json:"-"`
}

type ModelList struct {
	Items []ScoringModel `json:"items"`
}

type UpdateModelInput struct {
	Name         *string  `json:"name,omitempty"`
	Description  *string  `json:"description,omitempty"`
	Min          *float64 `json:"min,omitempty"`
	Max          *float64 `json:"max,omitempty"`
	CapPerDay    *float64 `json:"capPerDay,omitempty"`
	MaxPerPeriod *float64 `json:"maxPerPeriod,omitempty"`
	CapPolicy    *string  `json:"capPolicy,omitempty"`
}

type PeriodState struct {
	Status       string    `json:"status"`
	ReopenReason *string   `json:"reopenReason,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type UpdatePeriodInput struct {
	Status       string  `json:"status"`
	ReopenReason *string `json:"reopenReason,omitempty"`
}

type ScoreReportInput struct {
	Date   string
	Period string
}

type CohortMember struct {
	UserID            string   `json:"userId"`
	FullName          string   `json:"fullName"`
	Week1Score        *float64 `json:"week1Score,omitempty"`
	Week1Estimated    *bool    `json:"week1Estimated,omitempty"`
	DayCappedScore    float64  `json:"dayCappedScore"`
	DayRawScore       float64  `json:"dayRawScore"`
	StrongestCategory string   `json:"strongestCategory"`
}

type SkillAnalytic struct {
	Category   string  `json:"category"`
	AvgPercent float64 `json:"avgPercent"`
}

type ReportsResponse struct {
	CohortMembers  []CohortMember  `json:"cohortMembers"`
	SkillAnalytics []SkillAnalytic `json:"skillAnalytics"`
	GroupAverage   float64         `json:"groupAverage"`
}

type ReportScore struct {
	UserID      string
	FullName    string
	ScoreDate   string
	Score       float64
	IsEstimated bool
	ModelID     string
	Category    string
	Min         float64
	Max         float64
	CapPerDay   float64
}

type RequestMeta struct {
	IP        string
	RequestID string
	Channel   string
}
