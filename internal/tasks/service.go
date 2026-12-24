package tasks

import (
	"context"
	"math"
	"strings"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
	"wmp/internal/rbac"
)

// PenaltySyncHook lets the penalties module recalculate PROPOSED adjustments on task/assignee updates.
type PenaltySyncHook interface {
	SyncTaskPenalties(ctx context.Context, orgID, taskID, actorID string) error
}

// NotifyHook delivers task assignment events into the transactional notifications/outbox pipeline.
type NotifyHook interface {
	NotifyTaskAssigned(ctx context.Context, orgID, recipientID, taskID, taskKey, taskTitle string) error
}

// Service enforces task creation, assignment resolution, roll-up progress, overdue calculation, and concurrency rules.
type Service struct {
	store       Store
	rbac        *rbac.Service
	audit       audit.Recorder
	penaltyHook PenaltySyncHook
	notifyHook  NotifyHook
	nowFn       func() time.Time
	loc         *time.Location
}

func NewService(store Store, rbacSvc *rbac.Service, aud audit.Recorder) *Service {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return &Service{
		store: store,
		rbac:  rbacSvc,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
		loc:   loc,
	}
}

// SetClock overrides the service clock for deterministic overdue/concurrency unit tests.
func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

// SetPenaltySyncHook wires late-submission penalty recalculation without circular imports.
func (s *Service) SetPenaltySyncHook(hook PenaltySyncHook) {
	s.penaltyHook = hook
}

// SetNotifyHook wires assignment notifications without circular imports.
func (s *Service) SetNotifyHook(hook NotifyHook) {
	s.notifyHook = hook
}

