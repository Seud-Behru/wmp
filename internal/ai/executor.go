package ai

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"wmp/internal/aiguard"
	"wmp/internal/dashboards"
	"wmp/internal/helpers"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
	"wmp/internal/worklogs"
)

const ProposalTTL = 15 * time.Minute

var (
	ErrUserOptedOut        = errors.New("user has opted out of AI features")
	ErrProjectExternalAI   = errors.New("project disables external AI processing")
	ErrFeatureDisabled     = errors.New("AI feature is disabled for this organization")
	ErrDataClassDisallowed = errors.New("data class is not allowed for AI processing")
	ErrToolForbidden       = errors.New("insufficient permissions for tool")
)

// TaskReader exposes read-only task queries needed by AI tools.
type TaskReader interface {
	ListMyTasks(ctx context.Context, orgID, userID, view string, lp helpers.ListParams) (helpers.PagedResult[tasks.Task], error)
	GetTask(ctx context.Context, orgID, viewerID, taskID string) (*tasks.Task, error)
	ListTasks(ctx context.Context, orgID, viewerID, projectID, status, priority string, lp helpers.ListParams) (helpers.PagedResult[tasks.Task], error)
}

// ProjectReader exposes read-only project queries needed by AI tools.
type ProjectReader interface {
	GetProject(ctx context.Context, orgID, viewerID, projectID string) (*projects.Project, error)
}

// WorkLogReader exposes read-only work log queries needed by AI tools.
type WorkLogReader interface {
	ListWorkLogs(ctx context.Context, orgID, viewerID, taskID, filterUserID, fromDate, toDate string, lp helpers.ListParams) (helpers.PagedResult[worklogs.WorkLog], error)
}

// DashboardReader exposes read-only project KPIs needed by AI tools.
type DashboardReader interface {
	GetProjectDashboard(ctx context.Context, orgID, viewerID, projectID string) (*dashboards.ProjectKPIs, error)
}

// PolicyStore checks opt-out / no_external_ai flags and persists proposals.
type PolicyStore interface {
	IsUserOptedOut(ctx context.Context, orgID, userID string) (bool, error)
	IsProjectExternalAIBlocked(ctx context.Context, orgID, projectID string) (bool, error)
	BlockedProjectIDs(ctx context.Context, orgID string) (map[string]bool, error)
	CreateProposal(ctx context.Context, rec ProposalRecord) (*Proposal, error)
}

// ExecContext carries verified caller identity and org settings.
type ExecContext struct {
	OrgID    string
	UserID   string
	Settings Settings
}

// ToolResult holds the redacted allow-list DTO, source citations, and optional proposal.
type ToolResult struct {
	Data     any         `json:"data"`
	Sources  []SourceRef `json:"sources,omitempty"`
	Proposal *Proposal   `json:"-"`
}

// ToolExecutor runs allow-listed AI tools through RBAC, aiguard, policy checks, services, and DTO redaction.
type ToolExecutor struct {
	RBAC       aiguard.PermissionChecker
	Authorizer *aiguard.Authorizer
	Policy     PolicyStore
	Tasks      TaskReader
	Projects   ProjectReader
	WorkLogs   WorkLogReader
	Dashboards DashboardReader
	Registry   map[string]ToolSpec
	NowFn      func() time.Time
}

// NewToolExecutor constructs a ToolExecutor wired to the existing domain services.
func NewToolExecutor(
	rbacChecker aiguard.PermissionChecker,
	policy PolicyStore,
	taskSvc TaskReader,
	projSvc ProjectReader,
	wlSvc WorkLogReader,
	dashSvc DashboardReader,
) *ToolExecutor {
	return &ToolExecutor{
		RBAC:       rbacChecker,
		Authorizer: aiguard.NewAuthorizer(rbacChecker),
		Policy:     policy,
		Tasks:      taskSvc,
		Projects:   projSvc,
		WorkLogs:   wlSvc,
		Dashboards: dashSvc,
		Registry:   ToolRegistry(),
		NowFn:      func() time.Time { return time.Now().UTC() },
	}
}

