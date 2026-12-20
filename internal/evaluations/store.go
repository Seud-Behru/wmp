package evaluations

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
)

type PostgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

func mapPGError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return ErrNotFound
		case "23514", "22P02":
			return NewValidationError("One or more evaluation fields are invalid.")
		}
	}
	return err
}

func (s *PostgresStore) ListScores(ctx context.Context, orgID, actorID, scope, modelID, projectID, scoreDate, userID string) ([]Score, error) {
	args := []any{orgID, actorID, strings.ToUpper(scope)}
	filters := ""
	add := func(value any, sql string) {
		args = append(args, value)
		filters += fmt.Sprintf(sql, len(args))
	}
	if modelID != "" {
		add(modelID, " AND se.model_id = $%d::uuid")
	}
	if projectID != "" {
		add(projectID, " AND t.project_id = $%d::uuid")
	}
	if scoreDate != "" {
		add(scoreDate, " AND se.score_date = $%d::date")
	}
	if userID != "" {
		add(userID, " AND se.user_id = $%d::uuid")
	}
	rows, err := s.pool.Query(ctx, `
		SELECT se.id::text, se.model_id::text, se.task_id::text, se.user_id::text,
		       to_char(se.score_date, 'YYYY-MM-DD'), se.score::float8, se.remark, se.is_estimated,
		       se.created_at, se.updated_at
		FROM score_entries se
		JOIN tasks t ON t.id = se.task_id AND t.org_id = se.org_id
		JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id
		WHERE se.org_id = $1::uuid`+filters+`
		  AND `+evaluationScopeFilter("$2::uuid", "$3", "p")+`
		ORDER BY se.score_date DESC, se.created_at DESC
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("list evaluation scores: %w", err)
	}
	defer rows.Close()
	items := []Score{}
	for rows.Next() {
		var item Score
		if err := rows.Scan(&item.ID, &item.ModelID, &item.TaskID, &item.UserID, &item.ScoreDate, &item.Score, &item.Remark, &item.IsEstimated, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

const modelEffectiveSelect = `
	SELECT sm.id::text, COALESCE(o.model_name, sm.name), COALESCE(o.description, sm.config->>'description', ''),
	       COALESCE(o.min_score, (sm.config->>'min')::numeric, 0)::float8,
	       COALESCE(o.max_score, (sm.config->>'max')::numeric, 0)::float8,
	       COALESCE(o.cap_per_day, (sm.config->>'cap_per_day')::numeric, (sm.config->>'max')::numeric, 0)::float8,
	       COALESCE(o.max_per_period, (sm.config->>'max_period')::numeric,
	           CASE WHEN sm.config->>'period' = 'week'
	                THEN 5 * COALESCE((sm.config->>'max')::numeric, 0)
	                ELSE COALESCE((sm.config->>'max')::numeric, 0) END)::float8,
	       COALESCE(o.cap_policy, 'CAP'), COALESCE(sm.config->>'period', 'month')
	FROM scoring_models sm
	LEFT JOIN evaluation_model_overrides o ON o.org_id = $1::uuid AND o.model_id = sm.id
	WHERE sm.id = $2::uuid AND (sm.org_id IS NULL OR sm.org_id = $1::uuid)
`

func scanModel(row pgx.Row) (*ScoringModel, error) {
	m := &ScoringModel{}
	err := row.Scan(&m.ID, &m.Name, &m.Description, &m.Min, &m.Max, &m.CapPerDay, &m.MaxPerPeriod, &m.CapPolicy, &m.Period)
	return m, err
}

func (s *PostgresStore) model(ctx context.Context, orgID, modelID string) (*ScoringModel, error) {
	model, err := scanModel(s.pool.QueryRow(ctx, modelEffectiveSelect, orgID, modelID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get scoring model: %w", err)
	}
	return model, nil
}

func (s *PostgresStore) UpsertScore(ctx context.Context, orgID, actorID, scope, userID string, in CreateScoreInput, scorerID string, now time.Time) (*Score, *Score, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	lockKey := orgID + ":" + in.ModelID + ":" + userID + ":" + in.ScoreDate
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, orgID+":evaluation-period"); err != nil {
		return nil, nil, err
	}
	var periodStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM evaluation_period_states WHERE org_id = $1::uuid`, orgID).Scan(&periodStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		periodStatus = "OPEN"
	} else if err != nil {
		return nil, nil, err
	}
	if periodStatus != "OPEN" {
		return nil, nil, NewConflictError("PERIOD_CLOSED", "Scores can only be changed while the evaluation period is OPEN.")
	}
	var model ScoringModel
	err = tx.QueryRow(ctx, `
		SELECT sm.id::text, COALESCE(o.model_name, sm.name), COALESCE(o.description, sm.config->>'description', ''),
		       COALESCE(o.min_score, (sm.config->>'min')::numeric, 0)::float8,
		       COALESCE(o.max_score, (sm.config->>'max')::numeric, 0)::float8,
		       COALESCE(o.cap_per_day, (sm.config->>'cap_per_day')::numeric, (sm.config->>'max')::numeric, 0)::float8,
		       COALESCE(o.max_per_period, (sm.config->>'max_period')::numeric,
		         CASE WHEN sm.config->>'period' = 'week' THEN 5 * COALESCE((sm.config->>'max')::numeric, 0)
		              ELSE COALESCE((sm.config->>'max')::numeric, 0) END)::float8,
		       COALESCE(o.cap_policy, 'CAP'), COALESCE(sm.config->>'period', 'month')
		FROM scoring_models sm
		LEFT JOIN evaluation_model_overrides o ON o.org_id = $1::uuid AND o.model_id = sm.id
		WHERE sm.id = $2::uuid AND (sm.org_id IS NULL OR sm.org_id = $1::uuid)
	`, orgID, in.ModelID).Scan(&model.ID, &model.Name, &model.Description, &model.Min, &model.Max,
		&model.CapPerDay, &model.MaxPerPeriod, &model.CapPolicy, &model.Period)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("load score model: %w", err)
	}
	var taskAllowed bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1
		  FROM tasks t
		  JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id
		  JOIN task_assignees ta ON ta.task_id = t.id AND ta.org_id = t.org_id
		  JOIN users u ON u.id = ta.user_id AND u.org_id = ta.org_id
		  WHERE t.id = $2::uuid AND ta.user_id = $3::uuid
		    AND t.org_id = $1::uuid AND u.org_id = $1::uuid
		    AND ta.withdrawn_at IS NULL AND t.archived_at IS NULL
		    AND `+evaluationScopeFilter("$4::uuid", "$5", "p")+`
		)
	`, orgID, in.TaskID, userID, actorID, strings.ToUpper(scope)).Scan(&taskAllowed)
	if err != nil {
		return nil, nil, err
	}
	if !taskAllowed {
		return nil, nil, ErrNotFound
	}
	var before *Score
	var existing Score
	err = tx.QueryRow(ctx, `
		SELECT id::text, model_id::text, task_id::text, user_id::text, to_char(score_date, 'YYYY-MM-DD'),
		       score::float8, remark, created_at, updated_at
		FROM score_entries
		WHERE org_id = $1::uuid AND model_id = $2::uuid AND task_id = $3::uuid
		  AND user_id = $4::uuid AND score_date = $5::date
		FOR UPDATE
	`, orgID, in.ModelID, in.TaskID, userID, in.ScoreDate).Scan(
		&existing.ID, &existing.ModelID, &existing.TaskID, &existing.UserID, &existing.ScoreDate,
		&existing.Score, &existing.Remark, &existing.CreatedAt, &existing.UpdatedAt)
	if err == nil {
		before = &existing
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, err
	}
	if in.Score < model.Min || in.Score > model.Max {
		return nil, nil, NewValidationError("score must be within the scoring model min and max.")
	}
	var usedDay, usedPeriod float64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(score), 0)::float8
		FROM score_entries
		WHERE org_id = $1::uuid AND model_id = $2::uuid AND user_id = $3::uuid AND score_date = $4::date
		  AND NOT (task_id = $5::uuid)
	`, orgID, in.ModelID, userID, in.ScoreDate, in.TaskID).Scan(&usedDay); err != nil {
		return nil, nil, err
	}
	period := strings.ToLower(model.Period)
	periodWhere := "score_date >= date_trunc('month', $4::date)::date AND score_date < (date_trunc('month', $4::date) + interval '1 month')::date"
	if period == "week" {
		periodWhere = "score_date >= date_trunc('week', $4::date)::date AND score_date < (date_trunc('week', $4::date) + interval '1 week')::date"
	} else if period == "task" {
		periodWhere = "task_id = $5::uuid"
	}
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(score), 0)::float8
		FROM score_entries
		WHERE org_id = $1::uuid AND model_id = $2::uuid AND user_id = $3::uuid AND `+periodWhere+`
		  AND NOT (task_id = $5::uuid AND score_date = $4::date)
	`, orgID, in.ModelID, userID, in.ScoreDate, in.TaskID).Scan(&usedPeriod); err != nil {
		return nil, nil, err
	}
	savedScore := in.Score
	savedScore, err = applyCaps(model, savedScore, usedDay, usedPeriod)
	if err != nil {
		return nil, nil, err
	}
	var after Score
	err = tx.QueryRow(ctx, `
		INSERT INTO score_entries (org_id, model_id, task_id, user_id, score_date, score, remark, scored_by, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::date, $6, $7, $8::uuid, $9, $9)
		ON CONFLICT (model_id, task_id, user_id, score_date) DO UPDATE
		  SET score = EXCLUDED.score, remark = EXCLUDED.remark, scored_by = EXCLUDED.scored_by,
		      is_estimated = false, updated_at = EXCLUDED.updated_at, version = score_entries.version + 1
		RETURNING id::text, model_id::text, task_id::text, user_id::text, to_char(score_date, 'YYYY-MM-DD'),
		          score::float8, remark, created_at, updated_at
	`, orgID, in.ModelID, in.TaskID, userID, in.ScoreDate, savedScore, in.Remark, scorerID, now).Scan(
		&after.ID, &after.ModelID, &after.TaskID, &after.UserID, &after.ScoreDate,
		&after.Score, &after.Remark, &after.CreatedAt, &after.UpdatedAt)
	if err != nil {
		return nil, nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return before, &after, nil
}

func (s *PostgresStore) GetPeriod(ctx context.Context, orgID string, now time.Time) (*PeriodState, error) {
	var state PeriodState
	err := s.pool.QueryRow(ctx, `
		SELECT status, reopen_reason, updated_at FROM evaluation_period_states WHERE org_id = $1::uuid
	`, orgID).Scan(&state.Status, &state.ReopenReason, &state.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return &PeriodState{Status: "OPEN", UpdatedAt: now}, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}

func (s *PostgresStore) UpdatePeriod(ctx context.Context, orgID, actorID string, in UpdatePeriodInput, now time.Time) (*PeriodState, *PeriodState, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, orgID+":evaluation-period"); err != nil {
		return nil, nil, err
	}
	var before PeriodState
	err = tx.QueryRow(ctx, `SELECT status, reopen_reason, updated_at FROM evaluation_period_states WHERE org_id = $1::uuid FOR UPDATE`, orgID).
		Scan(&before.Status, &before.ReopenReason, &before.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		before = PeriodState{Status: "OPEN", UpdatedAt: now}
	} else if err != nil {
		return nil, nil, err
	}
	if before.Status == in.Status {
		return &before, &before, nil
	}
	valid := (before.Status == "OPEN" && in.Status == "IN_REVIEW") ||
		(before.Status == "IN_REVIEW" && in.Status == "FINALIZED") ||
		(before.Status == "FINALIZED" && in.Status == "OPEN")
	if !valid {
		return nil, nil, NewConflictError("INVALID_PERIOD_TRANSITION", "Evaluation period status transition is not allowed.")
	}
	if before.Status == "FINALIZED" && (in.ReopenReason == nil || strings.TrimSpace(*in.ReopenReason) == "") {
		return nil, nil, NewValidationError("reopenReason is required when reopening a finalized period.")
	}
	var after PeriodState
	err = tx.QueryRow(ctx, `
		INSERT INTO evaluation_period_states (org_id, status, reopen_reason, updated_by, updated_at)
		VALUES ($1::uuid, $2, CASE WHEN $2 = 'OPEN' THEN $3 ELSE NULL END, $4::uuid, $5)
		ON CONFLICT (org_id) DO UPDATE
		  SET status = EXCLUDED.status, reopen_reason = EXCLUDED.reopen_reason,
		      updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
		RETURNING status, reopen_reason, updated_at
	`, orgID, in.Status, in.ReopenReason, actorID, now).Scan(&after.Status, &after.ReopenReason, &after.UpdatedAt)
	if err != nil {
		return nil, nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return &before, &after, nil
}

func (s *PostgresStore) ListModels(ctx context.Context, orgID string) ([]ScoringModel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sm.id::text, COALESCE(o.model_name, sm.name), COALESCE(o.description, sm.config->>'description', ''),
		       COALESCE(o.min_score, (sm.config->>'min')::numeric, 0)::float8,
		       COALESCE(o.max_score, (sm.config->>'max')::numeric, 0)::float8,
		       COALESCE(o.cap_per_day, (sm.config->>'cap_per_day')::numeric, (sm.config->>'max')::numeric, 0)::float8,
		       COALESCE(o.max_per_period, (sm.config->>'max_period')::numeric,
		         CASE WHEN sm.config->>'period' = 'week' THEN 5 * COALESCE((sm.config->>'max')::numeric, 0)
		              ELSE COALESCE((sm.config->>'max')::numeric, 0) END)::float8,
		       COALESCE(o.cap_policy, 'CAP')
		FROM scoring_models sm
		LEFT JOIN evaluation_model_overrides o ON o.org_id = $1::uuid AND o.model_id = sm.id
		WHERE sm.org_id IS NULL OR sm.org_id = $1::uuid
		ORDER BY sm.name, sm.id
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ScoringModel{}
	for rows.Next() {
		var item ScoringModel
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.Min, &item.Max,
			&item.CapPerDay, &item.MaxPerPeriod, &item.CapPolicy); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *PostgresStore) UpdateModel(ctx context.Context, orgID, modelID string, in UpdateModelInput) (*ScoringModel, *ScoringModel, error) {
	current, err := s.model(ctx, orgID, modelID)
	if err != nil {
		return nil, nil, err
	}
	before := *current
	if in.Name != nil {
		current.Name = *in.Name
	}
	if in.Description != nil {
		current.Description = *in.Description
	}
	if in.Min != nil {
		current.Min = *in.Min
	}
	if in.Max != nil {
		current.Max = *in.Max
	}
	if in.CapPerDay != nil {
		current.CapPerDay = *in.CapPerDay
	}
	if in.MaxPerPeriod != nil {
		current.MaxPerPeriod = *in.MaxPerPeriod
	}
	if in.CapPolicy != nil {
		current.CapPolicy = *in.CapPolicy
	}
	if current.Min < 0 || current.Min > current.Max || current.CapPerDay < current.Min || current.CapPerDay > current.Max ||
		current.MaxPerPeriod < current.Min || current.CapPolicy != "CAP" && current.CapPolicy != "REJECT" {
		return nil, nil, NewValidationError("model limits must satisfy 0 <= min <= capPerDay <= max and maxPerPeriod >= min.")
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO evaluation_model_overrides
		  (org_id, model_id, model_name, description, min_score, max_score, cap_per_day, max_per_period, cap_policy, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (org_id, model_id) DO UPDATE
		  SET model_name = EXCLUDED.model_name, description = EXCLUDED.description,
		      min_score = EXCLUDED.min_score, max_score = EXCLUDED.max_score,
		      cap_per_day = EXCLUDED.cap_per_day, max_per_period = EXCLUDED.max_per_period,
		      cap_policy = EXCLUDED.cap_policy, updated_at = EXCLUDED.updated_at
	`, orgID, modelID, current.Name, current.Description, current.Min, current.Max, current.CapPerDay, current.MaxPerPeriod, current.CapPolicy)
	if err != nil {
		return nil, nil, mapPGError(err)
	}
	return &before, current, nil
}

