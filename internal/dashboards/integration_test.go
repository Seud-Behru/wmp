package dashboards_test

import (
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
	"wmp/internal/dashboards"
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

func TestDashboardsIntegrationPersonalAndProjectKPIs(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "dash-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("DashOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("DashOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, owner1Tok := createUser(org1ID, "owner@dash1.test", "OWNER")
	mem1ID, mem1Tok := createUser(org1ID, "mem1@dash1.test", "MEMBER")
	_, owner2Tok := createUser(org2ID, "owner@dash2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)
	wlSvc := worklogs.NewService(worklogs.NewPostgresStore(pool), rbacSvc, aud)
	dashSvc := dashboards.NewService(dashboards.NewPostgresStore(pool, wlSvc), rbacSvc)
	dashH := dashboards.NewHandler(dashSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/dashboards/me", guard("read", "reports", rbac.ScopeOwn, dashH.GetMyDashboard))
	mux.Handle("GET /api/v1/dashboards/projects/{id}", guard("read", "reports", rbac.ScopeOwn, dashH.GetProjectDashboard))

	doReq := func(target, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	privProj, _ := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "PRV", Name: "Private Dashboard Project", Visibility: "PRIVATE", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	_, _ = taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: privProj.ID, Title: "Private Task", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: owner1ID},
	}, tasks.RequestMeta{})

	pubProj, _ := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "KPI", Name: "Public KPI Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	tDone, _ := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: pubProj.ID, Title: "Completed KPI Task", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	doneSt := "DONE"
	_, _ = taskSvc.UpdateAssigneeProgress(ctx, org1ID, mem1ID, tDone.ID, mem1ID, tasks.UpdateAssigneeStatusInput{Status: &doneSt}, tasks.RequestMeta{})

	timestampProj, err := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "TSD", Name: "Timestamp Dashboard Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	if err != nil {
		t.Fatalf("create timestamp project: %v", err)
	}
	now := time.Now().UTC()
	startAt := now.Add(time.Hour)
	dueSoonAt := now.Add(24 * time.Hour)
	if _, err := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: timestampProj.ID, Title: "Timestamp due soon", StartAt: &startAt, DueAt: &dueSoonAt,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{}); err != nil {
		t.Fatalf("create due-soon task: %v", err)
	}
	overdueAt := now.Add(-time.Hour)
	overdueTask, err := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: timestampProj.ID, Title: "Timestamp overdue",
		DueAt:  &overdueAt,
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create overdue task: %v", err)
	}

	// Non-member cannot view PRIVATE project KPIs -> 403
	if rr := doReq("/api/v1/dashboards/projects/"+privProj.ID, mem1Tok); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-member on private project dashboard, got %d", rr.Code)
	}
	// Cross-org -> 404
	if rr := doReq("/api/v1/dashboards/projects/"+pubProj.ID, owner2Tok); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404, got %d", rr.Code)
	}
	// Owner views KPI project -> 200 with 1 completed task
	rr := doReq("/api/v1/dashboards/projects/"+pubProj.ID, owner1Tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /dashboards/projects/{id} failed: %d %s", rr.Code, rr.Body.String())
	}
	var kpis dashboards.ProjectKPIs
	_ = json.Unmarshal(rr.Body.Bytes(), &kpis)
	if kpis.TotalTasks != 1 || kpis.CompletedTasks != 1 {
		t.Fatalf("expected 1/1 KPI tasks, got %+v", kpis)
	}
	// Personal dashboard includes exact timestamp deadlines and classifies them by timestamp.
	rr = doReq("/api/v1/dashboards/me", mem1Tok)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /dashboards/me failed: %d %s", rr.Code, rr.Body.String())
	}
	var personal dashboards.PersonalDashboard
	if err := json.Unmarshal(rr.Body.Bytes(), &personal); err != nil {
		t.Fatal(err)
	}
	foundDueSoon, foundOverdue := false, false
	for _, task := range personal.MyTasks {
		if task.Title == "Timestamp due soon" && (task.StartAt == nil || task.DueAt == nil) {
			t.Fatalf("dashboard task is missing timestamps: %+v", task)
		}
	}
	for _, task := range personal.DueSoonTasks {
		if task.Title == "Timestamp due soon" && task.StartAt != nil && task.DueAt != nil {
			foundDueSoon = true
		}
	}
	for _, task := range personal.OverdueTasks {
		if task.ID == overdueTask.ID && task.DueAt != nil {
			foundOverdue = true
		}
	}
	if !foundDueSoon || !foundOverdue {
		t.Fatalf("expected timestamp-classified dashboard tasks; dueSoon=%v overdue=%v dashboard=%+v", foundDueSoon, foundOverdue, personal)
	}
}
