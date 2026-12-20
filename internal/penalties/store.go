package penalties

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/helpers"
)

// Store isolates all PostgreSQL queries and transactions for penalty policies, adjustments,
// exemption checks, visibility masking, and notifications.
type Store interface {
	EnsureDefaultPolicy(ctx context.Context, orgID string) error
	ListPolicies(ctx context.Context, orgID string, lp helpers.ListParams) ([]PenaltyPolicy, int, error)
	ListPoliciesScoped(ctx context.Context, orgID, deptHeadUserID string, lp helpers.ListParams) ([]PenaltyPolicy, int, error)
	GetPolicy(ctx context.Context, orgID, policyID string) (*PenaltyPolicy, error)
	CreatePolicy(ctx context.Context, orgID string, in CreatePolicyInput, now time.Time) (*PenaltyPolicy, error)
	UpdatePolicy(ctx context.Context, orgID, policyID string, in UpdatePolicyInput, now time.Time) (*PenaltyPolicy, error)
	ValidatePolicyTarget(ctx context.Context, orgID, appliesType, targetID string) (bool, string, error)
	ValidatePolicyContext(ctx context.Context, orgID, appliesType, appliesID, userID, projectID, taskID string) (string, string, map[string]string, error)
	CanDepartmentHeadManageTarget(ctx context.Context, orgID, actorID, appliesType, targetID string) (bool, error)

	ResolvePolicyForTask(ctx context.Context, orgID, taskID, projectID, userID string, activityID *string) (*PenaltyPolicy, error)
	FindExemptionReason(ctx context.Context, orgID, taskID, userID, dueDate string, graceHours int, orgTZ string, refTime time.Time) (string, error)
	ListOrganizationIDs(ctx context.Context) ([]string, error)
	ListEvaluationCandidates(ctx context.Context, orgID, taskFilter string) ([]EvaluationCandidate, error)
	UpsertProposedAdjustment(ctx context.Context, orgID, taskID, userID string, policyID, modelID *string, daysLate int, amount float64, isProvisional bool, exemptionReason *string, now time.Time) (*ScoreAdjustment, *ScoreAdjustment, bool, error)

	ListPenalties(ctx context.Context, orgID, viewerID string, scopeDeptOnly bool, projectID, userID, status string, lp helpers.ListParams) ([]ScoreAdjustment, int, error)
	GetPenaltyForAccess(ctx context.Context, orgID, adjustmentID string) (*AdjustmentAccessRef, error)
	ApplyPenalty(ctx context.Context, orgID, actorID, adjustmentID string, now time.Time) (*ScoreAdjustment, *ScoreAdjustment, error)
	WaivePenalty(ctx context.Context, orgID, actorID, adjustmentID, reason string, now time.Time) (*ScoreAdjustment, *ScoreAdjustment, error)

	GetUserVisibilityLevel(ctx context.Context, orgID, userID string) (string, error)
	ListMyPenalties(ctx context.Context, orgID, userID string, lp helpers.ListParams) ([]ScoreAdjustment, int, error)

	CreateDueSoonReminderIfNotSent(ctx context.Context, orgID, userID, taskID, title, body string) (bool, error)
	ListEvaluatorIDsForProject(ctx context.Context, orgID, projectID string) ([]string, error)
	CreateEvaluatorNotice(ctx context.Context, orgID, evaluatorID, title, body, entityType, entityID string) error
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
		case "23505":
			return NewConflictError("DUPLICATE", "Duplicate penalty record.")
		case "23514":
			return NewValidationError("Constraint check failed.")
		}
	}
	return err
}

