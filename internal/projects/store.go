package projects

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

// Store isolates all SQL for categories, projects, project members, and milestones.
type Store interface {
	ListCategories(ctx context.Context, orgID string, lp helpers.ListParams) ([]Category, int, error)
	CreateCategory(ctx context.Context, orgID string, in CreateCategoryInput) (*Category, error)
	UpdateCategory(ctx context.Context, orgID, categoryID string, in UpdateCategoryInput) (*Category, error)
	CategoryExistsInOrg(ctx context.Context, orgID, categoryID string) (bool, error)
	TeamExistsInOrg(ctx context.Context, orgID, teamID string) (bool, error)
	DepartmentExistsInOrg(ctx context.Context, orgID, deptID string) (bool, error)
	UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error)
	ResolveRoleID(ctx context.Context, orgID, roleID, roleName string) (string, error)

	ListProjects(ctx context.Context, orgID, viewerID string, canReadAll, isGuest bool, status, categoryID string, lp helpers.ListParams) ([]Project, int, error)
	GetProject(ctx context.Context, orgID, projectID string) (*Project, error)
	CreateProject(ctx context.Context, orgID, creatorID string, in CreateProjectInput) (*Project, error)
	UpdateProject(ctx context.Context, orgID, projectID string, in UpdateProjectInput, now time.Time) (*Project, error)
	ArchiveOrDeleteProject(ctx context.Context, orgID, projectID string, now time.Time) (*DeleteProjectResult, error)

	CanUserAccessProject(ctx context.Context, orgID, userID string, proj *Project, isGuest bool) (bool, error)
	GetProjectMemberRole(ctx context.Context, orgID, projectID, userID string) (string, error)

	ListProjectMembers(ctx context.Context, orgID, projectID string, lp helpers.ListParams) ([]ProjectMember, int, error)
	UpsertProjectMember(ctx context.Context, orgID, projectID, userID, roleID string) (*ProjectMember, error)
	RemoveProjectMember(ctx context.Context, orgID, projectID, userID string) error

	ListMilestones(ctx context.Context, orgID, projectID string, lp helpers.ListParams) ([]Milestone, int, error)
	GetMilestone(ctx context.Context, orgID, projectID, milestoneID string) (*Milestone, error)
	CreateMilestone(ctx context.Context, orgID, projectID string, in CreateMilestoneInput) (*Milestone, error)
	UpdateMilestone(ctx context.Context, orgID, projectID, milestoneID string, in UpdateMilestoneInput, now time.Time) (*Milestone, error)
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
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

