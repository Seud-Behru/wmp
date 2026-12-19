package tasks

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
	"wmp/internal/helpers"
)

// Store isolates all PostgreSQL queries and transactions for tasks, assignees, checklists, and history.
type Store interface {
	GetProjectRef(ctx context.Context, orgID, projectID string) (*ProjectRef, error)
	MilestoneExistsInProject(ctx context.Context, orgID, projectID, milestoneID string) (bool, error)
	CanAccessProject(ctx context.Context, orgID, userID string, proj *ProjectRef, isGuest bool) (bool, error)
	GetProjectMemberRole(ctx context.Context, orgID, projectID, userID string) (string, error)
	ResolveAssigneeUserIDs(ctx context.Context, orgID, projectID string, in AssignTaskInput) ([]string, *string, error)
	CanAssignUsers(ctx context.Context, orgID, actorID string, userIDs []string) (bool, error)

	ListTasks(ctx context.Context, orgID, viewerID string, canReadAll, isGuest bool, projectID, status, priority string, lp helpers.ListParams) ([]Task, int, error)
	ListMyTasks(ctx context.Context, orgID, userID string, canReadAll bool, view, todayStr, weekEndStr string, lp helpers.ListParams) ([]Task, int, error)
	GetTask(ctx context.Context, orgID, taskID string) (*Task, error)
	CreateTask(ctx context.Context, orgID, actorID string, in CreateTaskInput, resolvedUsers []string, sourceRefID *string, assignMode string, includeLate bool, now time.Time) (*Task, error)
	UpdateTask(ctx context.Context, orgID, actorID, taskID string, in UpdateTaskInput, now time.Time) (*Task, error)
	ArchiveTask(ctx context.Context, orgID, actorID, taskID string, now time.Time) error

	ReplaceTaskAssignees(ctx context.Context, orgID, actorID, taskID, mode string, sourceRefID *string, includeLate bool, userIDs []string, completionRule string, now time.Time) ([]TaskAssignee, error)
	UpdateAssigneeStatus(ctx context.Context, orgID, actorID, taskID, targetUserID string, in UpdateAssigneeStatusInput, completionRule string, now time.Time) (*Task, error)
	WithdrawOrRemoveAssignee(ctx context.Context, orgID, actorID, taskID, targetUserID, completionRule string, now time.Time) error
	SyncLateJoiner(ctx context.Context, orgID, sourceType, sourceID, userID, actorID string, now time.Time) (int, error)

	BulkUpdateTasks(ctx context.Context, orgID, actorID string, taskIDs []string, in BulkUpdateTasksInput, resolvedUsers []string, sourceRefID *string, assignMode string, includeLate bool, now time.Time) (int, error)

	ListChecklists(ctx context.Context, orgID, taskID string) ([]ChecklistItem, error)
	CreateChecklist(ctx context.Context, orgID, actorID, taskID string, in CreateChecklistInput) (*ChecklistItem, error)
	UpdateChecklist(ctx context.Context, orgID, actorID, taskID, itemID string, in UpdateChecklistInput, now time.Time) (*ChecklistItem, error)
	DeleteChecklist(ctx context.Context, orgID, actorID, taskID, itemID string) error
	ListHistory(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]TaskHistoryEntry, int, error)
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
		case "23503":
			return ErrNotFound
		case "23514":
			return NewValidationError("Constraint check failed.")
		}
	}
	return err
}

func (s *PostgresStore) GetProjectRef(ctx context.Context, orgID, projectID string) (*ProjectRef, error) {
	var p ProjectRef
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, key, completion_rule, visibility, department_id::text, team_id::text, owner_id::text, start_at, due_at
		FROM projects
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, projectID, orgID).Scan(&p.ID, &p.Key, &p.CompletionRule, &p.Visibility, &p.DepartmentID, &p.TeamID, &p.OwnerID, &p.StartAt, &p.DueAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get project ref: %w", err)
	}
	return &p, nil
}