func (s *Service) ListTasks(ctx context.Context, orgID, viewerID, projectID, status, priority string, lp helpers.ListParams) (helpers.PagedResult[Task], error) {
	canReadAll, isGuest, err := s.viewerCapabilities(ctx, orgID, viewerID)
	if err != nil {
		return helpers.PagedResult[Task]{}, err
	}
	items, total, err := s.store.ListTasks(ctx, orgID, viewerID, canReadAll, isGuest, projectID, strings.ToUpper(strings.TrimSpace(status)), strings.ToUpper(strings.TrimSpace(priority)), lp)
	if err != nil {
		return helpers.PagedResult[Task]{}, err
	}
	s.markOverdue(items)
	return helpers.PagedResult[Task]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

// ListMyTasks returns the caller's unified assigned tasks (today, week, overdue, all) in Africa/Addis_Ababa (FR-TSK-17, BR-11).
func (s *Service) ListMyTasks(ctx context.Context, orgID, userID, view string, lp helpers.ListParams) (helpers.PagedResult[Task], error) {
	v := strings.ToLower(strings.TrimSpace(view))
	if v == "" {
		v = "all"
	}
	switch v {
	case "all", "today", "week", "overdue":
	default:
		return helpers.PagedResult[Task]{}, NewValidationError("view must be all, today, week, or overdue.")
	}
	canReadAll, _, err := s.viewerCapabilities(ctx, orgID, userID)
	if err != nil {
		return helpers.PagedResult[Task]{}, err
	}
	localNow := s.nowFn().In(s.loc)
	todayStr := localNow.Format("2006-01-02")
	weekEndStr := localNow.AddDate(0, 0, 7).Format("2006-01-02")

	items, total, err := s.store.ListMyTasks(ctx, orgID, userID, canReadAll, v, todayStr, weekEndStr, lp)
	if err != nil {
		return helpers.PagedResult[Task]{}, err
	}
	s.markOverdue(items)
	return helpers.PagedResult[Task]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

func (s *Service) GetTask(ctx context.Context, orgID, viewerID, taskID string) (*Task, error) {
	tk, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, viewerID, tk.ProjectID); err != nil {
		return nil, err
	}
	tk.IsOverdue = IsTaskOverdue(tk.Status, tk.DueAt, tk.DueDate, s.nowFn(), s.loc)
	return tk, nil
}

func (s *Service) CreateTask(ctx context.Context, orgID, actorID string, in CreateTaskInput, meta RequestMeta) (*Task, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Title) < 2 || len(in.Title) > 200 {
		return nil, NewValidationError("Task title must be between 2 and 200 characters.")
	}
	if !helpers.IsValidUUID(in.ProjectID) {
		return nil, NewValidationError("projectId must be a valid UUID.")
	}

	proj, err := s.store.GetProjectRef(ctx, orgID, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, proj.ID); err != nil {
		return nil, err
	}

	if in.MilestoneID != nil && *in.MilestoneID != "" {
		ok, err := s.store.MilestoneExistsInProject(ctx, orgID, in.ProjectID, *in.MilestoneID)
		if err != nil || !ok {
			return nil, NewValidationError("milestoneId not found in this project.")
		}
	}

	prio := strings.ToUpper(strings.TrimSpace(in.Priority))
	if prio == "" {
		prio = "MEDIUM"
	}
	if !isValidPriority(prio) {
		return nil, NewValidationError("Priority must be CRITICAL, HIGH, MEDIUM, or LOW.")
	}
	in.Priority = prio

	status := strings.ToUpper(strings.TrimSpace(in.Status))
	if status == "" {
		status = "TODO"
	}
	if !isValidTaskStatus(status) {
		return nil, NewValidationError("Status must be TODO, IN_PROGRESS, BLOCKED, or DONE.")
	}
	in.Status = status

	if err := validateOptionalDateRange(in.StartDate, in.DueDate); err != nil {
		return nil, err
	}
	startAt, dueAt, startDate, dueDate, err := resolveTaskTimestamps(in.StartAt, in.DueAt, in.StartDate, in.DueDate)
	if err != nil {
		return nil, err
	}
	if startAt != nil && startAt.Before(s.nowFn().UTC()) && s.rbac != nil {
		isAdmin, err := s.rbac.Can(ctx, actorID, "create", "roles", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return nil, err
		}
		if !isAdmin {
			return nil, NewValidationError("Only ADMIN can create a task with startAt in the past.")
		}
	}
	if proj.StartAt != nil && startAt != nil && startAt.Before(*proj.StartAt) {
		return nil, NewValidationError("Task startAt must fall inside the project window.")
	}
	if proj.DueAt != nil && dueAt != nil && dueAt.After(*proj.DueAt) {
		return nil, NewValidationError("Task dueAt must fall inside the project window.")
	}
	in.StartAt, in.DueAt, in.StartDate, in.DueDate = startAt, dueAt, startDate, dueDate
	if in.EstimateHours != nil && *in.EstimateHours < 0 {
		return nil, NewValidationError("estimateHours cannot be negative.")
	}

	assignMode := "SELECTED"
	includeLate := true
	var sourceRefID *string
	var resolvedUsers []string
	if in.Assign != nil {
		assignMode = strings.ToUpper(strings.TrimSpace(in.Assign.Mode))
		if in.Assign.IncludeLateJoiners != nil {
			includeLate = *in.Assign.IncludeLateJoiners
		}
		resolvedUsers, sourceRefID, err = s.store.ResolveAssigneeUserIDs(ctx, orgID, in.ProjectID, *in.Assign)
		if err != nil {
			return nil, err
		}
	}
	if err := s.authorizeAssignees(ctx, orgID, actorID, resolvedUsers, sourceRefID, includeLate); err != nil {
		return nil, err
	}

	tk, err := s.store.CreateTask(ctx, orgID, actorID, in, resolvedUsers, sourceRefID, assignMode, includeLate, s.nowFn())
	if err != nil {
		return nil, err
	}
	tk.IsOverdue = IsTaskOverdue(tk.Status, tk.DueAt, tk.DueDate, s.nowFn(), s.loc)
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.task_created", "task", tk.ID, nil, tk)
	if s.notifyHook != nil {
		for _, uid := range resolvedUsers {
			if uid != actorID {
				_ = s.notifyHook.NotifyTaskAssigned(ctx, orgID, uid, tk.ID, tk.Key, tk.Title)
			}
		}
	}
	return tk, nil
}

