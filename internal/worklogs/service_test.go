package worklogs

import (
	"context"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
)

type stubStore struct {
	settings  *OrgLogSettings
	created   *WorkLog
	beforeLog *WorkLog
	period    *WorkPeriod
	isIntern  bool
	canReview bool
	deleted   bool
}

func (s *stubStore) GetOrgLogSettings(_ context.Context, _ string) (*OrgLogSettings, error) {
	if s.settings != nil {
		return s.settings, nil
	}
	return &OrgLogSettings{
		Timezone:       "Africa/Addis_Ababa",
		WorkDays:       []int{1, 2, 3, 4, 5},
		Holidays:       map[string]bool{},
		EditWindowDays: 7,
		BackfillDays:   7,
	}, nil
}
func (s *stubStore) IsActiveAssignee(_ context.Context, _, _, _ string) (bool, error) {
	return true, nil
}
func (s *stubStore) IsDateFinalized(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}
func (s *stubStore) ListWorkLogs(_ context.Context, _, _, _, _, _, _, _ string, _ helpers.ListParams) ([]WorkLog, int, error) {
	return nil, 0, nil
}
func (s *stubStore) GetWorkLog(_ context.Context, _, _ string) (*WorkLog, error) {
	if s.beforeLog == nil {
		return nil, ErrNotFound
	}
	return s.beforeLog, nil
}
func (s *stubStore) IsInternOnly(_ context.Context, _, _ string) (bool, error) {
	return s.isIntern, nil
}
func (s *stubStore) CreateWorkLog(_ context.Context, orgID, userID string, in CreateWorkLogInput, approvalStatus string, now time.Time) (*WorkLog, error) {
	wl := WorkLog{
		ID: "wl-1", OrgID: orgID, TaskID: in.TaskID, UserID: userID,
		LogDate: in.LogDate, Activity: in.Activity, Hours: in.Hours, Status: in.Status,
		ApprovalStatus: approvalStatus,
		Version:        1, CreatedAt: now, UpdatedAt: now,
	}
	s.created = &wl
	return &wl, nil
}
func (s *stubStore) UpdateWorkLog(_ context.Context, _, _ string, _ UpdateWorkLogInput, isIntern bool, _ time.Time) (*WorkLog, error) {
	if isIntern && s.beforeLog != nil && s.beforeLog.ApprovalStatus == ApprovalApproved {
		return nil, ErrWorkLogLocked
	}
	return s.beforeLog, nil
}
func (s *stubStore) DeleteWorkLog(_ context.Context, _, _ string, expectedVersion int, isIntern bool) error {
	if s.beforeLog == nil {
		return ErrNotFound
	}
	if expectedVersion != s.beforeLog.Version {
		return ErrVersionConflict
	}
	if isIntern && s.beforeLog.ApprovalStatus == ApprovalApproved {
		return ErrWorkLogLocked
	}
	s.deleted = true
	return nil
}
func (s *stubStore) GetReviewerScope(_ context.Context, _, _ string) (bool, []string, []string, error) {
	return s.canReview, nil, nil, nil
}
func (s *stubStore) CanReviewUser(_ context.Context, _, _, _ string) (bool, error) {
	return s.canReview, nil
}
func (s *stubStore) ListReviewQueue(_ context.Context, _, _, _, _, _, _, _, _ string, _ helpers.ListParams) ([]WorkLog, int, error) {
	return []WorkLog{}, 0, nil
}
func (s *stubStore) ReviewWorkLog(_ context.Context, _, reviewerID, id, approvalStatus, note string, _ int, now time.Time) (*WorkLog, error) {
	if s.beforeLog == nil {
		return nil, ErrNotFound
	}
	cp := *s.beforeLog
	cp.ApprovalStatus = approvalStatus
	cp.ReviewedBy = &reviewerID
	cp.ReviewedAt = &now
	cp.ReviewNote = note
	cp.Version++
	s.beforeLog = &cp
	return &cp, nil
}
func (s *stubStore) AlertTeamLeadOnBlocked(_ context.Context, _, _, _ string) error { return nil }
func (s *stubStore) GetMissingLogInputs(_ context.Context, _, _, _, _ string) ([]MissingTaskRef, map[string]bool, error) {
	return nil, map[string]bool{}, nil
}
func (s *stubStore) ListTimeEntries(_ context.Context, _, _, _, _, _ string, _ helpers.ListParams) ([]TimeEntry, int, error) {
	return nil, 0, nil
}
func (s *stubStore) GetTimeEntry(_ context.Context, _, _ string) (*TimeEntry, error) {
	return nil, ErrNotFound
}
func (s *stubStore) CreateTimeEntry(_ context.Context, _, _ string, _ CreateTimeEntryInput, _ time.Time) (*TimeEntry, error) {
	return nil, nil
}
func (s *stubStore) UpdateTimeEntry(_ context.Context, _, _ string, _ UpdateTimeEntryInput, _ time.Time) (*TimeEntry, error) {
	return nil, nil
}
func (s *stubStore) ListWorkPeriods(_ context.Context, _ string, _ helpers.ListParams) ([]WorkPeriod, int, error) {
	return nil, 0, nil
}
func (s *stubStore) GetWorkPeriod(_ context.Context, _, _ string) (*WorkPeriod, error) {
	if s.period == nil {
		return nil, ErrNotFound
	}
	return s.period, nil
}
func (s *stubStore) CreateWorkPeriod(_ context.Context, _ string, _ CreateWorkPeriodInput, _ time.Time) (*WorkPeriod, error) {
	return nil, nil
}
func (s *stubStore) UpdateWorkPeriod(_ context.Context, _, _, _ string, _ UpdateWorkPeriodInput, _ time.Time) (*WorkPeriod, error) {
	return s.period, nil
}

