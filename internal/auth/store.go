package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store defines persistence operations required by the auth Service so business rules can be tested without SQL.
type Store interface {
	EnsureDefaultOrg(ctx context.Context, name, timezone string) (string, error)
	GetUserByEmail(ctx context.Context, orgID, email string) (*User, error)
	GetUserByID(ctx context.Context, userID string) (*User, error)
	CreateUserWithOTP(ctx context.Context, user *User, otp *OTPCode) error
	GetNewestActiveOTP(ctx context.Context, userID, purpose string) (*OTPCode, error)
	GetLatestOTPCreatedAt(ctx context.Context, userID, purpose string) (*time.Time, error)
	ReplaceActiveOTP(ctx context.Context, otp *OTPCode, now time.Time) error
	RecordFailedOTPAttempt(ctx context.Context, otpID string, maxAttempts int, now time.Time) (attempts int, invalidated bool, err error)
	ConsumeOTPAndActivateUser(ctx context.Context, otpID, userID string, now time.Time) error
	RecordFailedLogin(ctx context.Context, userID string, threshold int, window, lockDuration time.Duration, now time.Time) (lockedNow bool, err error)
	ResetLoginFailures(ctx context.Context, userID string, now time.Time) error
	CreateRefreshToken(ctx context.Context, rt *RefreshToken) error
	GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*RefreshToken, error)
	RotateRefreshToken(ctx context.Context, oldID string, next *RefreshToken, now time.Time) error
	RevokeRefreshToken(ctx context.Context, tokenID string, now time.Time) error
	RevokeRefreshFamily(ctx context.Context, familyID string, now time.Time) error
	ConsumeOTPAndResetPassword(ctx context.Context, otpID, userID, passwordHash string, now time.Time) error
	HasAdminOrOwner(ctx context.Context, orgID string) (bool, error)
	CreateInitialAdmin(ctx context.Context, orgID, email, fullName, passwordHash string, now time.Time) (*User, error)
	ChangePasswordAndRevokeOtherSessions(ctx context.Context, userID, passwordHash, keepTokenHash string, now time.Time) error
}

// PostgresStore is the sole place containing SQL queries for the auth module.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// EnsureDefaultOrg resolves the single-company organization ID without trusting org_id from HTTP bodies (BR-01).
func (s *PostgresStore) EnsureDefaultOrg(ctx context.Context, name, timezone string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM organizations ORDER BY created_at ASC LIMIT 1
	`).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("select default org: %w", err)
	}
	err = s.pool.QueryRow(ctx, `
		INSERT INTO organizations (name, timezone)
		VALUES ($1, $2)
		RETURNING id::text
	`, name, timezone).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("insert default org: %w", err)
	}
	return id, nil
}

func (s *PostgresStore) GetUserByEmail(ctx context.Context, orgID, email string) (*User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, email, full_name, COALESCE(password_hash, ''), status,
		       email_verified_at, failed_login_count, failed_window_start, locked_until, must_change_password, created_at
		FROM users
		WHERE org_id = $1::uuid AND lower(email) = lower($2)
	`, orgID, email).Scan(
		&u.ID, &u.OrgID, &u.Email, &u.FullName, &u.PasswordHash, &u.Status,
		&u.EmailVerifiedAt, &u.FailedLoginCount, &u.FailedWindowStart, &u.LockedUntil, &u.MustChangePassword, &u.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	return &u, nil
}

