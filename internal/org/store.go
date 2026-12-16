package org

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

// Store isolates all SQL for departments, teams, groups, programs, and users directory.
type Store interface {
	UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error)
	IsDepartmentMember(ctx context.Context, orgID, deptID, userID string) (bool, error)

	// Departments
	ListDepartments(ctx context.Context, orgID string, parentID *string, lp helpers.ListParams) ([]Department, int, error)
	ListDepartmentsScoped(ctx context.Context, orgID, deptUserID string, parentID *string, lp helpers.ListParams) ([]Department, int, error)
	GetDepartment(ctx context.Context, orgID, deptID string) (*Department, error)
	CreateDepartment(ctx context.Context, orgID string, in CreateDepartmentInput) (*Department, error)
	UpdateDepartment(ctx context.Context, orgID, deptID string, in UpdateDepartmentInput, now time.Time) (*Department, error)
	IsDepartmentDescendant(ctx context.Context, orgID, candidateParentID, deptID string) (bool, error)
	ListDepartmentMembers(ctx context.Context, orgID, deptID string, lp helpers.ListParams) ([]MemberSummary, int, error)
	AddDepartmentMember(ctx context.Context, orgID, deptID, userID string) error
	RemoveDepartmentMember(ctx context.Context, orgID, deptID, userID string) error

	// Teams
	ListTeams(ctx context.Context, orgID string, deptID *string, lp helpers.ListParams) ([]Team, int, error)
	ListTeamsScoped(ctx context.Context, orgID, deptUserID string, deptID *string, lp helpers.ListParams) ([]Team, int, error)
	GetTeam(ctx context.Context, orgID, teamID string) (*Team, error)
	CreateTeam(ctx context.Context, orgID string, in CreateTeamInput) (*Team, error)
	UpdateTeam(ctx context.Context, orgID, teamID string, in UpdateTeamInput, now time.Time) (*Team, error)
	ListTeamMembers(ctx context.Context, orgID, teamID string, lp helpers.ListParams) ([]MemberSummary, int, error)
	AddTeamMember(ctx context.Context, orgID, teamID, userID string) error
	RemoveTeamMember(ctx context.Context, orgID, teamID, userID string) error

	// Groups
	ListGroups(ctx context.Context, orgID string, lp helpers.ListParams) ([]Group, int, error)
	GetGroup(ctx context.Context, orgID, groupID string) (*Group, error)
	CreateGroup(ctx context.Context, orgID string, in CreateGroupInput) (*Group, error)
	UpdateGroup(ctx context.Context, orgID, groupID string, in UpdateGroupInput, now time.Time) (*Group, error)
	ListGroupMembers(ctx context.Context, orgID, groupID string, lp helpers.ListParams) ([]MemberSummary, int, error)
	AddGroupMember(ctx context.Context, orgID, groupID, userID string) error
	RemoveGroupMember(ctx context.Context, orgID, groupID, userID string) error

	// Programs
	ListPrograms(ctx context.Context, orgID string, status string, lp helpers.ListParams) ([]Program, int, error)
	GetProgram(ctx context.Context, orgID, programID string) (*Program, error)
	CreateProgram(ctx context.Context, orgID string, in CreateProgramInput) (*Program, error)
	UpdateProgram(ctx context.Context, orgID, programID string, in UpdateProgramInput, now time.Time) (*Program, error)
	ListProgramMembers(ctx context.Context, orgID, programID string, lp helpers.ListParams) ([]MemberSummary, int, error)
	AddProgramMember(ctx context.Context, orgID, programID, userID string) error
	RemoveProgramMember(ctx context.Context, orgID, programID, userID string) error

	// Users directory & lifecycle
	ListUsers(ctx context.Context, orgID, viewerUserID string, teamScoped bool, status string, lp helpers.ListParams) ([]UserRecord, int, error)
	ListUsersByScope(ctx context.Context, orgID, viewerUserID, scopeMode, status string, lp helpers.ListParams) ([]UserRecord, int, error)
	GetUser(ctx context.Context, orgID, userID string) (*UserRecord, error)
	UpdateUser(ctx context.Context, orgID, userID string, in UpdateUserInput, now time.Time) (*UserRecord, error)
	DeactivateUser(ctx context.Context, orgID, userID string, now time.Time) (*UserRecord, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid AND org_id = $2::uuid)
	`, userID, orgID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) IsDepartmentMember(ctx context.Context, orgID, deptID, userID string) (bool, error) {
	var isMember bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM department_members
			WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid
			UNION ALL
			SELECT 1 FROM team_members tm
			JOIN teams t ON t.id = tm.team_id AND t.org_id = tm.org_id
			WHERE tm.org_id = $1::uuid AND t.department_id = $2::uuid AND tm.user_id = $3::uuid
		)
	`, orgID, deptID, userID).Scan(&isMember)
	if err != nil {
		return false, fmt.Errorf("check department membership: %w", err)
	}
	return isMember, nil
}

