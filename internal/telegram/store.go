package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store interface {
	StartLink(ctx context.Context, orgID, userID, tokenHash string, expiresAt time.Time) error
	IsLinked(ctx context.Context, orgID, userID string) (bool, error)
	Unlink(ctx context.Context, orgID, userID string) error
	CompleteLink(ctx context.Context, tokenHash string, telegramUserID, chatID int64, now time.Time) (LinkTarget, bool, error)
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
	var linked bool
	err := s.pool.QueryRow(ctx, `
		SELECT telegram_chat_id IS NOT NULL
		FROM users
		WHERE org_id = $1::uuid AND id = $2::uuid AND status = 'ACTIVE'
	`, orgID, userID).Scan(&linked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrAccountUnavailable
	}
	if err != nil {
		return false, fmt.Errorf("read Telegram link status: %w", err)
	}
	return linked, nil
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

func (s *PostgresStore) CompleteLink(ctx context.Context, tokenHash string, telegramUserID, chatID int64, now time.Time) (LinkTarget, bool, error) {
	var target LinkTarget
	err := s.pool.QueryRow(ctx, `
		UPDATE users
		SET telegram_user_id = $2, telegram_chat_id = $3,
		    telegram_link_token_hash = NULL, telegram_link_expires_at = NULL
		WHERE telegram_link_token_hash = $1 AND telegram_link_expires_at > $4 AND status = 'ACTIVE'
		RETURNING org_id::text, id::text
	`, tokenHash, telegramUserID, chatID, now).Scan(&target.OrgID, &target.UserID)
	if err == nil {
		return target, true, nil
	}
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return LinkTarget{}, false, ErrAlreadyLinked
			}
			return LinkTarget{}, false, fmt.Errorf("complete Telegram link: %w", err)
		}
	}

	// Telegram retries webhook updates. Treat an already-linked delivery from the same chat as success.
	var alreadyLinked bool
	err = s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM users
			WHERE telegram_user_id = $1 AND telegram_chat_id = $2
		)
	`, telegramUserID, chatID).Scan(&alreadyLinked)
	if err != nil {
		return LinkTarget{}, false, fmt.Errorf("check Telegram webhook retry: %w", err)
	}
	if alreadyLinked {
		err = s.pool.QueryRow(ctx, `
			SELECT org_id::text, id::text FROM users
			WHERE telegram_user_id = $1 AND telegram_chat_id = $2
			LIMIT 1
		`, telegramUserID, chatID).Scan(&target.OrgID, &target.UserID)
		if err != nil {
			return LinkTarget{}, false, fmt.Errorf("load Telegram webhook retry account: %w", err)
		}
		return target, false, nil
	}
	return LinkTarget{}, false, ErrInvalidLink
}
