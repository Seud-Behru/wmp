package evaluations

import (
	"context"
	"errors"
	"testing"
	"time"

	"wmp/internal/rbac"
)

type fakeEvaluationStore struct {
	scores      []Score
	period      *PeriodState
	upsertCalls int
	upserted    map[string]Score
}

func (f *fakeEvaluationStore) ListScores(context.Context, string, string, string, string, string, string, string) ([]Score, error) {
	return f.scores, nil
}

func (f *fakeEvaluationStore) UpsertScore(_ context.Context, _, _, _, userID string, in CreateScoreInput, _ string, now time.Time) (*Score, *Score, error) {
	f.upsertCalls++
	if f.upserted == nil {
		f.upserted = map[string]Score{}
	}
	key := in.ModelID + in.TaskID + userID + in.ScoreDate
	before, exists := f.upserted[key]
	var beforePtr *Score
	if exists {
		beforePtr = &before
	}
	saved := Score{ID: "saved-score-id", ModelID: in.ModelID, TaskID: in.TaskID, UserID: userID, ScoreDate: in.ScoreDate, Score: in.Score, Remark: in.Remark, CreatedAt: now, UpdatedAt: now}
	if exists {
		saved.CreatedAt = before.CreatedAt
	}
	f.upserted[key] = saved
	return beforePtr, &saved, nil
}

func (f *fakeEvaluationStore) GetPeriod(_ context.Context, _ string, now time.Time) (*PeriodState, error) {
	if f.period == nil {
		return &PeriodState{Status: "OPEN", UpdatedAt: now}, nil
	}
	return f.period, nil
}

func (f *fakeEvaluationStore) UpdatePeriod(context.Context, string, string, UpdatePeriodInput, time.Time) (*PeriodState, *PeriodState, error) {
	return nil, nil, nil
}

func (f *fakeEvaluationStore) ListModels(context.Context, string) ([]ScoringModel, error) {
	return nil, nil
}

func (f *fakeEvaluationStore) UpdateModel(context.Context, string, string, UpdateModelInput) (*ScoringModel, *ScoringModel, error) {
	return nil, nil, nil
}

func (f *fakeEvaluationStore) ListReportScores(context.Context, string, string, string, string, string) ([]ReportScore, error) {
	return nil, nil
}

type fakeRBACStore struct {
	grants map[string][]rbac.GrantRow
}

func (f *fakeRBACStore) ListUserGrants(_ context.Context, orgID, userID string) ([]rbac.GrantRow, error) {
	return f.grants[orgID+":"+userID], nil
}
func (*fakeRBACStore) ListUserRoleAssignments(context.Context, string, string) ([]rbac.UserRoleAssignment, error) {
	return nil, nil
}
func (*fakeRBACStore) ListRoles(context.Context, string) ([]rbac.Role, error) { return nil, nil }
func (*fakeRBACStore) GetRoleByID(context.Context, string, string) (*rbac.Role, error) {
	return nil, rbac.ErrNotFound
}
func (*fakeRBACStore) GetRoleByName(context.Context, string, string) (*rbac.Role, error) {
	return nil, rbac.ErrNotFound
}
func (*fakeRBACStore) CreateRole(context.Context, string, rbac.CreateRoleInput) (*rbac.Role, error) {
	return nil, nil
}
func (*fakeRBACStore) UpdateRole(context.Context, string, string, rbac.UpdateRoleInput) (*rbac.Role, error) {
	return nil, nil
}
func (*fakeRBACStore) UserExistsInOrg(context.Context, string, string) (bool, error) {
	return false, nil
}
func (*fakeRBACStore) AssignUserRole(context.Context, string, string, string, string, *string) (*rbac.UserRoleAssignment, error) {
	return nil, nil
}
func (*fakeRBACStore) RemoveUserRole(context.Context, string, string, string) error { return nil }

func evaluationService(store *fakeEvaluationStore, grants map[string][]rbac.GrantRow) *Service {
	rbacSvc := rbac.NewService(&fakeRBACStore{grants: grants}, nil)
	svc := NewService(store, rbacSvc, nil)
	svc.SetClock(func() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) })
	return svc
}

