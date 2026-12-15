package worklogs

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

// Store isolates PostgreSQL queries and transactions for work_logs, time_entries, and work_periods.
type Store interface {
	GetOrgLogSettings(ctx context.Context, orgID string) (*OrgLogSettings, error)
	IsActiveAssignee(ctx context.Context, orgID, taskID, userID string) (bool, error)
	IsDateFinalized(ctx context.Context, orgID, dateStr string) (bool, error)

	ListWorkLogs(ctx context.Context, orgID, viewerID, scopeLevel, taskID, userID, fromDate, toDate string, lp helpers.ListParams) ([]WorkLog, int, error)
	GetWorkLog(ctx context.Context, orgID, id string) (*WorkLog, error)
	IsInternOnly(ctx context.Context, orgID, userID string) (bool, error)
	CreateWorkLog(ctx context.Context, orgID, userID string, in CreateWorkLogInput, approvalStatus string, now time.Time) (*WorkLog, error)
	UpdateWorkLog(ctx context.Context, orgID, id string, in UpdateWorkLogInput, isIntern bool, now time.Time) (*WorkLog, error)
	DeleteWorkLog(ctx context.Context, orgID, id string, expectedVersion int, isIntern bool) error
	GetReviewerScope(ctx context.Context, orgID, reviewerID string) (canAll bool, deptIDs []string, teamIDs []string, err error)
	CanReviewUser(ctx context.Context, orgID, reviewerID, targetUserID string) (bool, error)
	ListReviewQueue(ctx context.Context, orgID, reviewerID, status, teamID, deptID, userID, fromDate, toDate string, lp helpers.ListParams) ([]WorkLog, int, error)
	ReviewWorkLog(ctx context.Context, orgID, reviewerID, id, approvalStatus, note string, expectedVersion int, now time.Time) (*WorkLog, error)
	AlertTeamLeadOnBlocked(ctx context.Context, orgID, taskID, userID string) error

	GetMissingLogInputs(ctx context.Context, orgID, userID, fromDate, toDate string) ([]MissingTaskRef, map[string]bool, error)

	ListTimeEntries(ctx context.Context, orgID, viewerID, scopeLevel, taskID, userID string, lp helpers.ListParams) ([]TimeEntry, int, error)
	GetTimeEntry(ctx context.Context, orgID, id string) (*TimeEntry, error)
	CreateTimeEntry(ctx context.Context, orgID, userID string, in CreateTimeEntryInput, now time.Time) (*TimeEntry, error)
	UpdateTimeEntry(ctx context.Context, orgID, id string, in UpdateTimeEntryInput, now time.Time) (*TimeEntry, error)

	ListWorkPeriods(ctx context.Context, orgID string, lp helpers.ListParams) ([]WorkPeriod, int, error)
	GetWorkPeriod(ctx context.Context, orgID, id string) (*WorkPeriod, error)
	CreateWorkPeriod(ctx context.Context, orgID string, in CreateWorkPeriodInput, now time.Time) (*WorkPeriod, error)
	UpdateWorkPeriod(ctx context.Context, orgID, actorID, id string, in UpdateWorkPeriodInput, now time.Time) (*WorkPeriod, error)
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
			if pgErr.ConstraintName == "work_logs_task_id_user_id_fkey" || pgErr.ConstraintName == "time_entries_task_id_user_id_fkey" {
				return ErrNotAssigned
			}
			return ErrNotFound
		case "23505":
			if pgErr.ConstraintName == "time_entries_user_running_uq" {
				return ErrRunningTimerExists
			}
			return ErrDuplicateLog
		case "23514":
			return NewValidationError("Constraint check failed.")
		}
	}
	return err
}

func (s *PostgresStore) GetOrgLogSettings(ctx context.Context, orgID string) (*OrgLogSettings, error) {
	out := &OrgLogSettings{
		Timezone:       "Africa/Addis_Ababa",
		WorkDays:       []int{1, 2, 3, 4, 5},
		Holidays:       map[string]bool{},
		EditWindowDays: 7,
		BackfillDays:   7,
	}
	var workDays []int32
	var holidayDates []time.Time
	var editWin, backfill *int
	err := s.pool.QueryRow(ctx, `
		SELECT o.timezone, os.work_days, os.holidays, os.log_edit_window_days, os.log_backfill_days
		FROM organizations o
		LEFT JOIN org_settings os ON os.org_id = o.id
		WHERE o.id = $1::uuid
	`, orgID).Scan(&out.Timezone, &workDays, &holidayDates, &editWin, &backfill)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if len(workDays) > 0 {
		wd := make([]int, len(workDays))
		for i, d := range workDays {
			wd[i] = int(d)
		}
		out.WorkDays = wd
	}
	for _, h := range holidayDates {
		out.Holidays[h.Format("2006-01-02")] = true
	}
	if editWin != nil {
		out.EditWindowDays = *editWin
	}
	if backfill != nil {
		out.BackfillDays = *backfill
	}
	return out, nil
}