func (s *PostgresStore) ListCategories(ctx context.Context, orgID string, lp helpers.ListParams) ([]Category, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM project_categories
		WHERE org_id = $1::uuid AND ($2 = '' OR name ILIKE '%' || $2 || '%')
	`, orgID, lp.Search).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, org_id::text, name, description, created_at
		FROM project_categories
		WHERE org_id = $1::uuid AND ($2 = '' OR name ILIKE '%%' || $2 || '%%')
		ORDER BY %s %s
		LIMIT $3 OFFSET $4
	`, lp.SortExpr, lp.SortDir), orgID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.OrgID, &c.Name, &c.Description, &c.CreatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, c)
	}
	if items == nil {
		items = []Category{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) CreateCategory(ctx context.Context, orgID string, in CreateCategoryInput) (*Category, error) {
	var c Category
	err := s.pool.QueryRow(ctx, `
		INSERT INTO project_categories (org_id, name, description)
		VALUES ($1::uuid, $2, $3)
		RETURNING id::text, org_id::text, name, description, created_at
	`, orgID, in.Name, in.Description).Scan(&c.ID, &c.OrgID, &c.Name, &c.Description, &c.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &c, nil
}

func (s *PostgresStore) UpdateCategory(ctx context.Context, orgID, categoryID string, in UpdateCategoryInput) (*Category, error) {
	var cur Category
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, description, created_at
		FROM project_categories
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, categoryID, orgID).Scan(&cur.ID, &cur.OrgID, &cur.Name, &cur.Description, &cur.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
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
	err = s.pool.QueryRow(ctx, `
		UPDATE project_categories SET name = $3, description = $4
		WHERE id = $1::uuid AND org_id = $2::uuid
		RETURNING id::text, org_id::text, name, description, created_at
	`, categoryID, orgID, name, desc).Scan(&cur.ID, &cur.OrgID, &cur.Name, &cur.Description, &cur.CreatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &cur, nil
}

func (s *PostgresStore) CategoryExistsInOrg(ctx context.Context, orgID, categoryID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project_categories WHERE id = $1::uuid AND org_id = $2::uuid)`, categoryID, orgID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) TeamExistsInOrg(ctx context.Context, orgID, teamID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM teams WHERE id = $1::uuid AND org_id = $2::uuid)`, teamID, orgID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) DepartmentExistsInOrg(ctx context.Context, orgID, deptID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM departments WHERE id = $1::uuid AND org_id = $2::uuid)`, deptID, orgID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) UserExistsInOrg(ctx context.Context, orgID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid AND org_id = $2::uuid)`, userID, orgID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) ResolveRoleID(ctx context.Context, orgID, roleID, roleName string) (string, error) {
	var id string
	if roleID != "" {
		err := s.pool.QueryRow(ctx, `
			SELECT id::text FROM roles WHERE id = $1::uuid AND (is_system = true OR org_id = $2::uuid)
		`, roleID, orgID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", NewValidationError("Specified project role not found.")
		}
		return id, err
	}
	if roleName == "" {
		roleName = "MEMBER"
	}
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM roles
		WHERE upper(name) = upper($1) AND (is_system = true OR org_id = $2::uuid)
		ORDER BY org_id NULLS LAST
		LIMIT 1
	`, roleName, orgID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", NewValidationError("Specified project role not found.")
	}
	return id, err
}

func (s *PostgresStore) ListProjects(ctx context.Context, orgID, viewerID string, canReadAll, isGuest bool, status, categoryID string, lp helpers.ListParams) ([]Project, int, error) {
	visClause := ""
	args := []any{orgID, status, nullableStr(categoryID), lp.Search}
	if !canReadAll {
		args = append(args, viewerID)
		if isGuest {
			visClause = ` AND EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = p.id AND pm.user_id = $5::uuid)`
		} else {
			visClause = ` AND (
				p.owner_id = $5::uuid
				OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = p.id AND pm.user_id = $5::uuid)
				OR p.visibility = 'COMPANY'
				OR (p.visibility = 'TEAM' AND p.team_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM team_members tm WHERE tm.team_id = p.team_id AND tm.user_id = $5::uuid
				))
				OR (p.visibility = 'DEPARTMENT' AND p.department_id IS NOT NULL AND (
					EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = p.department_id AND dm.user_id = $5::uuid)
					OR EXISTS (
						SELECT 1 FROM team_members tm
						JOIN teams t ON t.id = tm.team_id
						WHERE t.department_id = p.department_id AND tm.user_id = $5::uuid
					)
				))
			)`
		}
	}

	var total int
	countSQL := `
		SELECT count(*)
		FROM projects p
		WHERE p.org_id = $1::uuid
		  AND ($2 = '' OR p.status = $2)
		  AND ($3::uuid IS NULL OR p.category_id = $3::uuid)
		  AND ($4 = '' OR p.name ILIKE '%' || $4 || '%' OR p.key ILIKE '%' || $4 || '%')
	` + visClause
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count projects: %w", err)
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	listSQL := fmt.Sprintf(`
		SELECT p.id::text, p.org_id::text, p.key, p.name, p.description,
		       p.category_id::text, p.department_id::text, p.team_id::text, p.owner_id::text,
		       p.visibility, p.completion_rule, p.status,
		       p.start_at, p.due_at, to_char(p.start_date, 'YYYY-MM-DD'), to_char(p.end_date, 'YYYY-MM-DD'),
		       p.version, p.archived_at, p.created_at, p.updated_at
		FROM projects p
		WHERE p.org_id = $1::uuid
		  AND ($2 = '' OR p.status = $2)
		  AND ($3::uuid IS NULL OR p.category_id = $3::uuid)
		  AND ($4 = '' OR p.name ILIKE '%%' || $4 || '%%' OR p.key ILIKE '%%' || $4 || '%%')
		%s
		ORDER BY p.%s %s
		LIMIT $%d OFFSET $%d
	`, visClause, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	var items []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.populateProjectProgress(ctx, orgID, items); err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []Project{}
	}
	return items, total, nil
}

func (s *PostgresStore) GetProject(ctx context.Context, orgID, projectID string) (*Project, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, key, name, description,
		       category_id::text, department_id::text, team_id::text, owner_id::text,
		       visibility, completion_rule, status,
		       start_at, due_at, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		       version, archived_at, created_at, updated_at
		FROM projects
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, projectID, orgID)
	p, err := scanProject(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	slice := []Project{*p}
	if err := s.populateProjectProgress(ctx, orgID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

// CreateProject inserts the project, initializes its atomic task counter, and registers owner/creator as project members.
func (s *PostgresStore) CreateProject(ctx context.Context, orgID, creatorID string, in CreateProjectInput) (*Project, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create project tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var projectID string
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (
			org_id, key, name, description, category_id, department_id, team_id,
			owner_id, visibility, completion_rule, status, start_at, due_at, start_date, end_date
		) VALUES (
			$1::uuid, $2, $3, $4, $5::uuid, $6::uuid, $7::uuid,
			$8::uuid, $9, $10, $11, $12, $13, $14::date, $15::date
		)
		RETURNING id::text
	`, orgID, in.Key, in.Name, in.Description, in.CategoryID, in.DepartmentID, in.TeamID,
		in.OwnerID, in.Visibility, in.CompletionRule, in.Status, in.StartAt, in.DueAt, in.StartDate, in.EndDate,
	).Scan(&projectID)
	if err != nil {
		return nil, mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO project_counters (project_id, org_id, last_seq) VALUES ($1::uuid, $2::uuid, 0)
	`, projectID, orgID); err != nil {
		return nil, fmt.Errorf("init project counter: %w", err)
	}

	// Ensure creator (and owner if specified) are members with MANAGER role in project_members.
	var managerRoleID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM roles WHERE is_system = true AND name = 'MANAGER'`).Scan(&managerRoleID); err != nil {
		return nil, fmt.Errorf("lookup MANAGER role: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_members (org_id, project_id, user_id, role_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
		ON CONFLICT DO NOTHING
	`, orgID, projectID, creatorID, managerRoleID); err != nil {
		return nil, fmt.Errorf("add creator project member: %w", err)
	}
	if in.OwnerID != nil && *in.OwnerID != "" && *in.OwnerID != creatorID {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_members (org_id, project_id, user_id, role_id)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
			ON CONFLICT DO NOTHING
		`, orgID, projectID, *in.OwnerID, managerRoleID); err != nil {
			return nil, fmt.Errorf("add owner project member: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create project tx: %w", err)
	}
	return s.GetProject(ctx, orgID, projectID)
}

