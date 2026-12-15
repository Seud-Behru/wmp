-- Phase 2: Timestamps (start_at, due_at) for projects and tasks

ALTER TABLE projects
  ADD COLUMN IF NOT EXISTS start_at timestamptz,
  ADD COLUMN IF NOT EXISTS due_at timestamptz;

UPDATE projects
SET start_at = COALESCE(start_at, ((start_date::timestamp + time '09:00') AT TIME ZONE 'Africa/Addis_Ababa')),
    due_at = COALESCE(due_at, ((end_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
WHERE (start_date IS NOT NULL AND start_at IS NULL)
   OR (end_date IS NOT NULL AND due_at IS NULL);

ALTER TABLE projects
  DROP CONSTRAINT IF EXISTS projects_window_check,
  ADD CONSTRAINT projects_window_check CHECK (due_at IS NULL OR start_at IS NULL OR due_at > start_at);

CREATE INDEX IF NOT EXISTS projects_org_due_at_idx ON projects (org_id, due_at) WHERE due_at IS NOT NULL;

ALTER TABLE tasks
  ADD COLUMN IF NOT EXISTS start_at timestamptz,
  ADD COLUMN IF NOT EXISTS due_at timestamptz;

UPDATE tasks
SET start_at = COALESCE(start_at, ((start_date::timestamp + time '09:00') AT TIME ZONE 'Africa/Addis_Ababa')),
    due_at = COALESCE(due_at, ((due_date::timestamp + time '17:00') AT TIME ZONE 'Africa/Addis_Ababa'))
WHERE (start_date IS NOT NULL AND start_at IS NULL)
   OR (due_date IS NOT NULL AND due_at IS NULL);

ALTER TABLE tasks
  DROP CONSTRAINT IF EXISTS tasks_window_check,
  ADD CONSTRAINT tasks_window_check CHECK (due_at IS NULL OR start_at IS NULL OR due_at > start_at);

CREATE INDEX IF NOT EXISTS tasks_org_due_at_idx ON tasks (org_id, due_at) WHERE due_at IS NOT NULL;

-- Update KPI views to use due_at < now() and completed_at <= due_at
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
             AND COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE o.timezone)) < now()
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
         COALESCE(t.due_at, ((t.due_date::timestamp + time '17:00') AT TIME ZONE o.timezone)) AS effective_due_at,
         COALESCE(t.start_at, ((t.start_date::timestamp + time '09:00') AT TIME ZONE o.timezone), t.created_at) AS effective_start_at,
         t.archived_at,
         MAX(ta.completed_at) AS max_completed_at,
         (MAX(ta.completed_at) AT TIME ZONE o.timezone)::date AS completed_on,
         (now() AT TIME ZONE o.timezone)::date AS org_today
  FROM tasks t
  JOIN organizations o ON o.id = t.org_id
  LEFT JOIN task_assignees ta ON ta.task_id = t.id AND ta.withdrawn_at IS NULL
  GROUP BY t.id, t.org_id, t.project_id, t.status, t.due_date, t.due_at, t.start_date, t.start_at, t.created_at, t.archived_at, o.timezone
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
       COUNT(tc.task_id) FILTER (WHERE tc.archived_at IS NULL AND tc.status <> 'DONE' AND tc.effective_due_at < now()) AS overdue_tasks,
       COUNT(tc.task_id) FILTER (
         WHERE tc.archived_at IS NULL AND tc.status = 'DONE' AND tc.effective_due_at IS NOT NULL
           AND COALESCE(tc.max_completed_at, now()) <= tc.effective_due_at
       ) AS on_time_completed_tasks,
       COUNT(tc.task_id) FILTER (
         WHERE tc.archived_at IS NULL AND tc.status = 'DONE' AND tc.effective_due_at IS NOT NULL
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
