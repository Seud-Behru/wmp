package invitations_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/invitations"
	"wmp/internal/mailer"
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

func TestInvitationsPostgresAndAuditIntegration(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	var orgID, deptID, teamID, adminID, managerID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("Inv Org %d", time.Now().UnixNano())).Scan(&orgID); err != nil {
		t.Fatalf("insert org: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM invitations WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM refresh_tokens WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM team_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM department_members WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM teams WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM departments WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM user_roles WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM users WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cctx, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	if err := pool.QueryRow(ctx, `INSERT INTO users (org_id, email, full_name, status, email_verified_at) VALUES ($1::uuid, 'admin@inv.test', 'Admin', 'ACTIVE', now()) RETURNING id::text`, orgID).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (org_id, user_id, role_id, scope_type) SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = 'ADMIN'`, orgID, adminID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (org_id, email, full_name, status, email_verified_at) VALUES ($1::uuid, 'manager@inv.test', 'Manager', 'ACTIVE', now()) RETURNING id::text`, orgID).Scan(&managerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (org_id, user_id, role_id, scope_type) SELECT $1::uuid, $2::uuid, id, 'ORGANIZATION' FROM roles WHERE is_system = true AND name = 'MANAGER'`, orgID, managerID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO departments (org_id, name) VALUES ($1::uuid, 'Engineering') RETURNING id::text`, orgID).Scan(&deptID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO teams (org_id, department_id, name) VALUES ($1::uuid, $2::uuid, 'Platform') RETURNING id::text`, orgID, deptID).Scan(&teamID); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Env: "test", JWTSecret: "inv-integration-secret-at-least-32-chars",
		AccessTokenTTL: 15 * time.Minute, RefreshTokenTTL: 7 * 24 * time.Hour,
		FrontendURL: "https://app.simbatech.et", InviteMinTTL: time.Hour, InviteMaxTTL: 90 * 24 * time.Hour,
	}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	fm := &mailer.FakeMailer{}
	aud := &audit.Store{DB: pool, Logger: logger}
	authSvc := auth.NewService(auth.NewPostgresStore(pool), fm, aud, cfg)
	authH := auth.NewHandler(authSvc, cfg, logger)
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	rbacH := rbac.NewHandler(rbacSvc, logger)
	invSvc := invitations.NewService(invitations.NewPostgresStore(pool), authSvc, fm, aud, cfg, logger)
	invH := invitations.NewHandler(invSvc, authH, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/register", authH.Register)
	mux.HandleFunc("GET /api/v1/invitations/validate", invH.Validate)
	mux.HandleFunc("POST /api/v1/auth/accept-invite", invH.AcceptInvite)
	mux.Handle("GET /api/v1/me/permissions", authH.RequireAuth(http.HandlerFunc(rbacH.MePermissions)))
	mux.Handle("POST /api/v1/invitations", authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(http.HandlerFunc(invH.Create))))
	mux.Handle("GET /api/v1/invitations", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "read", "invitations", rbac.ScopeDepartment)(http.HandlerFunc(invH.List))))
	mux.Handle("POST /api/v1/invitations/{id}/resend", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "update", "invitations", rbac.ScopeDepartment)(http.HandlerFunc(invH.Resend))))
	mux.Handle("DELETE /api/v1/invitations/{id}", authH.RequireAuth(rbac.RequirePermission(rbacSvc, "delete", "invitations", rbac.ScopeDepartment)(http.HandlerFunc(invH.Revoke))))

	adminTok, err := auth.SignAccessToken(cfg.JWTSecret, adminID, orgID, time.Now().UTC(), 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	managerTok, err := auth.SignAccessToken(cfg.JWTSecret, managerID, orgID, time.Now().UTC(), 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, path, tok string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	assertInviteProblem := func(rr *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		var problem struct {
			Code   string `json:"code"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &problem); err != nil {
			t.Fatalf("decode problem response: %v; body=%s", err, rr.Body.String())
		}
		if rr.Code != status || problem.Status != status || problem.Code != code {
			t.Fatalf("expected %s (%d), got HTTP %d: %s", code, status, rr.Code, rr.Body.String())
		}
	}
	assertValidateError := func(token string, status int, code string) {
		t.Helper()
		path := "/api/v1/invitations/validate"
		if token != "" {
			path += "?token=" + url.QueryEscape(token)
		}
		assertInviteProblem(doReq(http.MethodGet, path, "", nil), status, code)
	}
	assertAcceptError := func(token string, status int, code string) {
		t.Helper()
		rr := doReq(http.MethodPost, "/api/v1/auth/accept-invite", "", map[string]any{
			"token": token, "fullName": "Intern One", "password": "StrongPassword#2026", "confirmPassword": "StrongPassword#2026",
		})
		assertInviteProblem(rr, status, code)
	}

	// 1. Public /auth/register returns 403
	if rr := doReq(http.MethodPost, "/api/v1/auth/register", "", map[string]any{"email": "x@y.com", "fullName": "Test", "password": "StrongPassword#2026"}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /auth/register, got %d", rr.Code)
	}

	// 2. Broad manager permissions do not authorize employee invitation.
	exp1 := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	if rr := doReq(http.MethodPost, "/api/v1/invitations", managerTok, map[string]any{
		"email": "manager-invite@inv.test", "role": "INTERN", "departmentId": deptID, "expiresAt": exp1,
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("expected MANAGER invitation to be forbidden, got %d: %s", rr.Code, rr.Body.String())
	}

	// Only organization administrators may create invitations.
	rr := doReq(http.MethodPost, "/api/v1/invitations", adminTok, map[string]any{
		"email": "newintern@inv.test", "role": "INTERN", "departmentId": deptID, "teamId": teamID, "expiresAt": exp1,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create invitation failed: %d %s", rr.Code, rr.Body.String())
	}
	assertValidateError("", http.StatusNotFound, "NOT_FOUND")
	assertAcceptError("", http.StatusNotFound, "NOT_FOUND")
	assertValidateError("unknown-invitation-token", http.StatusNotFound, "NOT_FOUND")
	assertAcceptError("unknown-invitation-token", http.StatusNotFound, "NOT_FOUND")
	var created invitations.Invitation
	_ = json.Unmarshal(rr.Body.Bytes(), &created)

	// 3. Extract token, resend, confirm old token invalid and new token validates
	extractTok := func() string {
		msg, ok := fm.Last()
		if !ok {
			t.Fatal("expected invite email")
		}
		body := msg.TextBody
		for _, line := range strings.Split(body, "\n") {
			if strings.Contains(line, "/accept-invite?token=") {
				u, _ := url.Parse(strings.TrimSpace(line))
				return u.Query().Get("token")
			}
		}
		t.Fatalf("no token in email: %s", body)
		return ""
	}
	tok1 := extractTok()

	exp2 := time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339)
	if rr := doReq(http.MethodPost, "/api/v1/invitations/"+created.ID+"/resend", adminTok, map[string]any{"expiresAt": exp2}); rr.Code != http.StatusOK {
		t.Fatalf("resend failed: %d %s", rr.Code, rr.Body.String())
	}
	tok2 := extractTok()

	if rr := doReq(http.MethodGet, "/api/v1/invitations/validate?token="+url.QueryEscape(tok1), "", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected old token 404, got %d", rr.Code)
	} else {
		assertInviteProblem(rr, http.StatusNotFound, "NOT_FOUND")
	}
	if rr := doReq(http.MethodGet, "/api/v1/invitations/validate?token="+url.QueryEscape(tok2), "", nil); rr.Code != http.StatusOK {
		t.Fatalf("expected valid token 200, got %d %s", rr.Code, rr.Body.String())
	} else {
		var validated invitations.ValidateInvitationResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &validated); err != nil || validated.Role != "INTERN" {
			t.Fatalf("expected validated invitation role INTERN, got %+v err=%v", validated, err)
		}
	}

	// 4. Reject unknown field email in accept-invite
	if rr := doReq(http.MethodPost, "/api/v1/auth/accept-invite", "", map[string]any{
		"token": tok2, "email": "spoof@evil.test", "fullName": "Intern One", "password": "StrongPassword#2026", "confirmPassword": "StrongPassword#2026",
	}); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting email field on accept-invite, got %d", rr.Code)
	}

	// 5. Accept invite creates ACTIVE user, role, dept/team memberships, and session
	rr = doReq(http.MethodPost, "/api/v1/auth/accept-invite", "", map[string]any{
		"token": tok2, "fullName": "Intern One", "password": "StrongPassword#2026", "confirmPassword": "StrongPassword#2026",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("accept-invite failed: %d %s", rr.Code, rr.Body.String())
	}
	var tokRes auth.AuthTokensResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &tokRes)
	if tokRes.AccessToken == "" || tokRes.User.Email != "newintern@inv.test" {
		t.Fatalf("unexpected accept-invite tokens: %+v", tokRes)
	}
	assertValidateError(tok2, http.StatusConflict, "INVITE_ALREADY_ACCEPTED")
	assertAcceptError(tok2, http.StatusConflict, "INVITE_ALREADY_ACCEPTED")

	// Revoked tokens report the same explicit state through both endpoints.
	revokedExpiresAt := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	rr = doReq(http.MethodPost, "/api/v1/invitations", adminTok, map[string]any{
		"email": "revoked@inv.test", "role": "EMPLOYEE", "departmentId": deptID, "expiresAt": revokedExpiresAt,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create revoked-state invitation failed: %d %s", rr.Code, rr.Body.String())
	}
	revokedTok := extractTok()
	var revoked invitations.Invitation
	if err := json.Unmarshal(rr.Body.Bytes(), &revoked); err != nil {
		t.Fatal(err)
	}
	if rr := doReq(http.MethodDelete, "/api/v1/invitations/"+revoked.ID, adminTok, nil); rr.Code != http.StatusOK {
		t.Fatalf("revoke invitation failed: %d %s", rr.Code, rr.Body.String())
	}
	assertValidateError(revokedTok, http.StatusGone, "INVITE_REVOKED")
	assertAcceptError(revokedTok, http.StatusGone, "INVITE_REVOKED")

	// Expired tokens report the explicit expiry state through both endpoints.
	expiredExpiresAt := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	rr = doReq(http.MethodPost, "/api/v1/invitations", adminTok, map[string]any{
		"email": "expired@inv.test", "role": "EMPLOYEE", "departmentId": deptID, "expiresAt": expiredExpiresAt,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create expired-state invitation failed: %d %s", rr.Code, rr.Body.String())
	}
	expiredTok := extractTok()
	var expired invitations.Invitation
	if err := json.Unmarshal(rr.Body.Bytes(), &expired); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE invitations SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, expired.ID); err != nil {
		t.Fatalf("expire invitation fixture: %v", err)
	}
	assertValidateError(expiredTok, http.StatusGone, "INVITE_EXPIRED")
	assertAcceptError(expiredTok, http.StatusGone, "INVITE_EXPIRED")

	// Verify GET /me/permissions returns INTERN role & permissions
	rr = doReq(http.MethodGet, "/api/v1/me/permissions", tokRes.AccessToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /me/permissions failed: %d %s", rr.Code, rr.Body.String())
	}
	var perms rbac.EffectivePermissions
	_ = json.Unmarshal(rr.Body.Bytes(), &perms)
	if perms.Role != "INTERN" || len(perms.Permissions) == 0 {
		t.Fatalf("expected INTERN role & permissions, got %+v", perms)
	}

	// Verify GET /invitations?status=ACCEPTED shows accepted invite
	rr = doReq(http.MethodGet, "/api/v1/invitations?status=ACCEPTED", adminTok, nil)
	var accepted invitations.PagedInvitations
	if err := json.Unmarshal(rr.Body.Bytes(), &accepted); err != nil || rr.Code != http.StatusOK ||
		len(accepted.Items) == 0 || accepted.Items[0].Role != "INTERN" {
		t.Fatalf("expected ACCEPTED invitation with role INTERN, got %d %+v err=%v", rr.Code, accepted, err)
	}

	// Verify audit_log rows exist for create, resend, accept
	var auditCnt int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE org_id = $1::uuid AND entity = 'invitation'`, orgID).Scan(&auditCnt); err != nil || auditCnt < 3 {
		t.Fatalf("expected >= 3 invitation audit rows, got %d (err=%v)", auditCnt, err)
	}
}
