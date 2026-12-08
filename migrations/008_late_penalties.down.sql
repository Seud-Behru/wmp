DROP VIEW IF EXISTS v_daily_final_scores;
DROP VIEW IF EXISTS v_task_final_scores;
DROP VIEW IF EXISTS v_daily_totals;

DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS user_absences;
DROP TABLE IF EXISTS task_extensions;
DROP TABLE IF EXISTS task_dependencies;
DROP TABLE IF EXISTS evaluation_visibility_policies;
DROP TABLE IF EXISTS score_adjustments;
DROP TABLE IF EXISTS score_entries;
DROP TABLE IF EXISTS scoring_models;
DROP TABLE IF EXISTS penalty_policies;

DELETE FROM role_permissions
WHERE permission_id IN (SELECT id FROM permissions WHERE resource = 'penalty_policies');
DELETE FROM permissions WHERE resource = 'penalty_policies';

DROP INDEX IF EXISTS task_assignees_completed_idx;
ALTER TABLE task_assignees DROP COLUMN IF EXISTS completed_at;