func (s *PostgresStore) ListReportScores(ctx context.Context, orgID, actorID, scope, date, period string) ([]ReportScore, error) {
	filter := ""
	args := []any{orgID, actorID, strings.ToUpper(scope)}
	anchor := date
	if anchor == "" && period != "" && period != "all" {
		anchor = time.Now().UTC().Format("2006-01-02")
	}
	if anchor != "" {
		switch period {
		case "week":
			args = append(args, anchor)
			filter = fmt.Sprintf(" AND se.score_date >= date_trunc('week', $%d::date)::date AND se.score_date < (date_trunc('week', $%d::date) + interval '1 week')::date", len(args), len(args))
		case "month":
			args = append(args, anchor)
			filter = fmt.Sprintf(" AND se.score_date >= date_trunc('month', $%d::date)::date AND se.score_date < (date_trunc('month', $%d::date) + interval '1 month')::date", len(args), len(args))
		case "all":
		default:
			args = append(args, anchor)
			filter = fmt.Sprintf(" AND se.score_date = $%d::date", len(args))
		}
	}
	rows, err := s.pool.Query(ctx, `
		SELECT se.user_id::text, u.full_name, to_char(se.score_date, 'YYYY-MM-DD'), se.score::float8,
		       se.is_estimated, se.model_id::text,
		       COALESCE(sm.config->>'category', COALESCE(o.model_name, sm.name)),
		       COALESCE(o.min_score, (sm.config->>'min')::numeric, 0)::float8,
		       COALESCE(o.max_score, (sm.config->>'max')::numeric, 0)::float8,
		       COALESCE(o.cap_per_day, (sm.config->>'cap_per_day')::numeric, (sm.config->>'max')::numeric, 0)::float8
		FROM score_entries se
		JOIN users u ON u.id = se.user_id AND u.org_id = se.org_id
		JOIN tasks t ON t.id = se.task_id AND t.org_id = se.org_id
		JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id
		JOIN scoring_models sm ON sm.id = se.model_id AND (sm.org_id IS NULL OR sm.org_id = se.org_id)
		LEFT JOIN evaluation_model_overrides o ON o.org_id = se.org_id AND o.model_id = sm.id
		WHERE se.org_id = $1::uuid`+filter+`
		  AND `+evaluationScopeFilter("$2::uuid", "$3", "p")+`
		ORDER BY se.score_date, u.full_name, sm.name
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ReportScore{}
	for rows.Next() {
		var row ReportScore
		if err := rows.Scan(&row.UserID, &row.FullName, &row.ScoreDate, &row.Score, &row.IsEstimated,
			&row.ModelID, &row.Category, &row.Min, &row.Max, &row.CapPerDay); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func evaluationScopeFilter(actorExpr, scopeExpr, projectAlias string) string {
	return fmt.Sprintf(`(
		UPPER(%[2]s) = 'ORGANIZATION'
		OR (
		  UPPER(%[2]s) = 'DEPARTMENT' AND (
		    EXISTS (SELECT 1 FROM departments d WHERE d.id = %[3]s.department_id AND d.org_id = %[3]s.org_id AND d.head_id = %[1]s)
		    OR EXISTS (SELECT 1 FROM department_members dm WHERE dm.org_id = %[3]s.org_id AND dm.department_id = %[3]s.department_id AND dm.user_id = %[1]s)
		    OR EXISTS (SELECT 1 FROM user_roles ur WHERE ur.org_id = %[3]s.org_id AND ur.user_id = %[1]s AND ur.scope_type = 'DEPARTMENT' AND ur.scope_id = %[3]s.department_id)
		  )
		)
		OR (
		  UPPER(%[2]s) = 'TEAM' AND (
		    EXISTS (SELECT 1 FROM teams tm WHERE tm.id = %[3]s.team_id AND tm.org_id = %[3]s.org_id AND tm.lead_id = %[1]s)
		    OR EXISTS (SELECT 1 FROM team_members tm WHERE tm.org_id = %[3]s.org_id AND tm.team_id = %[3]s.team_id AND tm.user_id = %[1]s)
		    OR EXISTS (SELECT 1 FROM user_roles ur WHERE ur.org_id = %[3]s.org_id AND ur.user_id = %[1]s AND ur.scope_type = 'TEAM' AND ur.scope_id = %[3]s.team_id)
		  )
		)
	)`, actorExpr, scopeExpr, projectAlias)
}

func applyCaps(model ScoringModel, requested, usedDay, usedPeriod float64) (float64, error) {
	remainingDay := model.CapPerDay - usedDay
	remainingPeriod := model.MaxPerPeriod - usedPeriod
	if model.CapPolicy == "REJECT" {
		if requested > remainingDay || requested > remainingPeriod {
			return 0, NewValidationError("score would exceed the model's daily or period limit.")
		}
		return requested, nil
	}
	capped := math.Min(requested, math.Min(remainingDay, remainingPeriod))
	if capped < model.Min {
		return 0, NewValidationError("remaining scoring capacity is below the model minimum.")
	}
	return capped, nil
}
