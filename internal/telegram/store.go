package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store interface {
	StartLink(ctx context.Context, orgID, userID, tokenHash string, expiresAt time.Time) error
	IsLinked(ctx context.Context, orgID, userID string) (bool, error)
	GetLinkStatus(ctx context.Context, orgID, userID string) (LinkStatus, error)
	Unlink(ctx context.Context, orgID, userID string) error
	CompleteLink(ctx context.Context, tokenHash string, telegramUserID, chatID int64, telegramUsername string, now time.Time) (LinkTarget, bool, error)

	GetTelegramConfig(ctx context.Context, orgID string) (*TelegramConfigRecord, error)
	UpsertTelegramConfig(ctx context.Context, orgID, actorID string, rec *TelegramConfigRecord, now time.Time) (*TelegramConfigRecord, error)
	UpdateWebhookVerification(ctx context.Context, orgID, status string, verifiedAt *time.Time, lastErr *string, now time.Time) error
	ListEnabledTelegramConfigs(ctx context.Context) ([]TelegramConfigRecord, error)
	ListLinkedMembers(ctx context.Context, orgID string) ([]LinkedMember, error)
	ListOpenTaskSummariesForTelegram(ctx context.Context, orgID, userID string, limit int) ([]string, error)
}

type LinkTarget struct {
	OrgID  string
	UserID string
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) StartLink(ctx context.Context, orgID, userID, tokenHash string, expiresAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE users
		SET telegram_link_token_hash = $3, telegram_link_expires_at = $4
		WHERE org_id = $1::uuid AND id = $2::uuid AND status = 'ACTIVE'
	`, orgID, userID, tokenHash, expiresAt)
	if err != nil {
		return fmt.Errorf("save Telegram link token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAccountUnavailable
	}
	return nil
}

func (s *PostgresStore) IsLinked(ctx context.Context, orgID, userID string) (bool, error) {
	st, err := s.GetLinkStatus(ctx, orgID, userID)
	return st.Linked, err
}

func (s *PostgresStore) GetLinkStatus(ctx context.Context, orgID, userID string) (LinkStatus, error) {
	var st LinkStatus
	err := s.pool.QueryRow(ctx, `
		SELECT telegram_chat_id IS NOT NULL, telegram_username, telegram_linked_at
		FROM users
		WHERE org_id = $1::uuid AND id = $2::uuid AND status = 'ACTIVE'
	`, orgID, userID).Scan(&st.Linked, &st.Username, &st.LinkedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return LinkStatus{}, ErrAccountUnavailable
	}
	if err != nil {
		return LinkStatus{}, fmt.Errorf("read Telegram link status: %w", err)
	}
	return st, nil
}

func (s *PostgresStore) Unlink(ctx context.Context, orgID, userID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin Telegram unlink: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := time.Now().UTC()

	tag, err := tx.Exec(ctx, `
		UPDATE users
		SET telegram_user_id = NULL, telegram_chat_id = NULL,
		    telegram_username = NULL, telegram_linked_at = NULL,
		    telegram_link_token_hash = NULL, telegram_link_expires_at = NULL
		WHERE org_id = $1::uuid AND id = $2::uuid AND status = 'ACTIVE'
	`, orgID, userID)
	if err != nil {
		return fmt.Errorf("unlink Telegram account: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAccountUnavailable
	}
	if _, err := tx.Exec(ctx, `
		UPDATE notification_prefs SET enabled = false, updated_at = $3
		WHERE org_id = $1::uuid AND user_id = $2::uuid AND channel = 'telegram'
	`, orgID, userID, now); err != nil {
		return fmt.Errorf("disable Telegram preferences: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbox SET status = 'SKIPPED', locked_by = NULL, locked_at = NULL, updated_at = $3
		WHERE org_id = $1::uuid AND recipient_user_id = $2::uuid AND channel = 'telegram'
		  AND status IN ('PENDING', 'FAILED')
	`, orgID, userID, now); err != nil {
		return fmt.Errorf("skip queued Telegram notifications: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit Telegram unlink: %w", err)
	}
	return nil
}

func normalizeTelegramUsername(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	return "@" + strings.TrimPrefix(u, "@")
}