func (s *Service) UpdateTask(ctx context.Context, orgID, actorID, taskID string, in UpdateTaskInput, meta RequestMeta) (*Task, error) {
	if in.Version <= 0 {
		return nil, NewValidationError("version is required for optimistic concurrency.")
	}
	before, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, before.ProjectID); err != nil {
		return nil, err
	}

	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if len(trimmed) < 2 || len(trimmed) > 200 {
			return nil, NewValidationError("Task title must be between 2 and 200 characters.")
		}
		in.Title = &trimmed
	}
	if in.Priority != nil {
		p := strings.ToUpper(strings.TrimSpace(*in.Priority))
		if !isValidPriority(p) {
			return nil, NewValidationError("Priority must be CRITICAL, HIGH, MEDIUM, or LOW.")
		}
		in.Priority = &p
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidTaskStatus(st) {
			return nil, NewValidationError("Status must be TODO, IN_PROGRESS, BLOCKED, or DONE.")
		}
		in.Status = &st
	}

	sd := before.StartDate
	if in.StartDate != nil {
		if *in.StartDate == "" {
			sd = nil
		} else {
			sd = in.StartDate
		}
	}
	ed := before.DueDate
	if in.DueDate != nil {
		if *in.DueDate == "" {
			ed = nil
		} else {
			ed = in.DueDate
		}
	}
	if err := validateOptionalDateRange(sd, ed); err != nil {
		return nil, err
	}
	startAtInput, dueAtInput := in.StartAt, in.DueAt
	if startAtInput == nil && in.StartDate == nil {
		startAtInput = before.StartAt
	}
	if dueAtInput == nil && in.DueDate == nil {
		dueAtInput = before.DueAt
	}
	startAt, dueAt, startDate, dueDate, err := resolveTaskTimestamps(startAtInput, dueAtInput, sd, ed)
	if err != nil {
		return nil, err
	}
	proj, err := s.store.GetProjectRef(ctx, orgID, before.ProjectID)
	if err != nil {
		return nil, err
	}
	if proj.StartAt != nil && startAt != nil && startAt.Before(*proj.StartAt) {
		return nil, NewValidationError("Task startAt must fall inside the project window.")
	}
	if proj.DueAt != nil && dueAt != nil && dueAt.After(*proj.DueAt) {
		return nil, NewValidationError("Task dueAt must fall inside the project window.")
	}
	in.StartAt, in.DueAt, in.StartDate, in.DueDate = startAt, dueAt, startDate, dueDate
	if in.EstimateHours != nil && *in.EstimateHours < 0 {
		return nil, NewValidationError("estimateHours cannot be negative.")
	}

	after, err := s.store.UpdateTask(ctx, orgID, actorID, taskID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	after.IsOverdue = IsTaskOverdue(after.Status, after.DueAt, after.DueDate, s.nowFn(), s.loc)
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.task_updated", "task", taskID, before, after)
	if s.penaltyHook != nil {
		_ = s.penaltyHook.SyncTaskPenalties(ctx, orgID, taskID, actorID)
	}
	return after, nil
}

func (s *Service) ArchiveTask(ctx context.Context, orgID, actorID, taskID string, meta RequestMeta) error {
	before, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, before.ProjectID); err != nil {
		return err
	}
	if err := s.store.ArchiveTask(ctx, orgID, actorID, taskID, s.nowFn()); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.task_archived", "task", taskID, before, nil)
	return nil
}

// AssignTask resolves ONE/SELECTED/TEAM/GROUP/PROGRAM/ROLE/PROJECT into individual task_assignees rows (BR-03, AT-01..03).
func (s *Service) AssignTask(ctx context.Context, orgID, actorID, taskID string, in AssignTaskInput, meta RequestMeta) ([]TaskAssignee, error) {
	tk, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, tk.ProjectID); err != nil {
		return nil, err
	}
	proj, err := s.store.GetProjectRef(ctx, orgID, tk.ProjectID)
	if err != nil {
		return nil, err
	}

	mode := strings.ToUpper(strings.TrimSpace(in.Mode))
	includeLate := true
	if in.IncludeLateJoiners != nil {
		includeLate = *in.IncludeLateJoiners
	}
	userIDs, sourceRefID, err := s.store.ResolveAssigneeUserIDs(ctx, orgID, tk.ProjectID, in)
	if err != nil {
		return nil, err
	}
	if len(userIDs) == 0 {
		return nil, NewValidationError("At least one assignee must be selected.")
	}
	if err := s.authorizeAssignees(ctx, orgID, actorID, userIDs, sourceRefID, includeLate); err != nil {
		return nil, err
	}

	assignees, err := s.store.ReplaceTaskAssignees(ctx, orgID, actorID, taskID, mode, sourceRefID, includeLate, userIDs, proj.CompletionRule, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.assignees_updated", "task", taskID, nil, map[string]any{
		"mode":  mode,
		"count": len(assignees),
	})
	if s.notifyHook != nil {
		for _, a := range assignees {
			if a.WithdrawnAt == nil && a.UserID != actorID {
				_ = s.notifyHook.NotifyTaskAssigned(ctx, orgID, a.UserID, tk.ID, tk.Key, tk.Title)
			}
		}
	}
	return assignees, nil
}

