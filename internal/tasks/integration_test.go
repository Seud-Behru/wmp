package tasks_test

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
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/org"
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

func TestTasksIntegrationConcurrencyCompletionRulesLateJoinersAndHierarchy(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "tasks-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("TaskOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("TaskOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_history WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_checklists WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM group_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM groups WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, owner1Tok := createUser(org1ID, "owner@t1.test", "OWNER")
	memberAID, memberATok := createUser(org1ID, "mema@t1.test", "MEMBER")
	memberBID, memberBTok := createUser(org1ID, "memb@t1.test", "MEMBER")
	lateJoinerID, _ := createUser(org1ID, "late@t1.test", "MEMBER")
	_, owner2Tok := createUser(org2ID, "owner@t2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)

	orgSvc := org.NewService(org.NewPostgresStore(pool), rbacSvc, aud)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)
	orgSvc.SetLateJoinerHook(taskSvc)
	taskH := tasks.NewHandler(taskSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/tasks", guard("read", "tasks", rbac.ScopeProject, taskH.ListTasks))
	mux.Handle("POST /api/v1/tasks", guard("create", "tasks", rbac.ScopeProject, taskH.CreateTask))
	mux.Handle("PATCH /api/v1/tasks/bulk", guard("update", "tasks", rbac.ScopeTeam, taskH.BulkUpdate))
	mux.Handle("GET /api/v1/tasks/{id}", guard("read", "tasks", rbac.ScopeProject, taskH.GetTask))
	mux.Handle("PATCH /api/v1/tasks/{id}", guard("update", "tasks", rbac.ScopeOwn, taskH.UpdateTask))
	mux.Handle("DELETE /api/v1/tasks/{id}", guard("delete", "tasks", rbac.ScopeTeam, taskH.ArchiveTask))
	mux.Handle("PUT /api/v1/tasks/{id}/assignees", guard("update", "tasks", rbac.ScopeOwn, taskH.AssignTask))
	mux.Handle("PATCH /api/v1/tasks/{id}/assignees/{userId}", guard("update", "tasks", rbac.ScopeOwn, taskH.UpdateAssigneeProgress))
	mux.Handle("DELETE /api/v1/tasks/{id}/assignees/{userId}", guard("update", "tasks", rbac.ScopeOwn, taskH.RemoveAssignee))
	mux.Handle("GET /api/v1/tasks/{id}/checklists", guard("read", "tasks", rbac.ScopeProject, taskH.ListChecklists))
	mux.Handle("POST /api/v1/tasks/{id}/checklists", guard("update", "tasks", rbac.ScopeOwn, taskH.CreateChecklist))
	mux.Handle("GET /api/v1/tasks/{id}/history", guard("read", "tasks", rbac.ScopeProject, taskH.ListHistory))
	mux.Handle("GET /api/v1/me/tasks", guard("read", "tasks", rbac.ScopeProject, taskH.ListMyTasks))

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

	projAll, err := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "CONC", Name: "Concurrency All Done", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	if err != nil {
		t.Fatalf("create project all_done: %v", err)
	}
	projAny, err := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "ANYP", Name: "Any Done Project", Visibility: "COMPANY", CompletionRule: "ANY_DONE",
	}, projects.RequestMeta{})
	if err != nil {
		t.Fatalf("create project any_done: %v", err)
	}
	if _, err := projSvc.AddMember(ctx, org1ID, owner1ID, projAll.ID, projects.AddProjectMemberInput{UserID: memberAID}, projects.RequestMeta{}); err != nil {
		t.Fatalf("add memberA to project: %v", err)
	}

	// Members may create only self-assigned tasks; indirect groups are validated after expansion.
	rr := doReq(http.MethodPost, "/api/v1/tasks", memberATok, tasks.CreateTaskInput{
		ProjectID: projAll.ID, Title: "Self-assigned member task",
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: memberAID},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("member self-assignment failed: %d %s", rr.Code, rr.Body.String())
	}
	var selfTask tasks.Task
	if err := json.Unmarshal(rr.Body.Bytes(), &selfTask); err != nil || len(selfTask.Assignees) != 1 || selfTask.Assignees[0].UserID != memberAID {
		t.Fatalf("expected exactly the member as assignee, got %+v err=%v", selfTask.Assignees, err)
	}
	var seqBefore, seqAfter int
	if err := pool.QueryRow(ctx, `SELECT last_seq FROM project_counters WHERE project_id = $1::uuid`, projAll.ID).Scan(&seqBefore); err != nil {
		t.Fatalf("read project sequence before denied request: %v", err)
	}
	if rr := doReq(http.MethodPost, "/api/v1/tasks", memberATok, tasks.CreateTaskInput{
		ProjectID: projAll.ID, Title: "Assign another member",
		Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: memberBID},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected forbidden when member assigns another user, got %d: %s", rr.Code, rr.Body.String())
	}
	if err := pool.QueryRow(ctx, `SELECT last_seq FROM project_counters WHERE project_id = $1::uuid`, projAll.ID).Scan(&seqAfter); err != nil || seqAfter != seqBefore {
		t.Fatalf("unauthorized task creation consumed sequence: before=%d after=%d err=%v", seqBefore, seqAfter, err)
	}
	taskGroup, err := orgSvc.CreateGroup(ctx, org1ID, owner1ID, org.CreateGroupInput{Name: "Mixed member task group"}, org.RequestMeta{})
	if err != nil {
		t.Fatalf("create mixed task group: %v", err)
	}
	for _, uid := range []string{memberAID, memberBID} {
		if err := orgSvc.AddGroupMember(ctx, org1ID, owner1ID, taskGroup.ID, uid, org.RequestMeta{}); err != nil {
			t.Fatalf("add group member: %v", err)
		}
	}
	if rr := doReq(http.MethodPost, "/api/v1/tasks", memberATok, tasks.CreateTaskInput{
		ProjectID: projAll.ID, Title: "Assign group members",
		Assign: &tasks.AssignTaskInput{Mode: "GROUP", TargetID: taskGroup.ID},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected forbidden when resolved group includes another user, got %d: %s", rr.Code, rr.Body.String())
	}

	// Department heads and team leads may assign within their persisted scope only.
	scopeDept, err := orgSvc.CreateDepartment(ctx, org1ID, owner1ID, org.CreateDepartmentInput{Name: "Task Assignment Scope"}, org.RequestMeta{})
	if err != nil {
		t.Fatalf("create task assignment department: %v", err)
	}
	scopeTeam, err := orgSvc.CreateTeam(ctx, org1ID, owner1ID, org.CreateTeamInput{Name: "Task Assignment Team", DepartmentID: &scopeDept.ID}, org.RequestMeta{})
	if err != nil {
		t.Fatalf("create task assignment team: %v", err)
	}
	if err := orgSvc.AddDepartmentMember(ctx, org1ID, owner1ID, scopeDept.ID, memberAID, org.RequestMeta{}); err != nil {
		t.Fatalf("add department assignee: %v", err)
	}
	if err := orgSvc.AddTeamMember(ctx, org1ID, owner1ID, scopeTeam.ID, memberAID, org.RequestMeta{}); err != nil {
		t.Fatalf("add team assignee: %v", err)
	}
	var deptHeadID, teamLeadID, deptHeadRoleID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, status, email_verified_at)
		VALUES ($1::uuid, $2, 'Department Head', 'ACTIVE', now()) RETURNING id::text
	`, org1ID, fmt.Sprintf("dept-head-%d@tasks.test", time.Now().UnixNano())).Scan(&deptHeadID); err != nil {
		t.Fatalf("insert department head: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO roles (org_id, name, is_system) VALUES ($1::uuid, 'DEPARTMENT_HEAD', false) RETURNING id::text
	`, org1ID).Scan(&deptHeadRoleID); err != nil {
		t.Fatalf("insert department head role: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO role_permissions (role_id, permission_id, scope)
		SELECT $1::uuid, id, 'PROJECT' FROM permissions WHERE resource = 'tasks' AND action = 'create'
	`, deptHeadRoleID); err != nil {
		t.Fatalf("grant department head task creation: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type, scope_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'DEPARTMENT', $4::uuid)
	`, org1ID, deptHeadID, deptHeadRoleID, scopeDept.ID); err != nil {
		t.Fatalf("assign department head role: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE departments SET head_id = $2::uuid WHERE id = $1::uuid`, scopeDept.ID, deptHeadID); err != nil {
		t.Fatalf("set department head: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, status, email_verified_at)
		VALUES ($1::uuid, $2, 'Team Lead', 'ACTIVE', now()) RETURNING id::text
	`, org1ID, fmt.Sprintf("team-lead-%d@tasks.test", time.Now().UnixNano())).Scan(&teamLeadID); err != nil {
		t.Fatalf("insert team lead: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type, scope_id)
		SELECT $1::uuid, $2::uuid, id, 'TEAM', $3::uuid FROM roles WHERE is_system = true AND name = 'TEAM_LEAD'
	`, org1ID, teamLeadID, scopeTeam.ID); err != nil {
		t.Fatalf("assign team lead role: %v", err)
	}
	for _, entry := range []struct {
		userID string
		role   string
	}{
		{deptHeadID, "department head"},
		{teamLeadID, "team lead"},
	} {
		if _, err := projSvc.AddMember(ctx, org1ID, owner1ID, projAll.ID, projects.AddProjectMemberInput{UserID: entry.userID}, projects.RequestMeta{}); err != nil {
			t.Fatalf("add %s to project: %v", entry.role, err)
		}
	}
	deptHeadTok, _ := auth.SignAccessToken(cfg.JWTSecret, deptHeadID, org1ID, time.Now().UTC(), 15*time.Minute)
	teamLeadTok, _ := auth.SignAccessToken(cfg.JWTSecret, teamLeadID, org1ID, time.Now().UTC(), 15*time.Minute)
	for _, tc := range []struct {
		name  string
		token string
		allow bool
	}{
		{"department head in scope", deptHeadTok, true},
		{"team lead in scope", teamLeadTok, true},
	} {
		rr := doReq(http.MethodPost, "/api/v1/tasks", tc.token, tasks.CreateTaskInput{
			ProjectID: projAll.ID, Title: tc.name,
			Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: memberAID},
		})
		if rr.Code != http.StatusCreated {
			t.Fatalf("%s could not assign within scope: %d %s", tc.name, rr.Code, rr.Body.String())
		}
	}
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"department head outside scope", deptHeadTok},
		{"team lead outside scope", teamLeadTok},
	} {
		rr := doReq(http.MethodPost, "/api/v1/tasks", tc.token, tasks.CreateTaskInput{
			ProjectID: projAll.ID, Title: tc.name,
			Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: memberBID},
		})
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected %s assignment denied, got %d: %s", tc.name, rr.Code, rr.Body.String())
		}
	}

	// 1. 50 concurrent task creations -> 50 unique keys CONC-1..CONC-50
	const totalConcurrent = 50
	keys := make(chan string, totalConcurrent)
	errs := make(chan error, totalConcurrent)
	var wg sync.WaitGroup
	for i := 0; i < totalConcurrent; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rr = doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
				ProjectID: projAll.ID,
				Title:     fmt.Sprintf("Concurrent task %d", idx),
			})
			if rr.Code != http.StatusCreated {
				errs <- fmt.Errorf("status %d: %s", rr.Code, rr.Body.String())
				return
			}
			var tk tasks.Task
			if err := json.Unmarshal(rr.Body.Bytes(), &tk); err != nil {
				errs <- err
				return
			}
			keys <- tk.Key
		}(i)
	}
	wg.Wait()
	close(keys)
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent create failed: %v", e)
	}
	seen := make(map[string]bool)
	for k := range keys {
		if seen[k] {
			t.Fatalf("duplicate generated task key: %s", k)
		}
		seen[k] = true
	}
	if len(seen) != totalConcurrent {
		t.Fatalf("expected %d unique keys, got %d", totalConcurrent, len(seen))
	}

	// 2. AT-01: ALL_DONE stays IN_PROGRESS until all active assignees are DONE
	rr = doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
		ProjectID: projAll.ID,
		Title:     "All Done Rule Task",
		Assign:    &tasks.AssignTaskInput{Mode: "SELECTED", UserIds: []string{memberAID, memberBID}},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create AT-01 task: %d %s", rr.Code, rr.Body.String())
	}
	var tAll tasks.Task
	_ = json.Unmarshal(rr.Body.Bytes(), &tAll)

	rr = doReq(http.MethodPatch, "/api/v1/tasks/"+tAll.ID+"/assignees/"+memberAID, memberATok, map[string]any{"status": "DONE"})
	if rr.Code != http.StatusOK {
		t.Fatalf("memberA DONE failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &tAll)
	if tAll.Status != "IN_PROGRESS" {
		t.Fatalf("AT-01 expected IN_PROGRESS after 1 of 2 DONE, got %s", tAll.Status)
	}

	rr = doReq(http.MethodPatch, "/api/v1/tasks/"+tAll.ID+"/assignees/"+memberBID, memberBTok, map[string]any{"status": "DONE"})
	if rr.Code != http.StatusOK {
		t.Fatalf("memberB DONE failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &tAll)
	if tAll.Status != "DONE" {
		t.Fatalf("AT-01 expected DONE after 2 of 2 DONE, got %s", tAll.Status)
	}

	// Cross-org GET must return 404
	if rr := doReq(http.MethodGet, "/api/v1/tasks/"+tAll.ID, owner2Tok, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404, got %d", rr.Code)
	}

	// 3. AT-02: ANY_DONE becomes DONE when first assignee finishes
	rr = doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
		ProjectID: projAny.ID,
		Title:     "Any Done Rule Task",
		Assign:    &tasks.AssignTaskInput{Mode: "SELECTED", UserIds: []string{memberAID, memberBID}},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create AT-02 task: %d %s", rr.Code, rr.Body.String())
	}
	var tAny tasks.Task
	_ = json.Unmarshal(rr.Body.Bytes(), &tAny)

	rr = doReq(http.MethodPatch, "/api/v1/tasks/"+tAny.ID+"/assignees/"+memberAID, memberATok, map[string]any{"status": "DONE"})
	if rr.Code != http.StatusOK {
		t.Fatalf("AT-02 memberA DONE failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &tAny)
	if tAny.Status != "DONE" {
		t.Fatalf("AT-02 expected DONE when first assignee finishes, got %s", tAny.Status)
	}

	// 4. AT-03: Late joiner hook via org.Service.AddGroupMember
	grp, err := orgSvc.CreateGroup(ctx, org1ID, owner1ID, org.CreateGroupInput{Name: "Ops Late Joiners"}, org.RequestMeta{})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := orgSvc.AddGroupMember(ctx, org1ID, owner1ID, grp.ID, memberAID, org.RequestMeta{}); err != nil {
		t.Fatalf("add initial group member: %v", err)
	}
	includeLate := true
	rr = doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
		ProjectID: projAll.ID,
		Title:     "Group Late Joiner Task",
		Assign:    &tasks.AssignTaskInput{Mode: "GROUP", TargetID: grp.ID, IncludeLateJoiners: &includeLate},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create group task: %d %s", rr.Code, rr.Body.String())
	}
	var tGroup tasks.Task
	_ = json.Unmarshal(rr.Body.Bytes(), &tGroup)

	if err := orgSvc.AddGroupMember(ctx, org1ID, owner1ID, grp.ID, lateJoinerID, org.RequestMeta{}); err != nil {
		t.Fatalf("add late joiner to group: %v", err)
	}
	rr = doReq(http.MethodGet, "/api/v1/tasks/"+tGroup.ID, owner1Tok, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get group task: %d", rr.Code)
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &tGroup)
	foundLate := false
	for _, a := range tGroup.Assignees {
		if a.UserID == lateJoinerID && a.WithdrawnAt == nil {
			foundLate = true
		}
	}
	if !foundLate {
		t.Fatalf("AT-03 expected late joiner %s in assignees, got %+v", lateJoinerID, tGroup.Assignees)
	}

	// 5. Subtask depth 0..5 allowed, depth 6 rejected with 422
	parentID := tAll.ID
	for d := 1; d <= 5; d++ {
		rr := doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
			ProjectID: projAll.ID,
			ParentID:  &parentID,
			Title:     fmt.Sprintf("Subtask depth %d", d),
		})
		if rr.Code != http.StatusCreated {
			t.Fatalf("expected depth %d subtask created, got %d %s", d, rr.Code, rr.Body.String())
		}
		var sub tasks.Task
		_ = json.Unmarshal(rr.Body.Bytes(), &sub)
		parentID = sub.ID
	}
	if rr := doReq(http.MethodPost, "/api/v1/tasks", owner1Tok, tasks.CreateTaskInput{
		ProjectID: projAll.ID,
		ParentID:  &parentID,
		Title:     "Too deep subtask",
	}); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected depth 6 rejected with 422, got %d", rr.Code)
	}

	// 6. Optimistic version conflict & /me/tasks + history
	staleTitle := "Stale Update"
	if rr := doReq(http.MethodPatch, "/api/v1/tasks/"+tAll.ID, owner1Tok, tasks.UpdateTaskInput{
		Title:   &staleTitle,
		Version: 999,
	}); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 version conflict, got %d %s", rr.Code, rr.Body.String())
	}

	if rr := doReq(http.MethodGet, "/api/v1/me/tasks?view=all", memberATok, nil); rr.Code != http.StatusOK {
		t.Fatalf("GET /me/tasks failed: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(http.MethodGet, "/api/v1/tasks/"+tAll.ID+"/history", owner1Tok, nil); rr.Code != http.StatusOK {
		t.Fatalf("GET /tasks/{id}/history failed: %d %s", rr.Code, rr.Body.String())
	}
}
