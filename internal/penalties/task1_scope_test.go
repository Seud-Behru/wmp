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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/helpers"
	"wmp/internal/org"
	"wmp/internal/penalties"
	"wmp/internal/rbac"
)

func penaltyFloat(v float64) *float64 { return &v }

func TestPenaltyIndividualScopePrecedenceAndDeptHeadLimits(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "task1-scope-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var orgID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("Task1Org-%d", time.Now().UnixNano())).Scan(&orgID); err != nil {
		t.Fatalf("insert org: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM penalty_policies WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM work_logs WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM team_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM teams WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM department_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM departments WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM user_roles WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM users WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	createUser := func(email, fullName, status, roleName, scopeType string) (string, string) {
		var uid string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (org_id, email, full_name, status, email_verified_at)
			VALUES ($1::uuid, $2, $3, $4, now())
			RETURNING id::text
		`, orgID, email, fullName, status).Scan(&uid); err != nil {
			t.Fatalf("insert user %s: %v", email, err)
		}
		if roleName != "" {
			if _, err := pool.Exec(ctx, `
				INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
				SELECT $1::uuid, $2::uuid, id, $4 FROM roles WHERE is_system = true AND name = $3
			`, orgID, uid, roleName, scopeType); err != nil {
				t.Fatalf("assign role %s: %v", roleName, err)
			}
		}

		tok, _ := auth.SignAccessToken(cfg.JWTSecret, uid, orgID, time.Now().UTC(), 15*time.Minute)
		return uid, tok
	}

	ownerID, ownerTok := createUser("owner@task1.test", "Owner User", "ACTIVE", "OWNER", "ORGANIZATION")
	headID, headTok := createUser("head@task1.test", "Head User", "ACTIVE", "DEPARTMENT_HEAD", "DEPARTMENT")
	deptMemberID, _ := createUser("deptmem@task1.test", "Abebe Kebede", "ACTIVE", "EMPLOYEE", "ORGANIZATION")
	otherUserID, _ := createUser("other@task1.test", "Other User", "ACTIVE", "EMPLOYEE", "ORGANIZATION")
	inactiveUserID, _ := createUser("inactive@task1.test", "Inactive User", "INVITED", "", "")

	var dept1ID, dept2ID, team1ID, team2ID, proj1ID, taskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO departments (org_id, name, head_id) VALUES ($1::uuid, 'Backend', $2::uuid) RETURNING id::text
	`, orgID, headID).Scan(&dept1ID); err != nil {
		t.Fatalf("insert dept1: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO departments (org_id, name) VALUES ($1::uuid, 'Sales') RETURNING id::text
	`, orgID).Scan(&dept2ID); err != nil {
		t.Fatalf("insert dept2: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO department_members (org_id, department_id, user_id) VALUES ($1::uuid, $2::uuid, $3::uuid)
	`, orgID, dept1ID, deptMemberID); err != nil {
		t.Fatalf("insert dept1 member: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO teams (org_id, department_id, name) VALUES ($1::uuid, $2::uuid, 'API Team') RETURNING id::text
	`, orgID, dept1ID).Scan(&team1ID); err != nil {
		t.Fatalf("insert team1: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO teams (org_id, department_id, name) VALUES ($1::uuid, $2::uuid, 'Outbound Team') RETURNING id::text
	`, orgID, dept2ID).Scan(&team2ID); err != nil {
		t.Fatalf("insert team2: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO team_members (org_id, team_id, user_id) VALUES ($1::uuid, $2::uuid, $3::uuid)
	`, orgID, team1ID, deptMemberID); err != nil {
		t.Fatalf("insert team1 member: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO projects (org_id, key, name, department_id, team_id, owner_id, status, visibility)
		VALUES ($1::uuid, 'PEN', 'Penalty Proj', $2::uuid, $3::uuid, $4::uuid, 'ACTIVE', 'COMPANY')
		RETURNING id::text
	`, orgID, dept1ID, team1ID, ownerID).Scan(&proj1ID); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO tasks (org_id, project_id, seq, title, created_by)
		VALUES ($1::uuid, $2::uuid, 1, 'Policy resolution task', $3::uuid)
		RETURNING id::text
	`, orgID, proj1ID, ownerID).Scan(&taskID); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO task_assignees (org_id, task_id, user_id, source)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'MANUAL')
	`, orgID, taskID, deptMemberID); err != nil {
		t.Fatalf("assign task: %v", err)
	}

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	penStore := penalties.NewPostgresStore(pool)
	penSvc := penalties.NewService(penStore, rbacSvc, aud)
	penH := penalties.NewHandler(penSvc, logger)
	orgSvc := org.NewService(org.NewPostgresStore(pool), rbacSvc, aud)
	orgH := org.NewHandler(orgSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/penalty-policies", guard("read", "penalty_policies", rbac.ScopeDepartment, penH.ListPolicies))
	mux.Handle("POST /api/v1/penalty-policies", guard("create", "penalty_policies", rbac.ScopeDepartment, penH.CreatePolicy))
	mux.Handle("PATCH /api/v1/penalty-policies/{id}", guard("update", "penalty_policies", rbac.ScopeDepartment, penH.UpdatePolicy))
	mux.Handle("GET /api/v1/departments", guard("read", "teams", rbac.ScopeTeam, orgH.ListDepartments))
	mux.Handle("GET /api/v1/teams", guard("read", "teams", rbac.ScopeTeam, orgH.ListTeams))
	mux.Handle("GET /api/v1/users", guard("read", "users", rbac.ScopeTeam, orgH.ListUsers))

	doReq := func(method, path, tok string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	cases := []struct {
		name     string
		token    string
		payload  penalties.CreatePolicyInput
		wantCode int
		wantName string
	}{
		{
			name:  "owner creates inactive user target -> 422",
			token: ownerTok,
			payload: penalties.CreatePolicyInput{
				Name: "Bad User", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "USER", TargetUserID: &inactiveUserID, Active: true,
			},
			wantCode: http.StatusUnprocessableEntity,
		},
		{
			name:  "user scope rejects department id as a user target -> 422",
			token: ownerTok,
			payload: penalties.CreatePolicyInput{
				Name: "Wrong Scope Target", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "USER", TargetUserID: &dept1ID, Active: true,
			},
			wantCode: http.StatusUnprocessableEntity,
		},
		{
			name:  "head creates ORG policy -> 403",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Head Org", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "ORG", Active: true,
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:  "head creates policy for other department -> 403",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Other Dept", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "DEPARTMENT", AppliesToID: &dept2ID, Active: true,
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:  "head creates policy for other team -> 403",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Other Team", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "TEAM", AppliesToID: &team2ID, Active: true,
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:  "head creates policy for other user -> 403",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Other User", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "USER", TargetUserID: &otherUserID, Active: true,
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:  "head creates policy for own department -> 201",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Backend Dept Policy", Mode: "FLAT", Amount: 2, MaxPenalty: penaltyFloat(10),
				AppliesToType: "DEPARTMENT", AppliesToID: &dept1ID, Active: true,
			},
			wantCode: http.StatusCreated,
			wantName: "Backend",
		},
		{
			name:  "head creates policy for own team -> 201",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "API Team Policy", Mode: "FLAT", Amount: 3, MaxPenalty: penaltyFloat(15),
				AppliesToType: "TEAM", AppliesToID: &team1ID, Active: true,
			},
			wantCode: http.StatusCreated,
			wantName: "API Team",
		},
		{
			name:  "head creates policy for own dept member -> 201",
			token: headTok,
			payload: penalties.CreatePolicyInput{
				Name: "Member Individual Policy", Mode: "FLAT", Amount: 4, MaxPenalty: penaltyFloat(20),
				AppliesToType: "USER", TargetUserID: &deptMemberID, Active: true,
			},
			wantCode: http.StatusCreated,
			wantName: "Abebe Kebede",
		},
	}

	createdByName := map[string]penalties.PenaltyPolicy{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doReq(http.MethodPost, "/api/v1/penalty-policies", tc.token, tc.payload)
			if rr.Code != tc.wantCode {
				t.Fatalf("got status %d, want %d: %s", rr.Code, tc.wantCode, rr.Body.String())
			}
			if rr.Code == http.StatusCreated {
				var p penalties.PenaltyPolicy
				if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil {
					t.Fatalf("decode policy: %v", err)
				}
				if p.TargetName == nil || *p.TargetName != tc.wantName {
					t.Fatalf("expected TargetName %q, got %v", tc.wantName, p.TargetName)
				}
				createdByName[p.Name] = p
			}
		})
	}

	// Verify picker endpoints scope DEPARTMENT_HEAD to their own department only.
	rrDept := doReq(http.MethodGet, "/api/v1/departments", headTok, nil)
	if rrDept.Code != http.StatusOK {
		t.Fatalf("GET /departments status %d: %s", rrDept.Code, rrDept.Body.String())
	}
	var deptPage helpers.PagedResult[org.Department]
	_ = json.Unmarshal(rrDept.Body.Bytes(), &deptPage)
	if deptPage.Total != 1 || deptPage.Items[0].ID != dept1ID {
		t.Fatalf("expected only Backend dept for dept head, got %+v", deptPage)
	}

	rrTeams := doReq(http.MethodGet, "/api/v1/teams", headTok, nil)
	if rrTeams.Code != http.StatusOK {
		t.Fatalf("GET /teams status %d: %s", rrTeams.Code, rrTeams.Body.String())
	}
	var teamPage helpers.PagedResult[org.Team]
	_ = json.Unmarshal(rrTeams.Body.Bytes(), &teamPage)
	if teamPage.Total != 1 || teamPage.Items[0].ID != team1ID {
		t.Fatalf("expected only API Team for dept head, got %+v", teamPage)
	}

	rrUsers := doReq(http.MethodGet, "/api/v1/users?q=Abebe&status=ACTIVE", headTok, nil)
	if rrUsers.Code != http.StatusOK {
		t.Fatalf("GET /users status %d: %s", rrUsers.Code, rrUsers.Body.String())
	}
	var userPage helpers.PagedResult[org.UserRecord]
	_ = json.Unmarshal(rrUsers.Body.Bytes(), &userPage)
	if userPage.Total != 1 || userPage.Items[0].ID != deptMemberID {
		t.Fatalf("expected only Abebe Kebede for dept head, got %+v", userPage)
	}

	// Precedence: USER > TEAM > DEPARTMENT > ORG, and inactive policies ignored.
	rrOrg := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
		Name: "Org Active Policy", Mode: "FLAT", Amount: 1, MaxPenalty: penaltyFloat(5),
		AppliesToType: "ORG", Active: true,
	})
	if rrOrg.Code != http.StatusCreated {
		t.Fatalf("create org policy: %d %s", rrOrg.Code, rrOrg.Body.String())
	}
	var orgPolicy penalties.PenaltyPolicy
	if err := json.Unmarshal(rrOrg.Body.Bytes(), &orgPolicy); err != nil {
		t.Fatalf("decode org policy: %v", err)
	}
	createdByName[orgPolicy.Name] = orgPolicy

	precedenceCases := []struct {
		name        string
		deactivate  string
		wantApplies string
		modelPolicy bool
	}{
		{name: "USER overrides TEAM DEPARTMENT and ORG", wantApplies: "USER", modelPolicy: true},
		{name: "inactive USER falls back to TEAM", deactivate: "Member Individual Policy", wantApplies: "TEAM"},
		{name: "inactive TEAM falls back to DEPARTMENT", deactivate: "API Team Policy", wantApplies: "DEPARTMENT"},
		{name: "inactive DEPARTMENT falls back to ORG default", deactivate: "Backend Dept Policy", wantApplies: "ORG"},
		{name: "inactive ORG policy is ignored", deactivate: "Org Active Policy"},
	}
	for _, tc := range precedenceCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.deactivate != "" {
				policy := createdByName[tc.deactivate]
				inactive := false
				token := headTok
				if tc.deactivate == "Org Active Policy" {
					token = ownerTok
				}
				rr := doReq(http.MethodPatch, "/api/v1/penalty-policies/"+policy.ID, token, penalties.UpdatePolicyInput{
					Active: &inactive, Version: policy.Version,
				})
				if rr.Code != http.StatusOK {
					t.Fatalf("deactivate policy: %d %s", rr.Code, rr.Body.String())
				}
			}
			got, err := penStore.ResolvePolicyForTask(ctx, orgID, taskID, proj1ID, deptMemberID, nil)
			if tc.wantApplies == "" {
				if err != nil || got != nil {
					t.Fatalf("expected no applicable policy, got %+v err=%v", got, err)
				}
				return
			}
			if err != nil || got == nil || got.AppliesToType != tc.wantApplies {
				t.Fatalf("expected %s policy to win, got %+v err=%v", tc.wantApplies, got, err)
			}
		})
	}

	createScopedPolicy := func(name, appliesType, appliesID string, projectID, policyTaskID *string) penalties.PenaltyPolicy {
		t.Helper()
		rr := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
			Name: name, Mode: "FIXED", Amount: 2, AppliesToType: appliesType,
			AppliesToID: &appliesID, ProjectID: projectID, TaskID: policyTaskID, Active: true,
		})
		if rr.Code != http.StatusCreated {
			t.Fatalf("create %s policy: %d %s", appliesType, rr.Code, rr.Body.String())
		}
		var policy penalties.PenaltyPolicy
		if err := json.Unmarshal(rr.Body.Bytes(), &policy); err != nil {
			t.Fatalf("decode %s policy: %v", appliesType, err)
		}
		return policy
	}

	projectPolicy := createScopedPolicy("Project scope policy", "PROJECT", proj1ID, nil, nil)
	if projectPolicy.TargetName == nil || *projectPolicy.TargetName != "Penalty Proj" ||
		projectPolicy.ProjectID == nil || *projectPolicy.ProjectID != proj1ID ||
		projectPolicy.ProjectName == nil || *projectPolicy.ProjectName != "Penalty Proj" {
		t.Fatalf("expected enriched project policy, got %+v", projectPolicy)
	}
	taskPolicy := createScopedPolicy("Task scope policy", "TASK", taskID, nil, nil)
	if taskPolicy.TaskID == nil || *taskPolicy.TaskID != taskID ||
		taskPolicy.TaskTitle == nil || *taskPolicy.TaskTitle != "PEN-1 · Policy resolution task" {
		t.Fatalf("expected enriched task policy, got %+v", taskPolicy)
	}

	var activityID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO work_logs (org_id, task_id, user_id, log_date, activity, hours, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, CURRENT_DATE, 'Completed API implementation and review', 1.00, 'DONE')
		RETURNING id::text
	`, orgID, taskID, deptMemberID).Scan(&activityID); err != nil {
		t.Fatalf("insert activity: %v", err)
	}
	activityPolicy := createScopedPolicy("Activity scope policy", "ACTIVITY", activityID, nil, nil)
	if activityPolicy.TargetName == nil || *activityPolicy.TargetName != "Completed API implementation and review" ||
		activityPolicy.ProjectID == nil || *activityPolicy.ProjectID != proj1ID ||
		activityPolicy.TaskID == nil || *activityPolicy.TaskID != taskID {
		t.Fatalf("expected enriched activity policy, got %+v", activityPolicy)
	}

	orgRequest := map[string]any{
		"name": "Nullable ORG cap", "mode": "PER_DAY", "amount": 1,
		"graceHours": 0, "maxPenalty": nil, "appliesToType": "ORG", "active": true,
	}
	rr := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, orgRequest)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create ORG policy with null maxPenalty: %d %s", rr.Code, rr.Body.String())
	}
	var orgNullablePolicy penalties.PenaltyPolicy
	if err := json.Unmarshal(rr.Body.Bytes(), &orgNullablePolicy); err != nil {
		t.Fatalf("decode nullable ORG policy: %v", err)
	}
	if orgNullablePolicy.MaxPenalty != nil || orgNullablePolicy.AppliesToID != nil {
		t.Fatalf("expected nullable ORG target and cap, got %+v", orgNullablePolicy)
	}
	omittedMaxPolicy := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
		Name: "Omitted ORG cap", Mode: "FLAT", Amount: 1, AppliesToType: "ORG", Active: true,
	})
	if omittedMaxPolicy.Code != http.StatusCreated {
		t.Fatalf("create ORG policy with omitted maxPenalty: %d %s", omittedMaxPolicy.Code, omittedMaxPolicy.Body.String())
	}

	userProject := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
		Name: "User project policy", Mode: "FIXED", Amount: 3, AppliesToType: "USER",
		TargetUserID: &deptMemberID, ProjectID: &proj1ID, Active: true,
	})
	if userProject.Code != http.StatusCreated {
		t.Fatalf("create USER+PROJECT policy: %d %s", userProject.Code, userProject.Body.String())
	}
	var userProjectPolicy penalties.PenaltyPolicy
	if err := json.Unmarshal(userProject.Body.Bytes(), &userProjectPolicy); err != nil {
		t.Fatalf("decode USER+PROJECT policy: %v", err)
	}
	userTask := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
		Name: "User task policy", Mode: "FIXED", Amount: 4, AppliesToType: "USER",
		TargetUserID: &deptMemberID, TaskID: &taskID, Active: true,
	})
	if userTask.Code != http.StatusCreated {
		t.Fatalf("create USER+TASK policy: %d %s", userTask.Code, userTask.Body.String())
	}
	var userTaskPolicy penalties.PenaltyPolicy
	if err := json.Unmarshal(userTask.Body.Bytes(), &userTaskPolicy); err != nil {
		t.Fatalf("decode USER+TASK policy: %v", err)
	}
	if userTaskPolicy.ProjectID == nil || *userTaskPolicy.ProjectID != proj1ID {
		t.Fatalf("expected USER+TASK scope to derive projectId, got %+v", userTaskPolicy)
	}
	resolved, err := penStore.ResolvePolicyForTask(ctx, orgID, taskID, proj1ID, deptMemberID, &activityID)
	if err != nil || resolved == nil || resolved.ID != userTaskPolicy.ID {
		t.Fatalf("expected USER+TASK policy to override USER+PROJECT and broader policies, got %+v err=%v", resolved, err)
	}

	var unassignedProjectID, unassignedTaskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO projects (org_id, key, name, owner_id, status)
		VALUES ($1::uuid, 'OTH', 'Unassigned Project', $2::uuid, 'ACTIVE')
		RETURNING id::text
	`, orgID, ownerID).Scan(&unassignedProjectID); err != nil {
		t.Fatalf("insert unassigned project: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO tasks (org_id, project_id, seq, title, created_by)
		VALUES ($1::uuid, $2::uuid, 1, 'Unassigned task', $3::uuid)
		RETURNING id::text
	`, orgID, proj1ID, ownerID).Scan(&unassignedTaskID); err != nil {
		t.Fatalf("insert unassigned task: %v", err)
	}
	for _, invalidTarget := range []struct {
		name      string
		projectID string
		taskID    string
	}{
		{name: "unassigned project", projectID: unassignedProjectID},
		{name: "unassigned task", taskID: unassignedTaskID},
	} {
		rr := doReq(http.MethodPost, "/api/v1/penalty-policies", ownerTok, penalties.CreatePolicyInput{
			Name: "Invalid " + invalidTarget.name, Mode: "FIXED", Amount: 1, AppliesToType: "USER",
			TargetUserID: &deptMemberID, ProjectID: optionalTestID(invalidTarget.projectID), TaskID: optionalTestID(invalidTarget.taskID),
		})
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for %s target, got %d %s", invalidTarget.name, rr.Code, rr.Body.String())
		}
		var problem helpers.ProblemDetail
		if err := json.Unmarshal(rr.Body.Bytes(), &problem); err != nil || len(problem.FieldErrors) == 0 {
			t.Fatalf("expected fieldErrors for %s target, got %+v err=%v", invalidTarget.name, problem, err)
		}
	}

	// Explicit nulls on PATCH remove an individual policy's project/task narrowing.
	rr = doReq(http.MethodPatch, "/api/v1/penalty-policies/"+userProjectPolicy.ID, ownerTok, map[string]any{
		"version": userProjectPolicy.Version, "projectId": nil, "taskId": nil,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("clear USER context: %d %s", rr.Code, rr.Body.String())
	}
	var genericUserPolicy penalties.PenaltyPolicy
	if err := json.Unmarshal(rr.Body.Bytes(), &genericUserPolicy); err != nil {
		t.Fatalf("decode cleared USER policy: %v", err)
	}
	if genericUserPolicy.ProjectID != nil || genericUserPolicy.TaskID != nil {
		t.Fatalf("expected USER policy to be broadened after null context update, got %+v", genericUserPolicy)
	}

	inactive := false
	for _, policy := range []penalties.PenaltyPolicy{
		projectPolicy, taskPolicy, activityPolicy, orgNullablePolicy, userTaskPolicy, genericUserPolicy,
	} {
		rr := doReq(http.MethodPatch, "/api/v1/penalty-policies/"+policy.ID, ownerTok, penalties.UpdatePolicyInput{
			Active: &inactive, Version: policy.Version,
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("patch %s policy: %d %s", policy.AppliesToType, rr.Code, rr.Body.String())
		}
	}
}

func optionalTestID(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func TestPenaltyScopeMigrationPreservesExistingPolicies(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	schema := fmt.Sprintf("penalty_migration_%d", time.Now().UnixNano())
	if _, err := tx.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL search_path TO `+schema); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `
		CREATE TABLE organizations (id uuid PRIMARY KEY);
		CREATE TABLE users (id uuid PRIMARY KEY, org_id uuid NOT NULL REFERENCES organizations(id));
		CREATE TABLE roles (id uuid PRIMARY KEY, name text NOT NULL);
		CREATE TABLE permissions (id uuid PRIMARY KEY, resource text NOT NULL, action text NOT NULL);
		CREATE TABLE role_permissions (role_id uuid, permission_id uuid, scope text);
		CREATE TABLE projects (id uuid PRIMARY KEY);
		CREATE TABLE tasks (id uuid PRIMARY KEY, project_id uuid NOT NULL REFERENCES projects(id));
		CREATE TABLE work_logs (id uuid PRIMARY KEY, task_id uuid NOT NULL REFERENCES tasks(id));
		CREATE TABLE penalty_policies (
			id uuid PRIMARY KEY,
			org_id uuid NOT NULL REFERENCES organizations(id),
			amount numeric(10,2) NOT NULL DEFAULT 1,
			max_penalty numeric(10,2) NOT NULL DEFAULT 5,
			applies_to_type text NOT NULL CHECK (applies_to_type IN ('ORGANIZATION', 'PROJECT', 'TEAM', 'PROGRAM')),
			applies_to_id uuid,
			active boolean NOT NULL DEFAULT false,
			is_default boolean NOT NULL DEFAULT false,
			CHECK ((applies_to_type = 'ORGANIZATION' AND applies_to_id IS NULL) OR
			       (applies_to_type <> 'ORGANIZATION' AND applies_to_id IS NOT NULL))
		);
		INSERT INTO organizations VALUES ('00000000-0000-0000-0000-000000000001');
		INSERT INTO projects VALUES ('00000000-0000-0000-0000-000000000031');
		INSERT INTO tasks VALUES ('00000000-0000-0000-0000-000000000041', '00000000-0000-0000-0000-000000000031');
		INSERT INTO work_logs VALUES ('00000000-0000-0000-0000-000000000051', '00000000-0000-0000-0000-000000000041');
		INSERT INTO penalty_policies (id, org_id, applies_to_type, applies_to_id, is_default) VALUES
			('00000000-0000-0000-0000-000000000011', '00000000-0000-0000-0000-000000000001', 'ORGANIZATION', NULL, true),
			('00000000-0000-0000-0000-000000000012', '00000000-0000-0000-0000-000000000001', 'PROJECT', '00000000-0000-0000-0000-000000000031', false);
	`)
	if err != nil {
		t.Fatal(err)
	}

	up, err := os.ReadFile(filepath.Join("..", "..", "migrations", "016_penalty_individual_scope.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("apply scope migration: %v", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM penalty_policies`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected both existing policies after migration, count=%d err=%v", count, err)
	}
	var migratedType string
	if err := tx.QueryRow(ctx, `SELECT applies_to_type FROM penalty_policies WHERE id = '00000000-0000-0000-0000-000000000011'`).Scan(&migratedType); err != nil || migratedType != "ORG" {
		t.Fatalf("expected existing organization policy to migrate to ORG, got %q err=%v", migratedType, err)
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "016_penalty_individual_scope.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("roll back scope migration: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM penalty_policies`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected both existing policies after rollback, count=%d err=%v", count, err)
	}

	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("reapply scope migration: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, org_id) VALUES
			('00000000-0000-0000-0000-000000000021', '00000000-0000-0000-0000-000000000001');
		INSERT INTO penalty_policies (id, org_id, applies_to_type, target_user_id) VALUES
			('00000000-0000-0000-0000-000000000013', '00000000-0000-0000-0000-000000000001', 'USER', '00000000-0000-0000-0000-000000000021');
		SAVEPOINT before_scope_rollback;
	`); err != nil {
		t.Fatal(err)
	}
	granularUp, err := os.ReadFile(filepath.Join("..", "..", "migrations", "020_granular_penalty_scopes.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(granularUp)); err != nil {
		t.Fatalf("apply granular scope migration: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO penalty_policies (id, org_id, applies_to_type, applies_to_id, project_id, task_id) VALUES
		  ('00000000-0000-0000-0000-000000000061', '00000000-0000-0000-0000-000000000001', 'TASK', '00000000-0000-0000-0000-000000000041', '00000000-0000-0000-0000-000000000031', '00000000-0000-0000-0000-000000000041'),
		  ('00000000-0000-0000-0000-000000000062', '00000000-0000-0000-0000-000000000001', 'ACTIVITY', '00000000-0000-0000-0000-000000000051', '00000000-0000-0000-0000-000000000031', '00000000-0000-0000-0000-000000000041');
		DELETE FROM penalty_policies
		WHERE id IN ('00000000-0000-0000-0000-000000000061', '00000000-0000-0000-0000-000000000062');
	`); err != nil {
		t.Fatalf("verify TASK and ACTIVITY policy constraints: %v", err)
	}
	granularDown, err := os.ReadFile(filepath.Join("..", "..", "migrations", "020_granular_penalty_scopes.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(granularDown)); err != nil {
		t.Fatalf("roll back granular scope migration: %v", err)
	}
	if _, err := tx.Exec(ctx, string(down)); err == nil {
		t.Fatal("expected rollback to reject loss of USER-scoped policies")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT before_scope_rollback`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM penalty_policies`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("expected rollback guard to preserve all policies, count=%d err=%v", count, err)
	}
}
