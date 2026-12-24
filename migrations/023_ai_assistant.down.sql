-- 023 down: Revert AI Assistant tables and opt-out columns.

ALTER TABLE projects
  DROP COLUMN IF EXISTS no_external_ai;

ALTER TABLE users
  DROP COLUMN IF EXISTS ai_opt_out;

DROP INDEX IF EXISTS idx_ai_proposals_expires_at;
DROP INDEX IF EXISTS idx_ai_proposals_org_user_status;
DROP TABLE IF EXISTS ai_proposals;

DROP INDEX IF EXISTS idx_ai_requests_org_user_created;
DROP INDEX IF EXISTS idx_ai_requests_org_created;
DROP TABLE IF EXISTS ai_requests;

DROP TABLE IF EXISTS ai_settings;