func (s *PostgresStore) MilestoneExistsInProject(ctx context.Context, orgID, projectID, milestoneID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM milestones WHERE id = $1::uuid AND org_id = $2::uuid AND project_id = $3::uuid)
	`, milestoneID, orgID, projectID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) CanAccessProject(ctx context.Context, orgID, userID string, proj *ProjectRef, _ bool) (bool, error) {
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
	if proj.TeamID != nil {
		var ok bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM team_members WHERE org_id = $1::uuid AND team_id = $2::uuid AND user_id = $3::uuid)
		`, orgID, *proj.TeamID, userID).Scan(&ok)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	if proj.DepartmentID != nil {
		var ok bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM department_members WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid
				UNION ALL
				SELECT 1 FROM team_members tm JOIN teams t ON t.id = tm.team_id
				WHERE tm.org_id = $1::uuid AND t.department_id = $2::uuid AND tm.user_id = $3::uuid
			)
		`, orgID, *proj.DepartmentID, userID).Scan(&ok)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func (s *PostgresStore) GetProjectMemberRole(ctx context.Context, orgID, projectID, userID string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `
		SELECT r.name
		FROM project_members pm
		JOIN roles r ON r.id = pm.role_id
		WHERE pm.org_id = $1::uuid AND pm.project_id = $2::uuid AND pm.user_id = $3::uuid
	`, orgID, projectID, userID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// CanAssignUsers checks every resolved assignee against the actor's persisted role scopes.
func (s *PostgresStore) CanAssignUsers(ctx context.Context, orgID, actorID string, userIDs []string) (bool, error) {
	if len(userIDs) == 0 {
		return false, nil
	}
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT
			EXISTS (
				SELECT 1
				FROM user_roles ur
				JOIN roles r ON r.id = ur.role_id
				WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid
				  AND ur.scope_type = 'ORGANIZATION' AND ur.scope_id IS NULL
				  AND upper(r.name) IN ('OWNER', 'ADMIN')
			)
			OR NOT EXISTS (
				SELECT 1
				FROM unnest($3::uuid[]) AS target(user_id)
				WHERE target.user_id <> $2::uuid
				  AND NOT (
					EXISTS (
						SELECT 1
						FROM departments d
						WHERE d.org_id = $1::uuid AND d.archived_at IS NULL
						  AND (
							d.head_id = $2::uuid
							OR EXISTS (
								SELECT 1 FROM user_roles ur
								JOIN roles r ON r.id = ur.role_id
								WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid
								  AND ur.scope_type = 'DEPARTMENT' AND ur.scope_id = d.id
								  AND upper(r.name) IN ('DEPARTMENT_HEAD', 'DEPT_HEAD')
							)
						  )
						  AND (
							EXISTS (
								SELECT 1 FROM department_members dm
								WHERE dm.org_id = $1::uuid AND dm.department_id = d.id
								  AND dm.user_id = target.user_id
							)
							OR EXISTS (
								SELECT 1 FROM team_members tm
								JOIN teams t ON t.id = tm.team_id AND t.org_id = tm.org_id
								WHERE tm.org_id = $1::uuid AND t.department_id = d.id
								  AND tm.user_id = target.user_id
							)
						  )
					)
					OR EXISTS (
						SELECT 1
						FROM teams t
						WHERE t.org_id = $1::uuid AND t.archived_at IS NULL
						  AND (
							t.lead_id = $2::uuid
							OR EXISTS (
								SELECT 1 FROM user_roles ur
								JOIN roles r ON r.id = ur.role_id
								WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid
								  AND ur.scope_type = 'TEAM' AND ur.scope_id = t.id
								  AND upper(r.name) IN ('TEAM_LEADER', 'TEAM_LEAD')
							)
						  )
						  AND EXISTS (
							SELECT 1 FROM team_members tm
							WHERE tm.org_id = $1::uuid AND tm.team_id = t.id
							  AND tm.user_id = target.user_id
						  )
					)
				  )
			)
	`, orgID, actorID, userIDs).Scan(&allowed)
	return allowed, err
}

// ResolveAssigneeUserIDs expands ONE, SELECTED, TEAM, GROUP, PROGRAM, ROLE, or PROJECT into active org user UUIDs (BR-03).
func (s *PostgresStore) ResolveAssigneeUserIDs(ctx context.Context, orgID, projectID string, in AssignTaskInput) ([]string, *string, error) {
	mode := strings.ToUpper(strings.TrimSpace(in.Mode))
	switch mode {
	case "ONE":
		if !helpers.IsValidUUID(in.UserID) {
			return nil, nil, NewValidationError("userId must be a valid UUID for ONE mode.")
		}
		var uid string
		err := s.pool.QueryRow(ctx, `
			SELECT id::text FROM users WHERE id = $1::uuid AND org_id = $2::uuid AND status <> 'DEACTIVATED'
		`, in.UserID, orgID).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, NewValidationError("Selected user does not exist or is deactivated.")
		}
		return []string{uid}, nil, err

	case "SELECTED":
		if len(in.UserIds) == 0 {
			return nil, nil, NewValidationError("At least one assignee must be selected.")
		}
		for _, id := range in.UserIds {
			if !helpers.IsValidUUID(id) {
				return nil, nil, NewValidationError("Every entry in userIds must be a valid UUID.")
			}
		}
		rows, err := s.pool.Query(ctx, `
			SELECT DISTINCT id::text FROM users
			WHERE org_id = $1::uuid AND id = ANY($2::uuid[]) AND status <> 'DEACTIVATED'
		`, orgID, in.UserIds)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, nil, err
			}
			out = append(out, id)
		}
		if len(out) == 0 {
			return nil, nil, NewValidationError("At least one active assignee in this organization must be selected.")
		}
		requested := make(map[string]struct{}, len(in.UserIds))
		for _, id := range in.UserIds {
			requested[id] = struct{}{}
		}
		if len(out) != len(requested) {
			return nil, nil, NewValidationError("Every selected assignee must be active and belong to this organization.")
		}
		return out, nil, rows.Err()

	case "TEAM", "GROUP", "PROGRAM", "ROLE":
		if !helpers.IsValidUUID(in.TargetID) {
			return nil, nil, NewValidationError("targetId must be a valid UUID.")
		}
		var q string
		switch mode {
		case "TEAM":
			var exists bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM teams WHERE id = $1::uuid AND org_id = $2::uuid)`, in.TargetID, orgID).Scan(&exists); err != nil || !exists {
				return nil, nil, ErrNotFound
			}
			q = `SELECT DISTINCT tm.user_id::text FROM team_members tm JOIN users u ON u.id = tm.user_id WHERE tm.org_id = $1::uuid AND tm.team_id = $2::uuid AND u.status <> 'DEACTIVATED'`
		case "GROUP":
			var exists bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id = $1::uuid AND org_id = $2::uuid)`, in.TargetID, orgID).Scan(&exists); err != nil || !exists {
				return nil, nil, ErrNotFound
			}
			q = `SELECT DISTINCT gm.user_id::text FROM group_members gm JOIN users u ON u.id = gm.user_id WHERE gm.org_id = $1::uuid AND gm.group_id = $2::uuid AND u.status <> 'DEACTIVATED'`
		case "PROGRAM":
			var exists bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM programs WHERE id = $1::uuid AND org_id = $2::uuid)`, in.TargetID, orgID).Scan(&exists); err != nil || !exists {
				return nil, nil, ErrNotFound
			}
			q = `SELECT DISTINCT pm.user_id::text FROM program_members pm JOIN users u ON u.id = pm.user_id WHERE pm.org_id = $1::uuid AND pm.program_id = $2::uuid AND u.status <> 'DEACTIVATED'`
		case "ROLE":
			var exists bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE id = $1::uuid AND (is_system = true OR org_id = $2::uuid))`, in.TargetID, orgID).Scan(&exists); err != nil || !exists {
				return nil, nil, ErrNotFound
			}
			q = `SELECT DISTINCT ur.user_id::text FROM user_roles ur JOIN users u ON u.id = ur.user_id WHERE ur.org_id = $1::uuid AND ur.role_id = $2::uuid AND u.status <> 'DEACTIVATED'`
		}
		rows, err := s.pool.Query(ctx, q, orgID, in.TargetID)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, nil, err
			}
			out = append(out, id)
		}
		if len(out) == 0 {
			return nil, nil, NewValidationError("Selected group has no active members to assign.")
		}
		ref := in.TargetID
		return out, &ref, rows.Err()

	case "PROJECT":
		rows, err := s.pool.Query(ctx, `
			SELECT DISTINCT pm.user_id::text
			FROM project_members pm
			JOIN users u ON u.id = pm.user_id
			WHERE pm.org_id = $1::uuid AND pm.project_id = $2::uuid AND u.status <> 'DEACTIVATED'
		`, orgID, projectID)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, nil, err
			}
			out = append(out, id)
		}
		if len(out) == 0 {
			return nil, nil, NewValidationError("Project has no active members to assign.")
		}
		ref := projectID
		return out, &ref, rows.Err()

	default:
		return nil, nil, NewValidationError("assign mode must be ONE, SELECTED, TEAM, GROUP, PROGRAM, ROLE, or PROJECT.")
	}
}