// Execute runs one tool call in strict security order:
// 1. validate args against schema
// 2. rbac.Can + aiguard
// 3. project visibility / no_external_ai / user opt-out / feature flag
// 4. call existing service with asking user's ID (or create proposal)
// 5. map to allow-list DTO
// 6. redact emails and phones
func (e *ToolExecutor) Execute(ctx context.Context, ec ExecContext, call ToolCall) (ToolResult, error) {
	spec, ok := e.Registry[call.Name]
	if !ok {
		return ToolResult{}, fmt.Errorf("%w: %s", ErrUnknownTool, call.Name)
	}

	// 1. Validate args against schema.
	args, err := spec.Validate(call.Arguments)
	if err != nil {
		return ToolResult{}, err
	}

	// 2. rbac.Can + aiguard.
	if e.RBAC == nil {
		return ToolResult{}, ErrToolForbidden
	}
	allowed, err := e.RBAC.Can(ctx, ec.UserID, spec.Permission.Action, spec.Permission.Resource, rbac.Scope{
		OrgID: ec.OrgID,
		Type:  spec.Permission.Scope,
	})
	if err != nil {
		return ToolResult{}, err
	}
	if !allowed {
		return ToolResult{}, ErrToolForbidden
	}
	if e.Authorizer != nil {
		if _, err := e.Authorizer.AuthorizeAIQuery(ctx, aiguard.QueryRequest{
			OrgID:              ec.OrgID,
			UserID:             ec.UserID,
			Channel:            "web",
			Resource:           spec.Permission.Resource,
			Action:             spec.Permission.Action,
			ScopeType:          spec.Permission.Scope,
			IncludeEvaluations: false,
		}); err != nil {
			return ToolResult{}, ErrToolForbidden
		}
	}

	// 3. Feature flag, data class, user opt-out, and no_external_ai checks.
	if len(ec.Settings.EnabledFeatures) > 0 && !slices.Contains(ec.Settings.EnabledFeatures, spec.Feature) {
		return ToolResult{}, ErrFeatureDisabled
	}
	if len(ec.Settings.AllowedDataClasses) > 0 && !slices.Contains(ec.Settings.AllowedDataClasses, spec.DataClass) {
		return ToolResult{}, ErrDataClassDisallowed
	}
	if e.Policy != nil {
		optedOut, err := e.Policy.IsUserOptedOut(ctx, ec.OrgID, ec.UserID)
		if err != nil {
			return ToolResult{}, err
		}
		if optedOut {
			return ToolResult{}, ErrUserOptedOut
		}
	}

	// 4-6. Execute service / proposal, map to allow-list DTO, and redact PII.
	switch spec.Name {
	case "list_my_tasks":
		return e.execListMyTasks(ctx, ec, args.(ListMyTasksArgs))
	case "get_task":
		return e.execGetTask(ctx, ec, args.(GetTaskArgs))
	case "list_blockers":
		return e.execListBlockers(ctx, ec, args.(ListBlockersArgs))
	case "get_project_status":
		return e.execGetProjectStatus(ctx, ec, args.(GetProjectStatusArgs))
	case "summarize_logs":
		return e.execSummarizeLogs(ctx, ec, args.(SummarizeLogsArgs))
	case "draft_task":
		return e.execDraftTask(ctx, ec, args.(DraftTaskArgs))
	case "add_comment_proposal":
		return e.execAddCommentProposal(ctx, ec, args.(AddCommentProposalArgs))
	case "log_work_proposal":
		return e.execLogWorkProposal(ctx, ec, args.(LogWorkProposalArgs))
	default:
		return ToolResult{}, ErrUnknownTool
	}
}

