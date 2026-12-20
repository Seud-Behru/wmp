package penalties

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/helpers"
)

func f64(v float64) *float64 { return &v }

type stubStore struct {
	policies      []PenaltyPolicy
	adjustments   []ScoreAdjustment
	visibility    string
	accessRef     *AdjustmentAccessRef
	appliedCalled bool
	waivedCalled  bool
}

func (s *stubStore) EnsureDefaultPolicy(_ context.Context, _ string) error { return nil }
func (s *stubStore) ListPolicies(_ context.Context, _ string, _ helpers.ListParams) ([]PenaltyPolicy, int, error) {
	return s.policies, len(s.policies), nil
}
func (s *stubStore) ListPoliciesScoped(_ context.Context, _, _ string, _ helpers.ListParams) ([]PenaltyPolicy, int, error) {
	return s.policies, len(s.policies), nil
}
func (s *stubStore) ValidatePolicyTarget(_ context.Context, _, _, _ string) (bool, string, error) {
	return true, "", nil
}
func (s *stubStore) ValidatePolicyContext(_ context.Context, _, _, _, _, projectID, taskID string) (string, string, map[string]string, error) {
	return projectID, taskID, nil, nil
}
func (s *stubStore) CanDepartmentHeadManageTarget(_ context.Context, _, _, _, _ string) (bool, error) {
	return true, nil
}
func (s *stubStore) GetPolicy(_ context.Context, _, id string) (*PenaltyPolicy, error) {
	for i := range s.policies {
		if s.policies[i].ID == id {
			return &s.policies[i], nil
		}
	}
	return nil, ErrNotFound
}
func (s *stubStore) CreatePolicy(_ context.Context, orgID string, in CreatePolicyInput, now time.Time) (*PenaltyPolicy, error) {
	p := PenaltyPolicy{
		ID:            "00000000-0000-0000-0000-000000000901",
		OrgID:         orgID,
		Name:          in.Name,
		Mode:          in.Mode,
		Amount:        in.Amount,
		GraceHours:    in.GraceHours,
		MaxPenalty:    in.MaxPenalty,
		AppliesToType: in.AppliesToType,
		AppliesToID:   in.AppliesToID,
		TargetUserID:  in.TargetUserID,
		ProjectID:     in.ProjectID,
		TaskID:        in.TaskID,
		Active:        in.Active,
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return &p, nil
}
func (s *stubStore) UpdatePolicy(_ context.Context, _, _ string, _ UpdatePolicyInput, _ time.Time) (*PenaltyPolicy, error) {
	return &s.policies[0], nil
}
func (s *stubStore) ResolvePolicyForTask(_ context.Context, _, _, _, _ string, _ *string) (*PenaltyPolicy, error) {
	return nil, nil
}
func (s *stubStore) FindExemptionReason(_ context.Context, _, _, _, _ string, _ int, _ string, _ time.Time) (string, error) {
	return "", nil
}
func (s *stubStore) ListOrganizationIDs(_ context.Context) ([]string, error) { return nil, nil }
func (s *stubStore) ListEvaluationCandidates(_ context.Context, _, _ string) ([]EvaluationCandidate, error) {
	return nil, nil
}
func (s *stubStore) UpsertProposedAdjustment(_ context.Context, _, _, _ string, _, _ *string, _ int, _ float64, _ bool, _ *string, _ time.Time) (*ScoreAdjustment, *ScoreAdjustment, bool, error) {
	return nil, nil, false, nil
}
func (s *stubStore) ListPenalties(_ context.Context, _, _ string, _ bool, _, _, _ string, _ helpers.ListParams) ([]ScoreAdjustment, int, error) {
	return s.adjustments, len(s.adjustments), nil
}
func (s *stubStore) GetPenaltyForAccess(_ context.Context, _, _ string) (*AdjustmentAccessRef, error) {
	if s.accessRef == nil {
		return nil, ErrNotFound
	}
	return s.accessRef, nil
}
func (s *stubStore) ApplyPenalty(_ context.Context, _, _, _ string, _ time.Time) (*ScoreAdjustment, *ScoreAdjustment, error) {
	s.appliedCalled = true
	return &s.adjustments[0], &s.adjustments[0], nil
}
func (s *stubStore) WaivePenalty(_ context.Context, _, _, _, _ string, _ time.Time) (*ScoreAdjustment, *ScoreAdjustment, error) {
	s.waivedCalled = true
	return &s.adjustments[0], &s.adjustments[0], nil
}
func (s *stubStore) GetUserVisibilityLevel(_ context.Context, _, _ string) (string, error) {
	if s.visibility == "" {
		return VisibilityHidden, nil
	}
	return s.visibility, nil
}
func (s *stubStore) ListMyPenalties(_ context.Context, _, _ string, _ helpers.ListParams) ([]ScoreAdjustment, int, error) {
	return s.adjustments, len(s.adjustments), nil
}
func (s *stubStore) CreateDueSoonReminderIfNotSent(_ context.Context, _, _, _, _, _ string) (bool, error) {
	return false, nil
}
func (s *stubStore) ListEvaluatorIDsForProject(_ context.Context, _, _ string) ([]string, error) {
	return nil, nil
}
func (s *stubStore) CreateEvaluatorNotice(_ context.Context, _, _, _, _, _, _ string) error {
	return nil
}

type recordingAudit struct {
	entries []audit.Entry
}

func (r *recordingAudit) Record(_ context.Context, e audit.Entry) error {
	r.entries = append(r.entries, e)
	return nil
}

func TestComputeDaysLateAndGracePeriodTableDriven(t *testing.T) {
	eat := time.FixedZone("EAT", 3*3600)
	due := "2026-12-07"

	cases := []struct {
		name       string
		graceHours int
		refTime    time.Time
		wantDays   int
	}{
		{
			name:       "on time before midnight EAT (20:59 UTC == 23:59 EAT)",
			graceHours: 0,
			refTime:    time.Date(2026, 12, 7, 20, 59, 0, 0, time.UTC),
			wantDays:   0,
		},
		{
			name:       "exactly at midnight EAT cutoff is on time",
			graceHours: 0,
			refTime:    time.Date(2026, 12, 7, 21, 0, 0, 0, time.UTC),
			wantDays:   0,
		},
		{
			name:       "1 minute past midnight EAT (21:01 UTC == 00:01 EAT Dec 8) is 1 day late",
			graceHours: 0,
			refTime:    time.Date(2026, 12, 7, 21, 1, 0, 0, time.UTC),
			wantDays:   1,
		},
		{
			name:       "within 4h grace period (Dec 8 02:00 EAT) is on time",
			graceHours: 4,
			refTime:    time.Date(2026, 12, 8, 2, 0, 0, 0, eat),
			wantDays:   0,
		},
		{
			name:       "past 4h grace period (Dec 8 05:00 EAT) is 1 day late",
			graceHours: 4,
			refTime:    time.Date(2026, 12, 8, 5, 0, 0, 0, eat),
			wantDays:   1,
		},
		{
			name:       "3 calendar days late (Dec 10 14:00 EAT)",
			graceHours: 0,
			refTime:    time.Date(2026, 12, 10, 14, 0, 0, 0, eat),
			wantDays:   3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeDaysLate(due, tc.graceHours, tc.refTime, eat); got != tc.wantDays {
				t.Fatalf("ComputeDaysLate = %d, want %d", got, tc.wantDays)
			}
		})
	}
}

