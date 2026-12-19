package org_test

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
	"wmp/internal/helpers"
	"wmp/internal/org"
	"wmp/internal/rbac"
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

func TestOrgCRUDMembersDirectoryPaginationAndCrossOrgIsolation(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{
		Env:       "test",
		JWTSecret: "org-integration-secret-at-least-32-chars",
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("OrgM2-1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("OrgM2-2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM program_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM programs WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM group_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM groups WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM team_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM teams WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM department_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM departments WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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
		`, orgID, email, roleName+" Person").Scan(&uid); err != nil {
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

	_, owner1Tok := createUser(org1ID, "owner@o1.test", "OWNER")
	_, manager1Tok := createUser(org1ID, "manager@o1.test", "MANAGER")
	member1ID, member1Tok := createUser(org1ID, "member@o1.test", "MEMBER")
	_, guest1Tok := createUser(org1ID, "guest@o1.test", "GUEST")
	_, owner2Tok := createUser(org2ID, "owner@o2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(auth.NewService(auth.NewPostgresStore(pool), nil, aud, cfg), cfg, logger)
	orgSvc := org.NewService(org.NewPostgresStore(pool), rbacSvc, aud)
	orgH := org.NewHandler(orgSvc, logger)

	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/departments", guard("read", "teams", rbac.ScopeTeam, orgH.ListDepartments))
	mux.Handle("POST /api/v1/departments", ownerAdmin(orgH.CreateDepartment))
	mux.Handle("GET /api/v1/departments/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetDepartment))
	mux.Handle("GET /api/v1/teams", guard("read", "teams", rbac.ScopeTeam, orgH.ListTeams))
	mux.Handle("POST /api/v1/teams", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateTeam))
	mux.Handle("GET /api/v1/teams/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetTeam))
	mux.Handle("POST /api/v1/teams/{id}/members", guard("update", "teams", rbac.ScopeDepartment, orgH.AddTeamMember))
	mux.Handle("GET /api/v1/teams/{id}/members", guard("read", "teams", rbac.ScopeTeam, orgH.ListTeamMembers))
	mux.Handle("DELETE /api/v1/teams/{id}/members/{userId}", guard("update", "teams", rbac.ScopeDepartment, orgH.RemoveTeamMember))
	mux.Handle("POST /api/v1/groups", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateGroup))
	mux.Handle("GET /api/v1/groups/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetGroup))
	mux.Handle("POST /api/v1/programs", guard("create", "teams", rbac.ScopeDepartment, orgH.CreateProgram))
	mux.Handle("GET /api/v1/programs/{id}", guard("read", "teams", rbac.ScopeTeam, orgH.GetProgram))
	mux.Handle("GET /api/v1/users", guard("read", "users", rbac.ScopeTeam, orgH.ListUsers))
	mux.Handle("POST /api/v1/users/{id}/deactivate", guard("update", "users", rbac.ScopeDepartment, orgH.DeactivateUser))
	root := helpers.RequestID(mux)

	doReq := func(method, path, tok, body string) *httptest.ResponseRecorder {
		var b *bytes.Buffer
		if body != "" {
			b = bytes.NewBufferString(body)
		} else {
			b = bytes.NewBuffer(nil)
		}
		req := httptest.NewRequest(method, path, b)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	// 1. Department tree + team + group + program creation in org1
	if rec := doReq(http.MethodPost, "/api/v1/departments", manager1Tok, `{"name":"Manager department"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected MANAGER department creation to be forbidden, got %d: %s", rec.Code, rec.Body.String())
	}
	rec := doReq(http.MethodPost, "/api/v1/departments", owner1Tok, `{"name":"Technology"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create dept = %d: %s", rec.Code, rec.Body.String())
	}
	var dept org.Department
	_ = json.Unmarshal(rec.Body.Bytes(), &dept)

	rec = doReq(http.MethodPost, "/api/v1/teams", owner1Tok, fmt.Sprintf(`{"name":"Golang Team","departmentId":%q}`, dept.ID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create team = %d: %s", rec.Code, rec.Body.String())
	}
	var team org.Team
	_ = json.Unmarshal(rec.Body.Bytes(), &team)

	if rec = doReq(http.MethodPost, "/api/v1/teams/"+team.ID+"/members", owner1Tok, fmt.Sprintf(`{"userId":%q}`, member1ID)); rec.Code != http.StatusCreated {
		t.Fatalf("add team member = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = doReq(http.MethodGet, "/api/v1/teams/"+team.ID+"/members", owner1Tok, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("list team members = %d: %s", rec.Code, rec.Body.String())
	}

	rec = doReq(http.MethodPost, "/api/v1/groups", owner1Tok, `{"name":"Odoo Interns"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d: %s", rec.Code, rec.Body.String())
	}
	var grp org.Group
	_ = json.Unmarshal(rec.Body.Bytes(), &grp)

	rec = doReq(http.MethodPost, "/api/v1/programs", owner1Tok, `{"name":"Cohort 1","startDate":"2026-11-16","endDate":"2027-02-05","status":"ACTIVE"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create program = %d: %s", rec.Code, rec.Body.String())
	}
	var prog org.Program
	_ = json.Unmarshal(rec.Body.Bytes(), &prog)

	// 2. People directory: GUEST receives 403, OWNER receives paginated list with total count
	if rec = doReq(http.MethodGet, "/api/v1/users", guest1Tok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for GUEST /users, got %d", rec.Code)
	}
	if rec = doReq(http.MethodGet, "/api/v1/users?page=1&pageSize=2&sort=-createdAt", owner1Tok, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":3`) {
		t.Fatalf("expected total:3 on org1 /users, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Cross-organization isolation: org2 owner gets 404 (not 403) on org1 dept, team, group, program, and empty org2 list
	for _, p := range []string{
		"/api/v1/departments/" + dept.ID,
		"/api/v1/teams/" + team.ID,
		"/api/v1/groups/" + grp.ID,
		"/api/v1/programs/" + prog.ID,
	} {
		if rec = doReq(http.MethodGet, p, owner2Tok, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 cross-org GET %s, got %d", p, rec.Code)
		}
	}
	if rec = doReq(http.MethodGet, "/api/v1/teams", owner2Tok, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":0`) {
		t.Fatalf("expected total:0 on org2 /teams, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Member cannot create departments (403)
	if rec = doReq(http.MethodPost, "/api/v1/departments", member1Tok, `{"name":"Forbidden"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for MEMBER creating department, got %d", rec.Code)
	}

	// 5. Deactivate user preserves history and sets DEACTIVATED
	if rec = doReq(http.MethodPost, "/api/v1/users/"+member1ID+"/deactivate", owner1Tok, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"DEACTIVATED"`) {
		t.Fatalf("expected DEACTIVATED user, got %d: %s", rec.Code, rec.Body.String())
	}
}
