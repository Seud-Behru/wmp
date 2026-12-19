package invitations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/auth"
	"wmp/internal/helpers"
)

type ActorScope struct {
	IsOrgAdmin  bool
	HeadDeptIDs []string
}

type DepartmentRef struct {
	ID   string
	Name string
}

type TeamRef struct {
	ID           string
	Name         string
	DepartmentID *string
}

type Store interface {
	GetActorInviteScope(ctx context.Context, orgID, userID string) (ActorScope, error)
	GetDepartment(ctx context.Context, orgID, deptID string) (*DepartmentRef, error)
	GetTeam(ctx context.Context, orgID, teamID string) (*TeamRef, error)
	CreateInvitation(ctx context.Context, orgID, actorID, email, role, deptID string, teamID *string, tokenHash string, expiresAt, now time.Time) (*Invitation, error)
	ListInvitations(ctx context.Context, orgID string, deptFilter []string, status string, lp helpers.ListParams, now time.Time) ([]Invitation, int, error)
	GetInvitationByID(ctx context.Context, orgID, id string, now time.Time) (*Invitation, error)
	ResendInvitation(ctx context.Context, orgID, id, newTokenHash string, expiresAt, now time.Time) (*Invitation, error)
	RevokeInvitation(ctx context.Context, orgID, id string, now time.Time) (*Invitation, error)
	ValidateToken(ctx context.Context, tokenHash string, now time.Time) (*ValidateInvitationResponse, error)
	AcceptInviteTx(ctx context.Context, tokenHash, fullName, passwordHash, refreshTokenHash, familyID, ua, ip string, refreshTTL time.Duration, now time.Time) (*auth.User, *Invitation, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) GetActorInviteScope(ctx context.Context, orgID, userID string) (ActorScope, error) {
	var scope ActorScope
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid
			  AND ur.user_id = $2::uuid
			  AND ur.scope_type = 'ORGANIZATION'
			  AND ur.scope_id IS NULL
			  AND upper(r.name) IN ('OWNER', 'ADMIN')
		)
	`, orgID, userID).Scan(&scope.IsOrgAdmin)
	if err != nil {
		return scope, fmt.Errorf("check org invite admin scope: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT d.id::text
		FROM departments d
		WHERE d.org_id = $1::uuid AND d.head_id = $2::uuid AND d.archived_at IS NULL
		  AND EXISTS (
			SELECT 1 FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid AND upper(r.name) IN ('DEPARTMENT_HEAD', 'DEPT_HEAD')
		  )
		UNION
		SELECT ur.scope_id::text
		FROM user_roles ur
		JOIN roles r ON r.id = ur.role_id
		WHERE ur.org_id = $1::uuid
		  AND ur.user_id = $2::uuid
		  AND ur.scope_type = 'DEPARTMENT'
		  AND ur.scope_id IS NOT NULL
		  AND upper(r.name) IN ('DEPARTMENT_HEAD', 'DEPT_HEAD')
	`, orgID, userID)
	if err != nil {
		return scope, fmt.Errorf("list actor head departments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return scope, err
		}
		scope.HeadDeptIDs = append(scope.HeadDeptIDs, id)
	}
	return scope, rows.Err()
}

func (s *PostgresStore) GetDepartment(ctx context.Context, orgID, deptID string) (*DepartmentRef, error) {
	var d DepartmentRef
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name
		FROM departments
		WHERE org_id = $1::uuid AND id = $2::uuid AND archived_at IS NULL
	`, orgID, deptID).Scan(&d.ID, &d.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get department: %w", err)
	}
	return &d, nil
}

func (s *PostgresStore) GetTeam(ctx context.Context, orgID, teamID string) (*TeamRef, error) {
	var tm TeamRef
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, department_id::text
		FROM teams
		WHERE org_id = $1::uuid AND id = $2::uuid AND archived_at IS NULL
	`, orgID, teamID).Scan(&tm.ID, &tm.Name, &tm.DepartmentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get team: %w", err)
	}
	return &tm, nil
}

func computeStatusSQL(nowParam int) string {
	return fmt.Sprintf(`CASE
		WHEN i.revoked_at IS NOT NULL THEN 'REVOKED'
		WHEN i.accepted_at IS NOT NULL THEN 'ACCEPTED'
		WHEN i.expires_at <= $%d THEN 'EXPIRED'
		ELSE 'PENDING'
	END`, nowParam)
}