func (s *PostgresStore) EnsureDefaultPolicy(ctx context.Context, orgID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO penalty_policies (org_id, name, mode, amount, grace_hours, max_penalty, applies_to_type, active, is_default)
		VALUES ($1::uuid, 'Default Late Submission Policy', 'FIXED_PER_DAY', 1.00, 0, 5.00, 'ORG', false, true)
		ON CONFLICT DO NOTHING
	`, orgID)
	return err
}

const policySelectJoin = `
	SELECT pp.id::text, pp.org_id::text, pp.name, pp.mode, pp.amount::float8, pp.grace_hours, pp.max_penalty::float8,
	       pp.applies_to_type, pp.applies_to_id::text, pp.target_user_id::text,
	       CASE pp.applies_to_type
	         WHEN 'USER' THEN COALESCE(NULLIF(u.full_name, ''), u.email)
	         WHEN 'TEAM' THEN t.name
	         WHEN 'DEPARTMENT' THEN d.name
	         WHEN 'PROJECT' THEN project.name
	         WHEN 'TASK' THEN task_display.task_title
	         WHEN 'ACTIVITY' THEN wl.activity
	         ELSE 'Organization'
	       END AS target_name,
	       pp.project_id::text, project.name,
	       pp.task_id::text, task_display.task_title,
	       pp.active, pp.is_default, pp.version, pp.created_at, pp.updated_at
	FROM penalty_policies pp
	LEFT JOIN users u ON pp.applies_to_type = 'USER' AND u.id = pp.target_user_id AND u.org_id = pp.org_id
	LEFT JOIN teams t ON pp.applies_to_type = 'TEAM' AND t.id = pp.applies_to_id AND t.org_id = pp.org_id
	LEFT JOIN departments d ON pp.applies_to_type = 'DEPARTMENT' AND d.id = pp.applies_to_id AND d.org_id = pp.org_id
	LEFT JOIN projects project ON project.id = pp.project_id AND project.org_id = pp.org_id
	LEFT JOIN tasks task ON task.id = pp.task_id AND task.org_id = pp.org_id
	LEFT JOIN LATERAL (
		SELECT wl.activity
		FROM work_logs wl
		WHERE pp.applies_to_type = 'ACTIVITY' AND wl.id = pp.applies_to_id AND wl.org_id = pp.org_id
		LIMIT 1
	) wl ON true
	LEFT JOIN LATERAL (
		SELECT project_task.key || '-' || task_row.seq::text || ' · ' || task_row.title AS task_title
		FROM tasks task_row
		JOIN projects project_task ON project_task.id = task_row.project_id AND project_task.org_id = task_row.org_id
		WHERE task_row.id = pp.task_id AND task_row.org_id = pp.org_id
	) task_display ON true
`

func (s *PostgresStore) ListPolicies(ctx context.Context, orgID string, lp helpers.ListParams) ([]PenaltyPolicy, int, error) {
	return s.ListPoliciesScoped(ctx, orgID, "", lp)
}

func (s *PostgresStore) ListPoliciesScoped(ctx context.Context, orgID, deptHeadUserID string, lp helpers.ListParams) ([]PenaltyPolicy, int, error) {
	if err := s.EnsureDefaultPolicy(ctx, orgID); err != nil {
		return nil, 0, err
	}

	scopeFilter := ""
	args := []any{orgID}
	if deptHeadUserID != "" {
		scopeFilter = ` AND (
			(pp.applies_to_type = 'DEPARTMENT' AND EXISTS (
				SELECT 1 FROM departments dh WHERE dh.id = pp.applies_to_id AND dh.org_id = $1::uuid AND dh.head_id = $2::uuid AND dh.archived_at IS NULL
			)) OR
			(pp.applies_to_type = 'TEAM' AND EXISTS (
				SELECT 1 FROM teams tm JOIN departments dh ON dh.id = tm.department_id
				WHERE tm.id = pp.applies_to_id AND tm.org_id = $1::uuid AND dh.head_id = $2::uuid AND tm.archived_at IS NULL AND dh.archived_at IS NULL
			)) OR
			(pp.applies_to_type = 'USER' AND EXISTS (
				SELECT 1 FROM departments dh
				WHERE dh.org_id = $1::uuid AND dh.head_id = $2::uuid AND dh.archived_at IS NULL AND (
					EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = dh.id AND dm.user_id = pp.target_user_id) OR
					EXISTS (SELECT 1 FROM team_members tm JOIN teams t ON t.id = tm.team_id WHERE t.department_id = dh.id AND tm.user_id = pp.target_user_id)
				)
			))
		)`
		args = append(args, deptHeadUserID)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM penalty_policies pp WHERE pp.org_id = $1::uuid`+scopeFilter, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count penalty policies: %w", err)
	}

	sortExpr := "pp.created_at"
	if lp.SortExpr != "" {
		sortExpr = "pp." + lp.SortExpr
	}
	sortDir := "DESC"
	if lp.SortDir != "" {
		sortDir = lp.SortDir
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	q := fmt.Sprintf(policySelectJoin+`
		WHERE pp.org_id = $1::uuid %s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`, scopeFilter, sortExpr, sortDir, limitIdx, offsetIdx)

	args = append(args, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list penalty policies: %w", err)
	}
	defer rows.Close()

	var items []PenaltyPolicy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *p)
	}
	if items == nil {
		items = []PenaltyPolicy{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetPolicy(ctx context.Context, orgID, policyID string) (*PenaltyPolicy, error) {
	row := s.pool.QueryRow(ctx, policySelectJoin+`
		WHERE pp.id = $1::uuid AND pp.org_id = $2::uuid
	`, policyID, orgID)
	p, err := scanPolicy(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get penalty policy: %w", err)
	}
	return p, nil
}

func (s *PostgresStore) CreatePolicy(ctx context.Context, orgID string, in CreatePolicyInput, now time.Time) (*PenaltyPolicy, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO penalty_policies (
			org_id, name, mode, amount, grace_hours, max_penalty, applies_to_type,
			applies_to_id, target_user_id, project_id, task_id, active, is_default, created_at, updated_at
		)
		VALUES (
			$1::uuid, $2, $3, $4, $5, $6, $7,
			NULLIF($8, '')::uuid, NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, NULLIF($11, '')::uuid,
			$12, false, $13, $13
		)
		RETURNING id::text
	`, orgID, in.Name, in.Mode, in.Amount, in.GraceHours, in.MaxPenalty, in.AppliesToType,
		derefStr(in.AppliesToID), derefStr(in.TargetUserID), derefStr(in.ProjectID), derefStr(in.TaskID), in.Active, now).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetPolicy(ctx, orgID, id)
}

func (s *PostgresStore) UpdatePolicy(ctx context.Context, orgID, policyID string, in UpdatePolicyInput, now time.Time) (*PenaltyPolicy, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanPolicy(tx.QueryRow(ctx, policySelectJoin+`
		WHERE pp.id = $1::uuid AND pp.org_id = $2::uuid
		FOR UPDATE OF pp
	`, policyID, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.Version != cur.Version {
		return nil, NewConflictError("VERSION_CONFLICT", "Penalty policy was modified by another request; reload and retry.")
	}

	name := cur.Name
	if in.Name != nil {
		name = *in.Name
	}
	mode := cur.Mode
	if in.Mode != nil {
		mode = *in.Mode
	}
	amount := cur.Amount
	if in.Amount != nil {
		amount = *in.Amount
	}
	grace := cur.GraceHours
	if in.GraceHours != nil {
		grace = *in.GraceHours
	}
	maxPen := cur.MaxPenalty
	if in.MaxPenalty != nil || in.maxPenaltySet {
		maxPen = in.MaxPenalty
	}
	appliesType := cur.AppliesToType
	if in.AppliesToType != nil {
		appliesType = *in.AppliesToType
	}
	appliesID := cur.AppliesToID
	if in.AppliesToID != nil {
		if *in.AppliesToID == "" {
			appliesID = nil
		} else {
			appliesID = in.AppliesToID
		}
	}
	targetUserID := cur.TargetUserID
	if in.TargetUserID != nil {
		if *in.TargetUserID == "" {
			targetUserID = nil
		} else {
			targetUserID = in.TargetUserID
		}
	}

	switch appliesType {
	case AppliesToOrg:
		appliesID = nil
		targetUserID = nil
	case AppliesToUser:
		appliesID = nil
	case AppliesToProject, AppliesToTask, AppliesToActivity, AppliesToDepartment, AppliesToTeam:
		targetUserID = nil
	}
	projectID := cur.ProjectID
	if in.ProjectID != nil {
		if *in.ProjectID == "" {
			projectID = nil
		} else {
			projectID = in.ProjectID
		}
	}
	taskID := cur.TaskID
	if in.TaskID != nil {
		if *in.TaskID == "" {
			taskID = nil
		} else {
			taskID = in.TaskID
		}
	}

	active := cur.Active
	if in.Active != nil {
		active = *in.Active
	}

	var updatedID string
	err = tx.QueryRow(ctx, `
		UPDATE penalty_policies
		SET name = $4, mode = $5, amount = $6, grace_hours = $7, max_penalty = $8,
		    applies_to_type = $9, applies_to_id = NULLIF($10, '')::uuid, target_user_id = NULLIF($11, '')::uuid,
		    project_id = NULLIF($12, '')::uuid, task_id = NULLIF($13, '')::uuid,
		    active = $14, version = version + 1, updated_at = $15
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
		RETURNING id::text
	`, policyID, orgID, cur.Version, name, mode, amount, grace, maxPen, appliesType,
		derefStr(appliesID), derefStr(targetUserID), derefStr(projectID), derefStr(taskID), active, now).Scan(&updatedID)
	if err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetPolicy(ctx, orgID, updatedID)
}

func (s *PostgresStore) ResolvePolicyForTask(ctx context.Context, orgID, taskID, projectID, userID string, activityID *string) (*PenaltyPolicy, error) {
	row := s.pool.QueryRow(ctx, policySelectJoin+`
		JOIN tasks current_task ON current_task.id = $2::uuid
		  AND current_task.org_id = $1::uuid AND current_task.project_id = $3::uuid
		JOIN projects current_project ON current_project.id = current_task.project_id
		  AND current_project.org_id = current_task.org_id
		WHERE pp.org_id = $1::uuid
		  AND pp.active = true
		  AND (
		    (pp.applies_to_type = 'USER' AND pp.target_user_id = $4::uuid AND pp.task_id = $2::uuid) OR
		    (pp.applies_to_type = 'USER' AND pp.target_user_id = $4::uuid AND pp.project_id = $3::uuid AND pp.task_id IS NULL) OR
		    (pp.applies_to_type = 'USER' AND pp.target_user_id = $4::uuid AND pp.project_id IS NULL AND pp.task_id IS NULL) OR
		    (pp.applies_to_type = 'TASK' AND pp.applies_to_id = $2::uuid) OR
		    (pp.applies_to_type = 'ACTIVITY' AND pp.applies_to_id = $5::uuid) OR
		    (pp.applies_to_type = 'PROJECT' AND pp.applies_to_id = $3::uuid) OR
		    (pp.applies_to_type = 'TEAM' AND current_project.team_id = pp.applies_to_id) OR
		    (pp.applies_to_type = 'DEPARTMENT' AND current_project.department_id = pp.applies_to_id) OR
		    pp.applies_to_type = 'ORG'
		  )
		ORDER BY
		  CASE
		    WHEN pp.applies_to_type = 'USER' AND pp.task_id = $2::uuid THEN 1
		    WHEN pp.applies_to_type = 'USER' AND pp.project_id = $3::uuid AND pp.task_id IS NULL THEN 2
		    WHEN pp.applies_to_type = 'USER' AND pp.project_id IS NULL AND pp.task_id IS NULL THEN 3
		    WHEN pp.applies_to_type = 'TASK' THEN 4
		    WHEN pp.applies_to_type = 'ACTIVITY' THEN 5
		    WHEN pp.applies_to_type = 'PROJECT' THEN 6
		    WHEN pp.applies_to_type = 'TEAM' THEN 7
		    WHEN pp.applies_to_type = 'DEPARTMENT' THEN 8
		    WHEN pp.applies_to_type = 'ORG' THEN 9
		    ELSE 10
		  END,
		  pp.is_default ASC,
		  pp.updated_at DESC
		LIMIT 1
	`, orgID, taskID, projectID, userID, activityID)
	p, err := scanPolicy(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve policy for task: %w", err)
	}
	return p, nil
}

// FindExemptionReason evaluates Rule 6 exemptions in order: due-date extended before expiry,
// approved assignee extension, unfinished dependency, or planned absence.
func (s *PostgresStore) FindExemptionReason(ctx context.Context, orgID, taskID, userID, dueDate string, graceHours int, orgTZ string, refTime time.Time) (string, error) {
	loc, err := time.LoadLocation(orgTZ)
	if err != nil || orgTZ == "" {
		loc = time.FixedZone("EAT", 3*3600)
	}
	refLocalDate := refTime.In(loc).Format("2006-01-02")

	// 1. Due date extended before it passed (from task_history)
	histRows, err := s.pool.Query(ctx, `
		SELECT changes, created_at
		FROM task_history
		WHERE org_id = $1::uuid AND task_id = $2::uuid AND action = 'updated'
		ORDER BY created_at ASC, id ASC
	`, orgID, taskID)
	if err != nil {
		return "", err
	}
	extendedBeforeExpiry := false
	for histRows.Next() {
		var raw json.RawMessage
		var changedAt time.Time
		if err := histRows.Scan(&raw, &changedAt); err != nil {
			histRows.Close()
			return "", err
		}
		var delta struct {
			Before map[string]any `json:"before"`
			After  map[string]any `json:"after"`
		}
		if json.Unmarshal(raw, &delta) != nil {
			continue
		}
		oldDue, okOld := delta.Before["dueDate"].(string)
		newDue, okNew := delta.After["dueDate"].(string)
		if !okOld || !okNew || oldDue == "" || newDue <= oldDue {
			continue
		}
		oldParsed, err := time.ParseInLocation("2006-01-02", oldDue, loc)
		if err != nil {
			continue
		}
		oldCutoff := oldParsed.AddDate(0, 0, 1).Add(time.Duration(graceHours) * time.Hour)
		if !changedAt.After(oldCutoff) {
			extendedBeforeExpiry = true
			break
		}
	}
	histRows.Close()
	if extendedBeforeExpiry {
		return ExemptDueDateExtended, nil
	}

	// 2. Approved assignee extension covering reference date
	var hasExt bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM task_extensions
			WHERE org_id = $1::uuid AND task_id = $2::uuid AND user_id = $3::uuid
			  AND status = 'APPROVED' AND extended_until >= $4::date
		)
	`, orgID, taskID, userID, refLocalDate).Scan(&hasExt); err != nil {
		return "", err
	}
	if hasExt {
		return ExemptApprovedExtension, nil
	}

	// 3. Blocked by unfinished dependency
	var hasBlocker bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM task_dependencies td
			JOIN tasks dep ON dep.id = td.depends_on_task_id
			WHERE td.org_id = $1::uuid AND td.task_id = $2::uuid
			  AND dep.archived_at IS NULL AND dep.status <> 'DONE'
		)
	`, orgID, taskID).Scan(&hasBlocker); err != nil {
		return "", err
	}
	if hasBlocker {
		return ExemptBlockedDependency, nil
	}

	// 4. Approved planned absence overlapping dueDate..refLocalDate
	var hasAbsence bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM user_absences
			WHERE org_id = $1::uuid AND user_id = $2::uuid AND status = 'APPROVED'
			  AND start_date <= $4::date AND end_date >= $3::date
		)
	`, orgID, userID, dueDate, refLocalDate).Scan(&hasAbsence); err != nil {
		return "", err
	}
	if hasAbsence {
		return ExemptPlannedAbsence, nil
	}

	return "", nil
}