func (s *PostgresStore) ListTasks(ctx context.Context, orgID, viewerID string, canReadAll, _ bool, projectID, status, priority string, lp helpers.ListParams) ([]Task, int, error) {
	visClause := ""
	args := []any{orgID, nullableStr(projectID), status, priority, lp.Search}
	if !canReadAll {
		args = append(args, viewerID)
		visClause = ` AND (
				p.owner_id = $6::uuid
				OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = t.project_id AND pm.user_id = $6::uuid)
				OR (p.team_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM team_members tm WHERE tm.team_id = p.team_id AND tm.user_id = $6::uuid
				))
				OR (p.department_id IS NOT NULL AND (
					EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = p.department_id AND dm.user_id = $6::uuid)
					OR EXISTS (SELECT 1 FROM team_members tm JOIN teams tm2 ON tm2.id = tm.team_id WHERE tm2.department_id = p.department_id AND tm.user_id = $6::uuid)
				))
			)`
	}

	var total int
	countSQL := `
		SELECT count(*)
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.org_id = $1::uuid
		  AND t.archived_at IS NULL
		  AND ($2::uuid IS NULL OR t.project_id = $2::uuid)
		  AND ($3 = '' OR t.status = $3)
		  AND ($4 = '' OR t.priority = $4)
		  AND ($5 = '' OR t.title ILIKE '%' || $5 || '%' OR (p.key || '-' || t.seq::text) ILIKE '%' || $5 || '%')
	` + visClause
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count tasks: %w", err)
	}

	limitIdx, offsetIdx := len(args)+1, len(args)+2
	listSQL := fmt.Sprintf(`
		SELECT t.id::text, t.org_id::text, t.project_id::text, p.key, t.seq,
		       t.parent_id::text, t.depth, t.milestone_id::text, t.title, t.description,
		       t.priority, t.status, t.start_at, t.due_at, to_char(t.start_date, 'YYYY-MM-DD'), to_char(t.due_date, 'YYYY-MM-DD'),
		       t.estimate_hours::float8, t.assign_mode, t.source_ref_id::text, t.include_late_joiners,
		       t.created_by::text, t.version, t.archived_at, t.created_at, t.updated_at
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.org_id = $1::uuid
		  AND t.archived_at IS NULL
		  AND ($2::uuid IS NULL OR t.project_id = $2::uuid)
		  AND ($3 = '' OR t.status = $3)
		  AND ($4 = '' OR t.priority = $4)
		  AND ($5 = '' OR t.title ILIKE '%%' || $5 || '%%' OR (p.key || '-' || t.seq::text) ILIKE '%%' || $5 || '%%')
		%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`, visClause, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var items []Task
	for rows.Next() {
		tk, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *tk)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.hydrateTasks(ctx, orgID, items); err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []Task{}
	}
	return items, total, nil
}