func (s *PostgresStore) GetUserByID(ctx context.Context, userID string) (*User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, email, full_name, COALESCE(password_hash, ''), status,
		       email_verified_at, failed_login_count, failed_window_start, locked_until, must_change_password, created_at
		FROM users
		WHERE id = $1::uuid
	`, userID).Scan(
		&u.ID, &u.OrgID, &u.Email, &u.FullName, &u.PasswordHash, &u.Status,
		&u.EmailVerifiedAt, &u.FailedLoginCount, &u.FailedWindowStart, &u.LockedUntil, &u.MustChangePassword, &u.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return &u, nil
}

// CreateUserWithOTP inserts the new INVITED user and initial VERIFY_EMAIL OTP atomically in one transaction.
func (s *PostgresStore) CreateUserWithOTP(ctx context.Context, user *User, otp *OTPCode) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	err = tx.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, password_hash, status)
		VALUES ($1::uuid, $2, $3, $4, $5)
		RETURNING id::text, created_at
	`, user.OrgID, user.Email, user.FullName, user.PasswordHash, user.Status).Scan(&user.ID, &user.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrNotFound // masked cleanly; caller checks/handles duplicates neutrally
		}
		return fmt.Errorf("insert user: %w", err)
	}

	otp.UserID = user.ID
	err = tx.QueryRow(ctx, `
		INSERT INTO otp_codes (org_id, user_id, purpose, code_hash, expires_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)
		RETURNING id::text
	`, otp.OrgID, otp.UserID, otp.Purpose, otp.CodeHash, otp.ExpiresAt, otp.CreatedAt).Scan(&otp.ID)
	if err != nil {
		return fmt.Errorf("insert initial otp: %w", err)
	}

	// First user of an organization becomes OWNER; subsequent self-registered users start as MEMBER (M1).
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
		SELECT $1::uuid, $2::uuid, r.id, 'ORGANIZATION'
		FROM roles r
		WHERE r.is_system = true
		  AND r.name = CASE
		    WHEN NOT EXISTS (SELECT 1 FROM user_roles WHERE org_id = $1::uuid) THEN 'OWNER'
		    ELSE 'MEMBER'
		  END
		ON CONFLICT DO NOTHING
	`, user.OrgID, user.ID); err != nil {
		return fmt.Errorf("assign initial role: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit register tx: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetNewestActiveOTP(ctx context.Context, userID, purpose string) (*OTPCode, error) {
	var o OTPCode
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, user_id::text, purpose, code_hash, expires_at, attempts, used_at, invalidated_at, created_at
		FROM otp_codes
		WHERE user_id = $1::uuid
		  AND purpose = $2
		  AND used_at IS NULL
		  AND invalidated_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
	`, userID, purpose).Scan(
		&o.ID, &o.OrgID, &o.UserID, &o.Purpose, &o.CodeHash,
		&o.ExpiresAt, &o.Attempts, &o.UsedAt, &o.InvalidatedAt, &o.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidOTP
	}
	if err != nil {
		return nil, fmt.Errorf("get newest otp: %w", err)
	}
	return &o, nil
}