func (e *ToolExecutor) checkProjectNotBlocked(ctx context.Context, orgID, projectID string) error {
	if e.Policy == nil || projectID == "" {
		return nil
	}
	blocked, err := e.Policy.IsProjectExternalAIBlocked(ctx, orgID, projectID)
	if err != nil {
		return err
	}
	if blocked {
		return ErrProjectExternalAI
	}
	return nil
}

func (e *ToolExecutor) blockedProjectsMap(ctx context.Context, orgID string) (map[string]bool, error) {
	if e.Policy == nil {
		return map[string]bool{}, nil
	}
	return e.Policy.BlockedProjectIDs(ctx, orgID)
}

func defaultListParams() helpers.ListParams {
	return helpers.ListParams{Page: 1, PageSize: 20, SortDir: "DESC"}
}

func (e *ToolExecutor) execListMyTasks(ctx context.Context, ec ExecContext, in ListMyTasksArgs) (ToolResult, error) {
	res, err := e.Tasks.ListMyTasks(ctx, ec.OrgID, ec.UserID, in.View, defaultListParams())
	if err != nil {
		return ToolResult{}, err
	}
	blocked, err := e.blockedProjectsMap(ctx, ec.OrgID)
	if err != nil {
		return ToolResult{}, err
	}
	items := make([]TaskSummaryDTO, 0, len(res.Items))
	sources := make([]SourceRef, 0, len(res.Items))
	for _, tk := range res.Items {
		if blocked[tk.ProjectID] {
			continue
		}
		items = append(items, mapTaskSummaryDTO(tk))
		sources = append(sources, SourceRef{Type: "task", Key: tk.Key})
	}
	return ToolResult{Data: map[string]any{"tasks": items, "total": len(items)}, Sources: sources}, nil
}

func (e *ToolExecutor) execGetTask(ctx context.Context, ec ExecContext, in GetTaskArgs) (ToolResult, error) {
	tk, err := e.Tasks.GetTask(ctx, ec.OrgID, ec.UserID, in.TaskID)
	if err != nil {
		return ToolResult{}, err
	}
	if err := e.checkProjectNotBlocked(ctx, ec.OrgID, tk.ProjectID); err != nil {
		return ToolResult{}, err
	}
	dto := mapTaskDetailDTO(tk)
	return ToolResult{
		Data:    dto,
		Sources: []SourceRef{{Type: "task", Key: tk.Key}},
	}, nil
}

func (e *ToolExecutor) execListBlockers(ctx context.Context, ec ExecContext, in ListBlockersArgs) (ToolResult, error) {
	if in.ProjectID != "" {
		if err := e.checkProjectNotBlocked(ctx, ec.OrgID, in.ProjectID); err != nil {
			return ToolResult{}, err
		}
	}
	res, err := e.Tasks.ListTasks(ctx, ec.OrgID, ec.UserID, in.ProjectID, "BLOCKED", "", defaultListParams())
	if err != nil {
		return ToolResult{}, err
	}
	blocked, err := e.blockedProjectsMap(ctx, ec.OrgID)
	if err != nil {
		return ToolResult{}, err
	}
	items := make([]TaskSummaryDTO, 0, len(res.Items))
	sources := make([]SourceRef, 0, len(res.Items))
	for _, tk := range res.Items {
		if blocked[tk.ProjectID] {
			continue
		}
		items = append(items, mapTaskSummaryDTO(tk))
		sources = append(sources, SourceRef{Type: "task", Key: tk.Key})
	}
	return ToolResult{Data: map[string]any{"blockers": items, "total": len(items)}, Sources: sources}, nil
}