func (s *PostgresStore) ListOrganizationIDs(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text FROM organizations ORDER BY created_at ASC`)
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

func (s *PostgresStore) ListEvaluationCandidates(ctx context.Context, orgID, taskFilter string) ([]EvaluationCandidate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.org_id::text, o.timezone, t.id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, p.department_id::text, p.team_id::text, ta.user_id::text,
		       to_char(t.due_date, 'YYYY-MM-DD'), ta.status, ta.completed_at,
		       COALESCE(se_info.model_id::text, sm_def.id::text) AS model_id,
		       COALESCE(sm_used.penalty_policy_id::text, sm_def.penalty_policy_id::text) AS model_policy_id,
		       COALESCE((COALESCE(sm_used.config, sm_def.config)->>'max')::float8, 20.0) AS model_max,
		       se_info.raw_score,
		       sa.status,
		       latest_worklog.id::text
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		JOIN organizations o ON o.id = t.org_id
		JOIN task_assignees ta ON ta.task_id = t.id AND ta.withdrawn_at IS NULL
		LEFT JOIN scoring_models sm_def ON sm_def.id = '00000000-0000-0000-0000-000000000201'::uuid
		LEFT JOIN LATERAL (
			SELECT se.model_id, SUM(se.score)::float8 AS raw_score
			FROM score_entries se
			WHERE se.org_id = t.org_id AND se.task_id = t.id AND se.user_id = ta.user_id
			GROUP BY se.model_id
			ORDER BY SUM(se.score) DESC
			LIMIT 1
		) se_info ON true
		LEFT JOIN scoring_models sm_used ON sm_used.id = se_info.model_id
		LEFT JOIN score_adjustments sa ON sa.task_id = t.id AND sa.user_id = ta.user_id AND sa.kind = 'LATE_PENALTY'
		LEFT JOIN LATERAL (
			SELECT wl.id
			FROM work_logs wl
			WHERE wl.org_id = t.org_id AND wl.task_id = t.id AND wl.user_id = ta.user_id
			ORDER BY wl.log_date DESC, wl.created_at DESC, wl.id DESC
			LIMIT 1
		) latest_worklog ON true
		WHERE t.org_id = $1::uuid
		  AND t.archived_at IS NULL
		  AND t.due_date IS NOT NULL
		  AND ($2 = '' OR t.id = $2::uuid)
	`, orgID, taskFilter)
	if err != nil {
		return nil, fmt.Errorf("list evaluation candidates: %w", err)
	}
	defer rows.Close()

	var out []EvaluationCandidate
	for rows.Next() {
		var c EvaluationCandidate
		if err := rows.Scan(
			&c.OrgID, &c.OrgTimezone, &c.TaskID, &c.TaskKey, &c.TaskTitle,
			&c.ProjectID, &c.DepartmentID, &c.TeamID, &c.UserID,
			&c.DueDate, &c.AssigneeStatus, &c.CompletedAt,
			&c.ModelID, &c.ModelPolicyID, &c.ModelMax, &c.RawTaskScore, &c.ExistingStatus, &c.ActivityID,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertProposedAdjustment(
	ctx context.Context,
	orgID, taskID, userID string,
	policyID, modelID *string,
	daysLate int,
	amount float64,
	isProvisional bool,
	exemptionReason *string,
	now time.Time,
) (*ScoreAdjustment, *ScoreAdjustment, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var before *ScoreAdjustment
	existing, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.task_id = $1::uuid AND sa.user_id = $2::uuid AND sa.kind = 'LATE_PENALTY'
		FOR UPDATE
	`, taskID, userID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, false, err
	}
	if err == nil {
		before = existing
		// Never overwrite APPLIED or WAIVED adjustments automatically (Rule 7).
		if existing.Status != StatusProposed {
			return existing, existing, false, nil
		}
		// Skip write & audit if nothing changed
		if existing.DaysLate == daysLate &&
			existing.Amount == amount &&
			existing.IsProvisional == isProvisional &&
			derefStr(existing.ExemptionReason) == derefStr(exemptionReason) &&
			derefStr(existing.PolicyID) == derefStr(policyID) {
			return existing, existing, false, nil
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO score_adjustments (
			org_id, task_id, user_id, policy_id, model_id, kind,
			days_late, amount, status, is_provisional, exemption_reason, created_at, updated_at
		)
		VALUES (
			$1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, 'LATE_PENALTY',
			$6, $7, 'PROPOSED', $8, NULLIF($9, ''), $10, $10
		)
		ON CONFLICT (task_id, user_id, kind) DO UPDATE SET
			policy_id = EXCLUDED.policy_id,
			model_id = EXCLUDED.model_id,
			days_late = EXCLUDED.days_late,
			amount = EXCLUDED.amount,
			is_provisional = EXCLUDED.is_provisional,
			exemption_reason = EXCLUDED.exemption_reason,
			updated_at = EXCLUDED.updated_at
		WHERE score_adjustments.status = 'PROPOSED'
	`, orgID, taskID, userID, derefStr(policyID), derefStr(modelID), daysLate, amount, isProvisional, derefStr(exemptionReason), now)
	if err != nil {
		return nil, nil, false, mapPGError(err)
	}

	after, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.task_id = $1::uuid AND sa.user_id = $2::uuid AND sa.kind = 'LATE_PENALTY'
	`, taskID, userID))
	if err != nil {
		return nil, nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, false, err
	}
	return before, after, true, nil
}

func (s *PostgresStore) ListPenalties(ctx context.Context, orgID, viewerID string, scopeDeptOnly bool, projectID, userID, status string, lp helpers.ListParams) ([]ScoreAdjustment, int, error) {
	scopeClause := ""
	args := []any{orgID, projectID, userID, status}
	if scopeDeptOnly {
		args = append(args, viewerID)
		scopeClause = `
			AND (
				p.owner_id = $5::uuid OR
				EXISTS (
					SELECT 1 FROM project_members pm
					WHERE pm.org_id = $1::uuid AND pm.project_id = p.id AND pm.user_id = $5::uuid
				) OR
				(p.department_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM department_members dm
					WHERE dm.org_id = $1::uuid AND dm.department_id = p.department_id AND dm.user_id = $5::uuid
				))
			)
		`
	}

	var total int
	countSQL := fmt.Sprintf(`
		SELECT count(*)
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		WHERE sa.org_id = $1::uuid
		  AND ($2 = '' OR t.project_id = $2::uuid)
		  AND ($3 = '' OR sa.user_id = $3::uuid)
		  AND ($4 = '' OR sa.status = $4)
		%s
	`, scopeClause)
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count penalties: %w", err)
	}

	sortExpr := "sa.created_at"
	if lp.SortExpr != "" {
		sortExpr = lp.SortExpr
	}
	sortDir := "DESC"
	if lp.SortDir != "" {
		sortDir = lp.SortDir
	}

	limitIdx, offsetIdx := len(args)+1, len(args)+2
	args = append(args, lp.PageSize, lp.Offset)
	listSQL := fmt.Sprintf(`
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.org_id = $1::uuid
		  AND ($2 = '' OR t.project_id = $2::uuid)
		  AND ($3 = '' OR sa.user_id = $3::uuid)
		  AND ($4 = '' OR sa.status = $4)
		%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d
	`, scopeClause, sortExpr, sortDir, limitIdx, offsetIdx)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list penalties: %w", err)
	}
	defer rows.Close()

	var items []ScoreAdjustment
	for rows.Next() {
		a, err := scanAdjustmentTx(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *a)
	}
	if items == nil {
		items = []ScoreAdjustment{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetPenaltyForAccess(ctx context.Context, orgID, adjustmentID string) (*AdjustmentAccessRef, error) {
	var ref AdjustmentAccessRef
	var deptID, ownerID *string
	row := s.pool.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at,
		       p.department_id::text, p.owner_id::text
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.id = $1::uuid AND sa.org_id = $2::uuid
	`, adjustmentID, orgID)

	var a ScoreAdjustment
	err := row.Scan(
		&a.ID, &a.OrgID, &a.TaskID, &a.TaskKey, &a.TaskTitle,
		&a.ProjectID, &a.UserID, &a.UserName, &a.PolicyID, &a.ModelID,
		&a.Kind, &a.DaysLate, &a.Amount, &a.Status, &a.IsProvisional, &a.ExemptionReason,
		&a.AppliedBy, &a.AppliedAt, &a.WaivedBy, &a.WaivedAt, &a.WaiveReason,
		&a.CreatedAt, &a.UpdatedAt,
		&deptID, &ownerID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ref.Adjustment = &a
	ref.DepartmentID = deptID
	ref.OwnerID = ownerID
	return &ref, nil
}