func (s *PostgresStore) GetLatestOTPCreatedAt(ctx context.Context, userID, purpose string) (*time.Time, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT created_at
		FROM otp_codes
		WHERE user_id = $1::uuid AND purpose = $2
		ORDER BY created_at DESC
		LIMIT 1
	`, userID, purpose).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get latest otp timestamp: %w", err)
	}
	return &t, nil
}

// ReplaceActiveOTP invalidates all previous unused OTPs for the same user+purpose before inserting the new code.
func (s *PostgresStore) ReplaceActiveOTP(ctx context.Context, otp *OTPCode, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin replace otp tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE otp_codes
		SET invalidated_at = $3
		WHERE user_id = $1::uuid
		  AND purpose = $2
		  AND used_at IS NULL
		  AND invalidated_at IS NULL
	`, otp.UserID, otp.Purpose, now); err != nil {
		return fmt.Errorf("invalidate older otps: %w", err)
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO otp_codes (org_id, user_id, purpose, code_hash, expires_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)
		RETURNING id::text
	`, otp.OrgID, otp.UserID, otp.Purpose, otp.CodeHash, otp.ExpiresAt, otp.CreatedAt).Scan(&otp.ID); err != nil {
		return fmt.Errorf("insert replacement otp: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit replace otp tx: %w", err)
	}
	return nil
}

func (s *PostgresStore) RecordFailedOTPAttempt(ctx context.Context, otpID string, maxAttempts int, now time.Time) (int, bool, error) {
	var attempts int
	var invalidatedAt *time.Time
	err := s.pool.QueryRow(ctx, `
		UPDATE otp_codes
		SET attempts = attempts + 1,
		    invalidated_at = CASE WHEN attempts + 1 >= $2 THEN $3 ELSE invalidated_at END
		WHERE id = $1::uuid
		RETURNING attempts, invalidated_at
	`, otpID, maxAttempts, now).Scan(&attempts, &invalidatedAt)
	if err != nil {
		return 0, false, fmt.Errorf("record failed otp attempt: %w", err)
	}
	return attempts, invalidatedAt != nil, nil
}

// ConsumeOTPAndActivateUser marks the OTP used and activates the user inside one transaction so partial state cannot occur.
func (s *PostgresStore) ConsumeOTPAndActivateUser(ctx context.Context, otpID, userID string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin verify tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE otp_codes
		SET used_at = $2
		WHERE id = $1::uuid AND used_at IS NULL AND invalidated_at IS NULL
	`, otpID, now)
	if err != nil {
		return fmt.Errorf("consume otp: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidOTP
	}

	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET status = 'ACTIVE',
		    email_verified_at = COALESCE(email_verified_at, $2),
		    updated_at = $2
		WHERE id = $1::uuid
	`, userID, now); err != nil {
		return fmt.Errorf("activate user: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit verify tx: %w", err)
	}
	return nil
}

// RecordFailedLogin atomically updates the 15-minute failure counter and locks the account on the 5th failure (FR-AUTH-05).
func (s *PostgresStore) RecordFailedLogin(ctx context.Context, userID string, threshold int, window, lockDuration time.Duration, now time.Time) (bool, error) {
	var count int
	var lockedUntil *time.Time
	windowStartCutoff := now.Add(-window)
	lockUntilTarget := now.Add(lockDuration)

	err := s.pool.QueryRow(ctx, `
		UPDATE users
		SET failed_login_count = CASE
				WHEN failed_window_start IS NULL OR failed_window_start < $2 THEN 1
				ELSE failed_login_count + 1
			END,
			failed_window_start = CASE
				WHEN failed_window_start IS NULL OR failed_window_start < $2 THEN $3
				ELSE failed_window_start
			END,
			locked_until = CASE
				WHEN (CASE
					WHEN failed_window_start IS NULL OR failed_window_start < $2 THEN 1
					ELSE failed_login_count + 1
				END) >= $4 THEN $5
				ELSE locked_until
			END,
			updated_at = $3
		WHERE id = $1::uuid
		RETURNING failed_login_count, locked_until
	`, userID, windowStartCutoff, now, threshold, lockUntilTarget).Scan(&count, &lockedUntil)
	if err != nil {
		return false, fmt.Errorf("record failed login: %w", err)
	}
	return count >= threshold && lockedUntil != nil, nil
}

func (s *PostgresStore) ResetLoginFailures(ctx context.Context, userID string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE users
		SET failed_login_count = 0,
		    failed_window_start = NULL,
		    locked_until = NULL,
		    updated_at = $2
		WHERE id = $1::uuid
	`, userID, now)
	if err != nil {
		return fmt.Errorf("reset login failures: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateRefreshToken(ctx context.Context, rt *RefreshToken) error {
	var ipArg any
	if rt.IP != "" {
		ipArg = rt.IP
	}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO refresh_tokens (org_id, user_id, family_id, token_hash, expires_at, created_at, user_agent, ip)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::inet)
		RETURNING id::text
	`, rt.OrgID, rt.UserID, rt.FamilyID, rt.TokenHash, rt.ExpiresAt, rt.CreatedAt, nullableStr(rt.UserAgent), ipArg).Scan(&rt.ID)
	if err != nil {
		return fmt.Errorf("create refresh token: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	var rt RefreshToken
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, user_id::text, family_id::text, token_hash,
		       expires_at, revoked_at, replaced_by::text, created_at, COALESCE(user_agent, ''), COALESCE(host(ip), '')
		FROM refresh_tokens
		WHERE token_hash = $1
	`, tokenHash).Scan(
		&rt.ID, &rt.OrgID, &rt.UserID, &rt.FamilyID, &rt.TokenHash,
		&rt.ExpiresAt, &rt.RevokedAt, &rt.ReplacedBy, &rt.CreatedAt, &rt.UserAgent, &rt.IP,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("get refresh token: %w", err)
	}
	return &rt, nil
}

// RotateRefreshToken atomically issues the successor token and revokes the predecessor in the same family.
func (s *PostgresStore) RotateRefreshToken(ctx context.Context, oldID string, next *RefreshToken, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rotate tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ipArg any
	if next.IP != "" {
		ipArg = next.IP
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO refresh_tokens (org_id, user_id, family_id, token_hash, expires_at, created_at, user_agent, ip)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::inet)
		RETURNING id::text
	`, next.OrgID, next.UserID, next.FamilyID, next.TokenHash, next.ExpiresAt, next.CreatedAt, nullableStr(next.UserAgent), ipArg).Scan(&next.ID)
	if err != nil {
		return fmt.Errorf("insert rotated refresh token: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET revoked_at = $3, replaced_by = $2::uuid
		WHERE id = $1::uuid AND revoked_at IS NULL
	`, oldID, next.ID, now)
	if err != nil {
		return fmt.Errorf("revoke old refresh token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTokenReuse
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rotate tx: %w", err)
	}
	return nil
}