// UpdateAssigneeProgress updates one assignee's status/progress and recalculates overall task status (BR-04, FR-TSK-06).
func (s *Service) UpdateAssigneeProgress(ctx context.Context, orgID, actorID, taskID, targetUserID string, in UpdateAssigneeStatusInput, meta RequestMeta) (*Task, error) {
	tk, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, tk.ProjectID); err != nil {
		return nil, err
	}
	if actorID != targetUserID && s.rbac != nil {
		allowed, err := s.rbac.Can(ctx, actorID, "update", "tasks", rbac.Scope{OrgID: orgID, Type: rbac.ScopeTeam})
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrForbidden
		}
	}

	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidAssigneeStatus(st) {
			return nil, NewValidationError("Assignee status must be NOT_STARTED, IN_PROGRESS, BLOCKED, or DONE.")
		}
		in.Status = &st
	}
	if in.Progress != nil && (*in.Progress < 0 || *in.Progress > 100) {
		return nil, NewValidationError("progress must be between 0 and 100.")
	}

	proj, err := s.store.GetProjectRef(ctx, orgID, tk.ProjectID)
	if err != nil {
		return nil, err
	}

	updated, err := s.store.UpdateAssigneeStatus(ctx, orgID, actorID, taskID, targetUserID, in, proj.CompletionRule, s.nowFn())
	if err != nil {
		return nil, err
	}
	updated.IsOverdue = IsTaskOverdue(updated.Status, updated.DueAt, updated.DueDate, s.nowFn(), s.loc)
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.assignee_status_updated", "task", taskID, nil, map[string]any{
		"userId": targetUserID,
		"status": updated.Status,
	})
	if s.penaltyHook != nil {
		_ = s.penaltyHook.SyncTaskPenalties(ctx, orgID, taskID, actorID)
	}
	return updated, nil
}

func (s *Service) RemoveAssignee(ctx context.Context, orgID, actorID, taskID, targetUserID string, meta RequestMeta) error {
	tk, err := s.store.GetTask(ctx, orgID, taskID)
	if err != nil {
		return err
	}
	if err := s.ensureCanAccessTaskProject(ctx, orgID, actorID, tk.ProjectID); err != nil {
		return err
	}
	proj, err := s.store.GetProjectRef(ctx, orgID, tk.ProjectID)
	if err != nil {
		return err
	}
	if err := s.store.WithdrawOrRemoveAssignee(ctx, orgID, actorID, taskID, targetUserID, proj.CompletionRule, s.nowFn()); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.assignee_removed", "task", taskID, map[string]string{"userId": targetUserID}, nil)
	return nil
}

// SyncLateJoiner implements org.LateJoinerHook to add new members to group/team/program tasks (AT-03).
func (s *Service) SyncLateJoiner(ctx context.Context, orgID, sourceType, sourceID, userID, actorID string) error {
	_, err := s.store.SyncLateJoiner(ctx, orgID, sourceType, sourceID, userID, actorID, s.nowFn())
	return err
}