func TestComputePenaltyAmountTableDriven(t *testing.T) {
	cases := []struct {
		name      string
		policy    *PenaltyPolicy
		daysLate  int
		baseScore float64
		want      float64
	}{
		{
			name:      "on time yields zero",
			policy:    &PenaltyPolicy{Mode: ModeFixedPerDay, Amount: 2, MaxPenalty: f64(5), Active: true},
			daysLate:  0,
			baseScore: 20,
			want:      0,
		},
		{
			name:      "inactive policy yields zero",
			policy:    &PenaltyPolicy{Mode: ModeFixedPerDay, Amount: 2, MaxPenalty: f64(5), Active: false},
			daysLate:  3,
			baseScore: 20,
			want:      0,
		},
		{
			name:      "1 day late FIXED_PER_DAY",
			policy:    &PenaltyPolicy{Mode: ModeFixedPerDay, Amount: 2, MaxPenalty: f64(5), Active: true},
			daysLate:  1,
			baseScore: 20,
			want:      2,
		},
		{
			name:      "3 days late FIXED_PER_DAY capped at max 5",
			policy:    &PenaltyPolicy{Mode: ModeFixedPerDay, Amount: 2, MaxPenalty: f64(5), Active: true},
			daysLate:  3,
			baseScore: 20,
			want:      5,
		},
		{
			name:      "PERCENT_PER_DAY 10% of 20 for 2 days",
			policy:    &PenaltyPolicy{Mode: ModePercentPerDay, Amount: 10, MaxPenalty: f64(5), Active: true},
			daysLate:  2,
			baseScore: 20,
			want:      4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputePenaltyAmount(tc.policy, tc.daysLate, tc.baseScore); got != tc.want {
				t.Fatalf("ComputePenaltyAmount = %.2f, want %.2f", got, tc.want)
			}
		})
	}
}