func (s *PostgresStore) ApplyPenalty(ctx context.Context, orgID, actorID, adjustmentID string, now time.Time) (*ScoreAdjustment, *ScoreAdjustment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.id = $1::uuid AND sa.org_id = $2::uuid
		FOR UPDATE OF sa
	`, adjustmentID, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if before.Status != StatusProposed {
		return nil, nil, NewConflictError("INVALID_PENALTY_STATE", fmt.Sprintf("Cannot apply penalty in status %s.", before.Status))
	}
	if before.IsProvisional {
		return nil, nil, NewValidationError("Cannot apply a provisional penalty before the assignee completes the task.")
	}

	if _, err := tx.Exec(ctx, `
		UPDATE score_adjustments
		SET status = 'APPLIED', applied_by = $3::uuid, applied_at = $4, updated_at = $4
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, adjustmentID, orgID, actorID, now); err != nil {
		return nil, nil, mapPGError(err)
	}

	after, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.id = $1::uuid AND sa.org_id = $2::uuid
	`, adjustmentID, orgID))
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return before, after, nil
}

func (s *PostgresStore) WaivePenalty(ctx context.Context, orgID, actorID, adjustmentID, reason string, now time.Time) (*ScoreAdjustment, *ScoreAdjustment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.id = $1::uuid AND sa.org_id = $2::uuid
		FOR UPDATE OF sa
	`, adjustmentID, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if before.Status == StatusWaived {
		return nil, nil, NewConflictError("ALREADY_WAIVED", "Penalty is already waived.")
	}

	if _, err := tx.Exec(ctx, `
		UPDATE score_adjustments
		SET status = 'WAIVED', waived_by = $3::uuid, waived_at = $4, waive_reason = $5, updated_at = $4
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, adjustmentID, orgID, actorID, now, reason); err != nil {
		return nil, nil, mapPGError(err)
	}

	after, err := scanAdjustmentTx(tx.QueryRow(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.id = $1::uuid AND sa.org_id = $2::uuid
	`, adjustmentID, orgID))
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return before, after, nil
}