func (e *ToolExecutor) execGetProjectStatus(ctx context.Context, ec ExecContext, in GetProjectStatusArgs) (ToolResult, error) {
	if err := e.checkProjectNotBlocked(ctx, ec.OrgID, in.ProjectID); err != nil {
		return ToolResult{}, err
	}
	proj, err := e.Projects.GetProject(ctx, ec.OrgID, ec.UserID, in.ProjectID)
	if err != nil {
		return ToolResult{}, err
	}
	dto := ProjectStatusDTO{
		ID:                 proj.ID,
		Key:                proj.Key,
		Name:               RedactPII(proj.Name),
		Status:             proj.Status,
		Visibility:         proj.Visibility,
		TaskCount:          proj.TaskCount,
		CompletedTaskCount: proj.CompletedTaskCount,
		PercentComplete:    proj.PercentComplete,
	}
	if e.Dashboards != nil {
		if kpis, err := e.Dashboards.GetProjectDashboard(ctx, ec.OrgID, ec.UserID, in.ProjectID); err == nil && kpis != nil {
			dto.OverdueTasks = kpis.OverdueTasks
			dto.BlockedTasks = kpis.BlockedTasks
		}
	}
	return ToolResult{
		Data:    dto,
		Sources: []SourceRef{{Type: "project", Key: proj.Key}},
	}, nil
}

func (e *ToolExecutor) execSummarizeLogs(ctx context.Context, ec ExecContext, in SummarizeLogsArgs) (ToolResult, error) {
	if in.TaskID != "" {
		tk, err := e.Tasks.GetTask(ctx, ec.OrgID, ec.UserID, in.TaskID)
		if err != nil {
			return ToolResult{}, err
		}
		if err := e.checkProjectNotBlocked(ctx, ec.OrgID, tk.ProjectID); err != nil {
			return ToolResult{}, err
		}
	}
	res, err := e.WorkLogs.ListWorkLogs(ctx, ec.OrgID, ec.UserID, in.TaskID, "", in.FromDate, in.ToDate, defaultListParams())
	if err != nil {
		return ToolResult{}, err
	}
	items := make([]WorkLogSummaryDTO, 0, len(res.Items))
	sources := make([]SourceRef, 0, len(res.Items))
	seenKeys := make(map[string]bool)
	for _, wl := range res.Items {
		items = append(items, WorkLogSummaryDTO{
			ID:             wl.ID,
			TaskKey:        wl.TaskKey,
			TaskTitle:      RedactPII(wl.TaskTitle),
			LogDate:        wl.LogDate,
			Hours:          wl.Hours,
			Status:         wl.Status,
			ApprovalStatus: wl.ApprovalStatus,
			Activity:       RedactPII(wl.Activity),
			Blockers:       RedactPII(wl.Blockers),
		})
		if wl.TaskKey != "" && !seenKeys[wl.TaskKey] {
			seenKeys[wl.TaskKey] = true
			sources = append(sources, SourceRef{Type: "task", Key: wl.TaskKey})
		}
	}
	return ToolResult{Data: map[string]any{"logs": items, "total": len(items)}, Sources: sources}, nil
}

func (e *ToolExecutor) execDraftTask(ctx context.Context, ec ExecContext, in DraftTaskArgs) (ToolResult, error) {
	if err := e.checkProjectNotBlocked(ctx, ec.OrgID, in.ProjectID); err != nil {
		return ToolResult{}, err
	}
	proj, err := e.Projects.GetProject(ctx, ec.OrgID, ec.UserID, in.ProjectID)
	if err != nil {
		return ToolResult{}, err
	}
	preview := map[string]any{
		"action":     "draft_task",
		"projectId":  proj.ID,
		"projectKey": proj.Key,
		"title":      RedactPII(in.Title),
		"priority":   in.Priority,
	}
	p, err := e.Policy.CreateProposal(ctx, ProposalRecord{
		OrgID:     ec.OrgID,
		UserID:    ec.UserID,
		Action:    "draft_task",
		Payload:   in,
		Preview:   preview,
		ExpiresAt: e.NowFn().Add(ProposalTTL),
	})
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{
		Data:     ProposalDTO{ProposalID: p.ID, Action: p.Action, Status: p.Status, ExpiresAt: p.ExpiresAt, Preview: preview},
		Sources:  []SourceRef{{Type: "project", Key: proj.Key}},
		Proposal: p,
	}, nil
}

