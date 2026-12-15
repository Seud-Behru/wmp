package dashboards

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/worklogs"
)

type Store interface {
	GetPersonalDashboardData(ctx context.Context, orgID, userID string, now time.Time) (*PersonalDashboard, error)
	CanAccessProjectDashboard(ctx context.Context, orgID, userID, projectID string, canReadAll bool) (bool, error)
	GetProjectKPIs(ctx context.Context, orgID, projectID string) (*ProjectKPIs, []float64, error)
}

type PostgresStore struct {
	pool  *pgxpool.Pool
	wlSvc *worklogs.Service
}

func NewPostgresStore(pool *pgxpool.Pool, wlSvc *worklogs.Service) *PostgresStore {
	return &PostgresStore{pool: pool, wlSvc: wlSvc}
}

func (s *PostgresStore) GetPersonalDashboardData(ctx context.Context, orgID, userID string, now time.Time) (*PersonalDashboard, error) {
	dash := &PersonalDashboard{
		MyTasks:             []DashboardTaskSummary{},
		DueSoonTasks:        []DashboardTaskSummary{},
		OverdueTasks:        []DashboardTaskSummary{},
		RecentNotifications: []NotificationItem{},
	}

	rows, err := s.pool.Query(ctx, `
		SELECT t.id::text, p.key || '-' || t.seq::text, t.title, t.status, t.priority,
		       COALESCE(t.start_at, ((t.start_date::timestamp + time '09:00') AT TIME ZONE 'Africa/Addis_Ababa')),
		       COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa')),
		       to_char(t.due_date, 'YYYY-MM-DD')
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		JOIN task_assignees ta ON ta.task_id = t.id AND ta.user_id = $2::uuid AND ta.withdrawn_at IS NULL
		WHERE t.org_id = $1::uuid AND t.archived_at IS NULL AND t.status <> 'DONE'
		ORDER BY COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa')) ASC NULLS LAST,
		         t.created_at DESC
		LIMIT 50
	`, orgID, userID)
	if err != nil {
		return nil, fmt.Errorf("query my dashboard tasks: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var t DashboardTaskSummary
		if err := rows.Scan(&t.ID, &t.Key, &t.Title, &t.Status, &t.Priority, &t.StartAt, &t.DueAt, &t.DueDate); err != nil {
			return nil, err
		}
		dash.MyTasks = append(dash.MyTasks, t)
		if t.DueAt != nil && t.DueAt.Before(now) {
			dash.OverdueTasks = append(dash.OverdueTasks, t)
		} else if t.DueAt != nil && !t.DueAt.After(now.Add(48*time.Hour)) {
			dash.DueSoonTasks = append(dash.DueSoonTasks, t)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Unread notifications & recent notifications (never includes confidential evaluation totals per BR-07)
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM notifications WHERE org_id = $1::uuid AND user_id = $2::uuid AND read_at IS NULL
	`, orgID, userID).Scan(&dash.UnreadNotificationsCount); err != nil {
		return nil, err
	}
	nRows, err := s.pool.Query(ctx, `
		SELECT id::text, kind, title, body, entity_type, entity_id, read_at, created_at
		FROM notifications
		WHERE org_id = $1::uuid AND user_id = $2::uuid
		ORDER BY created_at DESC
		LIMIT 10
	`, orgID, userID)
	if err != nil {
		return nil, err
	}
	defer nRows.Close()
	for nRows.Next() {
		var n NotificationItem
		if err := nRows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.EntityType, &n.EntityID, &n.ReadAt, &n.CreatedAt); err != nil {
			return nil, err
		}
		dash.RecentNotifications = append(dash.RecentNotifications, n)
	}
	if err := nRows.Err(); err != nil {
		return nil, err
	}

	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(assigned_tasks, 0), COALESCE(completed_tasks, 0), COALESCE(blocked_tasks, 0), COALESCE(overdue_tasks, 0),
		       COALESCE(approved_hours, 0)::float8, COALESCE(awaiting_review_hours, 0)::float8
		FROM v_personal_kpis
		WHERE org_id = $1::uuid AND user_id = $2::uuid
	`, orgID, userID).Scan(&dash.KPIs.AssignedTasks, &dash.KPIs.CompletedTasks, &dash.KPIs.BlockedTasks, &dash.KPIs.OverdueTasks, &dash.KPIs.ApprovedHours, &dash.KPIs.AwaitingReviewHours); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	dash.ApprovedHours = dash.KPIs.ApprovedHours
	dash.AwaitingReviewHours = dash.KPIs.AwaitingReviewHours

	if s.wlSvc != nil {
		missing, err := s.wlSvc.ListMyMissingLogs(ctx, orgID, userID, "", "")
		if err == nil && missing != nil {
			dash.MissingLogDaysCount = missing.Total
		}
	}

	return dash, nil
}

func (s *PostgresStore) CanAccessProjectDashboard(ctx context.Context, orgID, userID, projectID string, canReadAll bool) (bool, error) {
	var visibility string
	var deptID, teamID, ownerID *string
	err := s.pool.QueryRow(ctx, `
		SELECT visibility, department_id::text, team_id::text, owner_id::text
		FROM projects WHERE id = $1::uuid AND org_id = $2::uuid
	`, projectID, orgID).Scan(&visibility, &deptID, &teamID, &ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	if canReadAll || (ownerID != nil && *ownerID == userID) {
		return true, nil
	}
	var isMember bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project_members WHERE org_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid)`, orgID, projectID, userID).Scan(&isMember); err != nil {
		return false, err
	}
	if isMember {
		return true, nil
	}
	switch visibility {
	case "COMPANY":
		return true, nil
	case "DEPARTMENT":
		if deptID == nil {
			return false, nil
		}
		var ok bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM department_members WHERE org_id = $1::uuid AND department_id = $2::uuid AND user_id = $3::uuid)`, orgID, *deptID, userID).Scan(&ok)
		return ok, nil
	case "TEAM":
		if teamID == nil {
			return false, nil
		}
		var ok bool
		_ = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM team_members WHERE org_id = $1::uuid AND team_id = $2::uuid AND user_id = $3::uuid)`, orgID, *teamID, userID).Scan(&ok)
		return ok, nil
	default:
		return false, nil
	}
}

func (s *PostgresStore) GetProjectKPIs(ctx context.Context, orgID, projectID string) (*ProjectKPIs, []float64, error) {
	var k ProjectKPIs
	var onTimeDone, doneWithDue int
	err := s.pool.QueryRow(ctx, `
		SELECT project_id::text, project_key, project_name,
		       total_tasks, completed_tasks, blocked_tasks, overdue_tasks,
		       approved_hours, awaiting_review_hours,
		       on_time_completed_tasks, completed_with_due_tasks, weekly_throughput
		FROM v_project_kpis
		WHERE org_id = $1::uuid AND project_id = $2::uuid
	`, orgID, projectID).Scan(
		&k.ProjectID, &k.ProjectKey, &k.ProjectName,
		&k.TotalTasks, &k.CompletedTasks, &k.BlockedTasks, &k.OverdueTasks,
		&k.ApprovedHours, &k.AwaitingReviewHours,
		&onTimeDone, &doneWithDue, &k.WeeklyThroughput,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("query v_project_kpis: %w", err)
	}
	k.OnTimeDeliveryRate = ComputeRatioPercent(onTimeDone, doneWithDue)
	k.OverdueRatio = ComputeRatioPercent(k.OverdueTasks, k.TotalTasks)
	k.BlockedRatio = ComputeRatioPercent(k.BlockedTasks, k.TotalTasks)

	cRows, err := s.pool.Query(ctx, `
		SELECT GREATEST(0, EXTRACT(EPOCH FROM (MAX(ta.completed_at) - COALESCE(t.start_date::timestamptz, t.created_at))) / 86400.0)::float8 AS cycle_days
		FROM tasks t
		JOIN task_assignees ta ON ta.task_id = t.id AND ta.withdrawn_at IS NULL AND ta.completed_at IS NOT NULL
		WHERE t.org_id = $1::uuid AND t.project_id = $2::uuid AND t.archived_at IS NULL AND t.status = 'DONE'
		GROUP BY t.id, t.start_date, t.created_at
	`, orgID, projectID)
	if err != nil {
		return nil, nil, err
	}
	defer cRows.Close()

	var cycleDays []float64
	for cRows.Next() {
		var d float64
		if err := cRows.Scan(&d); err != nil {
			return nil, nil, err
		}
		cycleDays = append(cycleDays, d)
	}
	k.MedianCycleDays = ComputeMedianCycleDays(cycleDays)
	return &k, cycleDays, cRows.Err()
}

var _ = time.UTC