func (s *PostgresStore) UpdateProject(ctx context.Context, orgID, projectID string, in UpdateProjectInput, now time.Time) (*Project, error) {
	cur, err := s.GetProject(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if in.Version != nil && *in.Version != cur.Version {
		return nil, ErrVersionConflict
	}

	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	desc := cur.Description
	if in.Description != nil {
		desc = *in.Description
	}
	catID := cur.CategoryID
	if in.CategoryID != nil {
		if *in.CategoryID == "" {
			catID = nil
		} else {
			catID = in.CategoryID
		}
	}
	deptID := cur.DepartmentID
	if in.DepartmentID != nil {
		if *in.DepartmentID == "" {
			deptID = nil
		} else {
			deptID = in.DepartmentID
		}
	}
	teamID := cur.TeamID
	if in.TeamID != nil {
		if *in.TeamID == "" {
			teamID = nil
		} else {
			teamID = in.TeamID
		}
	}
	ownerID := cur.OwnerID
	if in.OwnerID != nil {
		if *in.OwnerID == "" {
			ownerID = nil
		} else {
			ownerID = in.OwnerID
		}
	}
	vis := cur.Visibility
	if in.Visibility != nil {
		vis = *in.Visibility
	}
	compRule := cur.CompletionRule
	if in.CompletionRule != nil {
		compRule = *in.CompletionRule
	}
	status := cur.Status
	if in.Status != nil {
		status = *in.Status
	}
	sd := cur.StartDate
	if in.StartDate != nil {
		if *in.StartDate == "" {
			sd = nil
		} else {
			sd = in.StartDate
		}
	}
	ed := cur.EndDate
	if in.EndDate != nil {
		if *in.EndDate == "" {
			ed = nil
		} else {
			ed = in.EndDate
		}
	}

	archivedAt := cur.ArchivedAt
	if status == "ARCHIVED" && archivedAt == nil {
		t := now
		archivedAt = &t
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE projects
		SET name = $4, description = $5, category_id = $6::uuid, department_id = $7::uuid, team_id = $8::uuid,
		    owner_id = $9::uuid, visibility = $10, completion_rule = $11, status = $12,
		    start_at = $13, due_at = $14, start_date = $15::date, end_date = $16::date, archived_at = $17,
		    version = version + 1, updated_at = $18
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
	`, projectID, orgID, cur.Version, name, desc, catID, deptID, teamID, ownerID, vis, compRule, status, in.StartAt, in.DueAt, sd, ed, archivedAt, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrVersionConflict
	}
	return s.GetProject(ctx, orgID, projectID)
}

// ArchiveOrDeleteProject enforces FR-PRJ-10: projects with tasks are archived, never deleted.
func (s *PostgresStore) ArchiveOrDeleteProject(ctx context.Context, orgID, projectID string, now time.Time) (*DeleteProjectResult, error) {
	if _, err := s.GetProject(ctx, orgID, projectID); err != nil {
		return nil, err
	}

	hasTasks, err := s.projectHasTasks(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	if hasTasks {
		_, err := s.pool.Exec(ctx, `
			UPDATE projects
			SET status = 'ARCHIVED', archived_at = COALESCE(archived_at, $3), version = version + 1, updated_at = $3
			WHERE id = $1::uuid AND org_id = $2::uuid
		`, projectID, orgID, now)
		if err != nil {
			return nil, err
		}
		return &DeleteProjectResult{Archived: true, Deleted: false, Status: "ARCHIVED"}, nil
	}

	_, err = s.pool.Exec(ctx, `DELETE FROM projects WHERE id = $1::uuid AND org_id = $2::uuid`, projectID, orgID)
	if err != nil {
		return nil, err
	}
	return &DeleteProjectResult{Archived: false, Deleted: true, Status: "DELETED"}, nil
}

func (s *PostgresStore) CanUserAccessProject(ctx context.Context, orgID, userID string, proj *Project, isGuest bool) (bool, error) {
	if proj.OwnerID != nil && *proj.OwnerID == userID {
		return true, nil
	}
	var isMember bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM project_members WHERE org_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid)
	`, orgID, proj.ID, userID).Scan(&isMember); err != nil {
		return false, err
	}
	if isMember {
		return true, nil
	}
	if isGuest {
		return false, nil
	}

	switch proj.Visibility {
	case "COMPANY":
		return true, nil
	case "TEAM":
		if proj.TeamID == nil {
			return false, nil
		}
		var inTeam bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM team_members WHERE org_id = $1::uuid AND team_id = $2::uuid AND user_id = $3::uuid)
		`, orgID, *proj.TeamID, userID).Scan(&inTeam)
		return inTeam, err
	case "DEPARTMENT":
		if proj.DepartmentID == nil {
			return false, nil
		}
		var inDept bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM department_members WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid
				UNION ALL
				SELECT 1 FROM team_members tm
				JOIN teams t ON t.id = tm.team_id
				WHERE tm.org_id = $1::uuid AND t.department_id = $2::uuid AND tm.user_id = $3::uuid
			)
		`, orgID, *proj.DepartmentID, userID).Scan(&inDept)
		return inDept, err
	default: // PRIVATE
		return false, nil
	}
}

