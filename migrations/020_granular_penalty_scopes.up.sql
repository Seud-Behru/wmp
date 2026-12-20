-- Expand penalty policy scopes to projects, tasks, activities, and contextual USER policies.
ALTER TABLE penalty_policies
  ALTER COLUMN max_penalty DROP NOT NULL,
  ADD COLUMN IF NOT EXISTS target_user_id uuid REFERENCES users(id),
  ADD COLUMN IF NOT EXISTS project_id uuid REFERENCES projects(id) ON DELETE CASCADE,
  ADD COLUMN IF NOT EXISTS task_id uuid REFERENCES tasks(id) ON DELETE CASCADE;

UPDATE penalty_policies
SET applies_to_type = 'ORG'
WHERE applies_to_type IN ('ORGANIZATION', 'ORG');

UPDATE penalty_policies
SET project_id = applies_to_id
WHERE applies_to_type = 'PROJECT' AND project_id IS NULL;

DO $$
DECLARE
  c record;
BEGIN
  FOR c IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'penalty_policies'::regclass
      AND contype = 'c'
      AND (
        pg_get_constraintdef(oid) ILIKE '%applies_to_type%'
        OR pg_get_constraintdef(oid) ILIKE '%applies_to_id%'
        OR pg_get_constraintdef(oid) ILIKE '%target_user_id%'
      )
  LOOP
    EXECUTE format('ALTER TABLE penalty_policies DROP CONSTRAINT IF EXISTS %I', c.conname);
  END LOOP;
END $$;

ALTER TABLE penalty_policies
  ADD CONSTRAINT penalty_policies_applies_to_type_chk
    CHECK (applies_to_type IN ('ORG', 'DEPARTMENT', 'TEAM', 'USER', 'PROJECT', 'TASK', 'ACTIVITY')),
  ADD CONSTRAINT penalty_policies_target_chk
    CHECK (
      (applies_to_type = 'ORG' AND applies_to_id IS NULL AND target_user_id IS NULL AND project_id IS NULL AND task_id IS NULL) OR
      (applies_to_type = 'USER' AND applies_to_id IS NULL AND target_user_id IS NOT NULL AND
        (task_id IS NULL OR project_id IS NOT NULL)) OR
      (applies_to_type IN ('DEPARTMENT', 'TEAM') AND applies_to_id IS NOT NULL AND target_user_id IS NULL AND project_id IS NULL AND task_id IS NULL) OR
      (applies_to_type = 'PROJECT' AND applies_to_id IS NOT NULL AND applies_to_id = project_id AND target_user_id IS NULL AND task_id IS NULL) OR
      (applies_to_type = 'TASK' AND applies_to_id IS NOT NULL AND applies_to_id = task_id AND target_user_id IS NULL AND project_id IS NOT NULL) OR
      (applies_to_type = 'ACTIVITY' AND applies_to_id IS NOT NULL AND target_user_id IS NULL AND project_id IS NOT NULL AND task_id IS NOT NULL)
    ),
  ADD CONSTRAINT penalty_policies_max_penalty_chk
    CHECK (max_penalty IS NULL OR (max_penalty >= 0 AND max_penalty >= amount));

CREATE INDEX IF NOT EXISTS penalty_policies_org_project_idx
  ON penalty_policies (org_id, project_id)
  WHERE project_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS penalty_policies_org_task_idx
  ON penalty_policies (org_id, task_id)
  WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS penalty_policies_org_activity_idx
  ON penalty_policies (org_id, applies_to_id)
  WHERE applies_to_type = 'ACTIVITY';
