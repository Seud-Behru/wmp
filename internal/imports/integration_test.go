package imports_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/audit"
	"wmp/internal/auth"
	"wmp/internal/config"
	"wmp/internal/imports"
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

func TestImportsDryRunCommitIdempotencyRollbackAndCrossOrg(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "imports-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("ImpOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("ImpOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM assessment_scores WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM assessment_participants WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM assessments WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM assessment_templates WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM import_idempotency_keys WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM import_batches WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM score_entries WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM work_logs WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM task_assignees WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM tasks WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_counters WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM projects WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM project_categories WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM program_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM programs WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM group_members WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM groups WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	_, admin1Tok := createUser(org1ID, "admin@imp1.test", "ADMIN")
	_, manager1Tok := createUser(org1ID, "manager@imp1.test", "MANAGER")
	_, mem1Tok := createUser(org1ID, "mem@imp1.test", "MEMBER")
	_, admin2Tok := createUser(org2ID, "admin@imp2.test", "ADMIN")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	impSvc := imports.NewService(imports.NewPostgresStore(pool), aud)
	impH := imports.NewHandler(impSvc, logger)

	mux := http.NewServeMux()
	guard := func(action, resource, scope string, fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequirePermission(rbacSvc, action, resource, scope)(fn))
	}
	ownerAdmin := func(fn http.HandlerFunc) http.Handler {
		return authH.RequireAuth(rbac.RequireOrganizationOwnerOrAdmin(rbacSvc)(fn))
	}
	mux.Handle("POST /api/v1/imports", ownerAdmin(impH.Upload))
	mux.Handle("GET /api/v1/imports/{id}", guard("read", "imports", rbac.ScopeOrganization, impH.GetBatch))
	mux.Handle("POST /api/v1/imports/{id}/commit", ownerAdmin(impH.Commit))
	mux.Handle("POST /api/v1/imports/{id}/rollback", ownerAdmin(impH.Rollback))

	rawXLSX, err := os.ReadFile(filepath.Join("..", "..", "Intern_Training_Tracker.xlsx"))
	if err != nil {
		t.Fatalf("read sample workbook: %v", err)
	}

	uploadWorkbook := func(tok string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "Intern_Training_Tracker.xlsx")
		_, _ = fw.Write(rawXLSX)
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/imports", &body)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	doReq := func(method, path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// Non-admin denied 403
	if rr := uploadWorkbook(mem1Tok); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member uploading import, got %d", rr.Code)
	}
	if rr := uploadWorkbook(manager1Tok); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for MANAGER uploading import, got %d", rr.Code)
	}

	// 1. Dry-run upload writes 0 projects
	rr := uploadWorkbook(admin1Tok)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /imports failed: %d %s", rr.Code, rr.Body.String())
	}
	var batch1 imports.ImportBatch
	_ = json.Unmarshal(rr.Body.Bytes(), &batch1)
	if batch1.Status != imports.StatusDryRun || !batch1.ValidationReport.Valid {
		t.Fatalf("expected valid DRY_RUN batch, got %+v", batch1)
	}
	if rr := doReq(http.MethodPost, "/api/v1/imports/"+batch1.ID+"/commit", manager1Tok); rr.Code != http.StatusForbidden {
		t.Fatalf("expected MANAGER provisioning commit to be forbidden, got %d: %s", rr.Code, rr.Body.String())
	}
	var projCnt int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1::uuid`, org1ID).Scan(&projCnt)
	if projCnt != 0 {
		t.Fatalf("dry run must write 0 projects, got %d", projCnt)
	}

	// Cross-org GET -> 404
	reqCross := httptest.NewRequest(http.MethodGet, "/api/v1/imports/"+batch1.ID, nil)
	reqCross.Header.Set("Authorization", "Bearer "+admin2Tok)
	rrCross := httptest.NewRecorder()
	mux.ServeHTTP(rrCross, reqCross)
	if rrCross.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404, got %d", rrCross.Code)
	}

	// 2. Commit batch -> creates 4 interns, 6 projects, 26 tasks, logs, Week 1 estimated avg=75
	reqCommit := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+batch1.ID+"/commit", nil)
	reqCommit.Header.Set("Authorization", "Bearer "+admin1Tok)
	rrCommit := httptest.NewRecorder()
	mux.ServeHTTP(rrCommit, reqCommit)
	if rrCommit.Code != http.StatusOK {
		t.Fatalf("POST /imports/{id}/commit failed: %d %s", rrCommit.Code, rrCommit.Body.String())
	}
	_ = json.Unmarshal(rrCommit.Body.Bytes(), &batch1)
	if batch1.ReconciliationReport == nil || !batch1.ReconciliationReport.Matched || batch1.ReconciliationReport.CommittedWeek1GroupAverage != 75 {
		t.Fatalf("AT-22 expected matched reconciliation with Week 1 avg 75, got %+v", batch1.ReconciliationReport)
	}

	// Check FR-EVL-14 is_estimated = true & no passwords imported
	var estCnt, pwCnt int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM score_entries WHERE org_id = $1::uuid AND is_estimated = true`, org1ID).Scan(&estCnt)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE org_id = $1::uuid AND password_hash IS NOT NULL AND email LIKE '%@simbatech.local'`, org1ID).Scan(&pwCnt)
	if estCnt != 4 || pwCnt != 0 {
		t.Fatalf("expected 4 estimated scores and 0 password hashes, got est=%d pw=%d", estCnt, pwCnt)
	}

	// 3. Re-running same workbook commits 0 duplicate projects/tasks (idempotency FR-IMP-05)
	rr2 := uploadWorkbook(admin1Tok)
	var batch2 imports.ImportBatch
	_ = json.Unmarshal(rr2.Body.Bytes(), &batch2)
	reqCommit2 := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+batch2.ID+"/commit", nil)
	reqCommit2.Header.Set("Authorization", "Bearer "+admin1Tok)
	rrCommit2 := httptest.NewRecorder()
	mux.ServeHTTP(rrCommit2, reqCommit2)
	_ = json.Unmarshal(rrCommit2.Body.Bytes(), &batch2)
	if batch2.ReconciliationReport.ReusedCounts["tasks"] != 26 || batch2.ReconciliationReport.CommittedCounts["tasks"] != 0 {
		t.Fatalf("expected 26 reused tasks & 0 duplicates on re-import, got %+v", batch2.ReconciliationReport)
	}

	// 4. Rollback batch1 cleanly reverts untouched batch1 rows
	reqRB := httptest.NewRequest(http.MethodPost, "/api/v1/imports/"+batch1.ID+"/rollback", nil)
	reqRB.Header.Set("Authorization", "Bearer "+admin1Tok)
	rrRB := httptest.NewRecorder()
	mux.ServeHTTP(rrRB, reqRB)
	if rrRB.Code != http.StatusOK {
		t.Fatalf("rollback failed: %d %s", rrRB.Code, rrRB.Body.String())
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1::uuid`, org1ID).Scan(&projCnt)
	if projCnt != 0 {
		t.Fatalf("expected 0 projects remaining after rollback, got %d", projCnt)
	}
}
