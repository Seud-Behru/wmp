package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

type ToolKind string

const (
	ToolKindRead     ToolKind = "read"
	ToolKindProposal ToolKind = "proposal"
)

var (
	ErrUnknownTool     = errors.New("tool is not in the fixed allow-list")
	ErrInvalidToolArgs = errors.New("invalid tool arguments")
)

// ToolPermission declares the exact RBAC (action, resource, scope) required by a tool.
type ToolPermission struct {
	Action   string
	Resource string
	Scope    string
}

// ToolSpec defines one allow-listed AI tool, its JSON schema, RBAC permission, and argument validator.
type ToolSpec struct {
	Name        string
	Kind        ToolKind
	Feature     string // "read_tools" | "proposals"
	DataClass   string // "tasks" | "projects" | "work_logs"
	Permission  ToolPermission
	Description string
	Parameters  map[string]any
	Validate    func(raw json.RawMessage) (any, error)
}

// Allow-list input structs (strictly decoded with DisallowUnknownFields).

type ListMyTasksArgs struct {
	View string `json:"view,omitempty"`
}

type GetTaskArgs struct {
	TaskID string `json:"taskId"`
}

type ListBlockersArgs struct {
	ProjectID string `json:"projectId,omitempty"`
}

type GetProjectStatusArgs struct {
	ProjectID string `json:"projectId"`
}

type SummarizeLogsArgs struct {
	TaskID   string `json:"taskId,omitempty"`
	FromDate string `json:"fromDate,omitempty"`
	ToDate   string `json:"toDate,omitempty"`
}

type DraftTaskArgs struct {
	ProjectID     string   `json:"projectId"`
	Title         string   `json:"title"`
	Description   string   `json:"description,omitempty"`
	Priority      string   `json:"priority,omitempty"`
	DueDate       string   `json:"dueDate,omitempty"`
	EstimateHours *float64 `json:"estimateHours,omitempty"`
}

type AddCommentProposalArgs struct {
	TaskID string `json:"taskId"`
	Body   string `json:"body"`
}

type LogWorkProposalArgs struct {
	TaskID   string  `json:"taskId"`
	LogDate  string  `json:"logDate"`
	Activity string  `json:"activity"`
	Hours    float64 `json:"hours"`
	Status   string  `json:"status,omitempty"`
	Blockers string  `json:"blockers,omitempty"`
}

// Allow-list output DTOs (never a deny-list of field names).

type TaskSummaryDTO struct {
	ID         string  `json:"id"`
	Key        string  `json:"key"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	Priority   string  `json:"priority"`
	DueDate    *string `json:"dueDate,omitempty"`
	ProjectID  string  `json:"projectId"`
	ProjectKey string  `json:"projectKey"`
	IsOverdue  bool    `json:"isOverdue"`
}

type TaskDetailDTO struct {
	ID            string   `json:"id"`
	Key           string   `json:"key"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Status        string   `json:"status"`
	Priority      string   `json:"priority"`
	DueDate       *string  `json:"dueDate,omitempty"`
	EstimateHours *float64 `json:"estimateHours,omitempty"`
	Progress      float64  `json:"progress"`
	ProjectID     string   `json:"projectId"`
	ProjectKey    string   `json:"projectKey"`
	IsOverdue     bool     `json:"isOverdue"`
	AssigneeNames []string `json:"assigneeNames,omitempty"`
}

type ProjectStatusDTO struct {
	ID                 string  `json:"id"`
	Key                string  `json:"key"`
	Name               string  `json:"name"`
	Status             string  `json:"status"`
	Visibility         string  `json:"visibility"`
	TaskCount          int     `json:"taskCount"`
	CompletedTaskCount int     `json:"completedTaskCount"`
	PercentComplete    float64 `json:"percentComplete"`
	OverdueTasks       int     `json:"overdueTasks"`
	BlockedTasks       int     `json:"blockedTasks"`
}

type WorkLogSummaryDTO struct {
	ID             string  `json:"id"`
	TaskKey        string  `json:"taskKey,omitempty"`
	TaskTitle      string  `json:"taskTitle,omitempty"`
	LogDate        string  `json:"logDate"`
	Hours          float64 `json:"hours"`
	Status         string  `json:"status"`
	ApprovalStatus string  `json:"approvalStatus"`
	Activity       string  `json:"activity"`
	Blockers       string  `json:"blockers,omitempty"`
}