func TestEmptyScoreCollectionAndUninitializedPeriod(t *testing.T) {
	store := &fakeEvaluationStore{}
	grant := rbac.GrantRow{Resource: "evaluations", Action: "read", ScopeType: rbac.ScopeOrganization, PermScope: rbac.ScopeDepartment}
	svc := evaluationService(store, map[string][]rbac.GrantRow{"org:viewer": {grant}})

	scores, err := svc.ListScores(context.Background(), "org", "viewer", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if scores.Items == nil || len(scores.Items) != 0 {
		t.Fatalf("expected initialized empty items, got %#v", scores.Items)
	}

	state, err := svc.GetPeriod(context.Background(), "org", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != "OPEN" || state.UpdatedAt.IsZero() {
		t.Fatalf("expected valid uninitialized OPEN period, got %#v", state)
	}
	models, err := svc.ListModels(context.Background(), "org", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if models.Items == nil || len(models.Items) != 0 {
		t.Fatalf("expected initialized empty model collection, got %#v", models.Items)
	}
}

func TestScoreUpsertValidationAndFinalizedPeriod(t *testing.T) {
	ctx := context.Background()
	createGrant := rbac.GrantRow{Resource: "evaluations", Action: "create", ScopeType: rbac.ScopeTeam, PermScope: rbac.ScopeTeam}
	store := &fakeEvaluationStore{}
	svc := evaluationService(store, map[string][]rbac.GrantRow{"org:evaluator": {createGrant}})
	in := CreateScoreInput{
		ModelID:   "00000000-0000-0000-0000-000000000001",
		TaskID:    "00000000-0000-0000-0000-000000000002",
		UserID:    "00000000-0000-0000-0000-000000000003",
		ScoreDate: "2026-12-20",
		Score:     8,
	}
	first, err := svc.UpsertScore(ctx, "org", "evaluator", in, RequestMeta{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.UpsertScore(ctx, "org", "evaluator", in, RequestMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID || store.upsertCalls != 2 {
		t.Fatalf("expected same logical score to be upserted, first=%#v second=%#v calls=%d", first, second, store.upsertCalls)
	}

	in.ModelID = "bad-id"
	if _, err := svc.UpsertScore(ctx, "org", "evaluator", in, RequestMeta{}); err == nil {
		t.Fatal("expected invalid model UUID to be rejected")
	}

	store.period = &PeriodState{Status: "FINALIZED"}
	in.ModelID = "00000000-0000-0000-0000-000000000001"
	_, err = svc.UpsertScore(ctx, "org", "evaluator", in, RequestMeta{})
	var appErr *AppError
	if !errors.As(err, &appErr) || appErr.Code != "PERIOD_CLOSED" {
		t.Fatalf("expected finalized-period restriction, got %v", err)
	}
	if store.upsertCalls != 2 {
		t.Fatalf("finalized period must not reach score storage, calls=%d", store.upsertCalls)
	}
}

func TestScopeAuthorizationAndTenantIsolation(t *testing.T) {
	store := &fakeEvaluationStore{}
	grant := rbac.GrantRow{Resource: "evaluations", Action: "read", ScopeType: rbac.ScopeOrganization, PermScope: rbac.ScopeDepartment}
	svc := evaluationService(store, map[string][]rbac.GrantRow{"org-a:viewer": {grant}})

	if _, err := svc.ListScores(context.Background(), "org-a", "viewer", "", "", "", ""); err != nil {
		t.Fatalf("expected authorized tenant read: %v", err)
	}
	_, err := svc.ListScores(context.Background(), "org-b", "viewer", "", "", "", "")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected cross-tenant authorization denial, got %v", err)
	}
	_, err = svc.ListScores(context.Background(), "org-a", "unprivileged", "", "", "", "")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected unauthorized read denial, got %v", err)
	}
}

func TestCapBehavior(t *testing.T) {
	model := ScoringModel{Min: 0, Max: 20, CapPerDay: 20, MaxPerPeriod: 100, CapPolicy: "CAP"}
	score, err := applyCaps(model, 12, 15, 75)
	if err != nil || score != 5 {
		t.Fatalf("CAP should clamp to remaining daily capacity, score=%v err=%v", score, err)
	}

	model.CapPolicy = "REJECT"
	if _, err := applyCaps(model, 12, 15, 75); err == nil {
		t.Fatal("REJECT should reject scores exceeding remaining capacity")
	}
}

func TestReportAggregationUsesPersistedScores(t *testing.T) {
	empty := aggregateReports(nil, "")
	if empty.CohortMembers == nil || empty.SkillAnalytics == nil || empty.GroupAverage != 0 {
		t.Fatalf("expected initialized empty report aggregates, got %#v", empty)
	}
	response := aggregateReports([]ReportScore{
		{UserID: "u1", FullName: "User One", ScoreDate: "2026-12-01", Score: 10, ModelID: "m1", Category: "Communication", Min: 0, Max: 20, CapPerDay: 8},
		{UserID: "u1", FullName: "User One", ScoreDate: "2026-12-02", Score: 15, ModelID: "m1", Category: "Communication", Min: 0, Max: 20, CapPerDay: 8, IsEstimated: true},
	}, "2026-12-03")
	if len(response.CohortMembers) != 1 || response.CohortMembers[0].DayRawScore != 25 || response.CohortMembers[0].DayCappedScore != 16 {
		t.Fatalf("unexpected report aggregation: %#v", response)
	}
	if response.CohortMembers[0].StrongestCategory != "Communication" || response.CohortMembers[0].Week1Score == nil || !*response.CohortMembers[0].Week1Estimated {
		t.Fatalf("expected derived category and estimated week score, got %#v", response.CohortMembers[0])
	}
}
