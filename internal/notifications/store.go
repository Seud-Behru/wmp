package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

type Store interface {
	ListMyNotifications(ctx context.Context, orgID, userID string, unreadOnly bool, lp helpers.ListParams) ([]NotificationItem, int, int, error)
	MarkRead(ctx context.Context, orgID, userID, notificationID string, now time.Time) (*NotificationItem, error)
	MarkAllRead(ctx context.Context, orgID, userID string, now time.Time) (int64, error)

	ListPrefs(ctx context.Context, orgID, userID string) ([]NotificationPref, error)
	UpsertPref(ctx context.Context, orgID, userID string, in UpsertPrefInput, now time.Time) (*NotificationPref, error)
	IsChannelEnabled(ctx context.Context, orgID, userID, eventType, channel string) (bool, error)
	HasTelegramLink(ctx context.Context, orgID, userID string) (bool, error)

	Enqueue(ctx context.Context, orgID string, in DispatchInput, channels []string, isSecurity bool, now time.Time) error
	ClaimBatch(ctx context.Context, workerID string, limit int, now time.Time) ([]OutboxMessage, error)
	MarkSent(ctx context.Context, id string, now time.Time) error
	MarkDeferred(ctx context.Context, id string, nextAttempt time.Time, now time.Time) error
	MarkFailed(ctx context.Context, id string, attempts int, nextAttempt time.Time, lastErr string, dead bool, now time.Time) error

	TryAdvisoryLock(ctx context.Context, lockName string) (bool, error)
	ReleaseAdvisoryLock(ctx context.Context, lockName string) error
	ListOrgsForDigestHour(ctx context.Context, hourEAT int) ([]string, error)
	ListDailyDigestTargets(ctx context.Context, orgID, todayStr string) ([]DigestCandidate, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) ListMyNotifications(ctx context.Context, orgID, userID string, unreadOnly bool, lp helpers.ListParams) ([]NotificationItem, int, int, error) {
	var total, unread int
	if err := s.pool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE NOT $3 OR read_at IS NULL),
			count(*) FILTER (WHERE read_at IS NULL)
		FROM notifications
		WHERE org_id = $1::uuid AND user_id = $2::uuid
	`, orgID, userID, unreadOnly).Scan(&total, &unread); err != nil {
		return nil, 0, 0, fmt.Errorf("count notifications: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, org_id::text, user_id::text, kind, event_type, channel, title, body,
		       entity_type, entity_id, is_security, metadata, read_at, created_at
		FROM notifications
		WHERE org_id = $1::uuid AND user_id = $2::uuid
		  AND (NOT $3 OR read_at IS NULL)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5
	`, orgID, userID, unreadOnly, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()

	var items []NotificationItem
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			return nil, 0, 0, err
		}
		items = append(items, *n)
	}
	if items == nil {
		items = []NotificationItem{}
	}
	return items, total, unread, rows.Err()
}

func (s *PostgresStore) MarkRead(ctx context.Context, orgID, userID, notificationID string, now time.Time) (*NotificationItem, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE notifications
		SET read_at = COALESCE(read_at, $4)
		WHERE id = $1::uuid AND org_id = $2::uuid AND user_id = $3::uuid
		RETURNING id::text, org_id::text, user_id::text, kind, event_type, channel, title, body,
		          entity_type, entity_id, is_security, metadata, read_at, created_at
	`, notificationID, orgID, userID, now)
	n, err := scanNotification(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return n, err
}

func (s *PostgresStore) MarkAllRead(ctx context.Context, orgID, userID string, now time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE notifications SET read_at = $3
		WHERE org_id = $1::uuid AND user_id = $2::uuid AND read_at IS NULL
	`, orgID, userID, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *PostgresStore) ListPrefs(ctx context.Context, orgID, userID string) ([]NotificationPref, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, org_id::text, user_id::text, event_type, channel, enabled, digest_frequency,
		       to_char(quiet_start, 'HH24:MI'), to_char(quiet_end, 'HH24:MI'), updated_at
		FROM notification_prefs
		WHERE org_id = $1::uuid AND user_id = $2::uuid
		ORDER BY event_type ASC, channel ASC
	`, orgID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []NotificationPref
	for rows.Next() {
		p, err := scanPref(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	if out == nil {
		out = []NotificationPref{}
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertPref(ctx context.Context, orgID, userID string, in UpsertPrefInput, now time.Time) (*NotificationPref, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO notification_prefs (org_id, user_id, event_type, channel, enabled, digest_frequency, quiet_start, quiet_end, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, NULLIF($7, '')::time, NULLIF($8, '')::time, $9)
		ON CONFLICT (org_id, user_id, event_type, channel) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			digest_frequency = EXCLUDED.digest_frequency,
			quiet_start = EXCLUDED.quiet_start,
			quiet_end = EXCLUDED.quiet_end,
			updated_at = EXCLUDED.updated_at
		RETURNING id::text, org_id::text, user_id::text, event_type, channel, enabled, digest_frequency,
		          to_char(quiet_start, 'HH24:MI'), to_char(quiet_end, 'HH24:MI'), updated_at
	`, orgID, userID, in.EventType, in.Channel, in.Enabled, in.DigestFrequency, derefStr(in.QuietStart), derefStr(in.QuietEnd), now)
	return scanPref(row)
}