type ProposalDTO struct {
	ProposalID string         `json:"proposalId"`
	Action     string         `json:"action"`
	Status     string         `json:"status"`
	ExpiresAt  time.Time      `json:"expiresAt"`
	Preview    map[string]any `json:"preview"`
}

// SourceRef identifies a source entity cited by the assistant.
type SourceRef struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// ToolRegistry returns the fixed v1 allow-list of AI tools.
// Permissions are copied verbatim from cmd/api/route.go guard() calls.
func ToolRegistry() map[string]ToolSpec {
	specs := []ToolSpec{
		{
			Name:        "list_my_tasks",
			Kind:        ToolKindRead,
			Feature:     "read_tools",
			DataClass:   "tasks",
			Permission:  ToolPermission{Action: "read", Resource: "tasks", Scope: rbac.ScopeProject},
			Description: "List tasks assigned to the asking user (all, today, week, or overdue).",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"view": map[string]any{
						"type": "string",
						"enum": []string{"all", "today", "week", "overdue"},
					},
				},
			},
			Validate: validateListMyTasks,
		},
		{
			Name:        "get_task",
			Kind:        ToolKindRead,
			Feature:     "read_tools",
			DataClass:   "tasks",
			Permission:  ToolPermission{Action: "read", Resource: "tasks", Scope: rbac.ScopeProject},
			Description: "Get details of a single task by UUID.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"taskId"},
				"properties": map[string]any{
					"taskId": map[string]any{"type": "string", "format": "uuid"},
				},
			},
			Validate: validateGetTask,
		},
		{
			Name:        "list_blockers",
			Kind:        ToolKindRead,
			Feature:     "read_tools",
			DataClass:   "tasks",
			Permission:  ToolPermission{Action: "read", Resource: "tasks", Scope: rbac.ScopeProject},
			Description: "List blocked tasks visible to the asking user, optionally filtered by projectId.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"projectId": map[string]any{"type": "string", "format": "uuid"},
				},
			},
			Validate: validateListBlockers,
		},
		{
			Name:        "get_project_status",
			Kind:        ToolKindRead,
			Feature:     "read_tools",
			DataClass:   "projects",
			Permission:  ToolPermission{Action: "read", Resource: "projects", Scope: rbac.ScopeProject},
			Description: "Get status and completion metrics for a project by UUID.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"projectId"},
				"properties": map[string]any{
					"projectId": map[string]any{"type": "string", "format": "uuid"},
				},
			},
			Validate: validateGetProjectStatus,
		},
		{
			Name:        "summarize_logs",
			Kind:        ToolKindRead,
			Feature:     "read_tools",
			DataClass:   "work_logs",
			Permission:  ToolPermission{Action: "read", Resource: "work_logs", Scope: rbac.ScopeOwn},
			Description: "List work logs visible to the asking user, optionally filtered by taskId and date range.",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]any{
					"taskId":   map[string]any{"type": "string", "format": "uuid"},
					"fromDate": map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
					"toDate":   map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
				},
			},
			Validate: validateSummarizeLogs,
		},
		{
			Name:        "draft_task",
			Kind:        ToolKindProposal,
			Feature:     "proposals",
			DataClass:   "tasks",
			Permission:  ToolPermission{Action: "create", Resource: "tasks", Scope: rbac.ScopeProject},
			Description: "Propose creating a new task (requires human confirmation before writing to tasks).",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"projectId", "title"},
				"properties": map[string]any{
					"projectId":     map[string]any{"type": "string", "format": "uuid"},
					"title":         map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
					"description":   map[string]any{"type": "string", "maxLength": 4000},
					"priority":      map[string]any{"type": "string", "enum": []string{"LOW", "MEDIUM", "HIGH", "URGENT"}},
					"dueDate":       map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
					"estimateHours": map[string]any{"type": "number", "minimum": 0.25, "maximum": 1000},
				},
			},
			Validate: validateDraftTask,
		},
		{
			Name:        "add_comment_proposal",
			Kind:        ToolKindProposal,
			Feature:     "proposals",
			DataClass:   "tasks",
			Permission:  ToolPermission{Action: "update", Resource: "tasks", Scope: rbac.ScopeOwn},
			Description: "Propose adding a comment to a task (requires human confirmation).",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"taskId", "body"},
				"properties": map[string]any{
					"taskId": map[string]any{"type": "string", "format": "uuid"},
					"body":   map[string]any{"type": "string", "minLength": 1, "maxLength": 4000},
				},
			},
			Validate: validateAddCommentProposal,
		},
		{
			Name:        "log_work_proposal",
			Kind:        ToolKindProposal,
			Feature:     "proposals",
			DataClass:   "work_logs",
			Permission:  ToolPermission{Action: "create", Resource: "work_logs", Scope: rbac.ScopeOwn},
			Description: "Propose logging work on a task (requires human confirmation).",
			Parameters: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"taskId", "logDate", "activity", "hours"},
				"properties": map[string]any{
					"taskId":   map[string]any{"type": "string", "format": "uuid"},
					"logDate":  map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
					"activity": map[string]any{"type": "string", "minLength": 1, "maxLength": 2000},
					"hours":    map[string]any{"type": "number", "minimum": 0.25, "maximum": 24},
					"status":   map[string]any{"type": "string", "enum": []string{"IN_PROGRESS", "BLOCKED", "DONE"}},
					"blockers": map[string]any{"type": "string", "maxLength": 2000},
				},
			},
			Validate: validateLogWorkProposal,
		},
	}

	out := make(map[string]ToolSpec, len(specs))
	for _, s := range specs {
		out[s.Name] = s
	}
	return out
}

