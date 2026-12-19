package tasks

import (
	"context"
	"testing"
	"time"

	"wmp/internal/helpers"
)

type stubStore struct {
	projRef         *ProjectRef
	task            *Task
	updateErr       error
	updateInput     *UpdateTaskInput
	canAccess       bool
	myTasksToday    string
	myTasksWeekEnd  string
	myTasksViewSeen string
}

func (s *stubStore) GetProjectRef(_ context.Context, _, _ string) (*ProjectRef, error) {
	if s.projRef == nil {
		return nil, ErrNotFound
	}
	return s.projRef, nil
}
func (s *stubStore) MilestoneExistsInProject(_ context.Context, _, _, _ string) (bool, error) {
	return true, nil
}
func (s *stubStore) CanAccessProject(_ context.Context, _, _ string, _ *ProjectRef, _ bool) (bool, error) {
	return s.canAccess, nil
}
func (s *stubStore) GetProjectMemberRole(_ context.Context, _, _, _ string) (string, error) {
	return "PROJECT_LEAD", nil
}
func (s *stubStore) ResolveAssigneeUserIDs(_ context.Context, _, _ string, _ AssignTaskInput) ([]string, *string, error) {
	return nil, nil, nil
}
func (s *stubStore) CanAssignUsers(context.Context, string, string, []string) (bool, error) {
	return true, nil
}
func (s *stubStore) ListTasks(_ context.Context, _, _ string, _, _ bool, _, _, _ string, _ helpers.ListParams) ([]Task, int, error) {
	return []Task{}, 0, nil
}
func (s *stubStore) ListMyTasks(_ context.Context, _, _ string, _ bool, view, todayStr, weekEndStr string, _ helpers.ListParams) ([]Task, int, error) {
	s.myTasksViewSeen = view
	s.myTasksToday = todayStr
	s.myTasksWeekEnd = weekEndStr
	return []Task{}, 0, nil
}
func (s *stubStore) GetTask(_ context.Context, _, _ string) (*Task, error) {
	if s.task == nil {
		return nil, ErrNotFound
	}
	return s.task, nil
}
func (s *stubStore) CreateTask(_ context.Context, orgID, actorID string, in CreateTaskInput, _ []string, _ *string, assignMode string, includeLate bool, now time.Time) (*Task, error) {
	return &Task{
		ID:                 "00000000-0000-0000-0000-000000000101",
		OrgID:              orgID,
		ProjectID:          in.ProjectID,
		ProjectKey:         "WMP",
		Seq:                1,
		Key:                "WMP-1",
		Title:              in.Title,
		Priority:           in.Priority,
		Status:             in.Status,
		DueDate:            in.DueDate,
		AssignMode:         assignMode,
		IncludeLateJoiners: includeLate,
		CreatedBy:          actorID,
		Version:            1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}, nil
}
func (s *stubStore) UpdateTask(_ context.Context, _, _, _ string, in UpdateTaskInput, _ time.Time) (*Task, error) {
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	s.updateInput = &in
	return s.task, nil
}
func (s *stubStore) ArchiveTask(_ context.Context, _, _, _ string, _ time.Time) error { return nil }
func (s *stubStore) ReplaceTaskAssignees(_ context.Context, _, _, _, _ string, _ *string, _ bool, _ []string, _ string, _ time.Time) ([]TaskAssignee, error) {
	return nil, nil
}
func (s *stubStore) UpdateAssigneeStatus(_ context.Context, _, _, _, _ string, _ UpdateAssigneeStatusInput, _ string, _ time.Time) (*Task, error) {
	return s.task, nil
}
func (s *stubStore) WithdrawOrRemoveAssignee(_ context.Context, _, _, _, _, _ string, _ time.Time) error {
	return nil
}
func (s *stubStore) SyncLateJoiner(_ context.Context, _, _, _, _, _ string, _ time.Time) (int, error) {
	return 0, nil
}
func (s *stubStore) BulkUpdateTasks(_ context.Context, _, _ string, _ []string, _ BulkUpdateTasksInput, _ []string, _ *string, _ string, _ bool, _ time.Time) (int, error) {
	return 0, nil
}
func (s *stubStore) ListChecklists(_ context.Context, _, _ string) ([]ChecklistItem, error) {
	return nil, nil
}
func (s *stubStore) CreateChecklist(_ context.Context, _, _, _ string, _ CreateChecklistInput) (*ChecklistItem, error) {
	return nil, nil
}
func (s *stubStore) UpdateChecklist(_ context.Context, _, _, _, _ string, _ UpdateChecklistInput, _ time.Time) (*ChecklistItem, error) {
	return nil, nil
}
func (s *stubStore) DeleteChecklist(_ context.Context, _, _, _, _ string) error { return nil }
func (s *stubStore) ListHistory(_ context.Context, _, _ string, _ helpers.ListParams) ([]TaskHistoryEntry, int, error) {
	return nil, 0, nil
}