func (s *PostgresStore) IsActiveAssignee(ctx context.Context, orgID, taskID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM task_assignees ta
			JOIN tasks t ON t.id = ta.task_id
			WHERE ta.org_id = $1::uuid AND ta.task_id = $2::uuid AND ta.user_id = $3::uuid
			  AND ta.withdrawn_at IS NULL AND t.archived_at IS NULL
		)
	`, orgID, taskID, userID).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) IsDateFinalized(ctx context.Context, orgID, dateStr string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM work_periods
			WHERE org_id = $1::uuid AND status = 'FINALIZED'
			  AND $2::date BETWEEN start_date AND end_date
		)
	`, orgID, dateStr).Scan(&ok)
	return ok, err
}

func (s *PostgresStore) ListWorkLogs(ctx context.Context, orgID, viewerID, scopeLevel, taskID, userID, fromDate, toDate string, lp helpers.ListParams) ([]WorkLog, int, error) {
	scopeClause, args := buildViewerScopeClause(orgID, viewerID, scopeLevel, []any{orgID, taskID, userID, fromDate, toDate})

	var total int
	countSQL := fmt.Sprintf(`
		SELECT count(*)
		FROM work_logs wl
		JOIN tasks t ON t.id = wl.task_id
		JOIN projects p ON p.id = t.project_id
		WHERE wl.org_id = $1::uuid
		  AND ($2 = '' OR wl.task_id = $2::uuid)
		  AND ($3 = '' OR wl.user_id = $3::uuid)
		  AND ($4 = '' OR wl.log_date >= $4::date)
		  AND ($5 = '' OR wl.log_date <= $5::date)
		%s
	`, scopeClause)
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count work logs: %w", err)
	}

	sortExpr := "wl.log_date"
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
		SELECT wl.id::text, wl.org_id::text, wl.task_id::text, p.key || '-' || t.seq::text, t.title,
		       wl.user_id::text, u.full_name, to_char(wl.log_date, 'YYYY-MM-DD'),
		       wl.activity, wl.hours::float8, wl.status, wl.approval_status, wl.reviewed_by::text, wl.reviewed_at, wl.review_note,
		       wl.blockers, wl.links, wl.version, wl.created_at, wl.updated_at
		FROM work_logs wl
		JOIN tasks t ON t.id = wl.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = wl.user_id
		WHERE wl.org_id = $1::uuid
		  AND ($2 = '' OR wl.task_id = $2::uuid)
		  AND ($3 = '' OR wl.user_id = $3::uuid)
		  AND ($4 = '' OR wl.log_date >= $4::date)
		  AND ($5 = '' OR wl.log_date <= $5::date)
		%s
		ORDER BY %s %s, wl.created_at DESC
		LIMIT $%d OFFSET $%d
	`, scopeClause, sortExpr, sortDir, limitIdx, offsetIdx)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list work logs: %w", err)
	}
	defer rows.Close()

	var items []WorkLog
	for rows.Next() {
		wl, err := scanWorkLog(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *wl)
	}
	if items == nil {
		items = []WorkLog{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetWorkLog(ctx context.Context, orgID, id string) (*WorkLog, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT wl.id::text, wl.org_id::text, wl.task_id::text, p.key || '-' || t.seq::text, t.title,
		       wl.user_id::text, u.full_name, to_char(wl.log_date, 'YYYY-MM-DD'),
		       wl.activity, wl.hours::float8, wl.status, wl.approval_status, wl.reviewed_by::text, wl.reviewed_at, wl.review_note,
		       wl.blockers, wl.links, wl.version, wl.created_at, wl.updated_at
		FROM work_logs wl
		JOIN tasks t ON t.id = wl.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = wl.user_id
		WHERE wl.id = $1::uuid AND wl.org_id = $2::uuid
	`, id, orgID)
	wl, err := scanWorkLog(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return wl, nil
}

