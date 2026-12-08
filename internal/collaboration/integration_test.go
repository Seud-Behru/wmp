package collaboration_test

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
	"wmp/internal/collaboration"
	"wmp/internal/config"
	"wmp/internal/projects"
	"wmp/internal/rbac"
	"wmp/internal/tasks"
)

type auditAuthz struct {
	svc *rbac.Service
}

func (a auditAuthz) CanReadAudit(ctx context.Context, orgID, userID string) (bool, bool, error) {
	canOrg, err := a.svc.Can(ctx, userID, "read", "audit_log", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
	if err != nil || canOrg {
		return canOrg, canOrg, err
	}
	canDept, err := a.svc.Can(ctx, userID, "read", "audit_log", rbac.Scope{OrgID: orgID, Type: rbac.ScopeDepartment})
	return false, canDept, err
}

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

func TestCollaborationAndAuditIntegration(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "collab-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("CollabOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("CollabOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM notifications WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_comments WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, owner1Tok := createUser(org1ID, "owner@col1.test", "OWNER")
	mem1ID, mem1Tok := createUser(org1ID, "mem1@col1.test", "MEMBER")
	_, owner2Tok := createUser(org2ID, "owner@col2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)

	collabSvc := collaboration.NewService(collaboration.NewPostgresStore(pool), rbacSvc, aud)
	collabH := collaboration.NewHandler(collabSvc, logger)
	auditH := audit.NewHandler(audit.NewQueryStore(pool), func(c context.Context) (string, string, bool) {
		p, ok := auth.PrincipalFromContext(c)
		if !ok {
			return "", "", false
		}
		return p.UserID, p.OrgID, true
	}, auditAuthz{svc: rbacSvc}, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	mux.Handle("GET /api/v1/audit", guard("read", "audit_log", rbac.ScopeDepartment, auditH.SearchAudit))
	mux.Handle("GET /api/v1/tasks/{id}/comments", guard("read", "tasks", rbac.ScopeProject, collabH.ListComments))
	mux.Handle("POST /api/v1/tasks/{id}/comments", guard("update", "tasks", rbac.ScopeOwn, collabH.CreateComment))
	mux.Handle("GET /api/v1/tasks/{id}/activity", guard("read", "tasks", rbac.ScopeProject, collabH.ListActivity))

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
		Key: "COL", Name: "Collab Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})
	tk, _ := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Commentable Task", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})

	// Post comment with @mention email -> creates mention & notification
	rr := doReq(http.MethodPost, "/api/v1/tasks/"+tk.ID+"/comments", owner1Tok, collaboration.CreateCommentInput{
		Body: "Please review this task @mem1@col1.test",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST comment failed: %d %s", rr.Code, rr.Body.String())
	}
	var cmt collaboration.Comment
	_ = json.Unmarshal(rr.Body.Bytes(), &cmt)
	if len(cmt.Mentions) != 1 || cmt.Mentions[0] != mem1ID {
		t.Fatalf("expected mention resolved to %s, got %+v", mem1ID, cmt.Mentions)
	}

	// Activity feed combines history + comment
	rr = doReq(http.MethodGet, "/api/v1/tasks/"+tk.ID+"/activity", mem1Tok, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "COMMENT") {
		t.Fatalf("GET activity failed: %d %s", rr.Code, rr.Body.String())
	}

	// Audit endpoint: MEMBER denied 403, OWNER gets org audit entries, cross-org isolated
	if rr := doReq(http.MethodGet, "/api/v1/audit", mem1Tok, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member accessing /audit, got %d", rr.Code)
	}
	if rr := doReq(http.MethodGet, "/api/v1/audit?entity=task_comment", owner1Tok, nil); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "collaboration.comment_created") {
		t.Fatalf("expected audit search match for owner1, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doReq(http.MethodGet, "/api/v1/tasks/"+tk.ID+"/comments", owner2Tok, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404 on task comments, got %d", rr.Code)
	}
}