func TestComputeOverallTaskStatusTableDriven(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name      string
		rule      string
		assignees []TaskAssignee
		want      string
	}{
		{
			name: "manual rule returns empty",
			rule: "MANUAL",
			assignees: []TaskAssignee{
				{Status: "DONE"},
			},
			want: "",
		},
		{
			name: "ALL_DONE waits for everyone active",
			rule: "ALL_DONE",
			assignees: []TaskAssignee{
				{Status: "DONE"},
				{Status: "IN_PROGRESS"},
			},
			want: "IN_PROGRESS",
		},
		{
			name: "ALL_DONE ignores withdrawn assignee",
			rule: "ALL_DONE",
			assignees: []TaskAssignee{
				{Status: "DONE"},
				{Status: "NOT_STARTED", WithdrawnAt: &now},
			},
			want: "DONE",
		},
		{
			name: "ANY_DONE completes on first DONE",
			rule: "ANY_DONE",
			assignees: []TaskAssignee{
				{Status: "DONE"},
				{Status: "NOT_STARTED"},
			},
			want: "DONE",
		},
		{
			name: "BLOCKED dominates IN_PROGRESS when not ANY_DONE",
			rule: "ALL_DONE",
			assignees: []TaskAssignee{
				{Status: "DONE"},
				{Status: "BLOCKED"},
			},
			want: "BLOCKED",
		},
		{
			name: "all NOT_STARTED maps to TODO",
			rule: "ALL_DONE",
			assignees: []TaskAssignee{
				{Status: "NOT_STARTED"},
				{Status: "NOT_STARTED"},
			},
			want: "TODO",
		},
		{
			name:      "no active assignees returns empty",
			rule:      "ALL_DONE",
			assignees: []TaskAssignee{{Status: "DONE", WithdrawnAt: &now}},
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeOverallTaskStatus(tc.rule, tc.assignees); got != tc.want {
				t.Fatalf("ComputeOverallTaskStatus(%s) = %q, want %q", tc.rule, got, tc.want)
			}
		})
	}
}

func TestComputeAssigneeProgressMeanTableDriven(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name      string
		assignees []TaskAssignee
		want      float64
	}{
		{"empty", nil, 0},
		{
			"excludes withdrawn",
			[]TaskAssignee{
				{Progress: 100},
				{Progress: 50},
				{Progress: 0, WithdrawnAt: &now},
			},
			75,
		},
		{
			"rounds to 2 decimals",
			[]TaskAssignee{
				{Progress: 100},
				{Progress: 0},
				{Progress: 0},
			},
			33.33,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeAssigneeProgressMean(tc.assignees); got != tc.want {
				t.Fatalf("got %.2f, want %.2f", got, tc.want)
			}
		})
	}
}

func TestComputeSubtaskWeightedProgressTableDriven(t *testing.T) {
	h2, h6 := 2.0, 6.0
	cases := []struct {
		name     string
		subtasks []Task
		want     float64
	}{
		{"empty", nil, 0},
		{
			"unweighted average when no estimateHours",
			[]Task{{Progress: 100}, {Progress: 50}},
			75,
		},
		{
			"weighted by estimateHours",
			[]Task{
				{Progress: 100, EstimateHours: &h2},
				{Progress: 20, EstimateHours: &h6},
			},
			40,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeSubtaskWeightedProgress(tc.subtasks); got != tc.want {
				t.Fatalf("got %.2f, want %.2f", got, tc.want)
			}
		})
	}
}