func (s *PostgresStore) ListMyTasks(ctx context.Context, orgID, userID string, canReadAll bool, view, todayStr, weekEndStr string, lp helpers.ListParams) ([]Task, int, error) {
	viewFilter := ""
	args := []any{orgID, userID}
	switch view {
	case "today":
		viewFilter = ` AND t.status <> 'DONE'
			AND COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
			    >= ($3::date::timestamp AT TIME ZONE 'Africa/Addis_Ababa')
			AND COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
			    < (($3::date + 1)::timestamp AT TIME ZONE 'Africa/Addis_Ababa')`
		args = append(args, todayStr)
	case "week":
		viewFilter = ` AND t.status <> 'DONE'
			AND COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
			    >= ($3::date::timestamp AT TIME ZONE 'Africa/Addis_Ababa')
			AND COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
			    < (($4::date + 1)::timestamp AT TIME ZONE 'Africa/Addis_Ababa')`
		args = append(args, todayStr, weekEndStr)
	case "overdue":
		viewFilter = ` AND t.status <> 'DONE'
			AND (t.due_at < now() OR (t.due_at IS NULL AND t.due_date < $3::date))`
		args = append(args, todayStr)
	}
	if !canReadAll {
		viewerArg := len(args) + 1
		viewFilter += fmt.Sprintf(` AND (
			p.owner_id = $%d::uuid
			OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.org_id = p.org_id AND pm.project_id = p.id AND pm.user_id = $%d::uuid)
			OR EXISTS (SELECT 1 FROM team_members tm WHERE tm.org_id = p.org_id AND tm.team_id = p.team_id AND tm.user_id = $%d::uuid)
			OR EXISTS (
				SELECT 1 FROM department_members dm
				WHERE dm.org_id = p.org_id AND dm.department_id = p.department_id AND dm.user_id = $%d::uuid
				UNION ALL
				SELECT 1 FROM team_members tm
				JOIN teams t ON t.id = tm.team_id AND t.org_id = tm.org_id
				WHERE tm.org_id = p.org_id AND t.department_id = p.department_id AND tm.user_id = $%d::uuid
			)
		)`, viewerArg, viewerArg, viewerArg, viewerArg, viewerArg)
		args = append(args, userID)
	}

	var total int
	countSQL := `
		SELECT count(*)
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $2::uuid AND ta.withdrawn_at IS NULL
		WHERE t.org_id = $1::uuid AND t.archived_at IS NULL
	` + viewFilter
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count my tasks: %w", err)
	}

	limitIdx, offsetIdx := len(args)+1, len(args)+2
	listSQL := fmt.Sprintf(`
		SELECT t.id::text, t.org_id::text, t.project_id::text, p.key, t.seq,
		       t.parent_id::text, t.depth, t.milestone_id::text, t.title, t.description,
		       t.priority, t.status, t.start_at, t.due_at, to_char(t.start_date, 'YYYY-MM-DD'), to_char(t.due_date, 'YYYY-MM-DD'),
		       t.estimate_hours::float8, t.assign_mode, t.source_ref_id::text, t.include_late_joiners,
		       t.created_by::text, t.version, t.archived_at, t.created_at, t.updated_at
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $2::uuid AND ta.withdrawn_at IS NULL
		WHERE t.org_id = $1::uuid AND t.archived_at IS NULL
		%s
		ORDER BY %s %s NULLS LAST
		LIMIT $%d OFFSET $%d
	`, viewFilter, lp.SortExpr, lp.SortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list my tasks: %w", err)
	}
	defer rows.Close()

	var items []Task
	for rows.Next() {
		tk, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *tk)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.hydrateTasks(ctx, orgID, items); err != nil {
		return nil, 0, err
	}
	if items == nil {
		items = []Task{}
	}
	return items, total, nil
}

