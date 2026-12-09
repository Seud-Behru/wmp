package imports

import (
	"errors"
	"net/http"
	"time"
)

const (
	MaxImportFileBytes = 10 << 20 // 10 MiB per SRS Section 4

	StatusDryRun     = "DRY_RUN"
	StatusCommitted  = "COMMITTED"
	StatusRolledBack = "ROLLED_BACK"
	StatusFailed     = "FAILED"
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
	ErrNotFound  = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Import batch not found."}
	ErrForbidden = &AppError{HTTPStatus: http.StatusForbidden, Code: "FORBIDDEN", Title: "Only organization administrators can manage imports."}
)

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

type ValidationIssue struct {
	Sheet   string `json:"sheet"`
	Row     int    `json:"row"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ValidationReport struct {
	Valid     bool              `json:"valid"`
	RowCounts map[string]int    `json:"rowCounts"`
	Errors    []ValidationIssue `json:"errors"`
	Warnings  []ValidationIssue `json:"warnings"`
}

type ReconciliationReport struct {
	SourceCounts               map[string]int `json:"sourceCounts"`
	CommittedCounts            map[string]int `json:"committedCounts"`
	ReusedCounts               map[string]int `json:"reusedCounts"`
	SourceHoursSum             float64        `json:"sourceHoursSum"`
	CommittedHoursSum          float64        `json:"committedHoursSum"`
	SourceDailyScoreSum        float64        `json:"sourceDailyScoreSum"`
	CommittedDailyScoreSum     float64        `json:"committedDailyScoreSum"`
	SourceWeek1GroupAverage    float64        `json:"sourceWeek1GroupAverage"`
	CommittedWeek1GroupAverage float64        `json:"committedWeek1GroupAverage"`
	Matched                    bool           `json:"matched"`
}

type ImportBatch struct {
	ID                   string                `json:"id"`
	OrgID                string                `json:"orgId"`
	UploadedBy           string                `json:"uploadedBy"`
	SourceFilename       string                `json:"sourceFilename"`
	FileSHA256           string                `json:"fileSha256"`
	Status               string                `json:"status"`
	MappingConfig        map[string]string     `json:"mappingConfig,omitempty"`
	ValidationReport     ValidationReport      `json:"validationReport"`
	ReconciliationReport *ReconciliationReport `json:"reconciliationReport,omitempty"`
	CreatedAt            time.Time             `json:"createdAt"`
	CommittedAt          *time.Time            `json:"committedAt,omitempty"`
	RolledBackAt         *time.Time            `json:"rolledBackAt,omitempty"`
}

type CreatedIDs struct {
	Users               []string `json:"users,omitempty"`
	Categories          []string `json:"categories,omitempty"`
	Groups              []string `json:"groups,omitempty"`
	Programs            []string `json:"programs,omitempty"`
	Projects            []string `json:"projects,omitempty"`
	Tasks               []string `json:"tasks,omitempty"`
	WorkLogs            []string `json:"workLogs,omitempty"`
	ScoreEntries        []string `json:"scoreEntries,omitempty"`
	AssessmentTemplates []string `json:"assessmentTemplates,omitempty"`
	Assessments         []string `json:"assessments,omitempty"`
	AssessmentScores    []string `json:"assessmentScores,omitempty"`
}

type ParsedIntern struct {
	Row      int    `json:"row"`
	FullName string `json:"fullName"`
	Email    string `json:"email"`
	Track    string `json:"track"`
	Skills   string `json:"skills"`
	Notes    string `json:"notes"`
}

type ParsedProject struct {
	Row        int    `json:"row"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	Category   string `json:"category"`
	Visibility string `json:"visibility"`
}

type ParsedTask struct {
	Row        int      `json:"row"`
	Code       string   `json:"code"`
	ProjectKey string   `json:"projectKey"`
	Title      string   `json:"title"`
	Priority   string   `json:"priority"`
	Status     string   `json:"status"`
	DueDate    string   `json:"dueDate"`
	AssignMode string   `json:"assignMode"` // ALL | SELECTED
	Assignees  []string `json:"assignees"`
}

type ParsedDailyLog struct {
	Row         int     `json:"row"`
	LogDate     string  `json:"logDate"`
	InternEmail string  `json:"internEmail"`
	TaskCode    string  `json:"taskCode"`
	Activity    string  `json:"activity"`
	Hours       float64 `json:"hours"`
	Status      string  `json:"status"`
	Blockers    string  `json:"blockers"`
}

type ParsedDailyScore struct {
	Row         int     `json:"row"`
	ScoreDate   string  `json:"scoreDate"`
	InternEmail string  `json:"internEmail"`
	TaskCode    string  `json:"taskCode"`
	Score       float64 `json:"score"`
	Remark      string  `json:"remark"`
}

type ParsedWeek1Score struct {
	Row         int     `json:"row"`
	InternEmail string  `json:"internEmail"`
	TaskCode    string  `json:"taskCode"`
	WeekDate    string  `json:"weekDate"`
	WeeklyTotal float64 `json:"weeklyTotal"`
	IsEstimated bool    `json:"isEstimated"`
	Notes       string  `json:"notes"`
}

type ParsedAssessmentRow struct {
	Row            int                `json:"row"`
	Title          string             `json:"title"`
	Date           string             `json:"date"`
	TemplateName   string             `json:"templateName"`
	InternEmail    string             `json:"internEmail"`
	Topic          string             `json:"topic"`
	CriteriaScores map[string]float64 `json:"criteriaScores"`
	TotalScore     float64            `json:"totalScore"`
	Remark         string             `json:"remark"`
}

type ParsedWorkbook struct {
	Categories       []string              `json:"categories"`
	Interns          []ParsedIntern        `json:"interns"`
	Projects         []ParsedProject       `json:"projects"`
	Tasks            []ParsedTask          `json:"tasks"`
	DailyLogs        []ParsedDailyLog      `json:"dailyLogs"`
	DailyScores      []ParsedDailyScore    `json:"dailyScores"`
	Week1Reports     []ParsedWeek1Score    `json:"week1Reports"`
	PresentationRows []ParsedAssessmentRow `json:"presentationRows"`
	SourceHoursSum   float64               `json:"sourceHoursSum"`
	SourceDailySum   float64               `json:"sourceDailySum"`
	SourceWeek1Avg   float64               `json:"sourceWeek1Avg"`
	SourceCounts     map[string]int        `json:"sourceCounts"`
}

type RequestMeta struct {
	IP        string
	RequestID string
}