func (s *PostgresStore) IsInternOnly(ctx context.Context, orgID, userID string) (bool, error) {
	var isIntern bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid AND r.name = 'INTERN'
		) AND NOT EXISTS (
			SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid
			  AND r.name IN ('OWNER', 'ADMIN', 'DEPARTMENT_HEAD', 'MANAGER', 'TEAM_LEADER', 'TEAM_LEAD', 'EMPLOYEE', 'MEMBER')
		)
	`, orgID, userID).Scan(&isIntern)
	return isIntern, err
}

func (s *PostgresStore) CreateWorkLog(ctx context.Context, orgID, userID string, in CreateWorkLogInput, approvalStatus string, now time.Time) (*WorkLog, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent daily-hours checks per (user, date)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1 || ':' || $2))`, userID, in.LogDate); err != nil {
		return nil, err
	}

	var isAssigned bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM task_assignees ta
			JOIN tasks t ON t.id = ta.task_id
			WHERE ta.org_id = $1::uuid AND ta.task_id = $2::uuid AND ta.user_id = $3::uuid
			  AND ta.withdrawn_at IS NULL AND t.archived_at IS NULL
		)
	`, orgID, in.TaskID, userID).Scan(&isAssigned); err != nil {
		return nil, err
	}
	if !isAssigned {
		return nil, ErrNotAssigned
	}

	var finalized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM work_periods
			WHERE org_id = $1::uuid AND status = 'FINALIZED' AND $2::date BETWEEN start_date AND end_date
		)
	`, orgID, in.LogDate).Scan(&finalized); err != nil {
		return nil, err
	}
	if finalized {
		return nil, ErrPeriodFinalized
	}

	var daySum float64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(hours), 0)::float8
		FROM work_logs
		WHERE org_id = $1::uuid AND user_id = $2::uuid AND log_date = $3::date
	`, orgID, userID, in.LogDate).Scan(&daySum); err != nil {
		return nil, err
	}
	if daySum+in.Hours > 24.0+1e-9 {
		return nil, ErrDailyHoursExceeded
	}

	links := in.Links
	if links == nil {
		links = []string{}
	}
	linksJSON, _ := json.Marshal(links)

	var newID string
	err = tx.QueryRow(ctx, `
		INSERT INTO work_logs (org_id, task_id, user_id, log_date, activity, hours, status, approval_status, blockers, links, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::date, $5, $6, $7, $8, $9, $10::jsonb, $11, $11)
		RETURNING id::text
	`, orgID, in.TaskID, userID, in.LogDate, in.Activity, in.Hours, in.Status, approvalStatus, in.Blockers, linksJSON, now).Scan(&newID)
	if err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetWorkLog(ctx, orgID, newID)
}

func (s *PostgresStore) UpdateWorkLog(ctx context.Context, orgID, id string, in UpdateWorkLogInput, isIntern bool, now time.Time) (*WorkLog, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curVersion int
	var userID, logDate, activity, status, approvalStatus, blockers string
	var hours float64
	var linksRaw []byte
	err = tx.QueryRow(ctx, `
		SELECT user_id::text, to_char(log_date, 'YYYY-MM-DD'), activity, hours::float8, status, approval_status, blockers, links, version
		FROM work_logs
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID).Scan(&userID, &logDate, &activity, &hours, &status, &approvalStatus, &blockers, &linksRaw, &curVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.Version != curVersion {
		return nil, ErrVersionConflict
	}
	if isIntern && approvalStatus == ApprovalApproved {
		return nil, ErrWorkLogLocked
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1 || ':' || $2))`, userID, logDate); err != nil {
		return nil, err
	}

	var finalized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM work_periods
			WHERE org_id = $1::uuid AND status = 'FINALIZED' AND $2::date BETWEEN start_date AND end_date
		)
	`, orgID, logDate).Scan(&finalized); err != nil {
		return nil, err
	}
	if finalized {
		return nil, ErrPeriodFinalized
	}

	if in.Activity != nil {
		activity = *in.Activity
	}
	if in.Hours != nil {
		hours = *in.Hours
	}
	if in.Status != nil {
		status = *in.Status
	}
	if in.Blockers != nil {
		blockers = *in.Blockers
	}
	if in.Links != nil {
		linksRaw, _ = json.Marshal(in.Links)
	}

	var otherSum float64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(hours), 0)::float8
		FROM work_logs
		WHERE org_id = $1::uuid AND user_id = $2::uuid AND log_date = $3::date AND id <> $4::uuid
	`, orgID, userID, logDate, id).Scan(&otherSum); err != nil {
		return nil, err
	}
	if otherSum+hours > 24.0+1e-9 {
		return nil, ErrDailyHoursExceeded
	}

	nextApproval := approvalStatus
	clearReview := false
	if isIntern && approvalStatus == ApprovalRejected {
		nextApproval = ApprovalPending
		clearReview = true
	}

	tag, err := tx.Exec(ctx, `
		UPDATE work_logs
		SET activity = $4, hours = $5, status = $6, blockers = $7, links = $8::jsonb,
		    approval_status = $9,
		    reviewed_by = CASE WHEN $10 THEN NULL ELSE reviewed_by END,
		    reviewed_at = CASE WHEN $10 THEN NULL ELSE reviewed_at END,
		    review_note = CASE WHEN $10 THEN '' ELSE review_note END,
		    version = version + 1, updated_at = $11
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
	`, id, orgID, curVersion, activity, hours, status, blockers, linksRaw, nextApproval, clearReview, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrVersionConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetWorkLog(ctx, orgID, id)
}

func (s *PostgresStore) DeleteWorkLog(ctx context.Context, orgID, id string, expectedVersion int, isIntern bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curVersion int
	var logDate, approvalStatus string
	err = tx.QueryRow(ctx, `
		SELECT to_char(log_date, 'YYYY-MM-DD'), approval_status, version
		FROM work_logs
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID).Scan(&logDate, &approvalStatus, &curVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if expectedVersion != curVersion {
		return ErrVersionConflict
	}
	if isIntern && approvalStatus == ApprovalApproved {
		return ErrWorkLogLocked
	}

	var finalized bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM work_periods
			WHERE org_id = $1::uuid AND status = 'FINALIZED' AND $2::date BETWEEN start_date AND end_date
		)
	`, orgID, logDate).Scan(&finalized); err != nil {
		return err
	}
	if finalized {
		return ErrPeriodFinalized
	}

	tag, err := tx.Exec(ctx, `DELETE FROM work_logs WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3`, id, orgID, curVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrVersionConflict
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GetReviewerScope(ctx context.Context, orgID, reviewerID string) (bool, []string, []string, error) {
	var canAll bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid AND r.name IN ('OWNER', 'ADMIN')
		)
	`, orgID, reviewerID).Scan(&canAll); err != nil {
		return false, nil, nil, err
	}

	var deptIDs []string
	dRows, err := s.pool.Query(ctx, `
		SELECT id::text FROM departments WHERE org_id = $1::uuid AND head_id = $2::uuid AND archived_at IS NULL
		UNION
		SELECT ur.scope_id::text FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid AND ur.scope_type = 'DEPARTMENT' AND ur.scope_id IS NOT NULL
		  AND r.name IN ('DEPARTMENT_HEAD', 'MANAGER')
		UNION
		SELECT dm.department_id::text FROM department_members dm
		JOIN user_roles ur ON ur.org_id = dm.org_id AND ur.user_id = dm.user_id
		JOIN roles r ON r.id = ur.role_id
		WHERE dm.org_id = $1::uuid AND dm.user_id = $2::uuid AND r.name IN ('DEPARTMENT_HEAD', 'MANAGER')
	`, orgID, reviewerID)
	if err != nil {
		return false, nil, nil, err
	}
	defer dRows.Close()
	for dRows.Next() {
		var id string
		if err := dRows.Scan(&id); err != nil {
			return false, nil, nil, err
		}
		deptIDs = append(deptIDs, id)
	}
	if err := dRows.Err(); err != nil {
		return false, nil, nil, err
	}

	var teamIDs []string
	tRows, err := s.pool.Query(ctx, `
		SELECT id::text FROM teams WHERE org_id = $1::uuid AND lead_id = $2::uuid AND archived_at IS NULL
		UNION
		SELECT ur.scope_id::text FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		WHERE ur.org_id = $1::uuid AND ur.user_id = $2::uuid AND ur.scope_type = 'TEAM' AND ur.scope_id IS NOT NULL
		  AND r.name IN ('TEAM_LEADER', 'TEAM_LEAD')
		UNION
		SELECT tm.team_id::text FROM team_members tm
		JOIN user_roles ur ON ur.org_id = tm.org_id AND ur.user_id = tm.user_id
		JOIN roles r ON r.id = ur.role_id
		WHERE tm.org_id = $1::uuid AND tm.user_id = $2::uuid AND r.name IN ('TEAM_LEADER', 'TEAM_LEAD')
	`, orgID, reviewerID)
	if err != nil {
		return false, nil, nil, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var id string
		if err := tRows.Scan(&id); err != nil {
			return false, nil, nil, err
		}
		teamIDs = append(teamIDs, id)
	}
	return canAll, deptIDs, teamIDs, tRows.Err()
}

