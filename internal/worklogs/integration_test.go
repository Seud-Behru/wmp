package worklogs_test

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
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
	"wmp/internal/worklogs"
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

func TestWorkLogsIntegrationConstraintsCapsPeriodsAndCrossOrg(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "worklogs-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	eat := time.FixedZone("EAT", 3*3600)

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("WLOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("WLOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM notifications WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM work_periods WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM time_entries WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM work_logs WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_history WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_counters WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, owner1Tok := createUser(org1ID, "owner@wl1.test", "OWNER")
	mem1ID, mem1Tok := createUser(org1ID, "mem1@wl1.test", "MEMBER")
	mem2ID, mem2Tok := createUser(org1ID, "mem2@wl1.test", "MEMBER")
	_, owner2Tok := createUser(org2ID, "owner@wl2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)
	wlSvc := worklogs.NewService(worklogs.NewPostgresStore(pool), rbacSvc, aud)
	wlSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, eat) })
	wlH := worklogs.NewHandler(wlSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/work-logs", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListWorkLogs))
	mux.Handle("POST /api/v1/work-logs", guard("create", "work_logs", rbac.ScopeOwn, wlH.CreateWorkLog))
	mux.Handle("PATCH /api/v1/work-logs/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.UpdateWorkLog))
	mux.Handle("GET /api/v1/me/missing-logs", guard("read", "work_logs", rbac.ScopeOwn, wlH.ListMyMissingLogs))
	mux.Handle("POST /api/v1/time-entries", guard("create", "work_logs", rbac.ScopeOwn, wlH.CreateTimeEntry))
	mux.Handle("PATCH /api/v1/time-entries/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.UpdateTimeEntry))
	mux.Handle("POST /api/v1/work-periods", guard("update", "work_logs", rbac.ScopeDepartment, wlH.CreateWorkPeriod))
	mux.Handle("PATCH /api/v1/work-periods/{id}", guard("update", "work_logs", rbac.ScopeDepartment, wlH.UpdateWorkPeriod))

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

	proj, _ := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "WLG", Name: "WorkLog Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	t1, _ := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Task One", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	t2, _ := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Task Two", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})

	// AT-04: Unassigned user rejected with 422 NOT_ASSIGNED & direct DB insert fails FK
	rr := doReq(http.MethodPost, "/api/v1/work-logs", mem2Tok, worklogs.CreateWorkLogInput{
		TaskID: t1.ID, LogDate: "2026-12-08", Activity: "Attempting log without task assignment", Hours: 2, Status: "IN_PROGRESS",
	})
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "NOT_ASSIGNED") {
		t.Fatalf("AT-04 expected 422 NOT_ASSIGNED, got %d %s", rr.Code, rr.Body.String())
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO work_logs (org_id, task_id, user_id, log_date, activity, hours, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, '2026-12-08', 'Direct unassigned DB insert check', 2, 'IN_PROGRESS')
	`, org1ID, t1.ID, mem2ID); err == nil {
		t.Fatal("AT-04 expected DB FK violation on direct insert for unassigned user")
	}

	// Valid log (16h) created for t1
	rr = doReq(http.MethodPost, "/api/v1/work-logs", mem1Tok, worklogs.CreateWorkLogInput{
		TaskID: t1.ID, LogDate: "2026-12-08", Activity: "Completed API endpoints and database layer", Hours: 16, Status: "IN_PROGRESS",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 create work log, got %d %s", rr.Code, rr.Body.String())
	}
	var wl1 worklogs.WorkLog
	_ = json.Unmarshal(rr.Body.Bytes(), &wl1)

	// AT-09: Duplicate log same user+task+date -> 409 Conflict
	if rr := doReq(http.MethodPost, "/api/v1/work-logs", mem1Tok, worklogs.CreateWorkLogInput{
		TaskID: t1.ID, LogDate: "2026-12-08", Activity: "Duplicate entry for the exact same day", Hours: 1, Status: "IN_PROGRESS",
	}); rr.Code != http.StatusConflict {
		t.Fatalf("AT-09 expected 409 conflict, got %d %s", rr.Code, rr.Body.String())
	}

	// AT-10: Total daily hours > 24 (16 + 9 = 25) -> 422 DAILY_HOURS_EXCEEDED
	if rr := doReq(http.MethodPost, "/api/v1/work-logs", mem1Tok, worklogs.CreateWorkLogInput{
		TaskID: t2.ID, LogDate: "2026-12-08", Activity: "Overflow daily hours past 24 hours cap", Hours: 9, Status: "IN_PROGRESS",
	}); rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "DAILY_HOURS_EXCEEDED") {
		t.Fatalf("AT-10 expected 422 DAILY_HOURS_EXCEEDED, got %d %s", rr.Code, rr.Body.String())
	}

	// Missing logs detects 2026-12-07 (Mon) if created <= 2026-12-07 and no log
	if rr := doReq(http.MethodGet, "/api/v1/me/missing-logs?from=2026-12-07&to=2026-12-08", mem1Tok, nil); rr.Code != http.StatusOK {
		t.Fatalf("GET /me/missing-logs failed: %d", rr.Code)
	}

	// AT-11: Finalized work period blocks edits until reopened with reason
	rr = doReq(http.MethodPost, "/api/v1/work-periods", owner1Tok, worklogs.CreateWorkPeriodInput{
		Name: "Week 49", StartDate: "2026-12-07", EndDate: "2026-12-11",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create work period failed: %d %s", rr.Code, rr.Body.String())
	}
	var wp worklogs.WorkPeriod
	_ = json.Unmarshal(rr.Body.Bytes(), &wp)

	rr = doReq(http.MethodPatch, "/api/v1/work-periods/"+wp.ID, owner1Tok, worklogs.UpdateWorkPeriodInput{
		Status: worklogs.PeriodFinalized, Version: wp.Version,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("finalize work period failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &wp)

	newAct := "Attempt edit inside finalized period"
	if rr := doReq(http.MethodPatch, "/api/v1/work-logs/"+wl1.ID, mem1Tok, worklogs.UpdateWorkLogInput{
		Activity: &newAct, Version: wl1.Version,
	}); rr.Code != http.StatusConflict {
		t.Fatalf("AT-11 expected 409 PERIOD_FINALIZED, got %d %s", rr.Code, rr.Body.String())
	}

	// Reopening requires reason
	if rr := doReq(http.MethodPatch, "/api/v1/work-periods/"+wp.ID, owner1Tok, worklogs.UpdateWorkPeriodInput{
		Status: worklogs.PeriodOpen, Version: wp.Version,
	}); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 reopen without reason, got %d", rr.Code)
	}
	reason := "Fix missing hours"
	if rr := doReq(http.MethodPatch, "/api/v1/work-periods/"+wp.ID, owner1Tok, worklogs.UpdateWorkPeriodInput{
		Status: worklogs.PeriodOpen, ReopenReason: &reason, Version: wp.Version,
	}); rr.Code != http.StatusOK {
		t.Fatalf("reopen period with reason failed: %d %s", rr.Code, rr.Body.String())
	}

	// Cross-org isolation on PATCH /work-logs/{id} -> 404
	if rr := doReq(http.MethodPatch, "/api/v1/work-logs/"+wl1.ID, owner2Tok, worklogs.UpdateWorkLogInput{
		Activity: &newAct, Version: wl1.Version,
	}); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404, got %d", rr.Code)
	}
}

func TestInternWorkLogApprovalQueueAndDashboardHoursIntegration(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "wl-approval-secret-at-least-32-chars", AccessTokenTTL: 15 * time.Minute, RefreshTokenTTL: time.Hour}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var orgID, deptID, teamAID, teamBID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name, timezone) VALUES ($1, 'Africa/Addis_Ababa') RETURNING id::text`, fmt.Sprintf("WL Approval Org %d", time.Now().UnixNano())).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM work_logs WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_counters WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM team_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM department_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM teams WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM departments WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM user_roles WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM users WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	mkUser := func(email, role string) (string, string) {
		var uid string
		if err := pool.QueryRow(ctx, `INSERT INTO users (org_id, email, full_name, status, email_verified_at) VALUES ($1::uuid, $2, $3, 'ACTIVE', now()) RETURNING id::text`, orgID, email, role).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO user_roles (org_id, user_id, role_id, scope_type) SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = $3`, orgID, uid, role); err != nil {
			t.Fatal(err)
		}
		tok, _ := auth.SignAccessToken(cfg.JWTSecret, uid, orgID, time.Now().UTC(), 15*time.Minute)
		return uid, tok
	}

	adminID, adminTok := mkUser("admin@wla.test", "ADMIN")
	headID, headTok := mkUser("head@wla.test", "DEPARTMENT_HEAD")
	leadAID, leadATok := mkUser("leada@wla.test", "TEAM_LEADER")
	leadBID, leadBTok := mkUser("leadb@wla.test", "TEAM_LEADER")
	internID, internTok := mkUser("intern@wla.test", "INTERN")

	_ = pool.QueryRow(ctx, `INSERT INTO departments (org_id, name, head_id) VALUES ($1::uuid, 'Eng', $2::uuid) RETURNING id::text`, orgID, headID).Scan(&deptID)
	_ = pool.QueryRow(ctx, `INSERT INTO teams (org_id, department_id, name, lead_id) VALUES ($1::uuid, $2::uuid, 'Team A', $3::uuid) RETURNING id::text`, orgID, deptID, leadAID).Scan(&teamAID)
	_ = pool.QueryRow(ctx, `INSERT INTO teams (org_id, department_id, name, lead_id) VALUES ($1::uuid, $2::uuid, 'Team B', $3::uuid) RETURNING id::text`, orgID, deptID, leadBID).Scan(&teamBID)
	_, _ = pool.Exec(ctx, `INSERT INTO department_members (org_id, department_id, user_id) VALUES ($1::uuid, $2::uuid, $3::uuid), ($1::uuid, $2::uuid, $4::uuid)`, orgID, deptID, headID, internID)
	_, _ = pool.Exec(ctx, `INSERT INTO team_members (org_id, team_id, user_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, orgID, teamAID, internID)

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)
	wlSvc := worklogs.NewService(worklogs.NewPostgresStore(pool), rbacSvc, aud)
	eat := time.FixedZone("EAT", 3*3600)
	wlSvc.SetClock(func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, eat) })

	proj, _ := projSvc.CreateProject(ctx, orgID, adminID, projects.CreateProjectInput{Key: "WLA", Name: "Approval Project", Visibility: "COMPANY"}, projects.RequestMeta{})
	t1, _ := taskSvc.CreateTask(ctx, orgID, adminID, tasks.CreateTaskInput{ProjectID: proj.ID, Title: "Intern Task 1", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: internID}}, tasks.RequestMeta{})
	t2, _ := taskSvc.CreateTask(ctx, orgID, adminID, tasks.CreateTaskInput{ProjectID: proj.ID, Title: "Intern Task 2", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: internID}}, tasks.RequestMeta{})

	wlH := worklogs.NewHandler(wlSvc, logger)
	authH := auth.NewHandler(nil, cfg, logger)
	guard := func(action, res, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, res, scope)(fn))
	}
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/work-logs/review-queue", guard("update", "work_logs", rbac.ScopeTeam, wlH.ListReviewQueue))
	mux.Handle("POST /api/v1/work-logs", guard("create", "work_logs", rbac.ScopeOwn, wlH.CreateWorkLog))
	mux.Handle("PATCH /api/v1/work-logs/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.UpdateWorkLog))
	mux.Handle("DELETE /api/v1/work-logs/{id}", guard("update", "work_logs", rbac.ScopeOwn, wlH.DeleteWorkLog))
	mux.Handle("POST /api/v1/work-logs/{id}/approve", guard("update", "work_logs", rbac.ScopeTeam, wlH.ApproveWorkLog))
	mux.Handle("POST /api/v1/work-logs/{id}/reject", guard("update", "work_logs", rbac.ScopeTeam, wlH.RejectWorkLog))

	doReq := func(method, path, tok string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Intern creates two logs -> both start PENDING_REVIEW
	rr := doReq(http.MethodPost, "/api/v1/work-logs", internTok, worklogs.CreateWorkLogInput{
		TaskID: t1.ID, LogDate: "2026-12-08", Activity: "Implemented feature A with unit tests", Hours: 3.0, Status: "IN_PROGRESS",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create intern log1 failed: %d %s", rr.Code, rr.Body.String())
	}
	var wl1 worklogs.WorkLog
	_ = json.Unmarshal(rr.Body.Bytes(), &wl1)
	if wl1.ApprovalStatus != worklogs.ApprovalPending {
		t.Fatalf("expected PENDING_REVIEW, got %s", wl1.ApprovalStatus)
	}

	rr = doReq(http.MethodPost, "/api/v1/work-logs", internTok, worklogs.CreateWorkLogInput{
		TaskID: t2.ID, LogDate: "2026-12-08", Activity: "Drafted task B documentation and schema", Hours: 1.5, Status: "IN_PROGRESS",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create intern log2 failed: %d %s", rr.Code, rr.Body.String())
	}
	var wl2 worklogs.WorkLog
	_ = json.Unmarshal(rr.Body.Bytes(), &wl2)

	// 2. Team A lead & Dept head & Admin see wl1 in review-queue; Team B lead does NOT
	for _, tc := range []struct {
		name string
		tok  string
		want int
	}{
		{"teamA lead", leadATok, 2},
		{"teamB lead", leadBTok, 0},
		{"dept head", headTok, 2},
		{"admin", adminTok, 2},
	} {
		qRes := doReq(http.MethodGet, "/api/v1/work-logs/review-queue", tc.tok, nil)
		if qRes.Code != http.StatusOK {
			t.Fatalf("%s review-queue = %d %s", tc.name, qRes.Code, qRes.Body.String())
		}
		var page worklogs.WorkLogsPage
		_ = json.Unmarshal(qRes.Body.Bytes(), &page)
		if page.Total != tc.want {
			t.Fatalf("%s expected total=%d, got %d", tc.name, tc.want, page.Total)
		}
	}

	// 3. Reject wl1 without note -> 422; reject with note -> REJECTED; intern edits -> back to PENDING_REVIEW
	if rr := doReq(http.MethodPost, "/api/v1/work-logs/"+wl1.ID+"/reject", leadATok, worklogs.RejectWorkLogInput{Note: ""}); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on blank reject note, got %d", rr.Code)
	}
	rr = doReq(http.MethodPost, "/api/v1/work-logs/"+wl1.ID+"/reject", leadATok, worklogs.RejectWorkLogInput{Note: "Clarify tests"})
	if rr.Code != http.StatusOK {
		t.Fatalf("reject failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &wl1)
	if wl1.ApprovalStatus != worklogs.ApprovalRejected || wl1.ReviewNote != "Clarify tests" {
		t.Fatalf("unexpected rejected log: %+v", wl1)
	}

	updatedAct := "Implemented feature A with full unit and integration tests"
	rr = doReq(http.MethodPatch, "/api/v1/work-logs/"+wl1.ID, internTok, worklogs.UpdateWorkLogInput{Activity: &updatedAct, Version: wl1.Version})
	if rr.Code != http.StatusOK {
		t.Fatalf("intern edit of rejected log failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &wl1)
	if wl1.ApprovalStatus != worklogs.ApprovalPending {
		t.Fatalf("expected edit of REJECTED log to reset to PENDING_REVIEW, got %s", wl1.ApprovalStatus)
	}

	// 4. Approve wl1 -> APPROVED; intern cannot edit or delete APPROVED log (409 WORK_LOG_LOCKED)
	rr = doReq(http.MethodPost, "/api/v1/work-logs/"+wl1.ID+"/approve", leadATok, worklogs.ApproveWorkLogInput{Note: "Approved"})
	if rr.Code != http.StatusOK {
		t.Fatalf("approve failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &wl1)
	if wl1.ApprovalStatus != worklogs.ApprovalApproved {
		t.Fatalf("expected APPROVED, got %s", wl1.ApprovalStatus)
	}
	if rr := doReq(http.MethodPatch, "/api/v1/work-logs/"+wl1.ID, internTok, worklogs.UpdateWorkLogInput{Activity: &updatedAct, Version: wl1.Version}); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 editing APPROVED log, got %d", rr.Code)
	}
	if rr := doReq(http.MethodDelete, fmt.Sprintf("/api/v1/work-logs/%s?version=%d", wl1.ID, wl1.Version), internTok, nil); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting APPROVED log, got %d", rr.Code)
	}

	// 5. Verify v_personal_kpis separates approved_hours (3.0) and awaiting_review_hours (1.5)
	var appHrs, waitHrs float64
	if err := pool.QueryRow(ctx, `SELECT approved_hours, awaiting_review_hours FROM v_personal_kpis WHERE org_id = $1::uuid AND user_id = $2::uuid`, orgID, internID).Scan(&appHrs, &waitHrs); err != nil {
		t.Fatal(err)
	}
	if appHrs != 3.0 || waitHrs != 1.5 {
		t.Fatalf("expected approved=3.0 awaiting=1.5, got approved=%.2f awaiting=%.2f", appHrs, waitHrs)
	}

	// 6. Intern can delete PENDING_REVIEW wl2 with valid version -> 204
	if rr := doReq(http.MethodDelete, fmt.Sprintf("/api/v1/work-logs/%s?version=%d", wl2.ID, wl2.Version), internTok, nil); rr.Code != http.StatusNoContent {
		t.Fatalf("expected 204 deleting PENDING_REVIEW log, got %d %s", rr.Code, rr.Body.String())
	}
}
