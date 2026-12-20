package penalties_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/penalties"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
)

func connectPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://wmp:simba-tech@127.0.0.1:5433/wmp?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("skipping postgres integration test: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("skipping postgres integration test (unreachable): %v", err)
	}
	return pool
}

func TestPenaltiesIntegrationEndToEndRulesViewsSecurityAndAudit(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "penalties-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	eat := time.FixedZone("EAT", 3*3600)

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("PenOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("PenOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM notifications WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM score_adjustments WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM score_entries WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM evaluation_visibility_policies WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_history WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_counters WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM penalty_policies WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM user_roles WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM users WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM organizations WHERE id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
	})

	createUser := func(orgID, email, roleName string) (string, string) {
		var uid string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (org_id, email, full_name, status, email_verified_at)
			VALUES ($1::uuid, $2, $3, 'ACTIVE', now())
			RETURNING id::text
		`, orgID, email, roleName+" User").Scan(&uid); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
			SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = $3
		`, orgID, uid, roleName); err != nil {
			t.Fatalf("assign role: %v", err)
		}
		tok, _ := auth.SignAccessToken(cfg.JWTSecret, uid, orgID, time.Now().UTC(), 15*time.Minute)
		return uid, tok
	}

	admin1ID, admin1Tok := createUser(org1ID, "admin@pen1.test", "ADMIN")
	mem1ID, mem1Tok := createUser(org1ID, "mem1@pen1.test", "MEMBER")
	mem2ID, mem2Tok := createUser(org1ID, "mem2@pen1.test", "MEMBER")
	_, admin2Tok := createUser(org2ID, "admin@pen2.test", "ADMIN")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)
	penSvc := penalties.NewService(penalties.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc.SetPenaltySyncHook(penSvc)
	penH := penalties.NewHandler(penSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/penalty-policies", guard("read", "penalty_policies", rbac.ScopeDepartment, penH.ListPolicies))
	mux.Handle("POST /api/v1/penalty-policies", guard("create", "penalty_policies", rbac.ScopeDepartment, penH.CreatePolicy))
	mux.Handle("PATCH /api/v1/penalty-policies/{id}", guard("update", "penalty_policies", rbac.ScopeDepartment, penH.UpdatePolicy))
	mux.Handle("GET /api/v1/penalties", guard("update", "evaluations", rbac.ScopeDepartment, penH.ListPenalties))
	mux.Handle("POST /api/v1/penalties/{id}/apply", guard("update", "evaluations", rbac.ScopeDepartment, penH.ApplyPenalty))
	mux.Handle("POST /api/v1/penalties/{id}/waive", guard("update", "evaluations", rbac.ScopeDepartment, penH.WaivePenalty))
	mux.Handle("GET /api/v1/me/penalties", authH.RequireAuth(http.HandlerFunc(penH.ListMyPenalties)))

	doReq := func(method, target, tok string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, target, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// Default policy must start OFF (active=false)
	rr := doReq(http.MethodGet, "/api/v1/penalty-policies", admin1Tok, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /penalty-policies failed: %d %s", rr.Code, rr.Body.String())
	}
	var polPage struct {
		Items []penalties.PenaltyPolicy `json:"items"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &polPage)
	if len(polPage.Items) == 0 || polPage.Items[0].Active {
		t.Fatalf("expected default policy inactive, got %+v", polPage.Items)
	}

	// Member cannot manage policies or read evaluator /penalties
	if rr := doReq(http.MethodGet, "/api/v1/penalty-policies", mem1Tok, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member listing policies, got %d", rr.Code)
	}
	if rr := doReq(http.MethodGet, "/api/v1/penalties", mem1Tok, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member listing /penalties, got %d", rr.Code)
	}

	proj, err := projSvc.CreateProject(ctx, org1ID, admin1ID, projects.CreateProjectInput{
		Key: "PEN", Name: "Penalty Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// Create active FIXED_PER_DAY policy: 2.00/day, 4h grace, max 5.00
	rr = doReq(http.MethodPost, "/api/v1/penalty-policies", admin1Tok, penalties.CreatePolicyInput{
		Name: "User 2/day max 5", Mode: penalties.ModeFixedPerDay, Amount: 2, GraceHours: 4, MaxPenalty: penaltyFloat(5),
		AppliesToType: penalties.AppliesToUser, TargetUserID: &mem1ID, Active: true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /penalty-policies failed: %d %s", rr.Code, rr.Body.String())
	}

	// 1. On-time completion -> NO penalty
	due := "2026-12-07"
	tOnTime, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "On time task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create on-time task: %v", err)
	}
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 7, 18, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 7, 18, 0, 0, 0, eat) })
	doneSt := "DONE"
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tOnTime.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("complete on-time task: %v", err)
	}

	// 2. Grace period respected (Dec 8 02:00 EAT with grace=4h) -> NO penalty
	tGrace, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Grace task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create grace task: %v", err)
	}
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 2, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 2, 0, 0, 0, eat) })
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tGrace.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("complete grace task: %v", err)
	}

	// 3. 1 day late (Dec 8 09:00 EAT -> 1 day * 2 = 2.00)
	t1Day, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "1 day late task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create 1-day task: %v", err)
	}
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, eat) })
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, t1Day.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("complete 1-day task: %v", err)
	}

	// 4. 3 days late capped at max 5 (Dec 10 10:00 EAT -> 3 * 2 = 6 -> capped at 5.00)
	t3Days, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "3 days late task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create 3-day task: %v", err)
	}
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 10, 10, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 10, 10, 0, 0, 0, eat) })
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, t3Days.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("complete 3-day task: %v", err)
	}

	// 5. Due date extended BEFORE passing -> exempt even if completed after original due date
	tExtended, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Extended task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create extended task: %v", err)
	}
	newDue := "2026-12-09"
	if _, err := taskSvc.UpdateTask(ctx, org1ID, admin1ID, tExtended.ID, tasks.UpdateTaskInput{DueDate: &newDue, Version: 1}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("extend due date: %v", err)
	}
	// Simulate extension occurred before Dec 7 midnight EAT
	_, _ = pool.Exec(ctx, `UPDATE task_history SET created_at = $2 WHERE task_id = $1::uuid AND action = 'updated'`, tExtended.ID, time.Date(2026, 12, 7, 15, 0, 0, 0, eat))
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, eat) })
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tExtended.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("complete extended task: %v", err)
	}

	// 6. Duplicate nightly job run creates ZERO duplicates
	jobRes1, err := penSvc.RunPenaltyJobForOrg(ctx, org1ID)
	if err != nil {
		t.Fatalf("job run 1 failed: %v", err)
	}
	jobRes2, err := penSvc.RunPenaltyJobForOrg(ctx, org1ID)
	if err != nil {
		t.Fatalf("job run 2 failed: %v", err)
	}
	if jobRes2.ProposedCreated != 0 {
		t.Fatalf("expected 0 new proposals on duplicate job run, got %+v (run1=%+v)", jobRes2, jobRes1)
	}

	// Verify DB refused unassigned person via composite FK (BR-05)
	if _, err := pool.Exec(ctx, `
		INSERT INTO score_adjustments (org_id, task_id, user_id, kind, days_late, amount, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'LATE_PENALTY', 1, 2.00, 'PROPOSED')
	`, org1ID, t1Day.ID, mem2ID); err == nil {
		t.Fatal("expected database FK violation for unassigned user penalty")
	}

	// Evaluator lists penalties and checks amounts + exemptions
	rr = doReq(http.MethodGet, "/api/v1/penalties?projectId="+proj.ID, admin1Tok, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /penalties failed: %d %s", rr.Code, rr.Body.String())
	}
	var penPage struct {
		Items []penalties.ScoreAdjustment `json:"items"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &penPage)

	byTask := map[string]penalties.ScoreAdjustment{}
	for _, it := range penPage.Items {
		byTask[it.TaskID] = it
	}
	if _, ok := byTask[tOnTime.ID]; ok {
		t.Fatalf("on-time task should have no penalty row")
	}
	if _, ok := byTask[tGrace.ID]; ok {
		t.Fatalf("grace-period task should have no penalty row")
	}
	if p1 := byTask[t1Day.ID]; p1.DaysLate != 1 || p1.Amount != 2 {
		t.Fatalf("expected 1 day late / amount 2, got %+v", p1)
	}
	if p3 := byTask[t3Days.ID]; p3.Amount != 5 {
		t.Fatalf("expected 3 days late capped at 5, got %+v", p3)
	}
	if px := byTask[tExtended.ID]; px.Amount != 0 || px.ExemptionReason == nil || *px.ExemptionReason != penalties.ExemptDueDateExtended {
		t.Fatalf("expected exemption DUE_DATE_EXTENDED_BEFORE_EXPIRY with amount 0, got %+v", px)
	}

	// Member cannot call apply or waive -> 403
	p1ID := byTask[t1Day.ID].ID
	p3ID := byTask[t3Days.ID].ID
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p3ID+"/apply", mem1Tok, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member apply, got %d", rr.Code)
	}
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p1ID+"/waive", mem1Tok, penalties.WaivePenaltyInput{Reason: "nope"}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member waive, got %d", rr.Code)
	}

	// Waive without reason -> 422; waive with reason -> 200 WAIVED
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p1ID+"/waive", admin1Tok, penalties.WaivePenaltyInput{Reason: "  "}); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for blank waive reason, got %d", rr.Code)
	}
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p1ID+"/waive", admin1Tok, penalties.WaivePenaltyInput{Reason: "Approved client outage delay"}); rr.Code != http.StatusOK {
		t.Fatalf("waive with reason failed: %d %s", rr.Code, rr.Body.String())
	}

	// Evaluator applies the 5.00 penalty & checks v_task_final_scores never drops below model min (0)
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p3ID+"/apply", admin1Tok, nil); rr.Code != http.StatusOK {
		t.Fatalf("apply penalty failed: %d %s", rr.Code, rr.Body.String())
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO score_entries (org_id, model_id, task_id, user_id, score_date, score, scored_by)
		VALUES ($1::uuid, '00000000-0000-0000-0000-000000000201'::uuid, $2::uuid, $3::uuid, '2026-12-10', 3.00, $4::uuid)
	`, org1ID, t3Days.ID, mem1ID, admin1ID); err != nil {
		t.Fatalf("insert raw score_entry: %v", err)
	}
	var rawScore, finalScore float64
	if err := pool.QueryRow(ctx, `
		SELECT raw_score::float8, final_score::float8
		FROM v_task_final_scores
		WHERE org_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid
	`, org1ID, t3Days.ID, mem1ID).Scan(&rawScore, &finalScore); err != nil {
		t.Fatalf("query v_task_final_scores: %v", err)
	}
	if rawScore != 3 || finalScore != 0 {
		t.Fatalf("expected raw=3, final floored at model min 0 (3-5 >= 0), got raw=%.2f final=%.2f", rawScore, finalScore)
	}

	// Reopen t1Day -> Waived stays WAIVED; reopen a PROPOSED task recalculates PROPOSED penalty
	inProg := "IN_PROGRESS"
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, t1Day.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &inProg}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("reopen t1Day: %v", err)
	}
	var checkWaived string
	var compAt *time.Time
	_ = pool.QueryRow(ctx, `SELECT status FROM score_adjustments WHERE id = $1::uuid`, p1ID).Scan(&checkWaived)
	_ = pool.QueryRow(ctx, `SELECT completed_at FROM task_assignees WHERE task_id = $1::uuid AND user_id = $2::uuid`, t1Day.ID, mem1ID).Scan(&compAt)
	if checkWaived != penalties.StatusWaived || compAt != nil {
		t.Fatalf("expected WAIVED preserved and completed_at cleared on reopen, got status=%s completed_at=%v", checkWaived, compAt)
	}

	// Reopening a PROPOSED task & pushing due date recalculates PROPOSED penalty to 0
	tReopen, err := taskSvc.CreateTask(ctx, org1ID, admin1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Reopen Proposed Task", DueDate: &due,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create tReopen: %v", err)
	}
	taskSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, eat) })
	penSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, eat) })
	updatedReopen, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tReopen.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("complete tReopen late: %v", err)
	}
	futureDue := "2026-12-12"
	if _, err := taskSvc.UpdateTask(ctx, org1ID, admin1ID, tReopen.ID, tasks.UpdateTaskInput{DueDate: &futureDue, Version: updatedReopen.Version}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("push tReopen due date: %v", err)
	}
	if _, err := taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tReopen.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &inProg}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("reopen tReopen: %v", err)
	}
	var reopenAmt float64
	var reopenProv bool
	_ = pool.QueryRow(ctx, `SELECT amount::float8, is_provisional FROM score_adjustments WHERE task_id = $1::uuid AND user_id = $2::uuid`, tReopen.ID, mem1ID).Scan(&reopenAmt, &reopenProv)
	if reopenAmt != 0 || !reopenProv {
		t.Fatalf("expected PROPOSED recalculated to 0 & provisional after reopen + extended due date, got amount=%.2f provisional=%v", reopenAmt, reopenProv)
	}

	// Cross-organization isolation -> org2 admin gets 404 on org1 adjustment
	if rr := doReq(http.MethodPost, "/api/v1/penalties/"+p3ID+"/apply", admin2Tok, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404, got %d", rr.Code)
	}

	// Visibility policy (FR-EVL-11): HIDDEN by default for mem1, mem2 sees nothing, FULL reveals only own
	rr = doReq(http.MethodGet, "/api/v1/me/penalties", mem1Tok, nil)
	var meHidden penalties.MyPenaltiesPage
	_ = json.Unmarshal(rr.Body.Bytes(), &meHidden)
	if meHidden.Visibility != penalties.VisibilityHidden || len(meHidden.Items) != 0 {
		t.Fatalf("expected HIDDEN /me/penalties empty, got %+v", meHidden)
	}

	_, _ = pool.Exec(ctx, `
		INSERT INTO evaluation_visibility_policies (org_id, scope_type, level)
		VALUES ($1::uuid, 'ORGANIZATION', 'FULL')
	`, org1ID)
	rr = doReq(http.MethodGet, "/api/v1/me/penalties", mem2Tok, nil)
	var mem2Full penalties.MyPenaltiesPage
	_ = json.Unmarshal(rr.Body.Bytes(), &mem2Full)
	if len(mem2Full.Items) != 0 {
		t.Fatalf("mem2 should never see mem1 penalties, got %+v", mem2Full)
	}

	// Verify audit_log captured policy, proposal, waive, and apply actions
	var auditCount int
	_ = pool.QueryRow(ctx, `
		SELECT count(*) FROM audit_log
		WHERE org_id = $1::uuid AND action LIKE 'penalties.%'
	`, org1ID).Scan(&auditCount)
	if auditCount < 4 {
		t.Fatalf("expected at least 4 penalty audit_log entries, got %d", auditCount)
	}
}
