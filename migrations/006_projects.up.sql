-- M3: Project categories, extended projects, per-project members/roles, milestones, and atomic task counters

CREATE TABLE IF NOT EXISTS project_categories (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS project_categories_org_name_uq
  ON project_categories (org_id, lower(name));
CREATE INDEX IF NOT EXISTS project_categories_org_idx ON project_categories (org_id);

ALTER TABLE projects
  ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS category_id uuid REFERENCES project_categories(id) ON DELETE SET NULL,
  ADD COLUMN IF NOT EXISTS department_id uuid REFERENCES departments(id) ON DELETE SET NULL,
  ADD COLUMN IF NOT EXISTS team_id uuid REFERENCES teams(id) ON DELETE SET NULL,
  ADD COLUMN IF NOT EXISTS visibility text NOT NULL DEFAULT 'TEAM',
  ADD COLUMN IF NOT EXISTS completion_rule text NOT NULL DEFAULT 'ALL_DONE',
  ADD COLUMN IF NOT EXISTS start_date date,
  ADD COLUMN IF NOT EXISTS end_date date,
  ADD COLUMN IF NOT EXISTS archived_at timestamptz,
  ADD COLUMN IF NOT EXISTS version int NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'projects_visibility_chk') THEN
    ALTER TABLE projects
      ADD CONSTRAINT projects_visibility_chk
      CHECK (visibility IN ('PRIVATE', 'TEAM', 'DEPARTMENT', 'COMPANY'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'projects_completion_rule_chk') THEN
    ALTER TABLE projects
      ADD CONSTRAINT projects_completion_rule_chk
      CHECK (completion_rule IN ('ALL_DONE', 'ANY_DONE', 'MANUAL'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'projects_dates_chk') THEN
    ALTER TABLE projects
      ADD CONSTRAINT projects_dates_chk
      CHECK (end_date IS NULL OR start_date IS NULL OR end_date >= start_date);
  END IF;
END $$;

CREATE INDEX IF NOT EXISTS projects_org_status_idx ON projects (org_id, status);
CREATE INDEX IF NOT EXISTS projects_category_idx ON projects (category_id) WHERE category_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS projects_team_idx ON projects (team_id) WHERE team_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS projects_dept_idx ON projects (department_id) WHERE department_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS project_members (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role_id uuid NOT NULL REFERENCES roles(id),
  added_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS project_members_org_idx ON project_members (org_id);
CREATE INDEX IF NOT EXISTS project_members_user_idx ON project_members (user_id);

CREATE TABLE IF NOT EXISTS milestones (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  due_date date,
  status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'COMPLETED', 'ARCHIVED')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS milestones_project_due_idx ON milestones (org_id, project_id, due_date);

-- Atomic sequence counter per project for concurrency-safe task keys (ERP-1, ERP-2, ...)
CREATE TABLE IF NOT EXISTS project_counters (
  project_id uuid PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  last_seq int NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS project_counters_org_idx ON project_counters (org_id);