// ToolDefinitions returns ToolDefinition slices filtered by allowed tool kind.
func ToolDefinitions(allowProposals bool) []ToolDefinition {
	reg := ToolRegistry()
	order := []string{
		"list_my_tasks",
		"get_task",
		"list_blockers",
		"get_project_status",
		"summarize_logs",
		"draft_task",
		"add_comment_proposal",
		"log_work_proposal",
	}
	defs := make([]ToolDefinition, 0, len(order))
	for _, name := range order {
		spec := reg[name]
		if spec.Kind == ToolKindProposal && !allowProposals {
			continue
		}
		defs = append(defs, ToolDefinition{
			Name:        spec.Name,
			Description: spec.Description,
			Parameters:  spec.Parameters,
		})
	}
	return defs
}

func decodeStrictArgs(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidToolArgs, err)
	}
	return nil
}

func validateListMyTasks(raw json.RawMessage) (any, error) {
	var in ListMyTasksArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.View = strings.ToLower(strings.TrimSpace(in.View))
	if in.View == "" {
		in.View = "all"
	}
	switch in.View {
	case "all", "today", "week", "overdue":
		return in, nil
	default:
		return nil, fmt.Errorf("%w: view must be all, today, week, or overdue", ErrInvalidToolArgs)
	}
}

func validateGetTask(raw json.RawMessage) (any, error) {
	var in GetTaskArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	if !helpers.IsValidUUID(strings.TrimSpace(in.TaskID)) {
		return nil, fmt.Errorf("%w: taskId must be a valid UUID", ErrInvalidToolArgs)
	}
	in.TaskID = strings.TrimSpace(in.TaskID)
	return in, nil
}

func validateListBlockers(raw json.RawMessage) (any, error) {
	var in ListBlockersArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if in.ProjectID != "" && !helpers.IsValidUUID(in.ProjectID) {
		return nil, fmt.Errorf("%w: projectId must be a valid UUID", ErrInvalidToolArgs)
	}
	return in, nil
}

func validateGetProjectStatus(raw json.RawMessage) (any, error) {
	var in GetProjectStatusArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if !helpers.IsValidUUID(in.ProjectID) {
		return nil, fmt.Errorf("%w: projectId must be a valid UUID", ErrInvalidToolArgs)
	}
	return in, nil
}

func validateSummarizeLogs(raw json.RawMessage) (any, error) {
	var in SummarizeLogsArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.TaskID = strings.TrimSpace(in.TaskID)
	if in.TaskID != "" && !helpers.IsValidUUID(in.TaskID) {
		return nil, fmt.Errorf("%w: taskId must be a valid UUID", ErrInvalidToolArgs)
	}
	in.FromDate = strings.TrimSpace(in.FromDate)
	if in.FromDate != "" {
		if _, err := time.Parse("2006-01-02", in.FromDate); err != nil {
			return nil, fmt.Errorf("%w: fromDate must be YYYY-MM-DD", ErrInvalidToolArgs)
		}
	}
	in.ToDate = strings.TrimSpace(in.ToDate)
	if in.ToDate != "" {
		if _, err := time.Parse("2006-01-02", in.ToDate); err != nil {
			return nil, fmt.Errorf("%w: toDate must be YYYY-MM-DD", ErrInvalidToolArgs)
		}
	}
	return in, nil
}

