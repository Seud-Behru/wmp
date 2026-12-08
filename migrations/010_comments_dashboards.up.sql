-- M6: Task comments with @mentions and computed KPI SQL views (FR-COL-01, 02; FR-DSH-01, 04; SRS 9)

CREATE TABLE IF NOT EXISTS task_comments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  parent_id uuid REFERENCES task_comments(id) ON DELETE CASCADE,
  body text NOT NULL CHECK (char_length(btrim(body)) >= 1 AND char_length(body) <= 4000),
  mentions jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS task_comments_task_idx ON task_comments (org_id, task_id, created_at ASC);
CREATE INDEX IF NOT EXISTS task_comments_parent_idx ON task_comments (parent_id) WHERE parent_id IS NOT NULL;

CREATE OR REPLACE VIEW v_project_kpis AS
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
       ) AS weekly_throughput
FROM projects p
LEFT JOIN task_completion tc ON tc.project_id = p.id
GROUP BY p.id, p.org_id, p.key, p.name;

CREATE OR REPLACE VIEW v_personal_kpis AS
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
GROUP BY u.org_id, u.id;