func (s *PostgresStore) GetTask(ctx context.Context, orgID, taskID string) (*Task, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT t.id::text, t.org_id::text, t.project_id::text, p.key, t.seq,
		       t.parent_id::text, t.depth, t.milestone_id::text, t.title, t.description,
		       t.priority, t.status, t.start_at, t.due_at, to_char(t.start_date, 'YYYY-MM-DD'), to_char(t.due_date, 'YYYY-MM-DD'),
		       t.estimate_hours::float8, t.assign_mode, t.source_ref_id::text, t.include_late_joiners,
		       t.created_by::text, t.version, t.archived_at, t.created_at, t.updated_at
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE t.id = $1::uuid AND t.org_id = $2::uuid
	`, taskID, orgID)
	tk, err := scanTask(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	slice := []Task{*tk}
	if err := s.hydrateTasks(ctx, orgID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

// CreateTask allocates the next project sequence number under a row-level lock and inserts task, assignees, and history in one transaction.
func (s *PostgresStore) CreateTask(ctx context.Context, orgID, actorID string, in CreateTaskInput, resolvedUsers []string, sourceRefID *string, assignMode string, includeLate bool, now time.Time) (*Task, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create task tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	depth := 0
	if in.ParentID != nil && *in.ParentID != "" {
		var parentDepth int
		var parentProjectID string
		err := tx.QueryRow(ctx, `
			SELECT depth, project_id::text FROM tasks WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL
		`, *in.ParentID, orgID).Scan(&parentDepth, &parentProjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, NewValidationError("Parent task not found in this organization.")
		}
		if err != nil {
			return nil, err
		}
		if parentProjectID != in.ProjectID {
			return nil, NewValidationError("Subtask must belong to the same project as its parent task.")
		}
		if parentDepth >= 5 {
			return nil, NewValidationError("Maximum subtask nesting depth (5 levels) exceeded.")
		}
		depth = parentDepth + 1
	}

	// Row-level atomic counter update guarantees collision-free sequential task keys under concurrency.
	var seq int
	if err := tx.QueryRow(ctx, `
		INSERT INTO project_counters (project_id, org_id, last_seq)
		VALUES ($1::uuid, $2::uuid, 1)
		ON CONFLICT (project_id) DO UPDATE
		SET last_seq = project_counters.last_seq + 1
		RETURNING last_seq
	`, in.ProjectID, orgID).Scan(&seq); err != nil {
		return nil, fmt.Errorf("allocate task seq: %w", err)
	}

	var taskID string
	err = tx.QueryRow(ctx, `
		INSERT INTO tasks (
			org_id, project_id, seq, parent_id, depth, milestone_id,
			title, description, priority, status, start_at, due_at, start_date, due_date, estimate_hours,
			assign_mode, source_ref_id, include_late_joiners, created_by, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3, $4::uuid, $5, $6::uuid,
			$7, $8, $9, $10, $11, $12, $13::date, $14::date, $15,
			$16, $17::uuid, $18, $19::uuid, $20, $20
		)
		RETURNING id::text
	`, orgID, in.ProjectID, seq, in.ParentID, depth, in.MilestoneID,
		in.Title, in.Description, in.Priority, in.Status, in.StartAt, in.DueAt, in.StartDate, in.DueDate, in.EstimateHours,
		assignMode, sourceRefID, includeLate, actorID, now,
	).Scan(&taskID)
	if err != nil {
		return nil, mapPGError(err)
	}

	for _, uid := range resolvedUsers {
		if _, err := tx.Exec(ctx, `
			INSERT INTO task_assignees (org_id, task_id, user_id, source, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $5)
			ON CONFLICT (task_id, user_id) DO NOTHING
		`, orgID, taskID, uid, assignMode, now); err != nil {
			return nil, fmt.Errorf("insert task assignee: %w", err)
		}
	}

	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "created", map[string]any{
		"title":     in.Title,
		"priority":  in.Priority,
		"status":    in.Status,
		"assignees": len(resolvedUsers),
	}, now); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create task tx: %w", err)
	}
	return s.GetTask(ctx, orgID, taskID)
}

func (s *PostgresStore) UpdateTask(ctx context.Context, orgID, actorID, taskID string, in UpdateTaskInput, now time.Time) (*Task, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curVersion int
	var curTitle, curDesc, curPriority, curStatus string
	var curMilestoneID, curStart, curDue *string
	var curStartAt, curDueAt *time.Time
	var curEstimate *float64
	err = tx.QueryRow(ctx, `
		SELECT title, description, priority, status, milestone_id::text,
		       start_at, due_at, to_char(start_date, 'YYYY-MM-DD'), to_char(due_date, 'YYYY-MM-DD'),
		       estimate_hours::float8, version
		FROM tasks
		WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL
		FOR UPDATE
	`, taskID, orgID).Scan(&curTitle, &curDesc, &curPriority, &curStatus, &curMilestoneID, &curStartAt, &curDueAt, &curStart, &curDue, &curEstimate, &curVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.Version != curVersion {
		return nil, ErrVersionConflict
	}

	title := curTitle
	if in.Title != nil {
		title = *in.Title
	}
	desc := curDesc
	if in.Description != nil {
		desc = *in.Description
	}
	priority := curPriority
	if in.Priority != nil {
		priority = *in.Priority
	}
	status := curStatus
	if in.Status != nil {
		status = *in.Status
	}
	milestoneID := curMilestoneID
	if in.MilestoneID != nil {
		if *in.MilestoneID == "" {
			milestoneID = nil
		} else {
			milestoneID = in.MilestoneID
		}
	}
	sd := curStart
	if in.StartDate != nil {
		if *in.StartDate == "" {
			sd = nil
		} else {
			sd = in.StartDate
		}
	}
	ed := curDue
	if in.DueDate != nil {
		if *in.DueDate == "" {
			ed = nil
		} else {
			ed = in.DueDate
		}
	}
	startAt := curStartAt
	if in.StartAt != nil {
		startAt = in.StartAt
	}
	dueAt := curDueAt
	if in.DueAt != nil {
		dueAt = in.DueAt
	}
	est := curEstimate
	if in.EstimateHours != nil {
		est = in.EstimateHours
	}

	tag, err := tx.Exec(ctx, `
		UPDATE tasks
		SET title = $4, description = $5, priority = $6, status = $7, milestone_id = $8::uuid,
		    start_at = $9, due_at = $10, start_date = $11::date, due_date = $12::date, estimate_hours = $13,
		    version = version + 1, updated_at = $14
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
	`, taskID, orgID, curVersion, title, desc, priority, status, milestoneID, startAt, dueAt, sd, ed, est, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrVersionConflict
	}

	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "updated", map[string]any{
		"before": map[string]any{"title": curTitle, "status": curStatus, "priority": curPriority, "dueDate": curDue},
		"after":  map[string]any{"title": title, "status": status, "priority": priority, "dueDate": ed},
	}, now); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTask(ctx, orgID, taskID)
}

func (s *PostgresStore) ArchiveTask(ctx context.Context, orgID, actorID, taskID string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE tasks SET archived_at = COALESCE(archived_at, $3), version = version + 1, updated_at = $3
		WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL
	`, taskID, orgID, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "archived", map[string]any{"archivedAt": now}, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ReplaceTaskAssignees sets the active assignees for a task, withdrawing (never deleting) anyone who already has logs or scores (FR-TSK-05).
func (s *PostgresStore) ReplaceTaskAssignees(ctx context.Context, orgID, actorID, taskID, mode string, sourceRefID *string, includeLate bool, userIDs []string, completionRule string, now time.Time) ([]TaskAssignee, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL FOR UPDATE)
	`, taskID, orgID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}

	wantSet := make(map[string]struct{}, len(userIDs))
	for _, uid := range userIDs {
		wantSet[uid] = struct{}{}
	}

	rows, err := tx.Query(ctx, `
		SELECT user_id::text FROM task_assignees WHERE task_id = $1::uuid AND withdrawn_at IS NULL
	`, taskID)
	if err != nil {
		return nil, err
	}
	var currentActive []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			rows.Close()
			return nil, err
		}
		currentActive = append(currentActive, uid)
	}
	rows.Close()

	for _, uid := range currentActive {
		if _, keep := wantSet[uid]; keep {
			continue
		}
		if err := removeOrWithdrawTx(ctx, tx, taskID, uid, now); err != nil {
			return nil, err
		}
	}

	for _, uid := range userIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO task_assignees (org_id, task_id, user_id, source, withdrawn_at, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULL, $5, $5)
			ON CONFLICT (task_id, user_id) DO UPDATE
			SET withdrawn_at = NULL, source = EXCLUDED.source, updated_at = $5
		`, orgID, taskID, uid, mode, now); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE tasks
		SET assign_mode = $3, source_ref_id = $4::uuid, include_late_joiners = $5,
		    version = version + 1, updated_at = $6
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, taskID, orgID, mode, sourceRefID, includeLate, now); err != nil {
		return nil, err
	}

	if err := recalculateTaskStatusTx(ctx, tx, taskID, completionRule, now); err != nil {
		return nil, err
	}
	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "assignees_replaced", map[string]any{
		"mode":      mode,
		"userCount": len(userIDs),
	}, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.listTaskAssignees(ctx, taskID)
}