func (s *Service) BulkUpdate(ctx context.Context, orgID, actorID string, in BulkUpdateTasksInput, meta RequestMeta) (*BulkUpdateResult, error) {
	if len(in.TaskIDs) == 0 {
		return nil, NewValidationError("taskIds must contain at least one task ID.")
	}
	for _, id := range in.TaskIDs {
		if !helpers.IsValidUUID(id) {
			return nil, NewValidationError("All taskIds must be valid UUIDs.")
		}
	}
	if in.Status != nil {
		st := strings.ToUpper(strings.TrimSpace(*in.Status))
		if !isValidTaskStatus(st) {
			return nil, NewValidationError("Status must be TODO, IN_PROGRESS, BLOCKED, or DONE.")
		}
		in.Status = &st
	}
	if in.Priority != nil {
		p := strings.ToUpper(strings.TrimSpace(*in.Priority))
		if !isValidPriority(p) {
			return nil, NewValidationError("Priority must be CRITICAL, HIGH, MEDIUM, or LOW.")
		}
		in.Priority = &p
	}
	if in.DueDate != nil && *in.DueDate != "" {
		if _, err := time.Parse("2006-01-02", *in.DueDate); err != nil {
			return nil, NewValidationError("dueDate must be YYYY-MM-DD.")
		}
	}

	var resolvedUsers []string
	var sourceRefID *string
	assignMode := ""
	includeLate := true
	if in.Assign != nil {
		assignMode = strings.ToUpper(strings.TrimSpace(in.Assign.Mode))
		if in.Assign.IncludeLateJoiners != nil {
			includeLate = *in.Assign.IncludeLateJoiners
		}
		firstTask, err := s.store.GetTask(ctx, orgID, in.TaskIDs[0])
		if err != nil {
			return nil, err
		}
		resolvedUsers, sourceRefID, err = s.store.ResolveAssigneeUserIDs(ctx, orgID, firstTask.ProjectID, *in.Assign)
		if err != nil {
			return nil, err
		}
		if err := s.authorizeAssignees(ctx, orgID, actorID, resolvedUsers, sourceRefID, includeLate); err != nil {
			return nil, err
		}
	}

	count, err := s.store.BulkUpdateTasks(ctx, orgID, actorID, in.TaskIDs, in, resolvedUsers, sourceRefID, assignMode, includeLate, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.bulk_updated", "task", in.TaskIDs[0], nil, map[string]any{"count": count})
	return &BulkUpdateResult{UpdatedCount: count, TaskIDs: in.TaskIDs}, nil
}

// --- Checklists & History ---

func (s *Service) ListChecklists(ctx context.Context, orgID, viewerID, taskID string) ([]ChecklistItem, error) {
	if _, err := s.GetTask(ctx, orgID, viewerID, taskID); err != nil {
		return nil, err
	}
	return s.store.ListChecklists(ctx, orgID, taskID)
}

func (s *Service) CreateChecklist(ctx context.Context, orgID, actorID, taskID string, in CreateChecklistInput, meta RequestMeta) (*ChecklistItem, error) {
	if _, err := s.GetTask(ctx, orgID, actorID, taskID); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if len(in.Title) == 0 || len(in.Title) > 200 {
		return nil, NewValidationError("Checklist item title must be between 1 and 200 characters.")
	}
	item, err := s.store.CreateChecklist(ctx, orgID, actorID, taskID, in)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.checklist_added", "task_checklist", item.ID, nil, item)
	return item, nil
}

func (s *Service) UpdateChecklist(ctx context.Context, orgID, actorID, taskID, itemID string, in UpdateChecklistInput, meta RequestMeta) (*ChecklistItem, error) {
	if _, err := s.GetTask(ctx, orgID, actorID, taskID); err != nil {
		return nil, err
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || len(t) > 200 {
			return nil, NewValidationError("Checklist item title must be between 1 and 200 characters.")
		}
		in.Title = &t
	}
	item, err := s.store.UpdateChecklist(ctx, orgID, actorID, taskID, itemID, in, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.checklist_updated", "task_checklist", itemID, nil, item)
	return item, nil
}

func (s *Service) DeleteChecklist(ctx context.Context, orgID, actorID, taskID, itemID string, meta RequestMeta) error {
	if _, err := s.GetTask(ctx, orgID, actorID, taskID); err != nil {
		return err
	}
	if err := s.store.DeleteChecklist(ctx, orgID, actorID, taskID, itemID); err != nil {
		return err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "tasks.checklist_deleted", "task_checklist", itemID, nil, nil)
	return nil
}

func (s *Service) ListHistory(ctx context.Context, orgID, viewerID, taskID string, lp helpers.ListParams) (helpers.PagedResult[TaskHistoryEntry], error) {
	if _, err := s.GetTask(ctx, orgID, viewerID, taskID); err != nil {
		return helpers.PagedResult[TaskHistoryEntry]{}, err
	}
	items, total, err := s.store.ListHistory(ctx, orgID, taskID, lp)
	if err != nil {
		return helpers.PagedResult[TaskHistoryEntry]{}, err
	}
	return helpers.PagedResult[TaskHistoryEntry]{Items: items, Total: total, Page: lp.Page, PageSize: lp.PageSize}, nil
}

// --- Pure Business Calculation Rules (SRS Section 9, BR-04, BR-11) ---

// ComputeOverallTaskStatus derives task status from active assignees according to the project completion rule (BR-04, FR-TSK-06).
func ComputeOverallTaskStatus(completionRule string, assignees []TaskAssignee) string {
	if completionRule == "MANUAL" {
		return ""
	}
	var active []TaskAssignee
	for _, a := range assignees {
		if a.WithdrawnAt == nil {
			active = append(active, a)
		}
	}
	if len(active) == 0 {
		return ""
	}

	allDone := true
	anyDone := false
	anyBlocked := false
	anyInProgress := false
	for _, a := range active {
		switch a.Status {
		case "DONE":
			anyDone = true
		case "BLOCKED":
			allDone = false
			anyBlocked = true
		case "IN_PROGRESS":
			allDone = false
			anyInProgress = true
		default:
			allDone = false
		}
	}

	if completionRule == "ANY_DONE" && anyDone {
		return "DONE"
	}
	if completionRule == "ALL_DONE" && allDone {
		return "DONE"
	}
	if anyBlocked {
		return "BLOCKED"
	}
	if anyInProgress || anyDone {
		return "IN_PROGRESS"
	}
	return "TODO"
}

// ComputeAssigneeProgressMean returns the arithmetic mean of active assignees' progress (SRS 9).
func ComputeAssigneeProgressMean(assignees []TaskAssignee) float64 {
	sum := 0
	count := 0
	for _, a := range assignees {
		if a.WithdrawnAt != nil {
			continue
		}
		sum += a.Progress
		count++
	}
	if count == 0 {
		return 0
	}
	return math.Round((float64(sum)/float64(count))*100) / 100
}

// ComputeSubtaskWeightedProgress returns the weighted mean of subtask progress weighted by estimateHours when present (SRS 9, FR-TSK-08).
func ComputeSubtaskWeightedProgress(subtasks []Task) float64 {
	if len(subtasks) == 0 {
		return 0
	}
	totalWeight := 0.0
	weightedSum := 0.0
	for _, st := range subtasks {
		w := 1.0
		if st.EstimateHours != nil && *st.EstimateHours > 0 {
			w = *st.EstimateHours
		}
		totalWeight += w
		weightedSum += st.Progress * w
	}
	if totalWeight == 0 {
		return 0
	}
	return math.Round((weightedSum/totalWeight)*100) / 100
}

// IsTaskOverdue compares canonical deadlines as instants and falls back to legacy dates.
func IsTaskOverdue(status string, dueAt *time.Time, dueDate *string, now time.Time, loc *time.Location) bool {
	if status == "DONE" {
		return false
	}
	if dueAt != nil {
		return dueAt.Before(now)
	}
	if dueDate == nil || *dueDate == "" {
		return false
	}
	if loc == nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	todayStr := now.In(loc).Format("2006-01-02")
	return *dueDate < todayStr
}

func (s *Service) viewerCapabilities(ctx context.Context, orgID, userID string) (canReadAll bool, isGuest bool, err error) {
	if s.rbac == nil {
		return false, false, nil
	}
	canReadAll, err = s.rbac.IsOrganizationOwnerOrAdmin(ctx, orgID, userID)
	if err != nil {
		return false, false, err
	}
	canReadUsers, err := s.rbac.Can(ctx, userID, "read", "users", rbac.Scope{OrgID: orgID, Type: rbac.ScopeTeam})
	if err != nil {
		return false, false, err
	}
	return canReadAll, !canReadUsers, nil
}

func (s *Service) authorizeAssignees(ctx context.Context, orgID, actorID string, userIDs []string, sourceRefID *string, includeLate bool) error {
	isOrgAdmin := false
	var err error
	if s.rbac != nil {
		isOrgAdmin, err = s.rbac.IsOrganizationOwnerOrAdmin(ctx, orgID, actorID)
		if err != nil {
			return err
		}
	}
	if len(userIDs) == 0 {
		if isOrgAdmin {
			return nil
		}
		return ErrForbidden
	}
	canAssign, err := s.store.CanAssignUsers(ctx, orgID, actorID, userIDs)
	if err != nil {
		return err
	}
	if !canAssign {
		return ErrForbidden
	}
	if !isOrgAdmin && includeLate && sourceRefID != nil {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ensureCanAccessTaskProject(ctx context.Context, orgID, userID, projectID string) error {
	canReadAll, isGuest, err := s.viewerCapabilities(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if canReadAll {
		return nil
	}
	proj, err := s.store.GetProjectRef(ctx, orgID, projectID)
	if err != nil {
		return err
	}
	ok, err := s.store.CanAccessProject(ctx, orgID, userID, proj, isGuest)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (s *Service) markOverdue(items []Task) {
	now := s.nowFn()
	for i := range items {
		items[i].IsOverdue = IsTaskOverdue(items[i].Status, items[i].DueAt, items[i].DueDate, now, s.loc)
	}
}

func (s *Service) recordAudit(ctx context.Context, orgID, actorID string, meta RequestMeta, action, entity, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	channel := meta.Channel
	if channel == "" {
		channel = "web"
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID:     &orgID,
		UserID:    &actorID,
		Channel:   channel,
		Action:    action,
		Entity:    entity,
		EntityID:  &entityID,
		Before:    before,
		After:     after,
		IP:        meta.IP,
		RequestID: meta.RequestID,
	})
}

func coalesceTaskTime(primary, fallback *time.Time) *time.Time {
	if primary != nil {
		return primary
	}
	return fallback
}

func resolveTaskTimestamps(startAt, dueAt *time.Time, startDate, dueDate *string) (*time.Time, *time.Time, *string, *string, error) {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	if startAt == nil && startDate != nil && strings.TrimSpace(*startDate) != "" {
		t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(*startDate), loc)
		if err != nil {
			return nil, nil, nil, nil, NewValidationError("startDate must be YYYY-MM-DD.")
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, loc).UTC()
		startAt = &t
	}
	if dueAt == nil && dueDate != nil && strings.TrimSpace(*dueDate) != "" {
		t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(*dueDate), loc)
		if err != nil {
			return nil, nil, nil, nil, NewValidationError("dueDate must be YYYY-MM-DD.")
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), 17, 0, 0, 0, loc).UTC()
		dueAt = &t
	}
	if startAt != nil && dueAt != nil && !dueAt.After(*startAt) {
		return nil, nil, nil, nil, NewValidationError("dueAt must be after startAt.")
	}
	if startAt != nil {
		sd := startAt.In(loc).Format("2006-01-02")
		startDate = &sd
	}
	if dueAt != nil {
		dd := dueAt.In(loc).Format("2006-01-02")
		dueDate = &dd
	}
	return startAt, dueAt, startDate, dueDate, nil
}

func validateOptionalDateRange(startPtr, endPtr *string) error {
	var sd, ed time.Time
	var hasStart, hasEnd bool
	if startPtr != nil && strings.TrimSpace(*startPtr) != "" {
		p, err := time.Parse("2006-01-02", strings.TrimSpace(*startPtr))
		if err != nil {
			return NewValidationError("startDate must be YYYY-MM-DD.")
		}
		sd = p
		hasStart = true
	}
	if endPtr != nil && strings.TrimSpace(*endPtr) != "" {
		p, err := time.Parse("2006-01-02", strings.TrimSpace(*endPtr))
		if err != nil {
			return NewValidationError("dueDate must be YYYY-MM-DD.")
		}
		ed = p
		hasEnd = true
	}
	if hasStart && hasEnd && ed.Before(sd) {
		return NewValidationError("dueDate must be on or after startDate.")
	}
	return nil
}

func isValidPriority(p string) bool {
	return p == "CRITICAL" || p == "HIGH" || p == "MEDIUM" || p == "LOW"
}

func isValidTaskStatus(s string) bool {
	return s == "TODO" || s == "IN_PROGRESS" || s == "BLOCKED" || s == "DONE"
}

func isValidAssigneeStatus(s string) bool {
	return s == "NOT_STARTED" || s == "IN_PROGRESS" || s == "BLOCKED" || s == "DONE"
}