func (s *PostgresStore) CanReviewUser(ctx context.Context, orgID, reviewerID, targetUserID string) (bool, error) {
	canAll, deptIDs, teamIDs, err := s.GetReviewerScope(ctx, orgID, reviewerID)
	if err != nil {
		return false, err
	}
	if canAll {
		return true, nil
	}
	if len(deptIDs) > 0 {
		var inDept bool
		if err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM department_members WHERE org_id = $1::uuid AND user_id = $2::uuid AND department_id = ANY($3::uuid[]))
		`, orgID, targetUserID, deptIDs).Scan(&inDept); err != nil {
			return false, err
		}
		if inDept {
			return true, nil
		}
	}
	if len(teamIDs) > 0 {
		var inTeam bool
		if err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM team_members WHERE org_id = $1::uuid AND user_id = $2::uuid AND team_id = ANY($3::uuid[]))
		`, orgID, targetUserID, teamIDs).Scan(&inTeam); err != nil {
			return false, err
		}
		if inTeam {
			return true, nil
		}
	}
	return false, nil
}

func (s *PostgresStore) ListReviewQueue(ctx context.Context, orgID, reviewerID, status, teamID, deptID, userID, fromDate, toDate string, lp helpers.ListParams) ([]WorkLog, int, error) {
	canAll, deptIDs, teamIDs, err := s.GetReviewerScope(ctx, orgID, reviewerID)
	if err != nil {
		return nil, 0, err
	}
	if !canAll && len(deptIDs) == 0 && len(teamIDs) == 0 {
		return nil, 0, ErrForbidden
	}

	args := []any{orgID, status, teamID, deptID, userID, fromDate, toDate, reviewerID}
	scopeClause := ""
	if !canAll {
		idx := len(args) + 1
		args = append(args, deptIDs, teamIDs)
		scopeClause = fmt.Sprintf(`
			AND (
				EXISTS (SELECT 1 FROM department_members dm WHERE dm.org_id = $1::uuid AND dm.user_id = wl.user_id AND dm.department_id = ANY($%d::uuid[]))
				OR EXISTS (SELECT 1 FROM team_members tm WHERE tm.org_id = $1::uuid AND tm.user_id = wl.user_id AND tm.team_id = ANY($%d::uuid[]))
			)
		`, idx, idx+1)
	}

	where := fmt.Sprintf(`
		wl.org_id = $1::uuid
		AND wl.user_id <> $8::uuid
		AND EXISTS (
			SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid AND ur.user_id = wl.user_id AND r.name = 'INTERN'
		)
		AND ($2 = '' OR wl.approval_status = $2)
		AND ($3 = '' OR EXISTS (SELECT 1 FROM team_members tm WHERE tm.org_id = $1::uuid AND tm.user_id = wl.user_id AND tm.team_id = $3::uuid))
		AND ($4 = '' OR EXISTS (SELECT 1 FROM department_members dm WHERE dm.org_id = $1::uuid AND dm.user_id = wl.user_id AND dm.department_id = $4::uuid))
		AND ($5 = '' OR wl.user_id = $5::uuid)
		AND ($6 = '' OR wl.log_date >= $6::date)
		AND ($7 = '' OR wl.log_date <= $7::date)
		%s
	`, scopeClause)

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_logs wl WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count review queue: %w", err)
	}

	sortExpr := "wl.log_date"
	if lp.SortExpr != "" {
		sortExpr = lp.SortExpr
	}
	sortDir := "DESC"
	if lp.SortDir != "" {
		sortDir = lp.SortDir
	}
	limitIdx, offsetIdx := len(args)+1, len(args)+2
	args = append(args, lp.PageSize, lp.Offset)

	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT wl.id::text, wl.org_id::text, wl.task_id::text, p.key || '-' || t.seq::text, t.title,
		       wl.user_id::text, u.full_name, to_char(wl.log_date, 'YYYY-MM-DD'),
		       wl.activity, wl.hours::float8, wl.status, wl.approval_status, wl.reviewed_by::text, wl.reviewed_at, wl.review_note,
		       wl.blockers, wl.links, wl.version, wl.created_at, wl.updated_at
		FROM work_logs wl
		JOIN tasks t ON t.id = wl.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN users u ON u.id = wl.user_id
		WHERE %s
		ORDER BY %s %s, wl.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, sortExpr, sortDir, limitIdx, offsetIdx), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list review queue: %w", err)
	}
	defer rows.Close()

	items := make([]WorkLog, 0)
	for rows.Next() {
		wl, err := scanWorkLog(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *wl)
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) ReviewWorkLog(ctx context.Context, orgID, reviewerID, id, approvalStatus, note string, expectedVersion int, now time.Time) (*WorkLog, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curVersion int
	err = tx.QueryRow(ctx, `
		SELECT version FROM work_logs WHERE id = $1::uuid AND org_id = $2::uuid FOR UPDATE
	`, id, orgID).Scan(&curVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if expectedVersion > 0 && expectedVersion != curVersion {
		return nil, ErrVersionConflict
	}

	tag, err := tx.Exec(ctx, `
		UPDATE work_logs
		SET approval_status = $4,
		    reviewed_by = $5::uuid,
		    reviewed_at = $6,
		    review_note = $7,
		    version = version + 1,
		    updated_at = $6
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
	`, id, orgID, curVersion, approvalStatus, reviewerID, now, note)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrVersionConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetWorkLog(ctx, orgID, id)
}

func (s *PostgresStore) AlertTeamLeadOnBlocked(ctx context.Context, orgID, taskID, userID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO notifications (org_id, user_id, kind, title, body, entity_type, entity_id)
		SELECT $1::uuid, target_uid, 'WORK_LOG_BLOCKED',
		       'Task blocker reported',
		       'A work log reported status BLOCKED on ' || p.key || '-' || t.seq::text || ' (' || t.title || ').',
		       'task', t.id::text
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		LEFT JOIN teams tm ON tm.id = p.team_id
		CROSS JOIN LATERAL (
			SELECT DISTINCT uid AS target_uid
			FROM (VALUES (tm.lead_id), (p.owner_id)) AS v(uid)
			WHERE uid IS NOT NULL AND uid <> $3::uuid
		) recipients
		WHERE t.id = $2::uuid AND t.org_id = $1::uuid
	`, orgID, taskID, userID)
	return err
}

func (s *PostgresStore) GetMissingLogInputs(ctx context.Context, orgID, userID, fromDate, toDate string) ([]MissingTaskRef, map[string]bool, error) {
	tRows, err := s.pool.Query(ctx, `
		SELECT t.id::text, p.key || '-' || t.seq::text, t.title,
		       COALESCE(to_char(t.due_date, 'YYYY-MM-DD'), ''),
		       to_char((t.created_at AT TIME ZONE o.timezone)::date, 'YYYY-MM-DD')
		FROM task_assignees ta
		JOIN tasks t ON t.id = ta.task_id
		JOIN projects p ON p.id = t.project_id
		JOIN organizations o ON o.id = t.org_id
		WHERE ta.org_id = $1::uuid AND ta.user_id = $2::uuid
		  AND ta.withdrawn_at IS NULL AND t.archived_at IS NULL
		  AND (t.created_at AT TIME ZONE o.timezone)::date <= $3::date
	`, orgID, userID, toDate)
	if err != nil {
		return nil, nil, err
	}
	defer tRows.Close()

	var assigned []MissingTaskRef
	for tRows.Next() {
		var r MissingTaskRef
		if err := tRows.Scan(&r.TaskID, &r.TaskKey, &r.TaskTitle, &r.DueDate, &r.CreatedOn); err != nil {
			return nil, nil, err
		}
		assigned = append(assigned, r)
	}
	if err := tRows.Err(); err != nil {
		return nil, nil, err
	}

	lRows, err := s.pool.Query(ctx, `
		SELECT DISTINCT to_char(log_date, 'YYYY-MM-DD')
		FROM work_logs
		WHERE org_id = $1::uuid AND user_id = $2::uuid
		  AND approval_status = 'APPROVED'
		  AND log_date BETWEEN $3::date AND $4::date
	`, orgID, userID, fromDate, toDate)
	if err != nil {
		return nil, nil, err
	}
	defer lRows.Close()

	logged := make(map[string]bool)
	for lRows.Next() {
		var d string
		if err := lRows.Scan(&d); err != nil {
			return nil, nil, err
		}
		logged[d] = true
	}
	return assigned, logged, lRows.Err()
}

// --- Time Entries ---

func (s *PostgresStore) ListTimeEntries(ctx context.Context, orgID, viewerID, scopeLevel, taskID, userID string, lp helpers.ListParams) ([]TimeEntry, int, error) {
	scopeClause, args := buildViewerScopeClause(orgID, viewerID, scopeLevel, []any{orgID, taskID, userID})
	// Rebind param alias from wl to te by building directly:
	_ = scopeClause
	teScope, teArgs := buildTimeEntryScopeClause(orgID, viewerID, scopeLevel, []any{orgID, taskID, userID})
	_ = args

	var total int
	countSQL := fmt.Sprintf(`
		SELECT count(*)
		FROM time_entries te
		JOIN tasks t ON t.id = te.task_id
		JOIN projects p ON p.id = t.project_id
		WHERE te.org_id = $1::uuid
		  AND ($2 = '' OR te.task_id = $2::uuid)
		  AND ($3 = '' OR te.user_id = $3::uuid)
		%s
	`, teScope)
	if err := s.pool.QueryRow(ctx, countSQL, teArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limitIdx, offsetIdx := len(teArgs)+1, len(teArgs)+2
	teArgs = append(teArgs, lp.PageSize, lp.Offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT te.id::text, te.org_id::text, te.task_id::text, p.key || '-' || t.seq::text, te.user_id::text,
		       te.started_at, te.ended_at, te.duration_minutes, te.note, te.billable, te.version, te.created_at, te.updated_at
		FROM time_entries te
		JOIN tasks t ON t.id = te.task_id
		JOIN projects p ON p.id = t.project_id
		WHERE te.org_id = $1::uuid
		  AND ($2 = '' OR te.task_id = $2::uuid)
		  AND ($3 = '' OR te.user_id = $3::uuid)
		%s
		ORDER BY te.started_at DESC
		LIMIT $%d OFFSET $%d
	`, teScope, limitIdx, offsetIdx), teArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []TimeEntry
	for rows.Next() {
		te, err := scanTimeEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *te)
	}
	if items == nil {
		items = []TimeEntry{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetTimeEntry(ctx context.Context, orgID, id string) (*TimeEntry, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT te.id::text, te.org_id::text, te.task_id::text, p.key || '-' || t.seq::text, te.user_id::text,
		       te.started_at, te.ended_at, te.duration_minutes, te.note, te.billable, te.version, te.created_at, te.updated_at
		FROM time_entries te
		JOIN tasks t ON t.id = te.task_id
		JOIN projects p ON p.id = t.project_id
		WHERE te.id = $1::uuid AND te.org_id = $2::uuid
	`, id, orgID)
	te, err := scanTimeEntry(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return te, err
}

func (s *PostgresStore) CreateTimeEntry(ctx context.Context, orgID, userID string, in CreateTimeEntryInput, now time.Time) (*TimeEntry, error) {
	ok, err := s.IsActiveAssignee(ctx, orgID, in.TaskID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotAssigned
	}
	var id string
	err = s.pool.QueryRow(ctx, `
		INSERT INTO time_entries (org_id, task_id, user_id, started_at, note, billable, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $4, $4)
		RETURNING id::text
	`, orgID, in.TaskID, userID, now, in.Note, in.Billable).Scan(&id)
	if err != nil {
		return nil, mapPGError(err)
	}
	return s.GetTimeEntry(ctx, orgID, id)
}

func (s *PostgresStore) UpdateTimeEntry(ctx context.Context, orgID, id string, in UpdateTimeEntryInput, now time.Time) (*TimeEntry, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var startedAt time.Time
	var endedAt *time.Time
	var dur int
	var note string
	var billable bool
	var curVer int
	err = tx.QueryRow(ctx, `
		SELECT started_at, ended_at, duration_minutes, note, billable, version
		FROM time_entries
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID).Scan(&startedAt, &endedAt, &dur, &note, &billable, &curVer)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.Version != curVer {
		return nil, ErrVersionConflict
	}
	if in.Stop && endedAt == nil {
		end := now
		if end.Before(startedAt) {
			end = startedAt
		}
		endedAt = &end
		dur = int(end.Sub(startedAt).Minutes())
	}
	if in.Note != nil {
		note = *in.Note
	}
	if in.Billable != nil {
		billable = *in.Billable
	}
	tag, err := tx.Exec(ctx, `
		UPDATE time_entries
		SET ended_at = $4, duration_minutes = $5, note = $6, billable = $7, version = version + 1, updated_at = $8
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
	`, id, orgID, curVer, endedAt, dur, note, billable, now)
	if err != nil {
		return nil, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrVersionConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTimeEntry(ctx, orgID, id)
}

// --- Work Periods ---

func (s *PostgresStore) ListWorkPeriods(ctx context.Context, orgID string, lp helpers.ListParams) ([]WorkPeriod, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM work_periods WHERE org_id = $1::uuid`, orgID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, org_id::text, name, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		       status, reopen_reason, locked_by::text, locked_at, version, created_at, updated_at
		FROM work_periods
		WHERE org_id = $1::uuid
		ORDER BY start_date DESC
		LIMIT $2 OFFSET $3
	`, orgID, lp.PageSize, lp.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []WorkPeriod
	for rows.Next() {
		wp, err := scanWorkPeriod(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, *wp)
	}
	if items == nil {
		items = []WorkPeriod{}
	}
	return items, total, rows.Err()
}

func (s *PostgresStore) GetWorkPeriod(ctx context.Context, orgID, id string) (*WorkPeriod, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		       status, reopen_reason, locked_by::text, locked_at, version, created_at, updated_at
		FROM work_periods
		WHERE id = $1::uuid AND org_id = $2::uuid
	`, id, orgID)
	wp, err := scanWorkPeriod(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return wp, err
}

func (s *PostgresStore) CreateWorkPeriod(ctx context.Context, orgID string, in CreateWorkPeriodInput, now time.Time) (*WorkPeriod, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO work_periods (org_id, name, start_date, end_date, status, created_at, updated_at)
		VALUES ($1::uuid, $2, $3::date, $4::date, 'OPEN', $5, $5)
		RETURNING id::text, org_id::text, name, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		          status, reopen_reason, locked_by::text, locked_at, version, created_at, updated_at
	`, orgID, in.Name, in.StartDate, in.EndDate, now)
	wp, err := scanWorkPeriod(row)
	if err != nil {
		return nil, mapPGError(err)
	}
	return wp, nil
}

func (s *PostgresStore) UpdateWorkPeriod(ctx context.Context, orgID, actorID, id string, in UpdateWorkPeriodInput, now time.Time) (*WorkPeriod, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cur, err := scanWorkPeriod(tx.QueryRow(ctx, `
		SELECT id::text, org_id::text, name, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		       status, reopen_reason, locked_by::text, locked_at, version, created_at, updated_at
		FROM work_periods
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, id, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if in.Version != cur.Version {
		return nil, ErrVersionConflict
	}

	var lockedBy *string
	var lockedAt *time.Time
	reopenReason := cur.ReopenReason
	if in.Status == PeriodFinalized {
		lockedBy = &actorID
		lockedAt = &now
	} else if cur.Status == PeriodFinalized {
		reopenReason = in.ReopenReason
	}

	updated, err := scanWorkPeriod(tx.QueryRow(ctx, `
		UPDATE work_periods
		SET status = $4, reopen_reason = $5, locked_by = $6::uuid, locked_at = $7, version = version + 1, updated_at = $8
		WHERE id = $1::uuid AND org_id = $2::uuid AND version = $3
		RETURNING id::text, org_id::text, name, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'),
		          status, reopen_reason, locked_by::text, locked_at, version, created_at, updated_at
	`, id, orgID, cur.Version, in.Status, reopenReason, lockedBy, lockedAt, now))
	if err != nil {
		return nil, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return updated, nil
}

// --- Helpers ---

func buildViewerScopeClause(orgID, viewerID, scopeLevel string, args []any) (string, []any) {
	switch scopeLevel {
	case "ORGANIZATION":
		return "", args
	case "DEPARTMENT":
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(`
			AND (
				wl.user_id = $%d::uuid OR
				p.owner_id = $%d::uuid OR
				(p.department_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM department_members dm
					WHERE dm.org_id = $1::uuid AND dm.department_id = p.department_id AND dm.user_id = $%d::uuid
				))
			)
		`, idx, idx, idx), args
	case "TEAM":
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(`
			AND (
				wl.user_id = $%d::uuid OR
				(p.team_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM team_members tm
					WHERE tm.org_id = $1::uuid AND tm.team_id = p.team_id AND tm.user_id = $%d::uuid
				))
			)
		`, idx, idx), args
	default:
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(` AND wl.user_id = $%d::uuid`, idx), args
	}
}

func buildTimeEntryScopeClause(orgID, viewerID, scopeLevel string, args []any) (string, []any) {
	switch scopeLevel {
	case "ORGANIZATION":
		return "", args
	case "DEPARTMENT":
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(`
			AND (
				te.user_id = $%d::uuid OR
				p.owner_id = $%d::uuid OR
				(p.department_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM department_members dm
					WHERE dm.org_id = $1::uuid AND dm.department_id = p.department_id AND dm.user_id = $%d::uuid
				))
			)
		`, idx, idx, idx), args
	case "TEAM":
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(`
			AND (
				te.user_id = $%d::uuid OR
				(p.team_id IS NOT NULL AND EXISTS (
					SELECT 1 FROM team_members tm
					WHERE tm.org_id = $1::uuid AND tm.team_id = p.team_id AND tm.user_id = $%d::uuid
				))
			)
		`, idx, idx), args
	default:
		idx := len(args) + 1
		args = append(args, viewerID)
		return fmt.Sprintf(` AND te.user_id = $%d::uuid`, idx), args
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWorkLog(r rowScanner) (*WorkLog, error) {
	var wl WorkLog
	var linksRaw []byte
	err := r.Scan(
		&wl.ID, &wl.OrgID, &wl.TaskID, &wl.TaskKey, &wl.TaskTitle,
		&wl.UserID, &wl.UserName, &wl.LogDate,
		&wl.Activity, &wl.Hours, &wl.Status, &wl.ApprovalStatus, &wl.ReviewedBy, &wl.ReviewedAt, &wl.ReviewNote,
		&wl.Blockers, &linksRaw, &wl.Version, &wl.CreatedAt, &wl.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if len(linksRaw) > 0 {
		_ = json.Unmarshal(linksRaw, &wl.Links)
	}
	if wl.Links == nil {
		wl.Links = []string{}
	}
	return &wl, nil
}

func scanTimeEntry(r rowScanner) (*TimeEntry, error) {
	var te TimeEntry
	err := r.Scan(
		&te.ID, &te.OrgID, &te.TaskID, &te.TaskKey, &te.UserID,
		&te.StartedAt, &te.EndedAt, &te.DurationMinutes, &te.Note, &te.Billable, &te.Version, &te.CreatedAt, &te.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &te, nil
}

func scanWorkPeriod(r rowScanner) (*WorkPeriod, error) {
	var wp WorkPeriod
	err := r.Scan(
		&wp.ID, &wp.OrgID, &wp.Name, &wp.StartDate, &wp.EndDate,
		&wp.Status, &wp.ReopenReason, &wp.LockedBy, &wp.LockedAt, &wp.Version, &wp.CreatedAt, &wp.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &wp, nil
}