type recordingAudit struct {
	entries []audit.Entry
}

func (r *recordingAudit) Record(_ context.Context, e audit.Entry) error {
	r.entries = append(r.entries, e)
	return nil
}

func TestQuarterHourAndLogDateValidationTableDriven(t *testing.T) {
	hoursCases := []struct {
		hours float64
		want  bool
	}{
		{0, true},
		{0.25, true},
		{1.5, true},
		{7.75, true},
		{24, true},
		{-0.25, false},
		{24.25, false},
		{1.10, false},
		{0.33, false},
	}
	for _, tc := range hoursCases {
		if got := IsValidQuarterHour(tc.hours); got != tc.want {
			t.Fatalf("IsValidQuarterHour(%.2f) = %v, want %v", tc.hours, got, tc.want)
		}
	}

	eat := time.FixedZone("EAT", 3*3600)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, eat)
	dateCases := []struct {
		name    string
		date    string
		window  int
		wantErr bool
	}{
		{"today valid", "2026-12-08", 7, false},
		{"within 7-day backfill", "2026-12-01", 7, false},
		{"outside 7-day backfill", "2026-11-30", 7, true},
		{"future date rejected", "2026-12-09", 7, true},
		{"bad format", "08-12-2026", 7, true},
	}
	for _, tc := range dateCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateLogDate(tc.date, now, tc.window, eat)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateLogDate(%s) err=%v, wantErr=%v", tc.date, err, tc.wantErr)
			}
		})
	}
}

func TestComputeMissingWorkDaysTableDriven(t *testing.T) {
	// 2026-12-04 (Fri), 2026-12-05 (Sat), 2026-12-06 (Sun), 2026-12-07 (Mon - holiday), 2026-12-08 (Tue)
	workDays := []int{1, 2, 3, 4, 5}
	holidays := map[string]bool{"2026-12-07": true}
	assigned := []MissingTaskRef{{TaskID: "t1", TaskKey: "WMP-1", TaskTitle: "Task 1", CreatedOn: "2026-12-04"}}
	logged := map[string]bool{"2026-12-04": true}

	missing := ComputeMissingWorkDays("2026-12-04", "2026-12-08", workDays, holidays, assigned, logged)
	if len(missing) != 1 || missing[0].Date != "2026-12-08" {
		t.Fatalf("expected only 2026-12-08 missing (Fri logged, Sat/Sun weekend, Mon holiday), got %+v", missing)
	}
}

func TestWorkLogsServiceValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	taskID := "00000000-0000-0000-0000-000000000003"
	periodID := "00000000-0000-0000-0000-000000000004"

	eat := time.FixedZone("EAT", 3*3600)
	aud := &recordingAudit{}
	st := &stubStore{
		period: &WorkPeriod{ID: periodID, OrgID: orgID, Status: PeriodFinalized, Version: 2},
	}
	svc := NewService(st, nil, aud)
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, eat) })

	// Activity < 20 chars -> 422
	if _, err := svc.CreateWorkLog(ctx, orgID, userID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Too short", Hours: 2, Status: "IN_PROGRESS",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for short activity")
	}

	// Non-0.25h increment -> 422
	if _, err := svc.CreateWorkLog(ctx, orgID, userID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Worked on detailed integration tests", Hours: 1.1, Status: "IN_PROGRESS",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for invalid quarter-hour increment")
	}

	// Valid work log creates audit entry
	if _, err := svc.CreateWorkLog(ctx, orgID, userID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Implemented unit tests and validation checks", Hours: 2.5, Status: "IN_PROGRESS",
	}, RequestMeta{Channel: "web"}); err != nil {
		t.Fatalf("CreateWorkLog failed: %v", err)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != "worklogs.created" {
		t.Fatalf("expected worklogs.created audit entry, got %+v", aud.entries)
	}

	// Reopening finalized period requires reason -> 422
	if _, err := svc.UpdateWorkPeriod(ctx, orgID, userID, periodID, UpdateWorkPeriodInput{
		Status: PeriodOpen, Version: 2,
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 when reopening finalized period without reason")
	}
}

type nonAssigneeStore struct {
	stubStore
	notAssigned bool
	finalized   bool
}

func (n *nonAssigneeStore) IsActiveAssignee(_ context.Context, _, _, _ string) (bool, error) {
	return !n.notAssigned, nil
}
func (n *nonAssigneeStore) IsDateFinalized(_ context.Context, _, _ string) (bool, error) {
	return n.finalized, nil
}
func (n *nonAssigneeStore) CreateWorkLog(ctx context.Context, orgID, userID string, in CreateWorkLogInput, approvalStatus string, now time.Time) (*WorkLog, error) {
	if n.notAssigned {
		return nil, ErrNotAssigned
	}
	if n.finalized {
		return nil, ErrPeriodFinalized
	}
	return n.stubStore.CreateWorkLog(ctx, orgID, userID, in, approvalStatus, now)
}

func TestWorkLogsBR05BR06EdgeCasesTableDriven(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	otherID := "00000000-0000-0000-0000-000000000099"
	taskID := "00000000-0000-0000-0000-000000000003"
	eat := time.FixedZone("EAT", 3*3600)

	st := &nonAssigneeStore{notAssigned: true}
	svc := NewService(st, nil, &recordingAudit{})
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, eat) })

	// BR-05 / AT-04: Non-assignee rejected with 422 NOT_ASSIGNED before SQL
	if _, err := svc.CreateWorkLog(ctx, orgID, userID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Attempting log without assignment to task", Hours: 1.0, Status: "IN_PROGRESS",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 NOT_ASSIGNED")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 || ae.Code != "NOT_ASSIGNED" {
		t.Fatalf("expected 422 NOT_ASSIGNED, got %v", err)
	}

	// AT-11: Finalized period blocks new work logs
	st.notAssigned = false
	st.finalized = true
	if _, err := svc.CreateWorkLog(ctx, orgID, userID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Attempting log inside finalized period window", Hours: 1.0, Status: "IN_PROGRESS",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422/409 for finalized period")
	}

	// Cross-user update without department permission -> 403
	st.finalized = false
	st.beforeLog = &WorkLog{ID: "wl-1", OrgID: orgID, TaskID: taskID, UserID: otherID, LogDate: "2026-12-08", Version: 1}
	act := "Editing peer work log without permission"
	if _, err := svc.UpdateWorkLog(ctx, orgID, userID, "wl-1", UpdateWorkLogInput{Activity: &act, Version: 1}, RequestMeta{}); err == nil {
		t.Fatal("expected 403 updating another user's work log")
	}

	// Missing logs rejects > 90 day query range -> 422
	if _, err := svc.ListMyMissingLogs(ctx, orgID, userID, "2026-01-01", "2026-12-08"); err == nil {
		t.Fatal("expected 422 for > 90 day missing-log range")
	}

	// CreateWorkPeriod validates endDate >= startDate -> 422
	if _, err := svc.CreateWorkPeriod(ctx, orgID, userID, CreateWorkPeriodInput{
		Name: "Week 1", StartDate: "2026-12-10", EndDate: "2026-12-01",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 when endDate < startDate")
	}
}

