package rbac

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store isolates all RBAC SQL queries from business logic.
type Store interface {
	ListUserGrants(ctx context.Context, orgID, userID string) ([]GrantRow, error)
	ListUserRoleAssignments(ctx context.Context, orgID, userID string) ([]UserRoleAssignment, error)
	ListRoles(ctx context.Context, orgID string) ([]Role, error)
	GetRoleByID(ctx context.Context, orgID, roleID string) (*Role, error)
	GetRoleByName(ctx context.Context, orgID, name string) (*Role, error)
	CreateRole(ctx context.Context, orgID string, in CreateRoleInput) (*Role, error)
	UpdateRole(ctx context.Context, orgID, roleID string, in UpdateRoleInput) (*Role, error)
	UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error)
	AssignUserRole(ctx context.Context, orgID, userID, roleID, scopeType string, scopeID *string) (*UserRoleAssignment, error)
	RemoveUserRole(ctx context.Context, orgID, userID, assignmentID string) error
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) ListUserGrants(ctx context.Context, orgID, userID string) ([]GrantRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.name, ur.scope_type, ur.scope_id::text, p.resource, p.action, rp.scope
		FROM user_roles ur
		JOIN users u ON u.id = ur.user_id AND u.org_id = ur.org_id
		JOIN roles r ON r.id = ur.role_id
		JOIN role_permissions rp ON rp.role_id = r.id
		JOIN permissions p ON p.id = rp.permission_id
		WHERE ur.org_id = $1::uuid
		  AND ur.user_id = $2::uuid
		  AND u.status = 'ACTIVE'
	`, orgID, userID)
	if err != nil {
		return nil, fmt.Errorf("query user grants: %w", err)
	}
	defer rows.Close()

	var out []GrantRow
	for rows.Next() {
		var g GrantRow
		if err := rows.Scan(&g.RoleName, &g.ScopeType, &g.ScopeID, &g.Resource, &g.Action, &g.PermScope); err != nil {
			return nil, fmt.Errorf("scan user grant: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListUserRoleAssignments(ctx context.Context, orgID, userID string) ([]UserRoleAssignment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ur.id::text, ur.org_id::text, ur.user_id::text, ur.role_id::text, r.name,
		       ur.scope_type, ur.scope_id::text, ur.created_at
		FROM user_roles ur
		JOIN roles r ON r.id = ur.role_id
		WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid
		ORDER BY ur.created_at ASC
	`, orgID, userID)
	if err != nil {
		return nil, fmt.Errorf("list user role assignments: %w", err)
	}
	defer rows.Close()

	var out []UserRoleAssignment
	for rows.Next() {
		var a UserRoleAssignment
		if err := rows.Scan(&a.ID, &a.OrgID, &a.UserID, &a.RoleID, &a.RoleName, &a.ScopeType, &a.ScopeID, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan user role assignment: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListRoles(ctx context.Context, orgID string) ([]Role, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, org_id::text, name, description, is_system, created_at
		FROM roles
		WHERE is_system = true OR org_id = $1::uuid
		ORDER BY is_system DESC, name ASC
	`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	defer rows.Close()

	var roles []Role
	for rows.Next() {
		var r Role
		if err := rows.Scan(&r.ID, &r.OrgID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan role: %w", err)
		}
		roles = append(roles, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range roles {
		perms, err := s.listRolePermissions(ctx, roles[i].ID)
		if err != nil {
			return nil, err
		}
		roles[i].Permissions = perms
	}
	return roles, nil
}

func (s *PostgresStore) GetRoleByID(ctx context.Context, orgID, roleID string) (*Role, error) {
	var r Role
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, description, is_system, created_at
		FROM roles
		WHERE id = $1::uuid AND (is_system = true OR org_id = $2::uuid)
	`, roleID, orgID).Scan(&r.ID, &r.OrgID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get role by id: %w", err)
	}
	perms, err := s.listRolePermissions(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	r.Permissions = perms
	return &r, nil
}

func (s *PostgresStore) GetRoleByName(ctx context.Context, orgID, name string) (*Role, error) {
	var r Role
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, description, is_system, created_at
		FROM roles
		WHERE upper(name) = upper($1) AND (is_system = true OR org_id = $2::uuid)
		ORDER BY org_id NULLS LAST
		LIMIT 1
	`, name, orgID).Scan(&r.ID, &r.OrgID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get role by name: %w", err)
	}
	return &r, nil
}

func (s *PostgresStore) CreateRole(ctx context.Context, orgID string, in CreateRoleInput) (*Role, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var r Role
	err = tx.QueryRow(ctx, `
		INSERT INTO roles (org_id, name, description, is_system)
		VALUES ($1::uuid, $2, $3, false)
		RETURNING id::text, org_id::text, name, description, is_system, created_at
	`, orgID, strings.ToUpper(strings.TrimSpace(in.Name)), strings.TrimSpace(in.Description)).Scan(
		&r.ID, &r.OrgID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("insert role: %w", err)
	}

	if err := replaceRolePermsTx(ctx, tx, r.ID, in.Permissions); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create role tx: %w", err)
	}
	r.Permissions = in.Permissions
	return &r, nil
}

func (s *PostgresStore) UpdateRole(ctx context.Context, orgID, roleID string, in UpdateRoleInput) (*Role, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update role tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var r Role
	err = tx.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, description, is_system, created_at
		FROM roles
		WHERE id = $1::uuid AND org_id = $2::uuid AND is_system = false
	`, roleID, orgID).Scan(&r.ID, &r.OrgID, &r.Name, &r.Description, &r.IsSystem, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select role for update: %w", err)
	}

	name := r.Name
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		name = strings.ToUpper(strings.TrimSpace(*in.Name))
	}
	desc := r.Description
	if in.Description != nil {
		desc = strings.TrimSpace(*in.Description)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE roles SET name = $2, description = $3 WHERE id = $1::uuid
	`, roleID, name, desc); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("update role: %w", err)
	}
	r.Name = name
	r.Description = desc

	if in.Permissions != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM role_permissions WHERE role_id = $1::uuid`, roleID); err != nil {
			return nil, fmt.Errorf("clear role permissions: %w", err)
		}
		if err := replaceRolePermsTx(ctx, tx, roleID, in.Permissions); err != nil {
			return nil, err
		}
		r.Permissions = in.Permissions
	} else {
		perms, err := s.listRolePermissions(ctx, roleID)
		if err != nil {
			return nil, err
		}
		r.Permissions = perms
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update role tx: %w", err)
	}
	return &r, nil
}