func (s *PostgresStore) CompleteLink(ctx context.Context, tokenHash string, telegramUserID, chatID int64, telegramUsername string, now time.Time) (LinkTarget, bool, error) {
	var target LinkTarget
	uname := normalizeTelegramUsername(telegramUsername)
	err := s.pool.QueryRow(ctx, `
		UPDATE users
		SET telegram_user_id = $2, telegram_chat_id = $3,
		    telegram_username = NULLIF($5, ''), telegram_linked_at = $4,
		    telegram_link_token_hash = NULL, telegram_link_expires_at = NULL
		WHERE telegram_link_token_hash = $1 AND telegram_link_expires_at > $4 AND status = 'ACTIVE'
		RETURNING org_id::text, id::text
	`, tokenHash, telegramUserID, chatID, now, uname).Scan(&target.OrgID, &target.UserID)
	if err == nil {
		return target, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return LinkTarget{}, false, ErrAlreadyLinked
		}
		return LinkTarget{}, false, fmt.Errorf("complete Telegram link: %w", err)
	}

	// Telegram retries webhook updates. Treat an already-linked delivery from the same chat as success.
	var alreadyLinked bool
	err = s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM users
			WHERE telegram_user_id = $1 AND telegram_chat_id = $2 AND status = 'ACTIVE'
		)
	`, telegramUserID, chatID).Scan(&alreadyLinked)
	if err != nil {
		return LinkTarget{}, false, fmt.Errorf("check Telegram webhook retry: %w", err)
	}
	if alreadyLinked {
		err = s.pool.QueryRow(ctx, `
			SELECT org_id::text, id::text FROM users
			WHERE telegram_user_id = $1 AND telegram_chat_id = $2 AND status = 'ACTIVE'
			LIMIT 1
		`, telegramUserID, chatID).Scan(&target.OrgID, &target.UserID)
		if err != nil {
			return LinkTarget{}, false, fmt.Errorf("load Telegram webhook retry account: %w", err)
		}
		return target, false, nil
	}
	return LinkTarget{}, false, ErrInvalidLink
}

func (s *PostgresStore) GetTelegramConfig(ctx context.Context, orgID string) (*TelegramConfigRecord, error) {
	var rec TelegramConfigRecord
	var botEnc, secEnc *string
	var cmdsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT tc.org_id::text, tc.enabled, tc.bot_username, tc.bot_token_enc, tc.webhook_secret_enc,
		       tc.webhook_url, tc.webhook_status, tc.last_verified_at, tc.last_error,
		       tc.rate_limit_per_minute, tc.link_code_expiry_minutes,
		       tc.notify_task_assigned, tc.notify_task_overdue, tc.notify_work_log_review, tc.notify_penalty_applied,
		       tc.allowed_commands, tc.updated_at, tc.updated_by::text, u.full_name,
		       (SELECT count(*) FROM users lu WHERE lu.org_id = $1::uuid AND lu.status = 'ACTIVE' AND lu.telegram_chat_id IS NOT NULL) AS linked_count
		FROM telegram_configs tc
		LEFT JOIN users u ON u.id = tc.updated_by
		WHERE tc.org_id = $1::uuid
	`, orgID).Scan(
		&rec.OrgID, &rec.Enabled, &rec.BotUsername, &botEnc, &secEnc,
		&rec.WebhookURL, &rec.WebhookStatus, &rec.LastVerifiedAt, &rec.LastError,
		&rec.RateLimitPerMinute, &rec.LinkCodeExpiryMinutes,
		&rec.NotifyTaskAssigned, &rec.NotifyTaskOverdue, &rec.NotifyWorkLogReview, &rec.NotifyPenaltyApplied,
		&cmdsRaw, &rec.UpdatedAt, &rec.UpdatedBy, &rec.UpdatedByName, &rec.LinkedMembersCount,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		var linkedCount int
		_ = s.pool.QueryRow(ctx, `
			SELECT count(*) FROM users WHERE org_id = $1::uuid AND status = 'ACTIVE' AND telegram_chat_id IS NOT NULL
		`, orgID).Scan(&linkedCount)
		return &TelegramConfigRecord{
			OrgID:                 orgID,
			Enabled:               false,
			WebhookURL:            DefaultWebhookURL,
			WebhookStatus:         WebhookStatusDisabled,
			RateLimitPerMinute:    DefaultRateLimitPerMinute,
			LinkCodeExpiryMinutes: DefaultLinkCodeExpiryMinute,
			NotifyTaskAssigned:    true,
			NotifyTaskOverdue:     true,
			NotifyWorkLogReview:   true,
			NotifyPenaltyApplied:  true,
			AllowedCommands:       DefaultAllowedCommands(),
			LinkedMembersCount:    linkedCount,
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get telegram config: %w", err)
	}
	if botEnc != nil {
		rec.BotTokenEnc = *botEnc
	}
	if secEnc != nil {
		rec.WebhookSecretEnc = *secEnc
	}
	if len(cmdsRaw) > 0 {
		_ = json.Unmarshal(cmdsRaw, &rec.AllowedCommands)
	}
	if len(rec.AllowedCommands) == 0 {
		rec.AllowedCommands = DefaultAllowedCommands()
	}
	return &rec, nil
}