func (s *PostgresStore) CreateInvitation(ctx context.Context, orgID, actorID, email, role, deptID string, teamID *string, tokenHash string, expiresAt, now time.Time) (*Invitation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent invitations for the same email within an org.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, orgID+":"+email); err != nil {
		return nil, fmt.Errorf("lock invitation email: %w", err)
	}

	var accountExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users WHERE org_id = $1::uuid AND lower(email) = lower($2))
	`, orgID, email).Scan(&accountExists); err != nil {
		return nil, fmt.Errorf("check existing user: %w", err)
	}
	if accountExists {
		return nil, NewConflictError("ACCOUNT_EXISTS", "An account with this email already exists.")
	}

	var pendingExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM invitations
			WHERE org_id = $1::uuid
			  AND lower(email) = lower($2)
			  AND accepted_at IS NULL
			  AND revoked_at IS NULL
			  AND expires_at > $3
		)
	`, orgID, email, now).Scan(&pendingExists); err != nil {
		return nil, fmt.Errorf("check pending invite: %w", err)
	}
	if pendingExists {
		return nil, NewConflictError("PENDING_INVITE_EXISTS", "A pending invitation already exists for this email.")
	}

	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO invitations (org_id, email, role, department_id, team_id, invited_by, token_hash, expires_at, created_at, updated_at)
		VALUES ($1::uuid, lower($2), $3, NULLIF($4, '')::uuid, $5::uuid, $6::uuid, $7, $8, $9, $9)
		RETURNING id::text
	`, orgID, email, role, deptID, teamID, actorID, tokenHash, expiresAt, now).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("insert invitation: %w", err)
	}

	inv, err := scanInvitationRow(tx.QueryRow(ctx, invitationSelectSQL(2)+` WHERE i.org_id = $1::uuid AND i.id = $3::uuid`, orgID, now, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create invitation: %w", err)
	}
	return inv, nil
}

func invitationSelectSQL(nowParam int) string {
	return `SELECT i.id::text, i.org_id::text, i.email, i.role, i.department_id::text, d.name,
		i.team_id::text, t.name, i.invited_by::text, i.expires_at, i.accepted_at, i.revoked_at, ` +
		computeStatusSQL(nowParam) + `, i.created_at, i.updated_at
		FROM invitations i
		LEFT JOIN departments d ON d.id = i.department_id
		LEFT JOIN teams t ON t.id = i.team_id`
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanInvitationRow(r rowScanner) (*Invitation, error) {
	var inv Invitation
	var deptID, deptName *string
	err := r.Scan(
		&inv.ID, &inv.OrgID, &inv.Email, &inv.Role, &deptID, &deptName,
		&inv.TeamID, &inv.TeamName, &inv.InvitedBy, &inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt,
		&inv.Status, &inv.CreatedAt, &inv.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan invitation: %w", err)
	}
	if deptID != nil {
		inv.DepartmentID = *deptID
	}
	if deptName != nil {
		inv.DepartmentName = *deptName
	}
	return &inv, nil
}

func (s *PostgresStore) ListInvitations(ctx context.Context, orgID string, deptFilter []string, status string, lp helpers.ListParams, now time.Time) ([]Invitation, int, error) {
	conds := []string{"i.org_id = $1::uuid", "$2::timestamptz IS NOT NULL"}
	args := []any{orgID, now}
	idx := 3

	if len(deptFilter) > 0 {
		conds = append(conds, fmt.Sprintf("i.department_id = ANY($%d::uuid[])", idx))
		args = append(args, deptFilter)
		idx++
	}
	if status != "" {
		switch status {
		case StatusRevoked:
			conds = append(conds, "i.revoked_at IS NOT NULL")
		case StatusAccepted:
			conds = append(conds, "i.revoked_at IS NULL AND i.accepted_at IS NOT NULL")
		case StatusExpired:
			conds = append(conds, "i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.expires_at <= $2")
		case StatusPending:
			conds = append(conds, "i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.expires_at > $2")
		}
	}
	if q := strings.TrimSpace(lp.Search); q != "" {
		conds = append(conds, fmt.Sprintf("lower(i.email) LIKE lower($%d)", idx))
		args = append(args, "%"+q+"%")
		idx++
	}

	where := strings.Join(conds, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM invitations i WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count invitations: %w", err)
	}

	sortExpr := lp.SortExpr
	if sortExpr == "" {
		sortExpr = "i.created_at"
	}
	query := invitationSelectSQL(2) + ` WHERE ` + where + fmt.Sprintf(` ORDER BY %s %s LIMIT $%d OFFSET $%d`, sortExpr, lp.SortDir, idx, idx+1)
	args = append(args, lp.PageSize, lp.Offset)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list invitations: %w", err)
	}
	defer rows.Close()

	items := make([]Invitation, 0)
	for rows.Next() {
		inv, err := scanInvitationRow(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *inv)
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetInvitationByID(ctx context.Context, orgID, id string, now time.Time) (*Invitation, error) {
	return scanInvitationRow(s.pool.QueryRow(ctx, invitationSelectSQL(2)+` WHERE i.org_id = $1::uuid AND i.id = $3::uuid`, orgID, now, id))
}

func (s *PostgresStore) ResendInvitation(ctx context.Context, orgID, id, newTokenHash string, expiresAt, now time.Time) (*Invitation, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE invitations
		SET token_hash = $3, expires_at = $4, updated_at = $5
		WHERE org_id = $1::uuid AND id = $2::uuid AND accepted_at IS NULL AND revoked_at IS NULL
	`, orgID, id, newTokenHash, expiresAt, now)
	if err != nil {
		return nil, fmt.Errorf("resend invitation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existing, err := s.GetInvitationByID(ctx, orgID, id, now)
		if err != nil {
			return nil, err
		}
		return nil, NewConflictError("INVITE_FINALIZED", fmt.Sprintf("Invitation already %s and cannot be resent.", strings.ToLower(existing.Status)))
	}
	return s.GetInvitationByID(ctx, orgID, id, now)
}

