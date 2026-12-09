package notifications_test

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
	"wmp/internal/mailer"
	"wmp/internal/notifications"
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

func TestNotificationsOutboxWorkerPrefsAndHooksIntegration(t *testing.T) {
	pool := connectPostgres(t)
	defer pool.Close()

	ctx := context.Background()
	cfg := &config.Config{Env: "test", JWTSecret: "notif-integration-secret-at-least-32-chars"}
	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))

	var org1ID, org2ID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("NotifOrg1-%d", time.Now().UnixNano())).Scan(&org1ID); err != nil {
		t.Fatalf("insert org1: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (name) VALUES ($1) RETURNING id::text`, fmt.Sprintf("NotifOrg2-%d", time.Now().UnixNano())).Scan(&org2ID); err != nil {
		t.Fatalf("insert org2: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cctx, `DELETE FROM audit_log WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM outbox WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM notification_prefs WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
		_, _ = pool.Exec(cctx, `DELETE FROM notifications WHERE org_id IN ($1::uuid, $2::uuid)`, org1ID, org2ID)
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

	owner1ID, _ := createUser(org1ID, "owner@n1.test", "OWNER")
	mem1ID, mem1Tok := createUser(org1ID, "mem1@n1.test", "MEMBER")
	_, owner2Tok := createUser(org2ID, "owner@n2.test", "OWNER")

	aud := &audit.Store{DB: pool, Logger: logger}
	rbacSvc := rbac.NewService(rbac.NewPostgresStore(pool), aud)
	authH := auth.NewHandler(nil, cfg, logger)
	projSvc := projects.NewService(projects.NewPostgresStore(pool), rbacSvc, aud)
	taskSvc := tasks.NewService(tasks.NewPostgresStore(pool), rbacSvc, aud)

	notifStore := notifications.NewPostgresStore(pool)
	notifSvc := notifications.NewService(notifStore, aud)
	bridge := notifications.NewEventBridge(notifSvc)
	taskSvc.SetNotifyHook(bridge)
	notifH := notifications.NewHandler(notifSvc, logger)

	fakeMail := &mailer.FakeMailer{}
	worker := notifications.NewWorker("int-worker", notifStore, notifSvc, fakeMail, logger)

	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/me/notifications", authH.RequireAuth(http.HandlerFunc(notifH.ListMyNotifications)))
	mux.Handle("PATCH /api/v1/me/notifications/{id}/read", authH.RequireAuth(http.HandlerFunc(notifH.MarkRead)))
	mux.Handle("POST /api/v1/me/notifications/read-all", authH.RequireAuth(http.HandlerFunc(notifH.MarkAllRead)))
	mux.Handle("GET /api/v1/me/notification-prefs", authH.RequireAuth(http.HandlerFunc(notifH.ListPrefs)))
	mux.Handle("PUT /api/v1/me/notification-prefs", authH.RequireAuth(http.HandlerFunc(notifH.UpsertPref)))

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
		Key: "NTF", Name: "Notifications Project", Visibility: "COMPANY", CompletionRule: "ALL_DONE",
	}, projects.RequestMeta{})

	// 1. Task creation triggers in_app + outbox email for mem1
	_, err := taskSvc.CreateTask(ctx, org1ID, owner1ID, tasks.CreateTaskInput{
		ProjectID: proj.ID, Title: "Assigned Notif Task", Assign: &tasks.AssignTaskInput{Mode: "ONE", UserID: mem1ID},
	}, tasks.RequestMeta{})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Outbox worker delivers email cleanly via Mailer interface
	processed, err := worker.ProcessOnce(ctx)
	if err != nil || processed != 1 || len(fakeMail.Messages) != 1 {
		t.Fatalf("expected worker to deliver 1 email, got processed=%d emails=%d err=%v", processed, len(fakeMail.Messages), err)
	}

	// 2. GET /me/notifications returns unread notification, cross-org mark-read -> 404, owner mark-read -> 200
	rr := doReq(http.MethodGet, "/api/v1/me/notifications?unreadOnly=true", mem1Tok, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /me/notifications failed: %d %s", rr.Code, rr.Body.String())
	}
	var page notifications.NotificationsPage
	_ = json.Unmarshal(rr.Body.Bytes(), &page)
	if page.UnreadCount != 1 || len(page.Items) != 1 {
		t.Fatalf("expected 1 unread notification, got %+v", page)
	}
	notifID := page.Items[0].ID

	if rr := doReq(http.MethodPatch, "/api/v1/me/notifications/"+notifID+"/read", owner2Tok, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected cross-org 404 on mark-read, got %d", rr.Code)
	}
	if rr := doReq(http.MethodPatch, "/api/v1/me/notifications/"+notifID+"/read", mem1Tok, nil); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on mark-read, got %d", rr.Code)
	}

	// 3. Preferences: security alert cannot be turned off (422); daily digest saved cleanly (200)
	if rr := doReq(http.MethodPut, "/api/v1/me/notification-prefs", mem1Tok, notifications.UpsertPrefInput{
		EventType: notifications.EventSecurityAlert, Channel: notifications.ChannelEmail, Enabled: false,
	}); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 disabling security notice, got %d", rr.Code)
	}
	if rr := doReq(http.MethodPut, "/api/v1/me/notification-prefs", mem1Tok, notifications.UpsertPrefInput{
		EventType: notifications.EventDailyDigest, Channel: notifications.ChannelEmail, Enabled: true, DigestFrequency: notifications.DigestDaily,
	}); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 saving daily digest pref, got %d %s", rr.Code, rr.Body.String())
	}
}
