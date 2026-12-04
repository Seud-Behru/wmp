DROP TABLE IF EXISTS audit_log;

DROP INDEX IF EXISTS projects_owner_idx;
DROP INDEX IF EXISTS projects_org_idx;
DROP INDEX IF EXISTS teams_org_idx;
DROP INDEX IF EXISTS users_manager_idx;
DROP INDEX IF EXISTS users_org_idx;
DROP INDEX IF EXISTS team_members_org_idx;
DROP INDEX IF EXISTS team_members_user_idx;

ALTER TABLE team_members DROP COLUMN IF EXISTS org_id;
ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_status_chk;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_status_chk;