func mapPGError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "23503":
			return ErrNotFound
		case "23514":
			return NewValidationError("Constraint check failed.")
		}
	}
	return err
}

// --- Departments ---

func (s *PostgresStore) ListDepartments(ctx context.Context, orgID string, parentID *string, lp helpers.ListParams) ([]Department, int, error) {
	return s.ListDepartmentsScoped(ctx, orgID, "", parentID, lp)
}

func (s *PostgresStore) ListDepartmentsScoped(ctx context.Context, orgID, deptUserID string, parentID *string, lp helpers.ListParams) ([]Department, int, error) {
	deptFilter := ""
	args := []any{orgID, parentID, lp.Search}
	if deptUserID != "" {
		deptFilter = ` AND (d.head_id = $4::uuid OR EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = d.id AND dm.user_id = $4::uuid))`
		args = append(args, deptUserID)
	}

	var total int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM departments d
		WHERE d.org_id = $1::uuid
		  AND d.archived_at IS NULL
		  AND ($2::uuid IS NULL OR d.parent_id = $2::uuid)
		  AND ($3 = '' OR d.name ILIKE '%' || $3 || '%')
	`+deptFilter, args...).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count departments: %w", err)
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	query := fmt.Sprintf(`
		SELECT d.id::text, d.org_id::text, d.parent_id::text, d.name, d.head_id::text, head.full_name,
		       (SELECT count(*) FROM department_members dm WHERE dm.department_id = d.id) AS member_count,
		       d.archived_at, d.created_at, d.updated_at
		FROM departments d
		LEFT JOIN users head ON head.id = d.head_id AND head.org_id = d.org_id
		WHERE d.org_id = $1::uuid
		  AND d.archived_at IS NULL
		  AND ($2::uuid IS NULL OR d.parent_id = $2::uuid)
		  AND ($3 = '' OR d.name ILIKE '%%' || $3 || '%%')
		  %s
		ORDER BY d.%s %s
		LIMIT $%d OFFSET $%d
	`, deptFilter, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list departments: %w", err)
	}
	defer rows.Close()

	var items []Department
	for rows.Next() {
		var d Department
		if err := rows.Scan(&d.ID, &d.OrgID, &d.ParentID, &d.Name, &d.HeadID, &d.HeadName, &d.MemberCount, &d.ArchivedAt, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan department: %w", err)
		}
		items = append(items, d)
	}
	if items == nil {
		items = []Department{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetDepartment(ctx context.Context, orgID, deptID string) (*Department, error) {
	var d Department
	err := s.pool.QueryRow(ctx, `
		SELECT d.id::text, d.org_id::text, d.parent_id::text, d.name, d.head_id::text, head.full_name,
		       (SELECT count(*) FROM department_members dm WHERE dm.department_id = d.id) AS member_count,
		       d.archived_at, d.created_at, d.updated_at
		FROM departments d
		LEFT JOIN users head ON head.id = d.head_id AND head.org_id = d.org_id
		WHERE d.id = $1::uuid AND d.org_id = $2::uuid
	`, deptID, orgID).Scan(&d.ID, &d.OrgID, &d.ParentID, &d.Name, &d.HeadID, &d.HeadName, &d.MemberCount, &d.ArchivedAt, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get department: %w", err)
	}
	return &d, nil
}

func (s *PostgresStore) CreateDepartment(ctx context.Context, orgID string, in CreateDepartmentInput) (*Department, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO departments (org_id, parent_id, name, head_id)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid)
		RETURNING id::text
	`, orgID, in.ParentID, in.Name, in.HeadID).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetDepartment(ctx, orgID, id)
}