func (s *PostgresStore) UpdateAssigneeStatus(ctx context.Context, orgID, actorID, taskID, targetUserID string, in UpdateAssigneeStatusInput, completionRule string, now time.Time) (*Task, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curStatus string
	var curProgress int
	err = tx.QueryRow(ctx, `
		SELECT status, progress
		FROM task_assignees
		WHERE org_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid AND withdrawn_at IS NULL
		FOR UPDATE
	`, orgID, taskID, targetUserID).Scan(&curStatus, &curProgress)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	status := curStatus
	if in.Status != nil {
		status = *in.Status
	}
	progress := curProgress
	if in.Progress != nil {
		progress = *in.Progress
	} else if status == "DONE" {
		progress = 100
	}

	if _, err := tx.Exec(ctx, `
		UPDATE task_assignees
		SET status = $3,
		    progress = $4,
		    completed_at = CASE WHEN $3 = 'DONE' THEN COALESCE(completed_at, $5) ELSE NULL END,
		    updated_at = $5
		WHERE task_id = $1::uuid AND user_id = $2::uuid
	`, taskID, targetUserID, status, progress, now); err != nil {
		return nil, err
	}

	if err := recalculateTaskStatusTx(ctx, tx, taskID, completionRule, now); err != nil {
		return nil, err
	}
	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "assignee_progress", map[string]any{
		"userId":   targetUserID,
		"status":   status,
		"progress": progress,
	}, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTask(ctx, orgID, taskID)
}