func TestNormalizePolicyModeAliases(t *testing.T) {
	tests := map[string]string{
		"FLAT": ModeFixedPerDay, "PER_DAY": ModeFixedPerDay, "FIXED": ModeFixedPerDay,
		"FIXED_PER_DAY": ModeFixedPerDay, "PERCENT": ModePercentPerDay, "PERCENT_PER_DAY": ModePercentPerDay,
	}
	for input, want := range tests {
		got, ok := normalizeMode(input)
		if !ok || got != want {
			t.Errorf("normalizeMode(%q) = %q, %v; want %q, true", input, got, ok, want)
		}
	}
}

func TestComputePenaltyAmountWithoutMaximum(t *testing.T) {
	policy := &PenaltyPolicy{Mode: ModeFixedPerDay, Amount: 2, Active: true}
	if got := ComputePenaltyAmount(policy, 3, 0); got != 6 {
		t.Fatalf("expected uncapped amount 6, got %.2f", got)
	}
}

func TestUpdatePolicyInputTracksExplicitNulls(t *testing.T) {
	var omitted UpdatePolicyInput
	if err := json.Unmarshal([]byte(`{"version":1}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if omitted.maxPenaltySet || omitted.projectIDSet || omitted.taskIDSet {
		t.Fatalf("omitted fields must remain distinguishable from explicit nulls: %+v", omitted)
	}

	var cleared UpdatePolicyInput
	if err := json.Unmarshal([]byte(`{"version":1,"maxPenalty":null,"projectId":null,"taskId":null}`), &cleared); err != nil {
		t.Fatal(err)
	}
	if !cleared.maxPenaltySet || !cleared.projectIDSet || !cleared.taskIDSet ||
		cleared.MaxPenalty != nil || cleared.ProjectID != nil || cleared.TaskID != nil {
		t.Fatalf("explicit nulls must be tracked for clearing: %+v", cleared)
	}
}

func TestMaskPenaltyForUserVisibilityTableDriven(t *testing.T) {
	reason := "Medical leave"
	adj := ScoreAdjustment{
		ID:              "adj-1",
		TaskID:          "task-1",
		Kind:            KindLatePenalty,
		DaysLate:        2,
		Amount:          4.0,
		Status:          StatusWaived,
		ExemptionReason: nil,
		WaiveReason:     &reason,
	}

	cases := []struct {
		vis        string
		wantOK     bool
		wantAmount bool
		wantReason bool
	}{
		{VisibilityHidden, false, false, false},
		{VisibilityRemarksOnly, true, false, true},
		{VisibilityTotalsOnly, true, true, false},
		{VisibilityFull, true, true, true},
	}

	for _, tc := range cases {
		t.Run(tc.vis, func(t *testing.T) {
			out, ok := MaskPenaltyForUser(adj, tc.vis)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if (out.Amount != nil) != tc.wantAmount {
				t.Fatalf("Amount present = %v, want %v", out.Amount != nil, tc.wantAmount)
			}
			if (out.WaiveReason != nil) != tc.wantReason {
				t.Fatalf("WaiveReason present = %v, want %v", out.WaiveReason != nil, tc.wantReason)
			}
		})
	}
}

func TestPenaltyServiceValidationAndAudit(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	userID := "00000000-0000-0000-0000-000000000002"
	adjID := "00000000-0000-0000-0000-000000000003"

	aud := &recordingAudit{}
	st := &stubStore{
		visibility: VisibilityHidden,
		adjustments: []ScoreAdjustment{
			{ID: adjID, OrgID: orgID, TaskID: "t1", UserID: userID, DaysLate: 1, Amount: 2, Status: StatusProposed},
		},
	}
	svc := NewService(st, nil, aud)

	// Invalid policy mode -> 422
	if _, err := svc.CreatePolicy(ctx, orgID, userID, CreatePolicyInput{
		Name: "Bad Mode", Mode: "WEIRD", Amount: 1, AppliesToType: AppliesToOrg,
	}, RequestMeta{}); err == nil {
		t.Fatal("expected validation error for invalid mode")
	}
	if _, err := svc.CreatePolicy(ctx, orgID, userID, CreatePolicyInput{
		Name: "Invalid max", Mode: "FIXED", Amount: 2, MaxPenalty: f64(1), AppliesToType: AppliesToOrg,
	}, RequestMeta{}); err == nil {
		t.Fatal("expected maxPenalty validation error when cap is below amount")
	} else if appErr, ok := AsAppError(err); !ok || appErr.HTTPStatus != 422 || appErr.FieldErrors["maxPenalty"] == "" {
		t.Fatalf("expected maxPenalty field error, got %v", err)
	}
	if _, err := svc.CreatePolicy(ctx, orgID, userID, CreatePolicyInput{
		Name: "Project scope without target", Mode: ModeFixedPerDay, Amount: 1, AppliesToType: "PROJECT",
	}, RequestMeta{}); err == nil {
		t.Fatal("expected validation error for project scope without target")
	}

	// Valid policy create logs audit entry
	if _, err := svc.CreatePolicy(ctx, orgID, userID, CreatePolicyInput{
		Name: "Standard", Mode: ModeFixedPerDay, Amount: 1, AppliesToType: AppliesToOrg, Active: true,
	}, RequestMeta{Channel: "web"}); err != nil {
		t.Fatalf("CreatePolicy failed: %v", err)
	}
	if len(aud.entries) != 1 || aud.entries[0].Action != "penalties.policy_created" {
		t.Fatalf("expected policy_created audit entry, got %+v", aud.entries)
	}

	// Waive requires written reason -> 422
	if _, err := svc.WaivePenalty(ctx, orgID, userID, adjID, WaivePenaltyInput{Reason: "   "}, RequestMeta{}); err == nil {
		t.Fatal("expected 422 for blank waive reason")
	} else if ae, ok := AsAppError(err); !ok || ae.HTTPStatus != 422 {
		t.Fatalf("expected 422, got %v", err)
	}

	// ListPenalties denies without RBAC
	if _, err := svc.ListPenalties(ctx, orgID, userID, "", "", "", helpers.ListParams{Page: 1, PageSize: 20}); err == nil {
		t.Fatal("expected 403 when RBAC denies")
	}

	// HIDDEN visibility masks /me/penalties
	myPage, err := svc.ListMyPenalties(ctx, orgID, userID, helpers.ListParams{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("ListMyPenalties failed: %v", err)
	}
	if myPage.Visibility != VisibilityHidden || len(myPage.Items) != 0 {
		t.Fatalf("expected HIDDEN empty list, got %+v", myPage)
	}

	// FULL visibility returns own row
	st.visibility = VisibilityFull
	myPage, err = svc.ListMyPenalties(ctx, orgID, userID, helpers.ListParams{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("ListMyPenalties FULL failed: %v", err)
	}
	if len(myPage.Items) != 1 || *myPage.Items[0].Amount != 2 {
		t.Fatalf("expected FULL visible penalty amount 2, got %+v", myPage)
	}

	// Pre-late reminder window check
	eat := time.FixedZone("EAT", 3*3600)
	if !IsWithinDueSoonWindow("2026-12-07", 0, time.Date(2026, 12, 7, 18, 0, 0, 0, eat), eat) {
		t.Fatal("expected 18:00 EAT on due date to be within due-soon reminder window")
	}
	if IsWithinDueSoonWindow("2026-12-07", 0, time.Date(2026, 12, 8, 1, 0, 0, 0, eat), eat) {
		t.Fatal("expected past cutoff not in pre-late due-soon window")
	}
}

type jobStubStore struct {
	stubStore
	policy      *PenaltyPolicy
	candidates  []EvaluationCandidate
	exemption   string
	upsertCalls int
}

func (j *jobStubStore) ListOrganizationIDs(_ context.Context) ([]string, error) {
	return []string{"00000000-0000-0000-0000-000000000001"}, nil
}
func (j *jobStubStore) ListEvaluationCandidates(_ context.Context, _, _ string) ([]EvaluationCandidate, error) {
	return j.candidates, nil
}
func (j *jobStubStore) ResolvePolicyForTask(_ context.Context, _, _, _, _ string, _ *string) (*PenaltyPolicy, error) {
	return j.policy, nil
}
func (j *jobStubStore) FindExemptionReason(_ context.Context, _, _, _, _ string, _ int, _ string, _ time.Time) (string, error) {
	return j.exemption, nil
}
func (j *jobStubStore) UpsertProposedAdjustment(_ context.Context, orgID, taskID, userID string, _ *string, _ *string, daysLate int, amount float64, _ bool, exemption *string, _ time.Time) (*ScoreAdjustment, *ScoreAdjustment, bool, error) {
	j.upsertCalls++
	adj := &ScoreAdjustment{
		ID: "adj-1", OrgID: orgID, TaskID: taskID, UserID: userID,
		DaysLate: daysLate, Amount: amount, Status: StatusProposed, ExemptionReason: exemption,
	}
	return nil, adj, true, nil
}

func TestNightlyPenaltyJobExemptionsAndScoringFloor(t *testing.T) {
	ctx := context.Background()
	orgID := "00000000-0000-0000-0000-000000000001"
	eat := time.FixedZone("EAT", 3*3600)
	due := "2026-12-07"
	comp := time.Date(2026, 12, 10, 12, 0, 0, 0, eat) // 3 days late
	rawScore := 4.0

	aud := &recordingAudit{}
	st := &jobStubStore{
		policy: &PenaltyPolicy{
			ID: "pol-1", OrgID: orgID, Mode: ModeFixedPerDay, Amount: 2, MaxPenalty: f64(5), Active: true,
		},
		candidates: []EvaluationCandidate{
			{OrgID: orgID, OrgTimezone: "Africa/Addis_Ababa", TaskID: "t1", TaskKey: "WMP-1", TaskTitle: "Task", ProjectID: "p1", UserID: "u1", DueDate: due, AssigneeStatus: "DONE", CompletedAt: &comp, RawTaskScore: &rawScore},
		},
		exemption: "APPROVED_EXTENSION",
	}
	svc := NewService(st, nil, aud)
	svc.SetClock(func() time.Time { return comp })

	res, err := svc.RunPenaltyJobForOrg(ctx, orgID)
	if err != nil {
		t.Fatalf("RunPenaltyJobForOrg: %v", err)
	}
	if st.upsertCalls != 1 || res.ExemptCount != 1 {
		t.Fatalf("expected 1 exempt upsert proposal, got calls=%d res=%+v", st.upsertCalls, res)
	}

	// Score penalty cap enforcement: 3 days * 2 = 6 capped at MaxPenalty 5
	capped := ComputePenaltyAmount(st.policy, 3, rawScore)
	if capped != 5 {
		t.Fatalf("expected capped penalty 5, got %.2f", capped)
	}
}