func (s *PostgresStore) RevokeRefreshToken(ctx context.Context, tokenID string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = $2 WHERE id = $1::uuid AND revoked_at IS NULL
	`, tokenID, now)
	if err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

func (s *PostgresStore) RevokeRefreshFamily(ctx context.Context, familyID string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = $2 WHERE family_id = $1::uuid AND revoked_at IS NULL
	`, familyID, now)
	if err != nil {
		return fmt.Errorf("revoke refresh family: %w", err)
	}
	return nil
}

// ConsumeOTPAndResetPassword atomically consumes the reset OTP, updates the password hash, clears lockouts, and revokes sessions.
func (s *PostgresStore) ConsumeOTPAndResetPassword(ctx context.Context, otpID, userID, passwordHash string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin password reset tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE otp_codes
		SET used_at = $2
		WHERE id = $1::uuid AND used_at IS NULL AND invalidated_at IS NULL
	`, otpID, now)
	if err != nil {
		return fmt.Errorf("consume reset otp: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidOTP
	}

	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET password_hash = $2,
		    failed_login_count = 0,
		    failed_window_start = NULL,
		    locked_until = NULL,
		    updated_at = $3
		WHERE id = $1::uuid
	`, userID, passwordHash, now); err != nil {
		return fmt.Errorf("update user password: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET revoked_at = $2
		WHERE user_id = $1::uuid AND revoked_at IS NULL
	`, userID, now); err != nil {
		return fmt.Errorf("revoke user sessions on reset: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit password reset tx: %w", err)
	}
	return nil
}

func (s *PostgresStore) HasAdminOrOwner(ctx context.Context, orgID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			JOIN users u ON u.id = ur.user_id
			WHERE ur.org_id = $1::uuid
			  AND u.org_id = $1::uuid
			  AND r.name IN ('OWNER', 'ADMIN')
		)
	`, orgID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check existing admin or owner: %w", err)
	}
	return ok, nil
}

func (s *PostgresStore) CreateInitialAdmin(ctx context.Context, orgID, email, fullName, passwordHash string, now time.Time) (*User, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin initial admin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "initial-admin:"+orgID); err != nil {
		return nil, fmt.Errorf("lock initial admin seed: %w", err)
	}

	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND r.name IN ('OWNER', 'ADMIN')
		)
	`, orgID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("recheck admin inside tx: %w", err)
	}
	if exists {
		return nil, nil
	}

	u := &User{
		OrgID:              orgID,
		Email:              email,
		FullName:           fullName,
		PasswordHash:       passwordHash,
		Status:             UserStatusActive,
		EmailVerifiedAt:    &now,
		MustChangePassword: true,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, password_hash, status, email_verified_at, must_change_password, created_at, updated_at)
		VALUES ($1::uuid, lower($2), $3, $4, 'ACTIVE', $5, true, $5, $5)
		RETURNING id::text, created_at
	`, orgID, email, fullName, passwordHash, now).Scan(&u.ID, &u.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert initial admin: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
		SELECT $1::uuid, $2::uuid, r.id, 'ORGANIZATION'
		FROM roles r
		WHERE r.is_system = true AND r.name = 'OWNER'
		ON CONFLICT DO NOTHING
	`, orgID, u.ID)
	if err != nil {
		return nil, fmt.Errorf("assign initial admin OWNER role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, fmt.Errorf("system role OWNER not found")
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit initial admin tx: %w", err)
	}
	return u, nil
}

func (s *PostgresStore) ChangePasswordAndRevokeOtherSessions(ctx context.Context, userID, passwordHash, keepTokenHash string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin change password tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET password_hash = $2, must_change_password = false, updated_at = $3
		WHERE id = $1::uuid
	`, userID, passwordHash, now); err != nil {
		return fmt.Errorf("update password: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET revoked_at = $2
		WHERE user_id = $1::uuid AND revoked_at IS NULL AND ($3 = '' OR token_hash <> $3)
	`, userID, now, keepTokenHash); err != nil {
		return fmt.Errorf("revoke other refresh tokens: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit change password tx: %w", err)
	}
	return nil
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
