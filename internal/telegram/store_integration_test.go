package telegram

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTelegramLinkStoreLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://wmp:simba-tech@127.0.0.1:5433/wmp?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("skipping PostgreSQL integration test: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("skipping PostgreSQL integration test (unreachable): %v", err)
	}

	var orgID, userID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO organizations (name) VALUES ($1) RETURNING id::text
	`, fmt.Sprintf("TelegramTest-%d", time.Now().UnixNano())).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, status)
		VALUES ($1::uuid, $2, 'Telegram Test', 'ACTIVE')
		RETURNING id::text
	`, orgID, fmt.Sprintf("telegram-%d@example.test", time.Now().UnixNano())).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM outbox WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM notification_prefs WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM users WHERE org_id = $1::uuid`, orgID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	store := NewPostgresStore(pool)
	now := time.Now().UTC()
	tokenHash := fmt.Sprintf("telegram-link-hash-%d", now.UnixNano())
	if err := store.StartLink(ctx, orgID, userID, tokenHash, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if linked, err := store.IsLinked(ctx, orgID, userID); err != nil || linked {
		t.Fatalf("new account link status = %v, err=%v; want false", linked, err)
	}
	telegramUserID := now.UnixNano()
	chatID := telegramUserID + 1
	target, linked, err := store.CompleteLink(ctx, tokenHash, telegramUserID, chatID, "abebe_tg", now)
	if err != nil || !linked || target.OrgID != orgID || target.UserID != userID {
		t.Fatalf("complete account link = %+v, linked=%v, err=%v", target, linked, err)
	}
	if st, err := store.GetLinkStatus(ctx, orgID, userID); err != nil || !st.Linked || st.Username == nil || *st.Username != "@abebe_tg" || st.LinkedAt == nil {
		t.Fatalf("linked account status = %+v, err=%v; want linked with @abebe_tg", st, err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO notification_prefs (org_id, user_id, event_type, channel, enabled)
		VALUES ($1::uuid, $2::uuid, 'TASK_ASSIGNED', 'telegram', true)
	`, orgID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO outbox (org_id, recipient_user_id, event_type, channel, subject, body, status)
		VALUES ($1::uuid, $2::uuid, 'TASK_ASSIGNED', 'telegram', 'Assigned', 'Details', 'PENDING')
	`, orgID, userID); err != nil {
		t.Fatal(err)
	}
	if err := store.Unlink(ctx, orgID, userID); err != nil {
		t.Fatal(err)
	}
	if linked, err := store.IsLinked(ctx, orgID, userID); err != nil || linked {
		t.Fatalf("unlinked account status = %v, err=%v; want false", linked, err)
	}

	var prefEnabled bool
	if err := pool.QueryRow(ctx, `
		SELECT enabled FROM notification_prefs WHERE org_id = $1::uuid AND user_id = $2::uuid AND channel = 'telegram'
	`, orgID, userID).Scan(&prefEnabled); err != nil || prefEnabled {
		t.Fatalf("Telegram preference enabled=%v err=%v; want disabled", prefEnabled, err)
	}
	var outboxStatus string
	if err := pool.QueryRow(ctx, `
		SELECT status FROM outbox WHERE org_id = $1::uuid AND recipient_user_id = $2::uuid AND channel = 'telegram'
	`, orgID, userID).Scan(&outboxStatus); err != nil || outboxStatus != "SKIPPED" {
		t.Fatalf("Telegram outbox status=%q err=%v; want SKIPPED", outboxStatus, err)
	}
}
