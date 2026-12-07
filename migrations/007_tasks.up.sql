-- M4: Tasks, assignees (BR-03/04), subtasks (5 levels), checklists, task history, and progress views

CREATE TABLE IF NOT EXISTS tasks (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  seq int NOT NULL,
  parent_id uuid REFERENCES tasks(id) ON DELETE RESTRICT,
  depth int NOT NULL DEFAULT 0 CHECK (depth BETWEEN 0 AND 5),
  milestone_id uuid REFERENCES milestones(id) ON DELETE SET NULL,
  title text NOT NULL,
  description text NOT NULL DEFAULT '',
  priority text NOT NULL DEFAULT 'MEDIUM' CHECK (priority IN ('CRITICAL', 'HIGH', 'MEDIUM', 'LOW')),
  status text NOT NULL DEFAULT 'TODO' CHECK (status IN ('TODO', 'IN_PROGRESS', 'BLOCKED', 'DONE')),
  status_id uuid,
  start_date date,
  due_date date,
  estimate_hours numeric(6,2) CHECK (estimate_hours IS NULL OR estimate_hours >= 0),
  assign_mode text NOT NULL DEFAULT 'SELECTED'
    CHECK (assign_mode IN ('ONE', 'SELECTED', 'TEAM', 'GROUP', 'PROGRAM', 'ROLE', 'PROJECT')),
  source_ref_id uuid,
  include_late_joiners boolean NOT NULL DEFAULT true,
  created_by uuid NOT NULL REFERENCES users(id),
  version int NOT NULL DEFAULT 1,
  archived_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, seq),
  CHECK (parent_id IS NULL OR parent_id <> id),
  CHECK (due_date IS NULL OR start_date IS NULL OR due_date >= start_date)
);

CREATE INDEX IF NOT EXISTS tasks_org_proj_seq_idx ON tasks (org_id, project_id, seq);
CREATE INDEX IF NOT EXISTS tasks_org_status_idx ON tasks (org_id, status) WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS tasks_org_due_idx ON tasks (org_id, due_date) WHERE archived_at IS NULL AND status <> 'DONE';
CREATE INDEX IF NOT EXISTS tasks_parent_idx ON tasks (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS tasks_milestone_idx ON tasks (milestone_id) WHERE milestone_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS tasks_late_joiners_idx
  ON tasks (org_id, assign_mode, source_ref_id)
  WHERE include_late_joiners = true AND archived_at IS NULL AND source_ref_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS task_assignees (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'NOT_STARTED' CHECK (status IN ('NOT_STARTED', 'IN_PROGRESS', 'BLOCKED', 'DONE')),
  progress int NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
  source text NOT NULL CHECK (source IN ('ONE', 'SELECTED', 'TEAM', 'GROUP', 'PROGRAM', 'ROLE', 'PROJECT', 'MANUAL')),
  withdrawn_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (task_id, user_id)
);

CREATE INDEX IF NOT EXISTS task_assignees_user_active_idx
  ON task_assignees (org_id, user_id)
  WHERE withdrawn_at IS NULL;
CREATE INDEX IF NOT EXISTS task_assignees_task_idx ON task_assignees (task_id);

CREATE TABLE IF NOT EXISTS task_checklists (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  title text NOT NULL,
  is_done boolean NOT NULL DEFAULT false,
  position int NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS task_checklists_task_idx ON task_checklists (org_id, task_id, position);

CREATE TABLE IF NOT EXISTS task_history (
  id bigserial PRIMARY KEY,
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  actor_id uuid REFERENCES users(id) ON DELETE SET NULL,
  action text NOT NULL,
  changes jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS task_history_task_idx ON task_history (org_id, task_id, created_at DESC);

-- Computed progress views per SRS Section 9 (never stored)
CREATE OR REPLACE VIEW v_task_progress AS
SELECT t.id AS task_id,
       t.org_id,
       t.project_id,
       COALESCE(ROUND(AVG(ta.progress) FILTER (WHERE ta.withdrawn_at IS NULL), 2), 0)::numeric(5,2) AS assignee_avg_progress,
       COUNT(ta.user_id) FILTER (WHERE ta.withdrawn_at IS NULL) AS active_assignee_count
FROM tasks t
LEFT JOIN task_assignees ta ON ta.task_id = t.id
WHERE t.archived_at IS NULL
GROUP BY t.id, t.org_id, t.project_id;

CREATE OR REPLACE VIEW v_project_progress AS
SELECT p.id AS project_id,
       p.org_id,
       COUNT(t.id) FILTER (WHERE t.archived_at IS NULL) AS total_tasks,
       COUNT(t.id) FILTER (WHERE t.archived_at IS NULL AND t.status = 'DONE') AS completed_tasks,
       CASE
         WHEN COUNT(t.id) FILTER (WHERE t.archived_at IS NULL) = 0 THEN 0::numeric(5,2)
         ELSE ROUND(
           (COUNT(t.id) FILTER (WHERE t.archived_at IS NULL AND t.status = 'DONE')::numeric
           / COUNT(t.id) FILTER (WHERE t.archived_at IS NULL)::numeric) * 100, 2
         )::numeric(5,2)
       END AS percent_complete
FROM projects p
LEFT JOIN tasks t ON t.project_id = p.id
GROUP BY p.id, p.org_id;