func TestIsTaskOverdueAddisAbabaTimezone(t *testing.T) {
	loc := time.FixedZone("EAT", 3*3600)
	due := "2026-12-07"

	// 2026-12-07 20:59 UTC == 2026-12-07 23:59 EAT -> still due today, not overdue.
	beforeMidnight := time.Date(2026, 12, 7, 20, 59, 0, 0, time.UTC)
	if IsTaskOverdue("IN_PROGRESS", nil, &due, beforeMidnight, loc) {
		t.Fatal("expected task not overdue at 23:59 EAT")
	}

	// 2026-12-07 21:01 UTC == 2026-12-08 00:01 EAT -> strictly past due date -> overdue.
	afterMidnight := time.Date(2026, 12, 7, 21, 1, 0, 0, time.UTC)
	if !IsTaskOverdue("IN_PROGRESS", nil, &due, afterMidnight, loc) {
		t.Fatal("expected task overdue at 00:01 EAT next day")
	}

	// DONE tasks are never overdue (BR-11).
	if IsTaskOverdue("DONE", nil, &due, afterMidnight, loc) {
		t.Fatal("expected DONE task never overdue")
	}

	deadline := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	beforeDeadline := deadline.Add(-time.Nanosecond)
	if IsTaskOverdue("IN_PROGRESS", &deadline, &due, beforeDeadline, loc) {
		t.Fatal("expected task not overdue immediately before timestamp deadline")
	}
	if IsTaskOverdue("IN_PROGRESS", &deadline, &due, deadline, loc) {
		t.Fatal("expected task not overdue at exact deadline")
	}
	if !IsTaskOverdue("IN_PROGRESS", &deadline, &due, deadline.Add(time.Nanosecond), loc) {
		t.Fatal("expected task overdue immediately after timestamp deadline")
	}
}

