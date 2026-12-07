package rbac_test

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

func TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{
		Env:             "test",
		JWTSecret:       "rbac-integration-secret-at-least-32-chars",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		DefaultOrgName:  "RBAC Test Org",
		DefaultTimezone: "Africa/Addis_Ababa",
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	// Create two isolated organizations for cross-org and first-user Owner tests
	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("RBAC Org1 %d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("RBAC Org2 %d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM user_roles WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM roles WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM users WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM organizations WHERE id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
	})

	createUserWithRole := func(orgID, email, roleName string) (string, string) {
		var userID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO users (org_id, email, full_name, status, email_verified_at)
			VALUES ($1::uuid, $2, $3, 'ACTIVE', now())
			RETURNING id::text
		`, orgID, email, roleName+" User").Scan(&userID); err != nil {
			t.Fatalf("insert user %s: %v", email, err)
		}
		if roleName != "" {
			if _, err := pool.Exec(ctx, `
				INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
				SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = $3
			`, orgID, userID, roleName); err != nil {
				t.Fatalf("assign role %s: %v", roleName, err)
			}
		}
		tok, err := auth.SignAccessToken(cfg.JWTSecret, userID, orgID, time.Now().UTC(), 15*time.Minute)
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		return userID, tok
	}

	ownerID, ownerTok := createUserWithRole(org1ID, "owner@org1.test", "OWNER")
	_, adminTok := createUserWithRole(org1ID, "admin@org1.test", "ADMIN")
	_, managerTok := createUserWithRole(org1ID, "manager@org1.test", "MANAGER")
	_, leadTok := createUserWithRole(org1ID, "lead@org1.test", "TEAM_LEAD")
	memberID, memberTok := createUserWithRole(org1ID, "member@org1.test", "MEMBER")
	_, guestTok := createUserWithRole(org1ID, "guest@org1.test", "GUEST")
	_, viewerTok := createUserWithRole(org1ID, "viewer@org1.test", "VIEWER")
	org2UserID, _ := createUserWithRole(org2ID, "user@org2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacStore := rbac.NewPostgresStore(pool)
	rbacSvc := rbac.NewService(rbacStore, aud)
	rbacH := rbac.NewHandler(rbacSvc, logger)
	authH := auth.NewHandler(auth.NewService(auth.NewPostgresStore(pool), nil, aud, cfg), cfg, logger)

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/me/permissions", authH.RequireAuth(http.HandlerFunc(rbacH.MePermissions)))
	mux.Handle("GET /api/v1/roles", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "read", "roles", rbac.ScopeOrganization)(http.HandlerFunc(rbacH.ListRoles))))
	mux.Handle("POST /api/v1/roles", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "create", "roles", rbac.ScopeOrganization)(http.HandlerFunc(rbacH.CreateRole))))
	mux.Handle("GET /api/v1/users/{id}/roles", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "read", "roles", rbac.ScopeOrganization)(http.HandlerFunc(rbacH.ListUserRoles))))
	mux.Handle("PUT /api/v1/users/{id}/roles", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "update", "roles", rbac.ScopeOrganization)(http.HandlerFunc(rbacH.AssignUserRole))))
	root := helpers.RequestID(mux)

	// 1. Every SRS role matrix check via Can(...)
	matrixTests := []struct {
		role     string
		tok      string
		canRead  bool // GET /roles
		canWrite bool // POST /roles
	}{
		{"OWNER", ownerTok, true, true},
		{"ADMIN", adminTok, true, true},
		{"MANAGER", managerTok, true, false},
		{"TEAM_LEAD", leadTok, false, false},
		{"MEMBER", memberTok, false, false},
		{"GUEST", guestTok, false, false},
		{"VIEWER", viewerTok, false, false},
	}

	for _, tc := range matrixTests {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/roles", nil)
		req.Header.Set("Authorization", "Bearer "+tc.tok)
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		wantRead := http.StatusForbidden
		if tc.canRead {
			wantRead = http.StatusOK
		}
		if rec.Code != wantRead {
			t.Fatalf("role %s GET /roles = %d, want %d", tc.role, rec.Code, wantRead)
		}

		body := fmt.Sprintf(`{"name":"CUSTOM_%s_%d","description":"Custom","permissions":[{"resource":"projects","action":"read","scope":"PROJECT"}]}`, tc.role, time.Now().UnixNano())
		req = httptest.NewRequest(http.MethodPost, "/api/v1/roles", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+tc.tok)
		rec = httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		wantWrite := http.StatusForbidden
		if tc.canWrite {
			wantWrite = http.StatusCreated
		}
		if rec.Code != wantWrite {
			t.Fatalf("role %s POST /roles = %d, want %d (%s)", tc.role, rec.Code, wantWrite, rec.Body.String())
		}
	}

	// 2. GET /api/v1/me/permissions returns caller's effective permissions
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me/permissions", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me/permissions = %d: %s", rec.Code, rec.Body.String())
	}
	var eff rbac.EffectivePermissions
	if err := json.Unmarshal(rec.Body.Bytes(), &eff); err != nil || eff.UserID != ownerID || len(eff.Permissions) == 0 {
		t.Fatalf("unexpected /me/permissions payload: %s", rec.Body.String())
	}

	// 3. Cross-organization isolation: Owner in org1 querying org2 user's roles gets 404 (not 403/200)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/users/"+org2UserID+"/roles", nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-org user roles lookup, got %d", rec.Code)
	}

	// 4. Same-org role assignment works for Owner
	assignBody := `{"roleName":"TEAM_LEAD","scopeType":"ORGANIZATION"}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/users/"+memberID+"/roles", bytes.NewBufferString(assignBody))
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec = httptest.NewRecorder()
	root.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 assigning role, got %d: %s", rec.Code, rec.Body.String())
	}
}