func (s *PostgresStore) GetUserVisibilityLevel(ctx context.Context, orgID, userID string) (string, error) {
	var level string
	err := s.pool.QueryRow(ctx, `
		SELECT evp.level
		FROM evaluation_visibility_policies evp
		WHERE evp.org_id = $1::uuid
		  AND (
		    (evp.scope_type = 'PROGRAM' AND EXISTS (
		      SELECT 1 FROM program_members pm WHERE pm.org_id = $1::uuid AND pm.program_id = evp.scope_id AND pm.user_id = $2::uuid
		    )) OR
		    (evp.scope_type = 'TEAM' AND EXISTS (
		      SELECT 1 FROM team_members tm WHERE tm.org_id = $1::uuid AND tm.team_id = evp.scope_id AND tm.user_id = $2::uuid
		    )) OR
		    (evp.scope_type = 'ORGANIZATION')
		  )
		ORDER BY
		  CASE evp.scope_type
		    WHEN 'PROGRAM' THEN 1
		    WHEN 'TEAM' THEN 2
		    ELSE 3
		  END ASC,
		  evp.updated_at DESC
		LIMIT 1
	`, orgID, userID).Scan(&level)
	if errors.Is(err, pgx.ErrNoRows) {
		return VisibilityHidden, nil
	}
	if err != nil {
		return VisibilityHidden, err
	}
	return level, nil
}