func TestTaskServiceValidationAndOptimisticConcurrency(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	projID := "00000000-0000-0000-0000-000000000003"
	taskID := "00000000-0000-0000-0000-000000000004"

	st := &stubStore{
		projRef:   &ProjectRef{ID: projID, Key: "WMP", CompletionRule: "ALL_DONE", Visibility: "COMPANY"},
		canAccess: true,
		task: &Task{
			ID:        taskID,
			OrgID:     orgID,
			ProjectID: projID,
			Status:    "TODO",
			Version:   2,
		},
	}
	svc := NewService(st, nil, nil)
	svc.SetClock(func() time.Time {
		return time.Date(2026, 12, 7, 21, 15, 0, 0, time.UTC) // 2026-12-08 00:15 EAT
	})

	if _, err := svc.CreateTask(ctx, orgID, userID, CreateTaskInput{ProjectID: projID, Title: "A"}, RequestMeta{}); err == nil {
		t.Fatal("expected validation error for short title")
	}
	badStart, badDue := "2026-12-10", "2026-12-05"
	if _, err := svc.CreateTask(ctx, orgID, userID, CreateTaskInput{
		ProjectID: projID,
		Title:     "Valid Title",
		StartDate: &badStart,
		DueDate:   &badDue,
	}, RequestMeta{}); err == nil {
		t.Fatal("expected validation error when dueDate < startDate")
	}

	// Missing optimistic lock version -> 422
	if _, err := svc.UpdateTask(ctx, orgID, userID, taskID, UpdateTaskInput{Version: 0}, RequestMeta{}); err == nil {
		t.Fatal("expected validation error when version is 0")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 {
		t.Fatalf("expected 422 for missing version, got %v", err)
	}

	// Stale optimistic lock version -> 409
	st.updateErr = ErrVersionConflict
	if _, err := svc.UpdateTask(ctx, orgID, userID, taskID, UpdateTaskInput{Version: 1}, RequestMeta{}); err == nil {
		t.Fatal("expected version conflict error")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 409 {
		t.Fatalf("expected 409 conflict, got %v", err)
	}

	// My tasks computes today & week bounds in EAT (2026-12-08..2026-12-15)
	lp := helpers.ListParams{Page: 1, PageSize: 20, SortExpr: "due_date", SortDir: "ASC"}
	if _, err := svc.ListMyTasks(ctx, orgID, userID, "week", lp); err != nil {
		t.Fatalf("ListMyTasks failed: %v", err)
	}
	if st.myTasksToday != "2026-12-08" || st.myTasksWeekEnd != "2026-12-15" {
		t.Fatalf("unexpected EAT window: today=%s weekEnd=%s", st.myTasksToday, st.myTasksWeekEnd)
	}
	if _, err := svc.ListMyTasks(ctx, orgID, userID, "bogus", lp); err == nil {
		t.Fatal("expected 422 for invalid view")
	}
}

func TestUpdateTaskPreservesUnchangedTimestampDeadlines(t *testing.T) {
	ctx := context.Background()
	startAt := time.Date(2026, 12, 8, 6, 0, 0, 0, time.UTC)
	dueAt := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
	startDate, dueDate := "2026-12-08", "2026-12-10"
	st := &stubStore{
		projRef:   &ProjectRef{ID: "project-1", Key: "WMP", Visibility: "COMPANY"},
		canAccess: true,
		task: &Task{
			ID: "task-1", ProjectID: "project-1", Status: "TODO", Version: 1,
			StartAt: &startAt, DueAt: &dueAt, StartDate: &startDate, DueDate: &dueDate,
		},
	}
	svc := NewService(st, nil, nil)
	title := "Updated task title"
	if _, err := svc.UpdateTask(ctx, "org-1", "user-1", "task-1", UpdateTaskInput{Version: 1, Title: &title}, RequestMeta{}); err != nil {
		t.Fatalf("UpdateTask failed: %v", err)
	}
	if st.updateInput == nil || st.updateInput.StartAt == nil || !st.updateInput.StartAt.Equal(startAt) ||
		st.updateInput.DueAt == nil || !st.updateInput.DueAt.Equal(dueAt) {
		t.Fatalf("expected unchanged canonical timestamps to be preserved, got %+v", st.updateInput)
	}
}

func TestTasksAssignmentAndStatusEdgeCasesTableDriven(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	actorID := "00000000-0000-0000-0000-000000000002"
	projID := "00000000-0000-0000-0000-000000000003"
	taskID := "00000000-0000-0000-0000-000000000004"

	st := &stubStore{
		projRef:   &ProjectRef{ID: projID, Key: "WMP", CompletionRule: "ALL_DONE", Visibility: "COMPANY"},
		canAccess: true,
		task:      &Task{ID: taskID, OrgID: orgID, ProjectID: projID, Status: "TODO", Version: 1},
	}
	svc := NewService(st, nil, nil)

	// BR-03: AssignTask with empty selection -> 422
	if _, err := svc.AssignTask(ctx, orgID, actorID, taskID, AssignTaskInput{Mode: "SELECTED"}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 when ResolveAssigneeUserIDs returns empty")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 {
		t.Fatalf("expected 422 for empty assignee selection, got %v", err)
	}

	// BR-04: UpdateAssigneeProgress validates status and 0..100 progress
	badSt := "INVALID_STATUS"
	if _, err := svc.UpdateAssigneeProgress(ctx, orgID, actorID, taskID, actorID, UpdateAssigneeStatusInput{Status: &badSt}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for invalid assignee status")
	}
	badProg := 105
	if _, err := svc.UpdateAssigneeProgress(ctx, orgID, actorID, taskID, actorID, UpdateAssigneeStatusInput{Progress: &badProg}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for progress > 100")
	}

	// Private project denies non-member access (FR-RBAC-05 / AT-08)
	st.canAccess = false
	if _, err := svc.GetTask(ctx, orgID, actorID, taskID); err == nil {
		t.Fatal("expected 403 when project access denied")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 403 {
		t.Fatalf("expected 403 on inaccessible project, got %v", err)
	}

	// Invalid status / priority on CreateTask -> 422
	st.canAccess = true
	if _, err := svc.CreateTask(ctx, orgID, actorID, CreateTaskInput{
		ProjectID: projID, Title: "Valid Task", Priority: "EXTREME",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for invalid priority")
	}
	if _, err := svc.CreateTask(ctx, orgID, actorID, CreateTaskInput{
		ProjectID: projID, Title: "Valid Task", Status: "ARCHIVED",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for invalid status")
	}
}
