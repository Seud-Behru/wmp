-- Phase 4: Intern work-log approval workflow and approved/awaiting-review KPI hours

ALTER TABLE work_logs
  ADD COLUMN IF NOT EXISTS approval_status text NOT NULL DEFAULT 'APPROVED'
    CHECK (approval_status IN ('PENDING_REVIEW', 'APPROVED', 'REJECTED')),
  ADD COLUMN IF NOT EXISTS reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN IF NOT EXISTS reviewed_at timestamptz,
  ADD COLUMN IF NOT EXISTS review_note text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS work_logs_org_approval_idx
  ON work_logs (org_id, approval_status, log_date DESC);

DROP VIEW IF EXISTS v_personal_kpis;
CREATE VIEW v_personal_kpis AS
WITH task_stats AS (
  SELECT u.org_id,
         u.id AS user_id,
         COUNT(DISTINCT ta.task_id) FILTER (WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL) AS assigned_tasks,
         COUNT(DISTINCT ta.task_id) FILTER (WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL AND ta.status = 'DONE') AS completed_tasks,
         COUNT(DISTINCT ta.task_id) FILTER (
           WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL AND ta.status <> 'DONE' AND t.status = 'BLOCKED'
         ) AS blocked_tasks,
         COUNT(DISTINCT ta.task_id) FILTER (
           WHERE t.archived_at IS NULL AND ta.withdrawn_at IS NULL AND ta.status <> 'DONE'
             AND t.due_date IS NOT NULL AND t.due_date < (now() AT TIME ZONE o.timezone)::date
         ) AS overdue_tasks
  FROM users u
  JOIN organizations o ON o.id = u.org_id
  LEFT JOIN task_assignees ta ON ta.user_id = u.id AND ta.org_id = u.org_id
  LEFT JOIN tasks t ON t.id = ta.task_id
  GROUP BY u.org_id, u.id
),
hour_stats AS (
  SELECT wl.org_id,
         wl.user_id,
         COALESCE(SUM(wl.hours) FILTER (WHERE wl.approval_status = 'APPROVED'), 0)::float8 AS approved_hours,
         COALESCE(SUM(wl.hours) FILTER (WHERE wl.approval_status = 'PENDING_REVIEW'), 0)::float8 AS awaiting_review_hours
  FROM work_logs wl
  GROUP BY wl.org_id, wl.user_id
)
SELECT ts.org_id,
       ts.user_id,
       ts.assigned_tasks,
       ts.completed_tasks,
       ts.blocked_tasks,
       ts.overdue_tasks,
       COALESCE(hs.approved_hours, 0)::float8 AS approved_hours,
       COALESCE(hs.awaiting_review_hours, 0)::float8 AS awaiting_review_hours
FROM task_stats ts
LEFT JOIN hour_stats hs ON hs.org_id = ts.org_id AND hs.user_id = ts.user_id;

DROP VIEW IF EXISTS v_project_kpis;
CREATE VIEW v_project_kpis AS
WITH task_completion AS (
  SELECT t.id AS task_id,
         t.org_id,
         t.project_id,
         t.status,
         t.due_date,
         COALESCE(t.start_date, (t.created_at AT TIME ZONE o.timezone)::date) AS started_on,
         t.archived_at,
         MAX(ta.completed_at) AS max_completed_at,
         (MAX(ta.completed_at) AT TIME ZONE o.timezone)::date AS completed_on,
         (now() AT TIME ZONE o.timezone)::date AS org_today
  FROM tasks t
  JOIN organizations o ON o.id = t.org_id
  LEFT JOIN task_assignees ta ON ta.task_id = t.id AND ta.withdrawn_at IS NULL
  GROUP BY t.id, t.org_id, t.project_id, t.status, t.due_date, t.start_date, t.created_at, t.archived_at, o.timezone
),
project_hours AS (
  SELECT t.project_id,
         COALESCE(SUM(wl.hours) FILTER (WHERE wl.approval_status = 'APPROVED'), 0)::float8 AS approved_hours,
         COALESCE(SUM(wl.hours) FILTER (WHERE wl.approval_status = 'PENDING_REVIEW'), 0)::float8 AS awaiting_review_hours
  FROM work_logs wl
  JOIN tasks t ON t.id = wl.task_id
  GROUP BY t.project_id
)
SELECT p.id AS project_id,
       p.org_id,
       p.key AS project_key,
       p.name AS project_name,
       COUNT(tc.task_id) FILTER (WHERE tc.archived_at IS NULL) AS total_tasks,
       COUNT(tc.task_id) FILTER (WHERE tc.archived_at IS NULL AND tc.status = 'DONE') AS completed_tasks,
       COUNT(tc.task_id) FILTER (WHERE tc.archived_at IS NULL AND tc.status = 'BLOCKED') AS blocked_tasks,
       COUNT(tc.task_id) FILTER (WHERE tc.archived_at IS NULL AND tc.status <> 'DONE' AND tc.due_date IS NOT NULL AND tc.due_date < tc.org_today) AS overdue_tasks,
       COUNT(tc.task_id) FILTER (
         WHERE tc.archived_at IS NULL AND tc.status = 'DONE' AND tc.due_date IS NOT NULL
           AND COALESCE(tc.completed_on, tc.org_today) <= tc.due_date
       ) AS on_time_completed_tasks,
       COUNT(tc.task_id) FILTER (
         WHERE tc.archived_at IS NULL AND tc.status = 'DONE' AND tc.due_date IS NOT NULL
       ) AS completed_with_due_tasks,
       COUNT(tc.task_id) FILTER (
         WHERE tc.archived_at IS NULL AND tc.status = 'DONE'
           AND COALESCE(tc.completed_on, tc.org_today) >= (tc.org_today - 6)
       ) AS weekly_throughput,
       COALESCE(ph.approved_hours, 0)::float8 AS approved_hours,
       COALESCE(ph.awaiting_review_hours, 0)::float8 AS awaiting_review_hours
FROM projects p
LEFT JOIN task_completion tc ON tc.project_id = p.id
LEFT JOIN project_hours ph ON ph.project_id = p.id
GROUP BY p.id, p.org_id, p.key, p.name, ph.approved_hours, ph.awaiting_review_hours;
