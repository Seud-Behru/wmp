-- M5: Work logs, time entries, and lockable work periods (FR-LOG-01 to 06, BR-05, AT-04, AT-09 to 11)

CREATE TABLE IF NOT EXISTS work_logs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL,
  user_id uuid NOT NULL,
  log_date date NOT NULL,
  activity text NOT NULL CHECK (char_length(btrim(activity)) >= 20),
  hours numeric(4,2) NOT NULL CHECK (hours >= 0 AND hours <= 24 AND ((hours * 100)::int % 25 = 0)),
  status text NOT NULL CHECK (status IN ('TODO', 'IN_PROGRESS', 'BLOCKED', 'DONE')),
  blockers text NOT NULL DEFAULT '',
  links jsonb NOT NULL DEFAULT '[]'::jsonb,
  version int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, task_id, log_date),
  -- BR-05 & AT-04: only assignees can log work
  FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS work_logs_org_user_date_idx ON work_logs (org_id, user_id, log_date DESC);
CREATE INDEX IF NOT EXISTS work_logs_org_task_idx ON work_logs (org_id, task_id, log_date DESC);

CREATE TABLE IF NOT EXISTS time_entries (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL,
  user_id uuid NOT NULL,
  started_at timestamptz NOT NULL,
  ended_at timestamptz,
  duration_minutes int NOT NULL DEFAULT 0 CHECK (duration_minutes >= 0),
  note text NOT NULL DEFAULT '',
  billable boolean NOT NULL DEFAULT false,
  version int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (ended_at IS NULL OR ended_at >= started_at),
  FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX IF NOT EXISTS time_entries_user_running_uq
  ON time_entries (org_id, user_id)
  WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS time_entries_org_user_idx ON time_entries (org_id, user_id, started_at DESC);

CREATE TABLE IF NOT EXISTS work_periods (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  start_date date NOT NULL,
  end_date date NOT NULL,
  status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'IN_REVIEW', 'FINALIZED')),
  reopen_reason text,
  locked_by uuid REFERENCES users(id) ON DELETE SET NULL,
  locked_at timestamptz,
  version int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (end_date >= start_date),
  CHECK (status <> 'FINALIZED' OR locked_at IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS work_periods_org_dates_idx ON work_periods (org_id, start_date, end_date);
