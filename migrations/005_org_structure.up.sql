-- M2: Organization structure (departments tree, teams, groups, programs, user profiles & settings)

CREATE TABLE IF NOT EXISTS departments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  parent_id uuid REFERENCES departments(id) ON DELETE RESTRICT,
  name text NOT NULL,
  head_id uuid REFERENCES users(id) ON DELETE SET NULL,
  archived_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE UNIQUE INDEX IF NOT EXISTS departments_org_parent_name_uq
  ON departments (org_id, COALESCE(parent_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name))
  WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS departments_org_idx ON departments (org_id);
CREATE INDEX IF NOT EXISTS departments_parent_idx ON departments (parent_id) WHERE parent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS department_members (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  department_id uuid NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  added_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (department_id, user_id)
);
CREATE INDEX IF NOT EXISTS department_members_org_idx ON department_members (org_id);
CREATE INDEX IF NOT EXISTS department_members_user_idx ON department_members (user_id);

-- Extend teams with department link and lifecycle timestamps
ALTER TABLE teams
  ADD COLUMN IF NOT EXISTS department_id uuid REFERENCES departments(id) ON DELETE SET NULL,
  ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS archived_at timestamptz,
  ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();

CREATE UNIQUE INDEX IF NOT EXISTS teams_org_name_uq
  ON teams (org_id, lower(name))
  WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS teams_dept_idx ON teams (department_id) WHERE department_id IS NOT NULL;

-- Ad-hoc user groups (FR-ORG-06)
CREATE TABLE IF NOT EXISTS groups (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  archived_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS groups_org_name_uq
  ON groups (org_id, lower(name))
  WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS groups_org_idx ON groups (org_id);

CREATE TABLE IF NOT EXISTS group_members (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  group_id uuid NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  added_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX IF NOT EXISTS group_members_org_idx ON group_members (org_id);
CREATE INDEX IF NOT EXISTS group_members_user_idx ON group_members (user_id);

-- Time-boxed programs such as internship cohorts (FR-ORG-07)
CREATE TABLE IF NOT EXISTS programs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  start_date date NOT NULL,
  end_date date NOT NULL,
  status text NOT NULL DEFAULT 'PLANNED' CHECK (status IN ('PLANNED', 'ACTIVE', 'COMPLETED', 'ARCHIVED')),
  archived_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (end_date >= start_date)
);
CREATE UNIQUE INDEX IF NOT EXISTS programs_org_name_uq
  ON programs (org_id, lower(name))
  WHERE archived_at IS NULL;
CREATE INDEX IF NOT EXISTS programs_org_idx ON programs (org_id);
CREATE INDEX IF NOT EXISTS programs_dates_idx ON programs (org_id, start_date, end_date);

CREATE TABLE IF NOT EXISTS program_members (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  program_id uuid NOT NULL REFERENCES programs(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  added_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (program_id, user_id)
);
CREATE INDEX IF NOT EXISTS program_members_org_idx ON program_members (org_id);
CREATE INDEX IF NOT EXISTS program_members_user_idx ON program_members (user_id);

-- Extend users profile & deactivation fields (FR-ORG-04, FR-ORG-08)
ALTER TABLE users
  ADD COLUMN IF NOT EXISTS phone text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS job_title text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS locale text NOT NULL DEFAULT 'en',
  ADD COLUMN IF NOT EXISTS deactivated_at timestamptz;

CREATE INDEX IF NOT EXISTS users_org_status_idx ON users (org_id, status);

-- Organization calendar and work-log window settings (FR-ORG-01, FR-ORG-10, FR-LOG-02)
CREATE TABLE IF NOT EXISTS org_settings (
  org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  work_days int[] NOT NULL DEFAULT '{1,2,3,4,5}',
  holidays date[] NOT NULL DEFAULT '{}',
  log_edit_window_days int NOT NULL DEFAULT 7 CHECK (log_edit_window_days >= 0),
  log_backfill_days int NOT NULL DEFAULT 7 CHECK (log_backfill_days >= 0),
  updated_at timestamptz NOT NULL DEFAULT now()
);