func (s *PostgresStore) UpdateDepartment(ctx context.Context, orgID, deptID string, in UpdateDepartmentInput, now time.Time) (*Department, error) {
	cur, err := s.GetDepartment(ctx, orgID, deptID)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	parentID := cur.ParentID
	if in.ParentID != nil {
		if *in.ParentID == "" {
			parentID = nil
		} else {
			parentID = in.ParentID
		}
	}
	headID := cur.HeadID
	if in.HeadID != nil {
		if *in.HeadID == "" {
			headID = nil
		} else {
			headID = in.HeadID
		}
	}
	archivedAt := cur.ArchivedAt
	if in.Archive != nil {
		if *in.Archive {
			t := now
			archivedAt = &t
		} else {
			archivedAt = nil
		}
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE departments
		SET name = $3, parent_id = $4::uuid, head_id = $5::uuid, archived_at = $6, updated_at = $7
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, deptID, orgID, name, parentID, headID, archivedAt, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetDepartment(ctx, orgID, deptID)
}

func (s *PostgresStore) IsDepartmentDescendant(ctx context.Context, orgID, candidateParentID, deptID string) (bool, error) {
	var isDesc bool
	err := s.pool.QueryRow(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, parent_id
			FROM departments
			WHERE id = $2::uuid AND org_id = $1::uuid
			UNION ALL
			SELECT d.id, d.parent_id
			FROM departments d
			JOIN tree t ON d.id = t.parent_id
			WHERE d.org_id = $1::uuid
		)
		SELECT EXISTS(SELECT 1 FROM tree WHERE id = $3::uuid)
	`, orgID, candidateParentID, deptID).Scan(&isDesc)
	return isDesc, err
}

func (s *PostgresStore) ListDepartmentMembers(ctx context.Context, orgID, deptID string, lp helpers.ListParams) ([]MemberSummary, int, error) {
	if _, err := s.GetDepartment(ctx, orgID, deptID); err != nil {
		return nil, 0, err
	}
	return s.listMembers(ctx, `department_members`, `department_id`, orgID, deptID, lp)
}

func (s *PostgresStore) AddDepartmentMember(ctx context.Context, orgID, deptID, userID string) error {
	if _, err := s.GetDepartment(ctx, orgID, deptID); err != nil {
		return err
	}
	ok, err := s.UserExistsInOrg(ctx, orgID, userID)
	if err != nil || !ok {
		return ErrNotFound
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO department_members (org_id, department_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
		ON CONFLICT DO NOTHING
	`, orgID, deptID, userID)
	return mapPGError(err)
}