func (s *PostgresStore) WithdrawOrRemoveAssignee(ctx context.Context, orgID, actorID, taskID, targetUserID, completionRule string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var activeCount int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM task_assignees WHERE org_id = $1::uuid AND task_id = $2::uuid AND withdrawn_at IS NULL
	`, orgID, taskID).Scan(&activeCount); err != nil {
		return err
	}
	var isActive bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM task_assignees WHERE org_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid AND withdrawn_at IS NULL)
	`, orgID, taskID, targetUserID).Scan(&isActive); err != nil {
		return err
	}
	if !isActive {
		return ErrNotFound
	}
	if activeCount <= 1 {
		return NewValidationError("A task cannot have zero assignees.")
	}

	if err := removeOrWithdrawTx(ctx, tx, taskID, targetUserID, now); err != nil {
		return err
	}
	if err := recalculateTaskStatusTx(ctx, tx, taskID, completionRule, now); err != nil {
		return err
	}
	if err := appendTaskHistoryTx(ctx, tx, orgID, taskID, actorID, "assignee_removed", map[string]any{"userId": targetUserID}, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SyncLateJoiner inserts active task_assignees rows when a new member joins a TEAM/GROUP/PROGRAM with include_late_joiners = true (AT-03).
func (s *PostgresStore) SyncLateJoiner(ctx context.Context, orgID, sourceType, sourceID, userID, actorID string, now time.Time) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id::text
		FROM tasks
		WHERE org_id = $1::uuid
		  AND assign_mode = $2
		  AND source_ref_id = $3::uuid
		  AND include_late_joiners = true
		  AND archived_at IS NULL
	`, orgID, sourceType, sourceID)
	if err != nil {
		return 0, err
	}
	var taskIDs []string
	for rows.Next() {
		var tid string
		if err := rows.Scan(&tid); err != nil {
			rows.Close()
			return 0, err
		}
		taskIDs = append(taskIDs, tid)
	}
	rows.Close()

	added := 0
	for _, tid := range taskIDs {
		tag, err := tx.Exec(ctx, `
			INSERT INTO task_assignees (org_id, task_id, user_id, source, withdrawn_at, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULL, $5, $5)
			ON CONFLICT (task_id, user_id) DO UPDATE
			SET withdrawn_at = NULL, source = EXCLUDED.source, updated_at = $5
			WHERE task_assignees.withdrawn_at IS NOT NULL
		`, orgID, tid, userID, sourceType, now)
		if err != nil {
			return 0, err
		}
		if tag.RowsAffected() > 0 {
			added++
			_ = appendTaskHistoryTx(ctx, tx, orgID, tid, actorID, "late_joiner_assigned", map[string]any{
				"userId": userID,
				"source": sourceType,
			}, now)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return added, nil
}

func (s *PostgresStore) BulkUpdateTasks(ctx context.Context, orgID, actorID string, taskIDs []string, in BulkUpdateTasksInput, resolvedUsers []string, sourceRefID *string, assignMode string, includeLate bool, now time.Time) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	updated := 0
	for _, tid := range taskIDs {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL)`, tid, orgID).Scan(&exists); err != nil {
			return 0, err
		}
		if !exists {
			return 0, ErrNotFound
		}

		if in.Status != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET status = $3, version = version + 1, updated_at = $4 WHERE id = $1::uuid AND org_id = $2::uuid`, tid, orgID, *in.Status, now); err != nil {
				return 0, err
			}
		}
		if in.Priority != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET priority = $3, version = version + 1, updated_at = $4 WHERE id = $1::uuid AND org_id = $2::uuid`, tid, orgID, *in.Priority, now); err != nil {
				return 0, err
			}
		}
		if in.DueDate != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET due_date = NULLIF($3, '')::date, version = version + 1, updated_at = $4 WHERE id = $1::uuid AND org_id = $2::uuid`, tid, orgID, *in.DueDate, now); err != nil {
				return 0, mapPGError(err)
			}
		}
		if len(resolvedUsers) > 0 {
			for _, uid := range resolvedUsers {
				if _, err := tx.Exec(ctx, `
					INSERT INTO task_assignees (org_id, task_id, user_id, source, withdrawn_at, created_at, updated_at)
					VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULL, $5, $5)
					ON CONFLICT (task_id, user_id) DO UPDATE SET withdrawn_at = NULL, source = EXCLUDED.source, updated_at = $5
				`, orgID, tid, uid, assignMode, now); err != nil {
					return 0, err
				}
			}
		}
		_ = appendTaskHistoryTx(ctx, tx, orgID, tid, actorID, "bulk_updated", in, now)
		updated++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return updated, nil
}

// --- Checklists & History ---

func (s *PostgresStore) ListChecklists(ctx context.Context, orgID, taskID string) ([]ChecklistItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, org_id::text, task_id::text, title, is_done, position, created_at, updated_at
		FROM task_checklists
		WHERE org_id = $1::uuid AND task_id = $2::uuid
		ORDER BY position ASC, created_at ASC
	`, orgID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ChecklistItem
	for rows.Next() {
		var c ChecklistItem
		if err := rows.Scan(&c.ID, &c.OrgID, &c.TaskID, &c.Title, &c.IsDone, &c.Position, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	if items == nil {
		items = []ChecklistItem{}
	}
	return items, rows.Err()
}

func (s *PostgresStore) CreateChecklist(ctx context.Context, orgID, actorID, taskID string, in CreateChecklistInput) (*ChecklistItem, error) {
	var c ChecklistItem
	err := s.pool.QueryRow(ctx, `
		INSERT INTO task_checklists (org_id, task_id, title, position)
		VALUES ($1::uuid, $2::uuid, $3, $4)
		RETURNING id::text, org_id::text, task_id::text, title, is_done, position, created_at, updated_at
	`, orgID, taskID, in.Title, in.Position).Scan(&c.ID, &c.OrgID, &c.TaskID, &c.Title, &c.IsDone, &c.Position, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &c, nil
}

func (s *PostgresStore) UpdateChecklist(ctx context.Context, orgID, actorID, taskID, itemID string, in UpdateChecklistInput, now time.Time) (*ChecklistItem, error) {
	var cur ChecklistItem
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, task_id::text, title, is_done, position, created_at, updated_at
		FROM task_checklists
		WHERE id = $1::uuid AND org_id = $2::uuid AND task_id = $3::uuid
	`, itemID, orgID, taskID).Scan(&cur.ID, &cur.OrgID, &cur.TaskID, &cur.Title, &cur.IsDone, &cur.Position, &cur.CreatedAt, &cur.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	title := cur.Title
	if in.Title != nil {
		title = *in.Title
	}
	isDone := cur.IsDone
	if in.IsDone != nil {
		isDone = *in.IsDone
	}
	pos := cur.Position
	if in.Position != nil {
		pos = *in.Position
	}
	err = s.pool.QueryRow(ctx, `
		UPDATE task_checklists
		SET title = $4, is_done = $5, position = $6, updated_at = $7
		WHERE id = $1::uuid AND org_id = $2::uuid AND task_id = $3::uuid
		RETURNING id::text, org_id::text, task_id::text, title, is_done, position, created_at, updated_at
	`, itemID, orgID, taskID, title, isDone, pos, now).Scan(&cur.ID, &cur.OrgID, &cur.TaskID, &cur.Title, &cur.IsDone, &cur.Position, &cur.CreatedAt, &cur.UpdatedAt)
	return &cur, err
}

func (s *PostgresStore) DeleteChecklist(ctx context.Context, orgID, actorID, taskID, itemID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM task_checklists WHERE id = $1::uuid AND org_id = $2::uuid AND task_id = $3::uuid
	`, itemID, orgID, taskID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListHistory(ctx context.Context, orgID, taskID string, lp helpers.ListParams) ([]TaskHistoryEntry, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM task_history WHERE org_id = $1::uuid AND task_id = $2::uuid
	`, orgID, taskID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, org_id::text, task_id::text, actor_id::text, action, changes, created_at
		FROM task_history
		WHERE org_id = $1::uuid AND task_id = $2::uuid
		ORDER BY created_at DESC, id DESC
		LIMIT $3 OFFSET $4
	`, orgID, taskID, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var items []TaskHistoryEntry
	for rows.Next() {
		var h TaskHistoryEntry
		if err := rows.Scan(&h.ID, &h.OrgID, &h.TaskID, &h.ActorID, &h.Action, &h.Changes, &h.CreatedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, h)
	}
	if items == nil {
		items = []TaskHistoryEntry{}
	}
	return items, total, rows.Err()
}

// --- Helpers ---

func (s *PostgresStore) listTaskAssignees(ctx context.Context, taskID string) ([]TaskAssignee, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ta.task_id::text, ta.org_id::text, ta.user_id::text, u.email, u.full_name,
		       ta.status, ta.progress, ta.source, ta.completed_at, ta.withdrawn_at, ta.created_at, ta.updated_at
		FROM task_assignees ta
		JOIN users u ON u.id = ta.user_id
		WHERE ta.task_id = $1::uuid
		ORDER BY ta.withdrawn_at NULLS FIRST, u.full_name ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskAssignee
	for rows.Next() {
		var a TaskAssignee
		if err := rows.Scan(&a.TaskID, &a.OrgID, &a.UserID, &a.Email, &a.FullName, &a.Status, &a.Progress, &a.Source, &a.CompletedAt, &a.WithdrawnAt, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if out == nil {
		out = []TaskAssignee{}
	}
	return out, rows.Err()
}

func (s *PostgresStore) hydrateTasks(ctx context.Context, orgID string, items []Task) error {
	for i := range items {
		items[i].Key = fmt.Sprintf("%s-%d", items[i].ProjectKey, items[i].Seq)
		assignees, err := s.listTaskAssignees(ctx, items[i].ID)
		if err != nil {
			return err
		}
		items[i].Assignees = assignees

		// Check subtasks for roll-up progress per SRS Section 9
		subRows, err := s.pool.Query(ctx, `
			SELECT t.id::text, t.status, t.estimate_hours::float8
			FROM tasks t
			WHERE t.org_id = $1::uuid AND t.parent_id = $2::uuid AND t.archived_at IS NULL
		`, orgID, items[i].ID)
		if err != nil {
			return err
		}
		var subs []Task
		for subRows.Next() {
			var st Task
			if err := subRows.Scan(&st.ID, &st.Status, &st.EstimateHours); err != nil {
				subRows.Close()
				return err
			}
			subs = append(subs, st)
		}
		subRows.Close()

		if len(subs) > 0 {
			for j := range subs {
				sa, err := s.listTaskAssignees(ctx, subs[j].ID)
				if err != nil {
					return err
				}
				subs[j].Progress = ComputeAssigneeProgressMean(sa)
			}
			items[i].Progress = ComputeSubtaskWeightedProgress(subs)
		} else {
			items[i].Progress = ComputeAssigneeProgressMean(assignees)
		}
	}
	return nil
}

func removeOrWithdrawTx(ctx context.Context, tx pgx.Tx, taskID, userID string, now time.Time) error {
	hasHistory := false
	for _, tbl := range []string{"public.work_logs", "public.score_entries"} {
		var regExists bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&regExists); err != nil {
			return err
		}
		if regExists {
			var cnt int
			q := fmt.Sprintf(`SELECT count(*) FROM %s WHERE task_id = $1::uuid AND user_id = $2::uuid`, tbl)
			if err := tx.QueryRow(ctx, q, taskID, userID).Scan(&cnt); err != nil {
				return err
			}
			if cnt > 0 {
				hasHistory = true
				break
			}
		}
	}

	if hasHistory {
		_, err := tx.Exec(ctx, `
			UPDATE task_assignees SET withdrawn_at = $3, updated_at = $3
			WHERE task_id = $1::uuid AND user_id = $2::uuid
		`, taskID, userID, now)
		return err
	}
	_, err := tx.Exec(ctx, `
		DELETE FROM task_assignees WHERE task_id = $1::uuid AND user_id = $2::uuid
	`, taskID, userID)
	return err
}

func recalculateTaskStatusTx(ctx context.Context, tx pgx.Tx, taskID, completionRule string, now time.Time) error {
	if completionRule == "MANUAL" {
		return nil
	}
	rows, err := tx.Query(ctx, `
		SELECT status, progress, withdrawn_at FROM task_assignees WHERE task_id = $1::uuid
	`, taskID)
	if err != nil {
		return err
	}
	var assignees []TaskAssignee
	for rows.Next() {
		var a TaskAssignee
		if err := rows.Scan(&a.Status, &a.Progress, &a.WithdrawnAt); err != nil {
			rows.Close()
			return err
		}
		assignees = append(assignees, a)
	}
	rows.Close()

	newStatus := ComputeOverallTaskStatus(completionRule, assignees)
	if newStatus == "" {
		return nil
	}
	_, err = tx.Exec(ctx, `
		UPDATE tasks SET status = $2, version = version + 1, updated_at = $3 WHERE id = $1::uuid
	`, taskID, newStatus, now)
	return err
}

func appendTaskHistoryTx(ctx context.Context, tx pgx.Tx, orgID, taskID, actorID, action string, changes any, now time.Time) error {
	payload, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO task_history (org_id, task_id, actor_id, action, changes, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6)
	`, orgID, taskID, actorID, action, payload, now)
	return err
}

func scanTask(row pgx.Row) (*Task, error) {
	var t Task
	err := row.Scan(
		&t.ID, &t.OrgID, &t.ProjectID, &t.ProjectKey, &t.Seq,
		&t.ParentID, &t.Depth, &t.MilestoneID, &t.Title, &t.Description,
		&t.Priority, &t.Status, &t.StartAt, &t.DueAt, &t.StartDate, &t.DueDate,
		&t.EstimateHours, &t.AssignMode, &t.SourceRefID, &t.IncludeLateJoiners,
		&t.CreatedBy, &t.Version, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullableStr(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