func (s *PostgresStore) GetProjectMemberRole(ctx context.Context, orgID, projectID, userID string) (string, error) {
	var roleName string
	err := s.pool.QueryRow(ctx, `
		SELECT r.name
		FROM project_members pm
		JOIN roles r ON r.id = pm.role_id
		WHERE pm.org_id = $1::uuid AND pm.project_id = $2::uuid AND pm.user_id = $3::uuid
	`, orgID, projectID, userID).Scan(&roleName)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return roleName, err
}

func (s *PostgresStore) ListProjectMembers(ctx context.Context, orgID, projectID string, lp helpers.ListParams) ([]ProjectMember, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM project_members pm
		JOIN users u ON u.id = pm.user_id AND u.org_id = pm.org_id
		WHERE pm.org_id = $1::uuid AND pm.project_id = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%' || $3 || '%' OR u.email ILIKE '%' || $3 || '%')
	`, orgID, projectID, lp.Search).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT pm.project_id::text, pm.org_id::text, pm.user_id::text, u.email, u.full_name,
		       pm.role_id::text, r.name, pm.added_at
		FROM project_members pm
		JOIN users u ON u.id = pm.user_id AND u.org_id = pm.org_id
		JOIN roles r ON r.id = pm.role_id
		WHERE pm.org_id = $1::uuid AND pm.project_id = $2::uuid
		  AND ($3 = '' OR u.full_name ILIKE '%' || $3 || '%' OR u.email ILIKE '%' || $3 || '%')
		ORDER BY u.full_name ASC
		LIMIT $4 OFFSET $5
	`, orgID, projectID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []ProjectMember
	for rows.Next() {
		var m ProjectMember
		if err := rows.Scan(&m.ProjectID, &m.OrgID, &m.UserID, &m.Email, &m.FullName, &m.RoleID, &m.RoleName, &m.AddedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, m)
	}
	if items == nil {
		items = []ProjectMember{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) UpsertProjectMember(ctx context.Context, orgID, projectID, userID, roleID string) (*ProjectMember, error) {
	var m ProjectMember
	err := s.pool.QueryRow(ctx, `
		INSERT INTO project_members (org_id, project_id, user_id, role_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
		ON CONFLICT (project_id, user_id) DO UPDATE SET role_id = EXCLUDED.role_id
		RETURNING project_id::text, org_id::text, user_id::text, role_id::text, added_at
	`, orgID, projectID, userID, roleID).Scan(&m.ProjectID, &m.OrgID, &m.UserID, &m.RoleID, &m.AddedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	_ = s.pool.QueryRow(ctx, `SELECT email, full_name FROM users WHERE id = $1::uuid`, userID).Scan(&m.Email, &m.FullName)
	_ = s.pool.QueryRow(ctx, `SELECT name FROM roles WHERE id = $1::uuid`, roleID).Scan(&m.RoleName)
	return &m, nil
}

func (s *PostgresStore) RemoveProjectMember(ctx context.Context, orgID, projectID, userID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM project_members
		WHERE org_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid
	`, orgID, projectID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Milestones ---

func (s *PostgresStore) ListMilestones(ctx context.Context, orgID, projectID string, lp helpers.ListParams) ([]Milestone, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM milestones
		WHERE org_id = $1::uuid AND project_id = $2::uuid
		  AND ($3 = '' OR name ILIKE '%' || $3 || '%')
	`, orgID, projectID, lp.Search).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id::text, org_id::text, project_id::text, name, description,
		       to_char(due_date, 'YYYY-MM-DD'), status, created_at, updated_at
		FROM milestones
		WHERE org_id = $1::uuid AND project_id = $2::uuid
		  AND ($3 = '' OR name ILIKE '%%' || $3 || '%%')
		ORDER BY %s %s NULLS LAST
		LIMIT $4 OFFSET $5
	`, lp.SortExpr, lp.SortDir), orgID, projectID, lp.Search, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []Milestone
	for rows.Next() {
		var m Milestone
		if err := rows.Scan(&m.ID, &m.OrgID, &m.ProjectID, &m.Name, &m.Description, &m.DueDate, &m.Status, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.populateMilestoneProgress(ctx, orgID, items); err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []Milestone{}
	}
	return items, total, nil
}

func (s *PostgresStore) GetMilestone(ctx context.Context, orgID, projectID, milestoneID string) (*Milestone, error) {
	var m Milestone
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, project_id::text, name, description,
		       to_char(due_date, 'YYYY-MM-DD'), status, created_at, updated_at
		FROM milestones
		WHERE id = $1::uuid AND org_id = $2::uuid AND project_id = $3::uuid
	`, milestoneID, orgID, projectID).Scan(&m.ID, &m.OrgID, &m.ProjectID, &m.Name, &m.Description, &m.DueDate, &m.Status, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	items := []Milestone{m}
	if err := s.populateMilestoneProgress(ctx, orgID, items); err != nil {
		return nil, err
	}
	return &items[0], nil
}

func (s *PostgresStore) CreateMilestone(ctx context.Context, orgID, projectID string, in CreateMilestoneInput) (*Milestone, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO milestones (org_id, project_id, name, description, due_date, status)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::date, $6)
		RETURNING id::text
	`, orgID, projectID, in.Name, in.Description, in.DueDate, in.Status).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetMilestone(ctx, orgID, projectID, id)
}

func (s *PostgresStore) UpdateMilestone(ctx context.Context, orgID, projectID, milestoneID string, in UpdateMilestoneInput, now time.Time) (*Milestone, error) {
	cur, err := s.GetMilestone(ctx, orgID, projectID, milestoneID)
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
	due := cur.DueDate
	if in.DueDate != nil {
		if *in.DueDate == "" {
			due = nil
		} else {
			due = in.DueDate
		}
	}
	status := cur.Status
	if in.Status != nil {
		status = *in.Status
	}
	_, err = s.pool.Exec(ctx, `
		UPDATE milestones
		SET name = $4, description = $5, due_date = $6::date, status = $7, updated_at = $8
		WHERE id = $1::uuid AND org_id = $2::uuid AND project_id = $3::uuid
	`, milestoneID, orgID, projectID, name, desc, due, status, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetMilestone(ctx, orgID, projectID, milestoneID)
}

func (s *PostgresStore) projectHasTasks(ctx context.Context, orgID, projectID string) (bool, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('public.tasks') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return false, err
	}
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE org_id = $1::uuid AND project_id = $2::uuid`, orgID, projectID).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// populateProjectProgress computes task counts and percent complete dynamically (never stored, SRS 9).
func (s *PostgresStore) populateProjectProgress(ctx context.Context, orgID string, items []Project) error {
	if len(items) == 0 {
		return nil
	}
	var tasksTableExists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('public.tasks') IS NOT NULL`).Scan(&tasksTableExists); err != nil || !tasksTableExists {
		return err
	}
	for i := range items {
		var total, done int
		err := s.pool.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE status = 'DONE')
			FROM tasks
			WHERE org_id = $1::uuid AND project_id = $2::uuid AND archived_at IS NULL
		`, orgID, items[i].ID).Scan(&total, &done)
		if err != nil {
			return err
		}
		items[i].TaskCount = total
		items[i].CompletedTaskCount = done
		items[i].PercentComplete = ComputePercentComplete(done, total)
	}
	return nil
}