func (s *PostgresStore) RemoveDepartmentMember(ctx context.Context, orgID, deptID, userID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM department_members
		WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid
	`, orgID, deptID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Teams ---

func (s *PostgresStore) ListTeams(ctx context.Context, orgID string, deptID *string, lp helpers.ListParams) ([]Team, int, error) {
	return s.ListTeamsScoped(ctx, orgID, "", deptID, lp)
}

func (s *PostgresStore) ListTeamsScoped(ctx context.Context, orgID, deptUserID string, deptID *string, lp helpers.ListParams) ([]Team, int, error) {
	deptFilter := ""
	args := []any{orgID, deptID, lp.Search}
	if deptUserID != "" {
		deptFilter = ` AND EXISTS (
			SELECT 1 FROM departments dh
			WHERE dh.id = t.department_id AND dh.org_id = $1::uuid
			  AND (dh.head_id = $4::uuid OR EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = dh.id AND dm.user_id = $4::uuid))
		)`
		args = append(args, deptUserID)
	}

	var total int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM teams t
		WHERE t.org_id = $1::uuid
		  AND t.archived_at IS NULL
		  AND ($2::uuid IS NULL OR t.department_id = $2::uuid)
		  AND ($3 = '' OR t.name ILIKE '%' || $3 || '%')
	`+deptFilter, args...).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count teams: %w", err)
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	query := fmt.Sprintf(`
		SELECT t.id::text, t.org_id::text, t.department_id::text, t.name, t.description, t.lead_id::text, lead.full_name,
		       (SELECT count(*) FROM team_members tm WHERE tm.team_id = t.id) AS member_count,
		       t.archived_at, t.created_at, t.updated_at
		FROM teams t
		LEFT JOIN users lead ON lead.id = t.lead_id AND lead.org_id = t.org_id
		WHERE t.org_id = $1::uuid
		  AND t.archived_at IS NULL
		  AND ($2::uuid IS NULL OR t.department_id = $2::uuid)
		  AND ($3 = '' OR t.name ILIKE '%%' || $3 || '%%')
		  %s
		ORDER BY t.%s %s
		LIMIT $%d OFFSET $%d
	`, deptFilter, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list teams: %w", err)
	}
	defer rows.Close()

	var items []Team
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.OrgID, &t.DepartmentID, &t.Name, &t.Description, &t.LeadID, &t.LeadName, &t.MemberCount, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan team: %w", err)
		}
		items = append(items, t)
	}
	if items == nil {
		items = []Team{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetTeam(ctx context.Context, orgID, teamID string) (*Team, error) {
	var t Team
	err := s.pool.QueryRow(ctx, `
		SELECT t.id::text, t.org_id::text, t.department_id::text, t.name, t.description, t.lead_id::text, lead.full_name,
		       (SELECT count(*) FROM team_members tm WHERE tm.team_id = t.id) AS member_count,
		       t.archived_at, t.created_at, t.updated_at
		FROM teams t
		LEFT JOIN users lead ON lead.id = t.lead_id AND lead.org_id = t.org_id
		WHERE t.id = $1::uuid AND t.org_id = $2::uuid
	`, teamID, orgID).Scan(&t.ID, &t.OrgID, &t.DepartmentID, &t.Name, &t.Description, &t.LeadID, &t.LeadName, &t.MemberCount, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get team: %w", err)
	}
	return &t, nil
}

func (s *PostgresStore) CreateTeam(ctx context.Context, orgID string, in CreateTeamInput) (*Team, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO teams (org_id, department_id, name, description, lead_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid)
		RETURNING id::text
	`, orgID, in.DepartmentID, in.Name, in.Description, in.LeadID).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetTeam(ctx, orgID, id)
}

func (s *PostgresStore) UpdateTeam(ctx context.Context, orgID, teamID string, in UpdateTeamInput, now time.Time) (*Team, error) {
	cur, err := s.GetTeam(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	desc := cur.Description
	if in.Description != nil {
		desc = *in.Description
	}
	deptID := cur.DepartmentID
	if in.DepartmentID != nil {
		if *in.DepartmentID == "" {
			deptID = nil
		} else {
			deptID = in.DepartmentID
		}
	}
	leadID := cur.LeadID
	if in.LeadID != nil {
		if *in.LeadID == "" {
			leadID = nil
		} else {
			leadID = in.LeadID
		}
	}
	archivedAt := cur.ArchivedAt
	if in.Archive != nil {
		if *in.Archive {
			t := now
			archivedAt = &t
		} else {
			archivedAt = nil
		}
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE teams
		SET name = $3, description = $4, department_id = $5::uuid, lead_id = $6::uuid, archived_at = $7, updated_at = $8
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, teamID, orgID, name, desc, deptID, leadID, archivedAt, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetTeam(ctx, orgID, teamID)
}

func (s *PostgresStore) ListTeamMembers(ctx context.Context, orgID, teamID string, lp helpers.ListParams) ([]MemberSummary, int, error) {
	if _, err := s.GetTeam(ctx, orgID, teamID); err != nil {
		return nil, 0, err
	}
	var total int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM team_members tm
		JOIN users u ON u.id = tm.user_id AND u.org_id = tm.org_id
		WHERE tm.org_id = $1::uuid AND tm.team_id = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%' || $3 || '%' OR u.email ILIKE '%' || $3 || '%')
	`, orgID, teamID, lp.Search).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT u.id::text, u.org_id::text, u.email, u.full_name, u.job_title, u.status, u.created_at
		FROM team_members tm
		JOIN users u ON u.id = tm.user_id AND u.org_id = tm.org_id
		WHERE tm.org_id = $1::uuid AND tm.team_id = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%' || $3 || '%' OR u.email ILIKE '%' || $3 || '%')
		ORDER BY u.full_name ASC
		LIMIT $4 OFFSET $5
	`, orgID, teamID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return scanMembers(rows, total)
}

func (s *PostgresStore) AddTeamMember(ctx context.Context, orgID, teamID, userID string) error {
	if _, err := s.GetTeam(ctx, orgID, teamID); err != nil {
		return err
	}
	ok, err := s.UserExistsInOrg(ctx, orgID, userID)
	if err != nil || !ok {
		return ErrNotFound
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO team_members (org_id, team_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
		ON CONFLICT DO NOTHING
	`, orgID, teamID, userID)
	return mapPGError(err)
}

