package projects_test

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
	"wmp/internal/projects"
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

func TestProjectsIntegrationVisibilityMembersMilestonesAndCrossOrg(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "proj-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("ProjOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("ProjOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM milestones WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_counters WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_categories WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, owner1Tok := createUser(org1ID, "owner@p1.test", "OWNER")
	_, manager1Tok := createUser(org1ID, "manager@p1.test", "MANAGER")
	member1ID, member1Tok := createUser(org1ID, "member@p1.test", "MEMBER")
	_, guest1Tok := createUser(org1ID, "guest@p1.test", "GUEST")
	_, owner2Tok := createUser(org2ID, "owner@p2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(auth.NewService(auth.NewPostgresStore(pool), nil, aud, cfg), cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	projH := projects.NewHandler(projSvc, logger)

	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}

	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/project-categories", guard("create", "projects", rbac.ScopeDepartment, projH.CreateCategory))
	mux.Handle("GET /api/v1/projects", guard("read", "projects", rbac.ScopeProject, projH.ListProjects))
	mux.Handle("POST /api/v1/projects", ownerAdmin(projH.CreateProject))
	mux.Handle("GET /api/v1/projects/{id}", guard("read", "projects", rbac.ScopeProject, projH.GetProject))
	mux.Handle("PATCH /api/v1/projects/{id}", authH.RequireAuth(http.HandlerFunc(projH.UpdateProject)))
	mux.Handle("POST /api/v1/projects/{id}/members", authH.RequireAuth(http.HandlerFunc(projH.AddMember)))
	mux.Handle("POST /api/v1/projects/{id}/milestones", authH.RequireAuth(http.HandlerFunc(projH.CreateMilestone)))
	mux.Handle("GET /api/v1/projects/{id}/milestones", guard("read", "projects", rbac.ScopeProject, projH.ListMilestones))
	root := helpers.RequestID(mux)

	doReq := func(method, path, tok, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create category & PRIVATE project
	rec := doReq(http.MethodPost, "/api/v1/project-categories", owner1Tok, `{"name":"Golang"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create category = %d: %s", rec.Code, rec.Body.String())
	}
	var cat projects.Category
	_ = json.Unmarshal(rec.Body.Bytes(), &cat)

	if rec = doReq(http.MethodPost, "/api/v1/projects", manager1Tok, `{"key":"MGR","name":"Manager project","visibility":"COMPANY"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected MANAGER project creation to be forbidden, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/v1/projects", owner1Tok, fmt.Sprintf(`{"key":"ERP","name":"ERP Core","categoryId":%q,"visibility":"PRIVATE","status":"ACTIVE"}`, cat.ID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project = %d: %s", rec.Code, rec.Body.String())
	}
	var privProj projects.Project
	_ = json.Unmarshal(rec.Body.Bytes(), &privProj)

	// COMPANY visibility alone does not grant access or reveal projects in list totals.
	companyProj, err := projSvc.CreateProject(ctx, org1ID, owner1ID, projects.CreateProjectInput{
		Key: "COMP", Name: "Unassigned Company Project", Visibility: "COMPANY",
	}, projects.RequestMeta{})
	if err != nil {
		t.Fatalf("create COMPANY project: %v", err)
	}
	if rec = doReq(http.MethodGet, "/api/v1/projects/"+companyProj.ID, member1Tok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected unassigned member denied on COMPANY project, got %d", rec.Code)
	}
	rec = doReq(http.MethodGet, "/api/v1/projects", member1Tok, "")
	var memberProjects projects.ProjectsPage
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &memberProjects) != nil || memberProjects.Total != 0 {
		t.Fatalf("expected empty accessible project list and total, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. AT-08: Non-member in org1 denied 403 on PRIVATE project; guest also denied
	if rec = doReq(http.MethodGet, "/api/v1/projects/"+privProj.ID, member1Tok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("AT-08: expected 403 for non-member on PRIVATE project, got %d", rec.Code)
	}
	if rec = doReq(http.MethodGet, "/api/v1/projects/"+privProj.ID, guest1Tok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("AT-08: expected 403 for guest on PRIVATE project, got %d", rec.Code)
	}

	// 3. Cross-org owner gets 404 (not 403)
	if rec = doReq(http.MethodGet, "/api/v1/projects/"+privProj.ID, owner2Tok, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-org GET project, got %d", rec.Code)
	}

	// 4. Add member1 as MANAGER on this project (FR-RBAC-03) -> now member1 can read project AND create milestone
	if rec = doReq(http.MethodPost, "/api/v1/projects/"+privProj.ID+"/members", owner1Tok, fmt.Sprintf(`{"userId":%q,"roleName":"MANAGER"}`, member1ID)); rec.Code != http.StatusCreated {
		t.Fatalf("add project member = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = doReq(http.MethodGet, "/api/v1/projects/"+privProj.ID, member1Tok, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after adding member, got %d", rec.Code)
	}
	if rec = doReq(http.MethodPost, "/api/v1/projects/"+privProj.ID+"/milestones", member1Tok, `{"name":"M1 Launch","dueDate":"2026-12-31"}`); rec.Code != http.StatusCreated {
		t.Fatalf("expected project MANAGER member to create milestone, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Optimistic concurrency: stale version returns 409
	if rec = doReq(http.MethodPatch, "/api/v1/projects/"+privProj.ID, owner1Tok, `{"name":"ERP Core v2","version":1}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on version 1 update, got %d", rec.Code)
	}
	if rec = doReq(http.MethodPatch, "/api/v1/projects/"+privProj.ID, owner1Tok, `{"name":"Stale","version":1}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale version update, got %d", rec.Code)
	}
}