func (e *ToolExecutor) execAddCommentProposal(ctx context.Context, ec ExecContext, in AddCommentProposalArgs) (ToolResult, error) {
	tk, err := e.Tasks.GetTask(ctx, ec.OrgID, ec.UserID, in.TaskID)
	if err != nil {
		return ToolResult{}, err
	}
	if err := e.checkProjectNotBlocked(ctx, ec.OrgID, tk.ProjectID); err != nil {
		return ToolResult{}, err
	}
	preview := map[string]any{
		"action":  "add_comment_proposal",
		"taskId":  tk.ID,
		"taskKey": tk.Key,
		"body":    RedactPII(in.Body),
	}
	p, err := e.Policy.CreateProposal(ctx, ProposalRecord{
		OrgID:     ec.OrgID,
		UserID:    ec.UserID,
		Action:    "add_comment_proposal",
		Payload:   in,
		Preview:   preview,
		ExpiresAt: e.NowFn().Add(ProposalTTL),
	})
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{
		Data:     ProposalDTO{ProposalID: p.ID, Action: p.Action, Status: p.Status, ExpiresAt: p.ExpiresAt, Preview: preview},
		Sources:  []SourceRef{{Type: "task", Key: tk.Key}},
		Proposal: p,
	}, nil
}

func (e *ToolExecutor) execLogWorkProposal(ctx context.Context, ec ExecContext, in LogWorkProposalArgs) (ToolResult, error) {
	tk, err := e.Tasks.GetTask(ctx, ec.OrgID, ec.UserID, in.TaskID)
	if err != nil {
		return ToolResult{}, err
	}
	if err := e.checkProjectNotBlocked(ctx, ec.OrgID, tk.ProjectID); err != nil {
		return ToolResult{}, err
	}
	preview := map[string]any{
		"action":   "log_work_proposal",
		"taskId":   tk.ID,
		"taskKey":  tk.Key,
		"logDate":  in.LogDate,
		"hours":    in.Hours,
		"status":   in.Status,
		"activity": RedactPII(in.Activity),
	}
	p, err := e.Policy.CreateProposal(ctx, ProposalRecord{
		OrgID:     ec.OrgID,
		UserID:    ec.UserID,
		Action:    "log_work_proposal",
		Payload:   in,
		Preview:   preview,
		ExpiresAt: e.NowFn().Add(ProposalTTL),
	})
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{
		Data:     ProposalDTO{ProposalID: p.ID, Action: p.Action, Status: p.Status, ExpiresAt: p.ExpiresAt, Preview: preview},
		Sources:  []SourceRef{{Type: "task", Key: tk.Key}},
		Proposal: p,
	}, nil
}

func mapTaskSummaryDTO(tk tasks.Task) TaskSummaryDTO {
	return TaskSummaryDTO{
		ID:         tk.ID,
		Key:        tk.Key,
		Title:      RedactPII(tk.Title),
		Status:     tk.Status,
		Priority:   tk.Priority,
		DueDate:    tk.DueDate,
		ProjectID:  tk.ProjectID,
		ProjectKey: tk.ProjectKey,
		IsOverdue:  tk.IsOverdue,
	}
}

func mapTaskDetailDTO(tk *tasks.Task) TaskDetailDTO {
	names := make([]string, 0, len(tk.Assignees))
	for _, a := range tk.Assignees {
		if a.FullName != "" {
			names = append(names, RedactPII(a.FullName))
		}
	}
	return TaskDetailDTO{
		ID:            tk.ID,
		Key:           tk.Key,
		Title:         RedactPII(tk.Title),
		Description:   RedactPII(tk.Description),
		Status:        tk.Status,
		Priority:      tk.Priority,
		DueDate:       tk.DueDate,
		EstimateHours: tk.EstimateHours,
		Progress:      tk.Progress,
		ProjectID:     tk.ProjectID,
		ProjectKey:    tk.ProjectKey,
		IsOverdue:     tk.IsOverdue,
		AssigneeNames: names,
	}
}