type fakeNotify struct {
	reviewed []string
}

func (f *fakeNotify) NotifyBlockedWorkLog(_ context.Context, _, _, _ string) error { return nil }
func (f *fakeNotify) NotifyWorkLogReviewed(_ context.Context, _, recipientID, workLogID, decision, note string) error {
	f.reviewed = append(f.reviewed, recipientID+":"+workLogID+":"+decision+":"+note)
	return nil
}

func TestInternApprovalRulesUnitTableDriven(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	internID := "00000000-0000-0000-0000-000000000002"
	leadID := "00000000-0000-0000-0000-000000000003"
	taskID := "00000000-0000-0000-0000-000000000004"
	eat := time.FixedZone("EAT", 3*3600)

	aud := &recordingAudit{}
	notif := &fakeNotify{}
	st := &stubStore{isIntern: true, canReview: true}
	svc := NewService(st, nil, aud)
	svc.SetNotifyHook(notif)
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, eat) })

	// 1. Intern creates -> PENDING_REVIEW
	wl, err := svc.CreateWorkLog(ctx, orgID, internID, CreateWorkLogInput{
		TaskID: taskID, LogDate: "2026-12-08", Activity: "Completed unit test setup for approval queue", Hours: 2, Status: "IN_PROGRESS",
	}, RequestMeta{})
	if err != nil || wl.ApprovalStatus != ApprovalPending {
		t.Fatalf("expected PENDING_REVIEW for intern, got %+v err=%v", wl, err)
	}

	// 2. Self-review forbidden -> 403
	st.beforeLog = wl
	if _, err := svc.ApproveWorkLog(ctx, orgID, internID, wl.ID, ApproveWorkLogInput{}, RequestMeta{}); err != ErrForbidden {
		t.Fatalf("expected 403 on self-review, got %v", err)
	}

	// 3. Reject requires written note -> 422
	if _, err := svc.RejectWorkLog(ctx, orgID, leadID, wl.ID, RejectWorkLogInput{Note: "   "}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 when reject note is blank")
	}

	// 4. Reject succeeds, notifies intern
	rej, err := svc.RejectWorkLog(ctx, orgID, leadID, wl.ID, RejectWorkLogInput{Note: "Add PR link"}, RequestMeta{})
	if err != nil || rej.ApprovalStatus != ApprovalRejected || rej.ReviewNote != "Add PR link" {
		t.Fatalf("unexpected reject result: %+v err=%v", rej, err)
	}

	// 5. Approve succeeds, notifies intern, and locks log against intern edit/delete
	app, err := svc.ApproveWorkLog(ctx, orgID, leadID, wl.ID, ApproveWorkLogInput{Note: "Looks good"}, RequestMeta{})
	if err != nil || app.ApprovalStatus != ApprovalApproved {
		t.Fatalf("unexpected approve result: %+v err=%v", app, err)
	}
	if len(notif.reviewed) != 2 {
		t.Fatalf("expected 2 review notifications, got %+v", notif.reviewed)
	}
	act := "Attempting edit after approval lock"
	if _, err := svc.UpdateWorkLog(ctx, orgID, internID, wl.ID, UpdateWorkLogInput{Activity: &act, Version: app.Version}, RequestMeta{}); err != ErrWorkLogLocked {
		t.Fatalf("expected ErrWorkLogLocked on edit, got %v", err)
	}
	if err := svc.DeleteWorkLog(ctx, orgID, internID, wl.ID, app.Version, RequestMeta{}); err != ErrWorkLogLocked {
		t.Fatalf("expected ErrWorkLogLocked on delete, got %v", err)
	}
}