func (s *PostgresStore) populateMilestoneProgress(ctx context.Context, orgID string, items []Milestone) error {
	if len(items) == 0 {
		return nil
	}
	var tasksTableExists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('public.tasks') IS NOT NULL`).Scan(&tasksTableExists); err != nil || !tasksTableExists {
		return err
	}
	for i := range items {
		var total, done int
		err := s.pool.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE status = 'DONE')
			FROM tasks
			WHERE org_id = $1::uuid AND milestone_id = $2::uuid AND archived_at IS NULL
		`, orgID, items[i].ID).Scan(&total, &done)
		if err != nil {
			return err
		}
		items[i].TaskCount = total
		items[i].CompletedTaskCount = done
		items[i].PercentComplete = ComputePercentComplete(done, total)
	}
	return nil
}

// ComputePercentComplete implements SRS Section 9 (completed tasks / total tasks * 100, rounded to 2 decimals).
func ComputePercentComplete(completed, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round((float64(completed)/float64(total))*10000) / 100
}

func scanProject(row pgx.Row) (*Project, error) {
	var p Project
	err := row.Scan(
		&p.ID, &p.OrgID, &p.Key, &p.Name, &p.Description,
		&p.CategoryID, &p.DepartmentID, &p.TeamID, &p.OwnerID,
		&p.Visibility, &p.CompletionRule, &p.Status,
		&p.StartAt, &p.DueAt, &p.StartDate, &p.EndDate, &p.Version, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func nullableStr(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