func (s *PostgresStore) RemoveTeamMember(ctx context.Context, orgID, teamID, userID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM team_members
		WHERE org_id = $1::uuid AND team_id = $2::uuid AND user_id = $3::uuid
	`, orgID, teamID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Groups ---

func (s *PostgresStore) ListGroups(ctx context.Context, orgID string, lp helpers.ListParams) ([]Group, int, error) {
	var total int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM groups
		WHERE org_id = $1::uuid AND archived_at IS NULL
		  AND ($2 = '' OR name ILIKE '%' || $2 || '%')
	`, orgID, lp.Search).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count groups: %w", err)
	}

	query := fmt.Sprintf(`
		SELECT g.id::text, g.org_id::text, g.name, g.description,
		       (SELECT count(*) FROM group_members gm WHERE gm.group_id = g.id) AS member_count,
		       g.archived_at, g.created_at, g.updated_at
		FROM groups g
		WHERE g.org_id = $1::uuid AND g.archived_at IS NULL
		  AND ($2 = '' OR g.name ILIKE '%%' || $2 || '%%')
		ORDER BY g.%s %s
		LIMIT $3 OFFSET $4
	`, lp.SortExpr, lp.SortDir)

	rows, err := s.pool.Query(ctx, query, orgID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list groups: %w", err)
	}
	defer rows.Close()

	var items []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.OrgID, &g.Name, &g.Description, &g.MemberCount, &g.ArchivedAt, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, g)
	}
	if items == nil {
		items = []Group{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetGroup(ctx context.Context, orgID, groupID string) (*Group, error) {
	var g Group
	err := s.pool.QueryRow(ctx, `
		SELECT g.id::text, g.org_id::text, g.name, g.description,
		       (SELECT count(*) FROM group_members gm WHERE gm.group_id = g.id) AS member_count,
		       g.archived_at, g.created_at, g.updated_at
		FROM groups g
		WHERE g.id = $1::uuid AND g.org_id = $2::uuid
	`, groupID, orgID).Scan(&g.ID, &g.OrgID, &g.Name, &g.Description, &g.MemberCount, &g.ArchivedAt, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *PostgresStore) CreateGroup(ctx context.Context, orgID string, in CreateGroupInput) (*Group, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO groups (org_id, name, description)
		VALUES ($1::uuid, $2, $3)
		RETURNING id::text
	`, orgID, in.Name, in.Description).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetGroup(ctx, orgID, id)
}

func (s *PostgresStore) UpdateGroup(ctx context.Context, orgID, groupID string, in UpdateGroupInput, now time.Time) (*Group, error) {
	cur, err := s.GetGroup(ctx, orgID, groupID)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	desc := cur.Description
	if in.Description != nil {
		desc = *in.Description
	}
	archivedAt := cur.ArchivedAt
	if in.Archive != nil {
		if *in.Archive {
			t := now
			archivedAt = &t
		} else {
			archivedAt = nil
		}
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE groups SET name = $3, description = $4, archived_at = $5, updated_at = $6
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, groupID, orgID, name, desc, archivedAt, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetGroup(ctx, orgID, groupID)
}

func (s *PostgresStore) ListGroupMembers(ctx context.Context, orgID, groupID string, lp helpers.ListParams) ([]MemberSummary, int, error) {
	if _, err := s.GetGroup(ctx, orgID, groupID); err != nil {
		return nil, 0, err
	}
	return s.listMembers(ctx, `group_members`, `group_id`, orgID, groupID, lp)
}

func (s *PostgresStore) AddGroupMember(ctx context.Context, orgID, groupID, userID string) error {
	if _, err := s.GetGroup(ctx, orgID, groupID); err != nil {
		return err
	}
	ok, err := s.UserExistsInOrg(ctx, orgID, userID)
	if err != nil || !ok {
		return ErrNotFound
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO group_members (org_id, group_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
		ON CONFLICT DO NOTHING
	`, orgID, groupID, userID)
	return mapPGError(err)
}

func (s *PostgresStore) RemoveGroupMember(ctx context.Context, orgID, groupID, userID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM group_members
		WHERE org_id = $1::uuid AND group_id = $2::uuid AND user_id = $3::uuid
	`, orgID, groupID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Programs ---

func (s *PostgresStore) ListPrograms(ctx context.Context, orgID string, status string, lp helpers.ListParams) ([]Program, int, error) {
	var total int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM programs
		WHERE org_id = $1::uuid AND archived_at IS NULL
		  AND ($2 = '' OR status = $2)
		  AND ($3 = '' OR name ILIKE '%' || $3 || '%')
	`, orgID, status, lp.Search).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count programs: %w", err)
	}

	query := fmt.Sprintf(`
		SELECT p.id::text, p.org_id::text, p.name, p.description,
		       to_char(p.start_date, 'YYYY-MM-DD'), to_char(p.end_date, 'YYYY-MM-DD'),
		       p.status,
		       (SELECT count(*) FROM program_members pm WHERE pm.program_id = p.id) AS member_count,
		       p.archived_at, p.created_at, p.updated_at
		FROM programs p
		WHERE p.org_id = $1::uuid AND p.archived_at IS NULL
		  AND ($2 = '' OR p.status = $2)
		  AND ($3 = '' OR p.name ILIKE '%%' || $3 || '%%')
		ORDER BY p.%s %s
		LIMIT $4 OFFSET $5
	`, lp.SortExpr, lp.SortDir)

	rows, err := s.pool.Query(ctx, query, orgID, status, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list programs: %w", err)
	}
	defer rows.Close()

	var items []Program
	for rows.Next() {
		var p Program
		if err := rows.Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.StartDate, &p.EndDate, &p.Status, &p.MemberCount, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, p)
	}
	if items == nil {
		items = []Program{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetProgram(ctx context.Context, orgID, programID string) (*Program, error) {
	var p Program
	err := s.pool.QueryRow(ctx, `
		SELECT p.id::text, p.org_id::text, p.name, p.description,
		       to_char(p.start_date, 'YYYY-MM-DD'), to_char(p.end_date, 'YYYY-MM-DD'),
		       p.status,
		       (SELECT count(*) FROM program_members pm WHERE pm.program_id = p.id) AS member_count,
		       p.archived_at, p.created_at, p.updated_at
		FROM programs p
		WHERE p.id = $1::uuid AND p.org_id = $2::uuid
	`, programID, orgID).Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.StartDate, &p.EndDate, &p.Status, &p.MemberCount, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *PostgresStore) CreateProgram(ctx context.Context, orgID string, in CreateProgramInput) (*Program, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO programs (org_id, name, description, start_date, end_date, status)
		VALUES ($1::uuid, $2, $3, $4::date, $5::date, $6)
		RETURNING id::text
	`, orgID, in.Name, in.Description, in.StartDate, in.EndDate, in.Status).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetProgram(ctx, orgID, id)
}

func (s *PostgresStore) UpdateProgram(ctx context.Context, orgID, programID string, in UpdateProgramInput, now time.Time) (*Program, error) {
	cur, err := s.GetProgram(ctx, orgID, programID)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	desc := cur.Description
	if in.Description != nil {
		desc = *in.Description
	}
	startDate := cur.StartDate
	if in.StartDate != nil {
		startDate = *in.StartDate
	}
	endDate := cur.EndDate
	if in.EndDate != nil {
		endDate = *in.EndDate
	}
	status := cur.Status
	if in.Status != nil {
		status = *in.Status
	}
	archivedAt := cur.ArchivedAt
	if in.Archive != nil {
		if *in.Archive {
			t := now
			archivedAt = &t
		} else {
			archivedAt = nil
		}
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE programs
		SET name = $3, description = $4, start_date = $5::date, end_date = $6::date, status = $7, archived_at = $8, updated_at = $9
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, programID, orgID, name, desc, startDate, endDate, status, archivedAt, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetProgram(ctx, orgID, programID)
}

func (s *PostgresStore) ListProgramMembers(ctx context.Context, orgID, programID string, lp helpers.ListParams) ([]MemberSummary, int, error) {
	if _, err := s.GetProgram(ctx, orgID, programID); err != nil {
		return nil, 0, err
	}
	return s.listMembers(ctx, `program_members`, `program_id`, orgID, programID, lp)
}

func (s *PostgresStore) AddProgramMember(ctx context.Context, orgID, programID, userID string) error {
	if _, err := s.GetProgram(ctx, orgID, programID); err != nil {
		return err
	}
	ok, err := s.UserExistsInOrg(ctx, orgID, userID)
	if err != nil || !ok {
		return ErrNotFound
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO program_members (org_id, program_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid)
		ON CONFLICT DO NOTHING
	`, orgID, programID, userID)
	return mapPGError(err)
}

func (s *PostgresStore) RemoveProgramMember(ctx context.Context, orgID, programID, userID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM program_members
		WHERE org_id = $1::uuid AND program_id = $2::uuid AND user_id = $3::uuid
	`, orgID, programID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Users Directory & Lifecycle ---

func (s *PostgresStore) ListUsers(ctx context.Context, orgID, viewerUserID string, teamScoped bool, status string, lp helpers.ListParams) ([]UserRecord, int, error) {
	mode := "org"
	if teamScoped {
		mode = "team"
	}
	return s.ListUsersByScope(ctx, orgID, viewerUserID, mode, status, lp)
}

func (s *PostgresStore) ListUsersByScope(ctx context.Context, orgID, viewerUserID, scopeMode, status string, lp helpers.ListParams) ([]UserRecord, int, error) {
	scopeFilter := ""
	args := []any{orgID, status, lp.Search}
	switch scopeMode {
	case "department":
		scopeFilter = ` AND (u.id = $4::uuid OR EXISTS (
			SELECT 1 FROM departments d
			WHERE d.org_id = $1::uuid AND d.archived_at IS NULL
			  AND (d.head_id = $4::uuid OR EXISTS (SELECT 1 FROM department_members dm1 WHERE dm1.department_id = d.id AND dm1.user_id = $4::uuid))
			  AND (
			    EXISTS (SELECT 1 FROM department_members dm2 WHERE dm2.department_id = d.id AND dm2.user_id = u.id) OR
			    EXISTS (SELECT 1 FROM team_members tm JOIN teams t ON t.id = tm.team_id WHERE t.department_id = d.id AND tm.user_id = u.id)
			  )
		))`
		args = append(args, viewerUserID)
	case "team":
		scopeFilter = ` AND (u.id = $4::uuid OR EXISTS (
			SELECT 1 FROM team_members tm1
			JOIN team_members tm2 ON tm1.team_id = tm2.team_id AND tm1.org_id = tm2.org_id
			WHERE tm1.org_id = $1::uuid AND tm1.user_id = $4::uuid AND tm2.user_id = u.id
		))`
		args = append(args, viewerUserID)
	}

	var total int
	countSQL := `
		SELECT count(*)
		FROM users u
		WHERE u.org_id = $1::uuid
		  AND ($2 = '' OR u.status = $2)
		  AND ($3 = '' OR u.full_name ILIKE '%' || $3 || '%' OR u.email ILIKE '%' || $3 || '%' OR u.job_title ILIKE '%' || $3 || '%')
	` + scopeFilter
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	listSQL := fmt.Sprintf(`
		SELECT u.id::text, u.org_id::text, u.email, u.full_name, u.status, u.phone, u.job_title, u.locale,
		       u.manager_id::text, u.email_verified_at, u.deactivated_at, u.created_at
		FROM users u
		WHERE u.org_id = $1::uuid
		  AND ($2 = '' OR u.status = $2)
		  AND ($3 = '' OR u.full_name ILIKE '%%' || $3 || '%%' OR u.email ILIKE '%%' || $3 || '%%' OR u.job_title ILIKE '%%' || $3 || '%%')
		%s
		ORDER BY u.%s %s
		LIMIT $%d OFFSET $%d
	`, scopeFilter, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var items []UserRecord
	for rows.Next() {
		var u UserRecord
		if err := rows.Scan(&u.ID, &u.OrgID, &u.Email, &u.FullName, &u.Status, &u.Phone, &u.JobTitle, &u.Locale,
			&u.ManagerID, &u.EmailVerifiedAt, &u.DeactivatedAt, &u.CreatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, u)
	}
	if items == nil {
		items = []UserRecord{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetUser(ctx context.Context, orgID, userID string) (*UserRecord, error) {
	var u UserRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, email, full_name, status, phone, job_title, locale,
		       manager_id::text, email_verified_at, deactivated_at, created_at
		FROM users
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, userID, orgID).Scan(&u.ID, &u.OrgID, &u.Email, &u.FullName, &u.Status, &u.Phone, &u.JobTitle, &u.Locale,
		&u.ManagerID, &u.EmailVerifiedAt, &u.DeactivatedAt, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *PostgresStore) UpdateUser(ctx context.Context, orgID, userID string, in UpdateUserInput, now time.Time) (*UserRecord, error) {
	cur, err := s.GetUser(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	fullName := cur.FullName
	if in.FullName != nil {
		fullName = *in.FullName
	}
	phone := cur.Phone
	if in.Phone != nil {
		phone = *in.Phone
	}
	jobTitle := cur.JobTitle
	if in.JobTitle != nil {
		jobTitle = *in.JobTitle
	}
	locale := cur.Locale
	if in.Locale != nil {
		locale = *in.Locale
	}
	managerID := cur.ManagerID
	if in.ManagerID != nil {
		if *in.ManagerID == "" {
			managerID = nil
		} else {
			managerID = in.ManagerID
		}
	}
	status := cur.Status
	if in.Status != nil {
		status = *in.Status
	}

	_, err = s.pool.Exec(ctx, `
		UPDATE users
		SET full_name = $3, phone = $4, job_title = $5, locale = $6, manager_id = $7::uuid, status = $8, updated_at = $9
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, userID, orgID, fullName, phone, jobTitle, locale, managerID, status, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetUser(ctx, orgID, userID)
}

// DeactivateUser transitions the user to DEACTIVATED and revokes active refresh tokens without deleting history (FR-ORG-08).
func (s *PostgresStore) DeactivateUser(ctx context.Context, orgID, userID string, now time.Time) (*UserRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin deactivate tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE users
		SET status = 'DEACTIVATED', deactivated_at = COALESCE(deactivated_at, $3), updated_at = $3
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, userID, orgID, now)
	if err != nil {
		return nil, fmt.Errorf("deactivate user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}

	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET revoked_at = $3
		WHERE user_id = $1::uuid AND org_id = $2::uuid AND revoked_at IS NULL
	`, userID, orgID, now); err != nil {
		return nil, fmt.Errorf("revoke sessions on deactivate: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit deactivate tx: %w", err)
	}
	return s.GetUser(ctx, orgID, userID)
}

func (s *PostgresStore) listMembers(ctx context.Context, table, fkCol, orgID, entityID string, lp helpers.ListParams) ([]MemberSummary, int, error) {
	var total int
	countSQL := fmt.Sprintf(`
		SELECT count(*)
		FROM %s m
		JOIN users u ON u.id = m.user_id AND u.org_id = m.org_id
		WHERE m.org_id = $1::uuid AND m.%s = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%%' || $3 || '%%' OR u.email ILIKE '%%' || $3 || '%%')
	`, table, fkCol)
	if err := s.pool.QueryRow(ctx, countSQL, orgID, entityID, lp.Search).Scan(&total); err != nil {
		return nil, 0, err
	}

	listSQL := fmt.Sprintf(`
		SELECT u.id::text, u.org_id::text, u.email, u.full_name, u.job_title, u.status, m.added_at
		FROM %s m
		JOIN users u ON u.id = m.user_id AND u.org_id = m.org_id
		WHERE m.org_id = $1::uuid AND m.%s = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%%' || $3 || '%%' OR u.email ILIKE '%%' || $3 || '%%')
		ORDER BY u.full_name ASC
		LIMIT $4 OFFSET $5
	`, table, fkCol)
	rows, err := s.pool.Query(ctx, listSQL, orgID, entityID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return scanMembers(rows, total)
}

func scanMembers(rows pgx.Rows, total int) ([]MemberSummary, int, error) {
	var items []MemberSummary
	for rows.Next() {
		var m MemberSummary
		if err := rows.Scan(&m.UserID, &m.OrgID, &m.Email, &m.FullName, &m.JobTitle, &m.Status, &m.AddedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, m)
	}
	if items == nil {
		items = []MemberSummary{}
	}
	return items, total, rows.Err()
}
