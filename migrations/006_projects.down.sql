DROP TABLE IF EXISTS project_counters;
DROP TABLE IF EXISTS milestones;
DROP TABLE IF EXISTS project_members;

DROP INDEX IF EXISTS projects_dept_idx;
DROP INDEX IF EXISTS projects_team_idx;
DROP INDEX IF EXISTS projects_category_idx;
DROP INDEX IF EXISTS projects_org_status_idx;

ALTER TABLE projects
  DROP CONSTRAINT IF EXISTS projects_dates_chk,
  DROP CONSTRAINT IF EXISTS projects_completion_rule_chk,
  DROP CONSTRAINT IF EXISTS projects_visibility_chk;

ALTER TABLE projects
  DROP COLUMN IF EXISTS updated_at,
  DROP COLUMN IF EXISTS version,
  DROP COLUMN IF EXISTS archived_at,
  DROP COLUMN IF EXISTS end_date,
  DROP COLUMN IF EXISTS start_date,
  DROP COLUMN IF EXISTS completion_rule,
  DROP COLUMN IF EXISTS visibility,
  DROP COLUMN IF EXISTS team_id,
  DROP COLUMN IF EXISTS department_id,
  DROP COLUMN IF EXISTS category_id,
  DROP COLUMN IF EXISTS description;

DROP TABLE IF EXISTS project_categories;