func (s *PostgresStore) RevokeInvitation(ctx context.Context, orgID, id string, now time.Time) (*Invitation, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE invitations
		SET revoked_at = $3, updated_at = $3
		WHERE org_id = $1::uuid AND id = $2::uuid AND accepted_at IS NULL AND revoked_at IS NULL
	`, orgID, id, now)
	if err != nil {
		return nil, fmt.Errorf("revoke invitation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existing, err := s.GetInvitationByID(ctx, orgID, id, now)
		if err != nil {
			return nil, err
		}
		return nil, NewConflictError("INVITE_FINALIZED", fmt.Sprintf("Invitation already %s.", strings.ToLower(existing.Status)))
	}
	return s.GetInvitationByID(ctx, orgID, id, now)
}

func (s *PostgresStore) ValidateToken(ctx context.Context, tokenHash string, now time.Time) (*ValidateInvitationResponse, error) {
	var res ValidateInvitationResponse
	var inv Invitation
	var deptName *string
	err := s.pool.QueryRow(ctx, `
		SELECT i.email, i.role, d.name, t.name, i.expires_at, i.accepted_at, i.revoked_at
		FROM invitations i
		LEFT JOIN departments d ON d.id = i.department_id
		LEFT JOIN teams t ON t.id = i.team_id
		WHERE i.token_hash = $1
	`, tokenHash).Scan(
		&res.Email, &res.Role, &deptName, &res.TeamName,
		&inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("validate invitation token: %w", err)
	}
	if stateErr := invitationStateError(inv, now); stateErr != nil {
		return nil, stateErr
	}
	if deptName != nil {
		res.DepartmentName = *deptName
	}
	res.ExpiresAt = inv.ExpiresAt
	return &res, nil
}

func (s *PostgresStore) AcceptInviteTx(ctx context.Context, tokenHash, fullName, passwordHash, refreshTokenHash, familyID, ua, ip string, refreshTTL time.Duration, now time.Time) (*auth.User, *Invitation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inv Invitation
	var deptID *string
	err = tx.QueryRow(ctx, `
		SELECT id::text, org_id::text, email, role, department_id::text, team_id::text, invited_by::text, expires_at, accepted_at, revoked_at, created_at, updated_at
		FROM invitations
		WHERE token_hash = $1
		FOR UPDATE
	`, tokenHash).Scan(
		&inv.ID, &inv.OrgID, &inv.Email, &inv.Role, &deptID, &inv.TeamID, &inv.InvitedBy,
		&inv.ExpiresAt, &inv.AcceptedAt, &inv.RevokedAt, &inv.CreatedAt, &inv.UpdatedAt,
	)
	if deptID != nil {
		inv.DepartmentID = *deptID
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("lock invitation: %w", err)
	}
	if stateErr := invitationStateError(inv, now); stateErr != nil {
		return nil, nil, stateErr
	}
	if inv.Role == RoleOwner || !isValidInviteRole(inv.Role) {
		return nil, nil, ErrForbidden
	}
	if roleRequiresDepartment(inv.Role) && inv.DepartmentID == "" {
		return nil, nil, ErrForbidden
	}
	if inv.DepartmentID != "" {
		var valid bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM departments
				WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL
			)
		`, inv.DepartmentID, inv.OrgID).Scan(&valid); err != nil {
			return nil, nil, fmt.Errorf("validate invitation department: %w", err)
		}
		if !valid {
			return nil, nil, ErrNotFound
		}
	}
	if inv.TeamID != nil && *inv.TeamID != "" {
		var valid bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM teams
				WHERE id = $1::uuid AND org_id = $2::uuid AND department_id = $3::uuid
				  AND archived_at IS NULL
			)
		`, *inv.TeamID, inv.OrgID, inv.DepartmentID).Scan(&valid); err != nil {
			return nil, nil, fmt.Errorf("validate invitation team: %w", err)
		}
		if !valid {
			return nil, nil, ErrNotFound
		}
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, inv.OrgID+":"+inv.Email); err != nil {
		return nil, nil, fmt.Errorf("lock invited email: %w", err)
	}

	user := &auth.User{
		OrgID:           inv.OrgID,
		Email:           inv.Email,
		FullName:        fullName,
		PasswordHash:    passwordHash,
		Status:          auth.UserStatusActive,
		EmailVerifiedAt: &now,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO users (org_id, email, full_name, password_hash, status, email_verified_at, created_at, updated_at)
		VALUES ($1::uuid, lower($2), $3, $4, 'ACTIVE', $5, $5, $5)
		RETURNING id::text, created_at
	`, user.OrgID, user.Email, user.FullName, user.PasswordHash, now).Scan(&user.ID, &user.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, nil, NewConflictError("ACCOUNT_EXISTS", "An account with this email already exists.")
		}
		return nil, nil, fmt.Errorf("insert invited user: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
		SELECT $1::uuid, $2::uuid, r.id, 'ORGANIZATION'
		FROM roles r
		WHERE r.is_system = true AND r.name = $3
		ON CONFLICT DO NOTHING
	`, inv.OrgID, user.ID, inv.Role)
	if err != nil {
		return nil, nil, fmt.Errorf("assign invited role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, nil, fmt.Errorf("system role %q not found", inv.Role)
	}

	if inv.DepartmentID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO department_members (org_id, department_id, user_id, added_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4)
			ON CONFLICT (department_id, user_id) DO NOTHING
		`, inv.OrgID, inv.DepartmentID, user.ID, now); err != nil {
			return nil, nil, fmt.Errorf("add department member: %w", err)
		}
	}

	if inv.TeamID != nil && *inv.TeamID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO team_members (team_id, user_id, org_id)
			VALUES ($1::uuid, $2::uuid, $3::uuid)
			ON CONFLICT (team_id, user_id) DO NOTHING
		`, *inv.TeamID, user.ID, inv.OrgID); err != nil {
			return nil, nil, fmt.Errorf("add team member: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE invitations
		SET accepted_at = $2, updated_at = $2
		WHERE id = $1::uuid
	`, inv.ID, now); err != nil {
		return nil, nil, fmt.Errorf("mark invitation accepted: %w", err)
	}
	inv.AcceptedAt = &now
	inv.UpdatedAt = now
	inv.Status = StatusAccepted

	var ipPtr *string
	if ip != "" {
		ipPtr = &ip
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO refresh_tokens (org_id, user_id, family_id, token_hash, expires_at, created_at, user_agent, ip)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::inet)
	`, inv.OrgID, user.ID, familyID, refreshTokenHash, now.Add(refreshTTL), now, ua, ipPtr); err != nil {
		return nil, nil, fmt.Errorf("create session refresh token: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit accept invite: %w", err)
	}
	return user, &inv, nil
}
