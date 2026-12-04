package audit

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAuditStoreIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://wmp:simba-tech@127.0.0.1:5433/wmp?sslmode=disable"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("skipping integration test: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		t.Skipf("skipping integration test (postgres unreachable): %v", err)
	}

	logger := slog.New(slog.NewJSONHandler(&strings.Builder{}, nil))
	store := &Store{DB: pool, Logger: logger}

	if err := store.Record(ctx, Entry{
		Channel:   "system",
		Action:    "audit.integration_test",
		Entity:    "system",
		IP:        "127.0.0.1",
		RequestID: "req-test-1",
		After:     map[string]any{"ok": true},
	}); err != nil {
		t.Fatalf("record audit entry failed: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE request_id = $1`, "req-test-1").Scan(&count); err != nil {
		t.Fatalf("query audit_log failed: %v", err)
	}
	if count == 0 {
		t.Fatal("expected audit_log row to be persisted")
	}

	_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE request_id = $1`, "req-test-1")
}