func validateDraftTask(raw json.RawMessage) (any, error) {
	var in DraftTaskArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if !helpers.IsValidUUID(in.ProjectID) {
		return nil, fmt.Errorf("%w: projectId must be a valid UUID", ErrInvalidToolArgs)
	}
	in.Title = strings.TrimSpace(in.Title)
	if len(in.Title) == 0 || len([]rune(in.Title)) > 200 {
		return nil, fmt.Errorf("%w: title must be 1..200 characters", ErrInvalidToolArgs)
	}
	in.Description = strings.TrimSpace(in.Description)
	if len([]rune(in.Description)) > 4000 {
		return nil, fmt.Errorf("%w: description exceeds 4000 characters", ErrInvalidToolArgs)
	}
	in.Priority = strings.ToUpper(strings.TrimSpace(in.Priority))
	if in.Priority != "" {
		switch in.Priority {
		case "LOW", "MEDIUM", "HIGH", "URGENT":
		default:
			return nil, fmt.Errorf("%w: invalid priority", ErrInvalidToolArgs)
		}
	}
	in.DueDate = strings.TrimSpace(in.DueDate)
	if in.DueDate != "" {
		if _, err := time.Parse("2006-01-02", in.DueDate); err != nil {
			return nil, fmt.Errorf("%w: dueDate must be YYYY-MM-DD", ErrInvalidToolArgs)
		}
	}
	if in.EstimateHours != nil && (*in.EstimateHours < 0.25 || *in.EstimateHours > 1000) {
		return nil, fmt.Errorf("%w: estimateHours must be 0.25..1000", ErrInvalidToolArgs)
	}
	return in, nil
}

func validateAddCommentProposal(raw json.RawMessage) (any, error) {
	var in AddCommentProposalArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.TaskID = strings.TrimSpace(in.TaskID)
	if !helpers.IsValidUUID(in.TaskID) {
		return nil, fmt.Errorf("%w: taskId must be a valid UUID", ErrInvalidToolArgs)
	}
	in.Body = strings.TrimSpace(in.Body)
	if len(in.Body) == 0 || len([]rune(in.Body)) > 4000 {
		return nil, fmt.Errorf("%w: body must be 1..4000 characters", ErrInvalidToolArgs)
	}
	return in, nil
}

func validateLogWorkProposal(raw json.RawMessage) (any, error) {
	var in LogWorkProposalArgs
	if err := decodeStrictArgs(raw, &in); err != nil {
		return nil, err
	}
	in.TaskID = strings.TrimSpace(in.TaskID)
	if !helpers.IsValidUUID(in.TaskID) {
		return nil, fmt.Errorf("%w: taskId must be a valid UUID", ErrInvalidToolArgs)
	}
	in.LogDate = strings.TrimSpace(in.LogDate)
	if _, err := time.Parse("2006-01-02", in.LogDate); err != nil {
		return nil, fmt.Errorf("%w: logDate must be YYYY-MM-DD", ErrInvalidToolArgs)
	}
	in.Activity = strings.TrimSpace(in.Activity)
	if len(in.Activity) == 0 || len([]rune(in.Activity)) > 2000 {
		return nil, fmt.Errorf("%w: activity must be 1..2000 characters", ErrInvalidToolArgs)
	}
	if in.Hours < 0.25 || in.Hours > 24 {
		return nil, fmt.Errorf("%w: hours must be 0.25..24", ErrInvalidToolArgs)
	}
	in.Status = strings.ToUpper(strings.TrimSpace(in.Status))
	if in.Status == "" {
		in.Status = "IN_PROGRESS"
	}
	switch in.Status {
	case "IN_PROGRESS", "BLOCKED", "DONE":
	default:
		return nil, fmt.Errorf("%w: invalid status", ErrInvalidToolArgs)
	}
	in.Blockers = strings.TrimSpace(in.Blockers)
	return in, nil
}