func (s *PostgresStore) ListMyPenalties(ctx context.Context, orgID, userID string, lp helpers.ListParams) ([]ScoreAdjustment, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM score_adjustments WHERE org_id = $1::uuid AND user_id = $2::uuid
	`, orgID, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT sa.id::text, sa.org_id::text, sa.task_id::text, p.key || '-' || t.seq::text, t.title,
		       t.project_id::text, sa.user_id::text, u.full_name, sa.policy_id::text, sa.model_id::text,
		       sa.kind, sa.days_late, sa.amount::float8, sa.status, sa.is_provisional, sa.exemption_reason,
		       sa.applied_by::text, sa.applied_at, sa.waived_by::text, sa.waived_at, sa.waive_reason,
		       sa.created_at, sa.updated_at
		FROM score_adjustments sa
		JOIN tasks t ON t.id = sa.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = sa.user_id
		WHERE sa.org_id = $1::uuid AND sa.user_id = $2::uuid
		ORDER BY sa.created_at DESC
		LIMIT $3 OFFSET $4
	`, orgID, userID, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []ScoreAdjustment
	for rows.Next() {
		a, err := scanAdjustmentTx(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *a)
	}
	if items == nil {
		items = []ScoreAdjustment{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) CreateDueSoonReminderIfNotSent(ctx context.Context, orgID, userID, taskID, title, body string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO notifications (org_id, user_id, kind, title, body, entity_type, entity_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'task', $6)
		ON CONFLICT (org_id, user_id, kind, entity_id) WHERE kind = 'TASK_DUE_SOON_REMINDER' DO NOTHING
	`, orgID, userID, NotificationDueSoonKind, title, body, taskID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *PostgresStore) ListEvaluatorIDsForProject(ctx context.Context, orgID, projectID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT u.id::text
		FROM users u
		JOIN user_roles ur ON ur.user_id = u.id AND ur.org_id = $1::uuid
		JOIN roles r ON r.id = ur.role_id
		LEFT JOIN projects p ON p.id = $2::uuid AND p.org_id = $1::uuid
		WHERE u.org_id = $1::uuid
		  AND u.status = 'ACTIVE'
		  AND (
		    r.name IN ('OWNER', 'ADMIN') OR
		    (r.name = 'MANAGER' AND (
		      p.owner_id = u.id OR
		      (p.department_id IS NOT NULL AND EXISTS (
		        SELECT 1 FROM department_members dm
		        WHERE dm.org_id = $1::uuid AND dm.department_id = p.department_id AND dm.user_id = u.id
		      ))
		    ))
		  )
	`, orgID, projectID)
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

func (s *PostgresStore) CreateEvaluatorNotice(ctx context.Context, orgID, evaluatorID, title, body, entityType, entityID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO notifications (org_id, user_id, kind, title, body, entity_type, entity_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)
	`, orgID, evaluatorID, NotificationProposedKind, title, body, entityType, entityID)
	return err
}

func (s *PostgresStore) ValidatePolicyTarget(ctx context.Context, orgID, appliesType, targetID string) (bool, string, error) {
	var ok bool
	var query string
	var msg string
	switch appliesType {
	case AppliesToUser:
		query = `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid AND org_id = $2::uuid AND status = 'ACTIVE')`
		msg = "Target user does not exist or is not ACTIVE."
	case AppliesToDepartment:
		query = `SELECT EXISTS(SELECT 1 FROM departments WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL)`
		msg = "Target department does not exist or is archived."
	case AppliesToTeam:
		query = `SELECT EXISTS(SELECT 1 FROM teams WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL)`
		msg = "Target team does not exist or is archived."
	case AppliesToProject:
		query = `SELECT EXISTS(SELECT 1 FROM projects WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL)`
		msg = "Target project does not exist or is archived."
	case AppliesToTask:
		query = `SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL)`
		msg = "Target task does not exist or is archived."
	case AppliesToActivity:
		query = `SELECT EXISTS(SELECT 1 FROM work_logs WHERE id = $1::uuid AND org_id = $2::uuid)`
		msg = "Target activity does not exist."
	default:
		return false, "Invalid policy target scope.", nil
	}
	err := s.pool.QueryRow(ctx, query, targetID, orgID).Scan(&ok)
	if err != nil {
		return false, "", err
	}
	if !ok {
		return false, msg, nil
	}
	return true, "", nil
}

func (s *PostgresStore) ValidatePolicyContext(
	ctx context.Context,
	orgID, appliesType, appliesID, userID, projectID, taskID string,
) (string, string, map[string]string, error) {
	fields := make(map[string]string)
	invalidContext := func() (string, string, map[string]string, error) {
		return "", "", fields, nil
	}

	switch appliesType {
	case AppliesToOrg, AppliesToDepartment, AppliesToTeam:
		if projectID != "" {
			fields["projectId"] = "projectId is only valid for USER, PROJECT, TASK, or ACTIVITY scope."
		}
		if taskID != "" {
			fields["taskId"] = "taskId is only valid for USER, TASK, or ACTIVITY scope."
		}
		return invalidContext()
	case AppliesToUser:
		if taskID != "" {
			var derivedProject string
			err := s.pool.QueryRow(ctx, `
				SELECT t.project_id::text
				FROM tasks t
				JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $3::uuid AND ta.withdrawn_at IS NULL
				WHERE t.id = $1::uuid AND t.org_id = $2::uuid AND t.archived_at IS NULL
			`, taskID, orgID, userID).Scan(&derivedProject)
			if errors.Is(err, pgx.ErrNoRows) {
				fields["taskId"] = "user must be an active assignee on the task in this organization."
				return invalidContext()
			}
			if err != nil {
				return "", "", nil, fmt.Errorf("validate user task policy scope: %w", err)
			}
			if projectID != "" && projectID != derivedProject {
				fields["projectId"] = "projectId must match the selected task's project."
				return invalidContext()
			}
			return derivedProject, taskID, fields, nil
		}
		if projectID != "" {
			var assigned bool
			err := s.pool.QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1
					FROM projects p
					WHERE p.id = $1::uuid AND p.org_id = $2::uuid AND p.archived_at IS NULL
					  AND (
					    p.owner_id = $3::uuid OR
					    EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = p.id AND pm.user_id = $3::uuid) OR
					    EXISTS (
					      SELECT 1 FROM tasks t
					      JOIN task_assignees ta ON ta.task_id = t.id
					      WHERE t.project_id = p.id AND ta.user_id = $3::uuid AND ta.withdrawn_at IS NULL
					    )
					  )
				)
			`, projectID, orgID, userID).Scan(&assigned)
			if err != nil {
				return "", "", nil, fmt.Errorf("validate user project policy scope: %w", err)
			}
			if !assigned {
				fields["projectId"] = "user must own, belong to, or be assigned to a task in the project."
			}
			return projectID, "", fields, nil
		}
		return "", "", fields, nil
	case AppliesToProject:
		if taskID != "" {
			fields["taskId"] = "taskId is not valid for PROJECT scope."
			return invalidContext()
		}
		if projectID != "" && projectID != appliesID {
			fields["projectId"] = "projectId must match appliesToId for PROJECT scope."
			return invalidContext()
		}
		return appliesID, "", fields, nil
	case AppliesToTask:
		var derivedProject string
		err := s.pool.QueryRow(ctx, `
			SELECT project_id::text FROM tasks
			WHERE id = $1::uuid AND org_id = $2::uuid AND archived_at IS NULL
		`, appliesID, orgID).Scan(&derivedProject)
		if errors.Is(err, pgx.ErrNoRows) {
			fields["appliesToId"] = "task does not exist in this organization."
			return invalidContext()
		}
		if err != nil {
			return "", "", nil, fmt.Errorf("resolve task policy scope: %w", err)
		}
		if taskID != "" && taskID != appliesID {
			fields["taskId"] = "taskId must match appliesToId for TASK scope."
		}
		if projectID != "" && projectID != derivedProject {
			fields["projectId"] = "projectId must match the selected task's project."
		}
		return derivedProject, appliesID, fields, nil
	case AppliesToActivity:
		var derivedProject, derivedTask string
		err := s.pool.QueryRow(ctx, `
			SELECT t.project_id::text, wl.task_id::text
			FROM work_logs wl
			JOIN tasks t ON t.id = wl.task_id AND t.org_id = wl.org_id
			WHERE wl.id = $1::uuid AND wl.org_id = $2::uuid AND t.archived_at IS NULL
		`, appliesID, orgID).Scan(&derivedProject, &derivedTask)
		if errors.Is(err, pgx.ErrNoRows) {
			fields["appliesToId"] = "activity does not exist in this organization."
			return invalidContext()
		}
		if err != nil {
			return "", "", nil, fmt.Errorf("resolve activity policy scope: %w", err)
		}
		if projectID != "" && projectID != derivedProject {
			fields["projectId"] = "projectId must match the activity's project."
		}
		if taskID != "" && taskID != derivedTask {
			fields["taskId"] = "taskId must match the activity's task."
		}
		return derivedProject, derivedTask, fields, nil
	default:
		fields["appliesToType"] = "unsupported policy scope."
		return invalidContext()
	}
}

