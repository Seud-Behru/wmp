DROP TABLE IF EXISTS org_settings;

DROP INDEX IF EXISTS users_org_status_idx;
ALTER TABLE users
  DROP COLUMN IF EXISTS deactivated_at,
  DROP COLUMN IF EXISTS locale,
  DROP COLUMN IF EXISTS job_title,
  DROP COLUMN IF EXISTS phone;

DROP TABLE IF EXISTS program_members;
DROP TABLE IF EXISTS programs;
DROP TABLE IF EXISTS group_members;
DROP TABLE IF EXISTS groups;

DROP INDEX IF EXISTS teams_dept_idx;
DROP INDEX IF EXISTS teams_org_name_uq;
ALTER TABLE teams
  DROP COLUMN IF EXISTS updated_at,
  DROP COLUMN IF EXISTS archived_at,
  DROP COLUMN IF EXISTS description,
  DROP COLUMN IF EXISTS department_id;

DROP TABLE IF EXISTS department_members;
DROP TABLE IF EXISTS departments;