func (s *PostgresStore) UpsertTelegramConfig(ctx context.Context, orgID, actorID string, rec *TelegramConfigRecord, now time.Time) (*TelegramConfigRecord, error) {
	cmdsJSON, err := json.Marshal(rec.AllowedCommands)
	if err != nil {
		return nil, fmt.Errorf("marshal allowed commands: %w", err)
	}
	var botEnc, secEnc *string
	if rec.BotTokenEnc != "" {
		botEnc = &rec.BotTokenEnc
	}
	if rec.WebhookSecretEnc != "" {
		secEnc = &rec.WebhookSecretEnc
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO telegram_configs (
			org_id, enabled, bot_username, bot_token_enc, webhook_secret_enc,
			webhook_url, webhook_status, last_verified_at, last_error,
			rate_limit_per_minute, link_code_expiry_minutes,
			notify_task_assigned, notify_task_overdue, notify_work_log_review, notify_penalty_applied,
			allowed_commands, updated_at, updated_by
		) VALUES (
			$1::uuid, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11,
			$12, $13, $14, $15,
			$16::jsonb, $17, NULLIF($18, '')::uuid
		)
		ON CONFLICT (org_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			bot_username = EXCLUDED.bot_username,
			bot_token_enc = EXCLUDED.bot_token_enc,
			webhook_secret_enc = EXCLUDED.webhook_secret_enc,
			webhook_url = EXCLUDED.webhook_url,
			webhook_status = EXCLUDED.webhook_status,
			last_verified_at = EXCLUDED.last_verified_at,
			last_error = EXCLUDED.last_error,
			rate_limit_per_minute = EXCLUDED.rate_limit_per_minute,
			link_code_expiry_minutes = EXCLUDED.link_code_expiry_minutes,
			notify_task_assigned = EXCLUDED.notify_task_assigned,
			notify_task_overdue = EXCLUDED.notify_task_overdue,
			notify_work_log_review = EXCLUDED.notify_work_log_review,
			notify_penalty_applied = EXCLUDED.notify_penalty_applied,
			allowed_commands = EXCLUDED.allowed_commands,
			updated_at = EXCLUDED.updated_at,
			updated_by = EXCLUDED.updated_by
	`, orgID, rec.Enabled, rec.BotUsername, botEnc, secEnc,
		rec.WebhookURL, rec.WebhookStatus, rec.LastVerifiedAt, rec.LastError,
		rec.RateLimitPerMinute, rec.LinkCodeExpiryMinutes,
		rec.NotifyTaskAssigned, rec.NotifyTaskOverdue, rec.NotifyWorkLogReview, rec.NotifyPenaltyApplied,
		cmdsJSON, now, actorID)
	if err != nil {
		return nil, fmt.Errorf("upsert telegram config: %w", err)
	}
	return s.GetTelegramConfig(ctx, orgID)
}

func (s *PostgresStore) UpdateWebhookVerification(ctx context.Context, orgID, status string, verifiedAt *time.Time, lastErr *string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE telegram_configs
		SET webhook_status = $2,
		    last_verified_at = COALESCE($3, last_verified_at),
		    last_error = $4,
		    updated_at = $5
		WHERE org_id = $1::uuid
	`, orgID, status, verifiedAt, lastErr, now)
	if err != nil {
		return fmt.Errorf("update webhook verification: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListEnabledTelegramConfigs(ctx context.Context) ([]TelegramConfigRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT org_id::text, enabled, bot_username, COALESCE(bot_token_enc, ''), COALESCE(webhook_secret_enc, ''),
		       webhook_url, webhook_status, rate_limit_per_minute, link_code_expiry_minutes,
		       notify_task_assigned, notify_task_overdue, notify_work_log_review, notify_penalty_applied,
		       allowed_commands
		FROM telegram_configs
		WHERE enabled = true
	`)
	if err != nil {
		return nil, fmt.Errorf("list enabled telegram configs: %w", err)
	}
	defer rows.Close()

	var out []TelegramConfigRecord
	for rows.Next() {
		var rec TelegramConfigRecord
		var cmdsRaw []byte
		if err := rows.Scan(
			&rec.OrgID, &rec.Enabled, &rec.BotUsername, &rec.BotTokenEnc, &rec.WebhookSecretEnc,
			&rec.WebhookURL, &rec.WebhookStatus, &rec.RateLimitPerMinute, &rec.LinkCodeExpiryMinutes,
			&rec.NotifyTaskAssigned, &rec.NotifyTaskOverdue, &rec.NotifyWorkLogReview, &rec.NotifyPenaltyApplied,
			&cmdsRaw,
		); err != nil {
			return nil, fmt.Errorf("scan enabled telegram config: %w", err)
		}
		if len(cmdsRaw) > 0 {
			_ = json.Unmarshal(cmdsRaw, &rec.AllowedCommands)
		}
		if len(rec.AllowedCommands) == 0 {
			rec.AllowedCommands = DefaultAllowedCommands()
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *PostgresStore) FindUserByTelegramChat(ctx context.Context, orgID string, telegramUserID, chatID int64) (string, error) {
	var userID string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text
		FROM users
		WHERE org_id = $1::uuid AND telegram_user_id = $2 AND telegram_chat_id = $3 AND status = 'ACTIVE'
		LIMIT 1
	`, orgID, telegramUserID, chatID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find user by telegram chat: %w", err)
	}
	return userID, nil
}

func (s *PostgresStore) ListLinkedMembers(ctx context.Context, orgID string) ([]LinkedMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, full_name, email, telegram_username, telegram_chat_id, telegram_linked_at
		FROM users
		WHERE org_id = $1::uuid AND status = 'ACTIVE' AND telegram_chat_id IS NOT NULL
		ORDER BY telegram_linked_at DESC NULLS LAST, full_name ASC
	`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list linked telegram members: %w", err)
	}
	defer rows.Close()

	out := make([]LinkedMember, 0)
	for rows.Next() {
		var m LinkedMember
		if err := rows.Scan(&m.UserID, &m.FullName, &m.Email, &m.TelegramUsername, &m.TelegramChatID, &m.TelegramLinkedAt); err != nil {
			return nil, fmt.Errorf("scan linked telegram member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListOpenTaskSummariesForTelegram(ctx context.Context, orgID, userID string, limit int) ([]string, error) {
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	rows, err := s.pool.Query(ctx, `
		SELECT t.task_key, t.title, ta.status, t.due_at
		FROM task_assignees ta
		JOIN tasks t ON t.id = ta.task_id AND t.org_id = ta.org_id
		WHERE ta.org_id = $1::uuid
		  AND ta.user_id = $2::uuid
		  AND ta.withdrawn_at IS NULL
		  AND ta.status <> 'DONE'
		ORDER BY t.due_at ASC NULLS LAST, t.created_at DESC
		LIMIT $3
	`, orgID, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list open tasks for telegram: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var key, title, status string
		var dueAt *time.Time
		if err := rows.Scan(&key, &title, &status, &dueAt); err != nil {
			return nil, err
		}
		dueStr := "no due date"
		if dueAt != nil {
			dueStr = "due " + dueAt.UTC().Format("2006-01-02")
		}
		out = append(out, fmt.Sprintf("- [%s] %s (%s, %s)", key, title, status, dueStr))
	}
	return out, rows.Err()
}