func (s *PostgresStore) UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid AND org_id = $2::uuid)
	`, userID, orgID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check user in org: %w", err)
	}
	return exists, nil
}

func (s *PostgresStore) AssignUserRole(ctx context.Context, orgID, userID, roleID, scopeType string, scopeID *string) (*UserRoleAssignment, error) {
	var a UserRoleAssignment
	err := s.pool.QueryRow(ctx, `
		INSERT INTO user_roles (org_id, user_id, role_id, scope_type, scope_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid)
		ON CONFLICT (org_id, user_id, role_id, scope_type, COALESCE(scope_id, '00000000-0000-0000-0000-000000000000'::uuid))
		DO UPDATE SET scope_type = EXCLUDED.scope_type
		RETURNING id::text, org_id::text, user_id::text, role_id::text, scope_type, scope_id::text, created_at
	`, orgID, userID, roleID, scopeType, scopeID).Scan(
		&a.ID, &a.OrgID, &a.UserID, &a.RoleID, &a.ScopeType, &a.ScopeID, &a.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("assign user role: %w", err)
	}
	_ = s.pool.QueryRow(ctx, `SELECT name FROM roles WHERE id = $1::uuid`, roleID).Scan(&a.RoleName)
	return &a, nil
}

func (s *PostgresStore) RemoveUserRole(ctx context.Context, orgID, userID, assignmentID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM user_roles
		WHERE id = $1::uuid AND org_id = $2::uuid AND user_id = $3::uuid
	`, assignmentID, orgID, userID)
	if err != nil {
		return fmt.Errorf("remove user role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) listRolePermissions(ctx context.Context, roleID string) ([]RolePermission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.resource, p.action, rp.scope
		FROM role_permissions rp
		JOIN permissions p ON p.id = rp.permission_id
		WHERE rp.role_id = $1::uuid
		ORDER BY p.resource, p.action
	`, roleID)
	if err != nil {
		return nil, fmt.Errorf("list role permissions: %w", err)
	}
	defer rows.Close()

	var out []RolePermission
	for rows.Next() {
		var rp RolePermission
		if err := rows.Scan(&rp.Resource, &rp.Action, &rp.Scope); err != nil {
			return nil, fmt.Errorf("scan role permission: %w", err)
		}
		out = append(out, rp)
	}
	return out, rows.Err()
}

func replaceRolePermsTx(ctx context.Context, tx pgx.Tx, roleID string, perms []RolePermission) error {
	for _, rp := range perms {
		var permID string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM permissions WHERE resource = $1 AND action = $2
		`, strings.ToLower(rp.Resource), strings.ToLower(rp.Action)).Scan(&permID)
		if errors.Is(err, pgx.ErrNoRows) {
			return NewValidationError(fmt.Sprintf("Unknown permission %s:%s.", rp.Resource, rp.Action))
		}
		if err != nil {
			return fmt.Errorf("lookup permission: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO role_permissions (role_id, permission_id, scope)
			VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT (role_id, permission_id) DO UPDATE SET scope = EXCLUDED.scope
		`, roleID, permID, strings.ToUpper(rp.Scope)); err != nil {
			return fmt.Errorf("upsert role permission: %w", err)
		}
	}
	return nil
}