func (s *PostgresStore) IsChannelEnabled(ctx context.Context, orgID, userID, eventType, channel string) (bool, error) {
	if IsSecurityEvent(eventType) {
		return true, nil
	}
	var enabled bool
	err := s.pool.QueryRow(ctx, `
		SELECT enabled FROM notification_prefs
		WHERE org_id = $1::uuid AND user_id = $2::uuid AND event_type = $3 AND channel = $4
	`, orgID, userID, eventType, channel).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		// Default opt-in for in_app and email; telegram defaults off until linked/enabled.
		return channel != ChannelTelegram, nil
	}
	if err != nil {
		return false, err
	}
	return enabled, nil
}

func (s *PostgresStore) HasTelegramLink(ctx context.Context, orgID, userID string) (bool, error) {
	var linked bool
	err := s.pool.QueryRow(ctx, `
		SELECT telegram_chat_id IS NOT NULL
		FROM users
		WHERE org_id = $1::uuid AND id = $2::uuid AND status = 'ACTIVE'
	`, orgID, userID).Scan(&linked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check Telegram account link: %w", err)
	}
	return linked, nil
}

// Enqueue persists in-app notifications and transactional outbox entries inside a single transaction (NFR-DAT-02).
func (s *PostgresStore) Enqueue(ctx context.Context, orgID string, in DispatchInput, channels []string, isSecurity bool, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	metaBytes := []byte("{}")
	if len(in.Metadata) > 0 {
		if b, err := json.Marshal(in.Metadata); err == nil {
			metaBytes = b
		}
	}

	for _, ch := range channels {
		// Burst throttle: avoid repeating identical non-security event+entity within 5 minutes
		if !isSecurity && in.EntityID != "" {
			var recent bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM outbox
					WHERE org_id = $1::uuid AND recipient_user_id = $2::uuid
					  AND event_type = $3 AND entity_id = $4 AND channel = $5
					  AND created_at >= $6
				)
			`, orgID, in.RecipientUserID, in.EventType, in.EntityID, ch, now.Add(-5*time.Minute)).Scan(&recent); err != nil {
				return err
			}
			if recent {
				continue
			}
		}

		if ch == ChannelInApp {
			if _, err := tx.Exec(ctx, `
				INSERT INTO notifications (org_id, user_id, kind, event_type, channel, title, body, entity_type, entity_id, is_security, metadata, created_at)
				VALUES ($1::uuid, $2::uuid, $3, $3, 'in_app', $4, $5, $6, $7, $8, $9::jsonb, $10)
				ON CONFLICT DO NOTHING
			`, orgID, in.RecipientUserID, in.EventType, in.Title, in.Body, in.EntityType, in.EntityID, isSecurity, metaBytes, now); err != nil {
				return err
			}
			continue
		}

		var dedupeArg *string
		if in.DedupeKey != "" {
			d := in.DedupeKey
			dedupeArg = &d
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbox (
				org_id, recipient_user_id, event_type, channel, subject, body,
				entity_type, entity_id, payload, dedupe_key, is_security, status, next_attempt_at, created_at, updated_at
			)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, 'PENDING', $12, $12, $12)
			ON CONFLICT DO NOTHING
		`, orgID, in.RecipientUserID, in.EventType, ch, in.Title, in.Body, in.EntityType, in.EntityID, metaBytes, dedupeArg, isSecurity, now); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

func (s *PostgresStore) ClaimBatch(ctx context.Context, workerID string, limit int, now time.Time) ([]OutboxMessage, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Reclaim stale PROCESSING locks older than 5 minutes + claim next due items using SKIP LOCKED
	rows, err := tx.Query(ctx, `
		WITH due AS (
			SELECT ob.id
			FROM outbox ob
			WHERE (ob.status IN ('PENDING', 'FAILED') AND ob.next_attempt_at <= $2)
			   OR (ob.status = 'PROCESSING' AND ob.locked_at < $3)
			ORDER BY ob.is_security DESC, ob.next_attempt_at ASC
			LIMIT $4
			FOR UPDATE OF ob SKIP LOCKED
		),
		claimed AS (
			UPDATE outbox ob
			SET status = 'PROCESSING', locked_by = $1, locked_at = $2, updated_at = $2
			FROM due
			WHERE ob.id = due.id
			RETURNING ob.id, ob.org_id, ob.recipient_user_id, ob.event_type, ob.channel,
			          ob.subject, ob.body, ob.entity_type, ob.entity_id, ob.dedupe_key,
			          ob.is_security, ob.status, ob.attempts, ob.max_attempts
		)
		SELECT c.id::text, c.org_id::text, o.timezone, c.recipient_user_id::text, u.email, u.full_name,
		       c.event_type, c.channel, c.subject, c.body, c.entity_type, c.entity_id, c.dedupe_key,
		       c.is_security, c.status, c.attempts, c.max_attempts,
		       to_char(np.quiet_start, 'HH24:MI'), to_char(np.quiet_end, 'HH24:MI'),
		       u.telegram_chat_id
		FROM claimed c
		JOIN organizations o ON o.id = c.org_id
		JOIN users u ON u.id = c.recipient_user_id
		LEFT JOIN notification_prefs np
		  ON np.org_id = c.org_id AND np.user_id = c.recipient_user_id
		 AND np.event_type = c.event_type AND np.channel = c.channel
	`, workerID, now, now.Add(-5*time.Minute), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []OutboxMessage
	for rows.Next() {
		var m OutboxMessage
		var telegramChatID *int64
		if err := rows.Scan(
			&m.ID, &m.OrgID, &m.OrgTimezone, &m.RecipientUserID, &m.RecipientEmail, &m.RecipientName,
			&m.EventType, &m.Channel, &m.Subject, &m.Body, &m.EntityType, &m.EntityID, &m.DedupeKey,
			&m.IsSecurity, &m.Status, &m.Attempts, &m.MaxAttempts, &m.QuietStart, &m.QuietEnd, &telegramChatID,
		); err != nil {
			return nil, err
		}
		m.TelegramChatID = telegramChatID
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return msgs, nil
}

func (s *PostgresStore) MarkSent(ctx context.Context, id string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE outbox SET status = 'SENT', sent_at = $2, locked_by = NULL, locked_at = NULL, updated_at = $2
		WHERE id = $1::uuid
	`, id, now)
	return err
}

func (s *PostgresStore) MarkDeferred(ctx context.Context, id string, nextAttempt time.Time, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE outbox SET status = 'PENDING', next_attempt_at = $2, locked_by = NULL, locked_at = NULL, updated_at = $3
		WHERE id = $1::uuid
	`, id, nextAttempt, now)
	return err
}

func (s *PostgresStore) MarkFailed(ctx context.Context, id string, attempts int, nextAttempt time.Time, lastErr string, dead bool, now time.Time) error {
	st := OutboxFailed
	if dead {
		st = OutboxDead
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE outbox
		SET status = $2, attempts = $3, next_attempt_at = $4, last_error = $5,
		    locked_by = NULL, locked_at = NULL, updated_at = $6
		WHERE id = $1::uuid
	`, id, st, attempts, nextAttempt, lastErr, now)
	return err
}

func (s *PostgresStore) TryAdvisoryLock(ctx context.Context, lockName string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, lockName).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) ReleaseAdvisoryLock(ctx context.Context, lockName string) error {
	_, err := s.pool.Exec(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, lockName)
	return err
}

func (s *PostgresStore) ListOrgsForDigestHour(ctx context.Context, hourEAT int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT o.id::text
		FROM organizations o
		LEFT JOIN org_settings os ON os.org_id = o.id
		WHERE COALESCE(os.digest_hour_eat, 8) = $1
	`, hourEAT)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *PostgresStore) ListDailyDigestTargets(ctx context.Context, orgID, todayStr string) ([]DigestCandidate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT o.id::text, o.timezone, u.id::text, u.email, u.full_name,
		       COUNT(DISTINCT t.id) FILTER (WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL AND t.status <> 'DONE') AS open_cnt,
		       COUNT(DISTINCT t.id) FILTER (WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL AND t.status <> 'DONE' AND t.due_date IS NOT NULL AND t.due_date < $2::date) AS overdue_cnt
		FROM notification_prefs np
		JOIN organizations o ON o.id = np.org_id
		JOIN users u ON u.id = np.user_id AND u.status = 'ACTIVE'
		LEFT JOIN task_assignees ta ON ta.user_id = u.id AND ta.org_id = np.org_id
		LEFT JOIN tasks t ON t.id = ta.task_id
		WHERE np.org_id = $1::uuid
		  AND np.event_type = 'DAILY_DIGEST'
		  AND np.enabled = true
		  AND np.digest_frequency = 'DAILY'
		GROUP BY o.id, o.timezone, u.id, u.email, u.full_name
	`, orgID, todayStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DigestCandidate
	for rows.Next() {
		var d DigestCandidate
		if err := rows.Scan(&d.OrgID, &d.OrgTimezone, &d.UserID, &d.Email, &d.FullName, &d.OpenCount, &d.OverdueCount); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanNotification(r rowScanner) (*NotificationItem, error) {
	var n NotificationItem
	if err := r.Scan(
		&n.ID, &n.OrgID, &n.UserID, &n.Kind, &n.EventType, &n.Channel, &n.Title, &n.Body,
		&n.EntityType, &n.EntityID, &n.IsSecurity, &n.Metadata, &n.ReadAt, &n.CreatedAt,
	); err != nil {
		return nil, err
	}
	return &n, nil
}

func scanPref(r rowScanner) (*NotificationPref, error) {
	var p NotificationPref
	if err := r.Scan(
		&p.ID, &p.OrgID, &p.UserID, &p.EventType, &p.Channel, &p.Enabled, &p.DigestFrequency,
		&p.QuietStart, &p.QuietEnd, &p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &p, nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