func (s *PostgresStore) CanDepartmentHeadManageTarget(ctx context.Context, orgID, actorID, appliesType, targetID string) (bool, error) {
	var ok bool
	var err error
	switch appliesType {
	case AppliesToDepartment:
		err = s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM departments
				WHERE id = $1::uuid AND org_id = $2::uuid AND head_id = $3::uuid AND archived_at IS NULL
			)
		`, targetID, orgID, actorID).Scan(&ok)
	case AppliesToTeam:
		err = s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM teams t
				JOIN departments d ON d.id = t.department_id AND d.org_id = t.org_id
				WHERE t.id = $1::uuid AND t.org_id = $2::uuid AND d.head_id = $3::uuid
				  AND t.archived_at IS NULL AND d.archived_at IS NULL
			)
		`, targetID, orgID, actorID).Scan(&ok)
	case AppliesToUser:
		err = s.pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM departments d
				WHERE d.org_id = $2::uuid AND d.head_id = $3::uuid AND (
					EXISTS (SELECT 1 FROM department_members dm WHERE dm.department_id = d.id AND dm.user_id = $1::uuid) OR
					EXISTS (SELECT 1 FROM team_members tm JOIN teams t ON t.id = tm.team_id WHERE t.department_id = d.id AND tm.user_id = $1::uuid)
				)
			)
		`, targetID, orgID, actorID).Scan(&ok)
	default:
		return false, nil
	}
	return ok, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPolicy(r rowScanner) (*PenaltyPolicy, error) {
	var p PenaltyPolicy
	err := r.Scan(
		&p.ID, &p.OrgID, &p.Name, &p.Mode, &p.Amount, &p.GraceHours, &p.MaxPenalty,
		&p.AppliesToType, &p.AppliesToID, &p.TargetUserID, &p.TargetName,
		&p.ProjectID, &p.ProjectName, &p.TaskID, &p.TaskTitle,
		&p.Active, &p.IsDefault, &p.Version, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func scanAdjustmentTx(r rowScanner) (*ScoreAdjustment, error) {
	var a ScoreAdjustment
	err := r.Scan(
		&a.ID, &a.OrgID, &a.TaskID, &a.TaskKey, &a.TaskTitle,
		&a.ProjectID, &a.UserID, &a.UserName, &a.PolicyID, &a.ModelID,
		&a.Kind, &a.DaysLate, &a.Amount, &a.Status, &a.IsProvisional, &a.ExemptionReason,
		&a.AppliedBy, &a.AppliedAt, &a.WaivedBy, &a.WaivedAt, &a.WaiveReason,
		&a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
