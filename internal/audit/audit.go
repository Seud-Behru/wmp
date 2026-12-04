package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
)

// Execer abstracts *pgxpool.Pool and pgx.Tx for writing audit records.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// Entry represents one append-only audit event (FR-AUD-01, FR-AUD-02).
type Entry struct {
	OrgID     *string
	UserID    *string
	Channel   string // web | telegram | ai | api | system
	Action    string
	Entity    string
	EntityID  *string
	Before    any
	After     any
	IP        string
	RequestID string
}

// Recorder writes audit log entries.
type Recorder interface {
	Record(ctx context.Context, e Entry) error
}

// Store persists append-only audit events into PostgreSQL.
type Store struct {
	DB     Execer
	Logger *slog.Logger
}

// Record inserts an immutable audit row using parameterized SQL so audit history cannot be forged.
func (s *Store) Record(ctx context.Context, e Entry) error {
	if s == nil || s.DB == nil {
		return nil
	}
	channel := e.Channel
	if channel == "" {
		channel = "web"
	}

	var beforeJSON, afterJSON []byte
	var err error
	if e.Before != nil {
		beforeJSON, err = json.Marshal(e.Before)
		if err != nil {
			return fmt.Errorf("marshal audit before: %w", err)
		}
	}
	if e.After != nil {
		afterJSON, err = json.Marshal(e.After)
		if err != nil {
			return fmt.Errorf("marshal audit after: %w", err)
		}
	}

	var ipArg any
	if e.IP != "" {
		ipArg = e.IP
	}

	_, err = s.DB.Exec(ctx, `
		INSERT INTO audit_log (org_id, user_id, channel, action, entity, entity_id, before, after, ip, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::inet, $10)
	`, e.OrgID, e.UserID, channel, e.Action, e.Entity, e.EntityID, nullableBytes(beforeJSON), nullableBytes(afterJSON), ipArg, nullableStr(e.RequestID))
	if err != nil {
		if s.Logger != nil {
			s.Logger.Error("audit_log_insert_failed", "action", e.Action, "request_id", e.RequestID, "error", err)
		}
		return fmt.Errorf("insert audit_log: %w", err)
	}
	return nil
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
