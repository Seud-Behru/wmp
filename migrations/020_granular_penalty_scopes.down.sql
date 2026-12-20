DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM penalty_policies
    WHERE applies_to_type IN ('TASK', 'ACTIVITY')
       OR (applies_to_type = 'USER' AND (project_id IS NOT NULL OR task_id IS NOT NULL))
       OR max_penalty IS NULL
  ) THEN
    RAISE EXCEPTION 'Cannot roll back granular penalty scopes while task/activity/contextual policies or uncapped policies exist';
  END IF;
END $$;

DROP INDEX IF EXISTS penalty_policies_org_activity_idx;
DROP INDEX IF EXISTS penalty_policies_org_task_idx;
DROP INDEX IF EXISTS penalty_policies_org_project_idx;

ALTER TABLE penalty_policies
  DROP CONSTRAINT IF EXISTS penalty_policies_max_penalty_chk,
  DROP CONSTRAINT IF EXISTS penalty_policies_target_chk,
  DROP CONSTRAINT IF EXISTS penalty_policies_applies_to_type_chk,
  DROP COLUMN IF EXISTS task_id,
  DROP COLUMN IF EXISTS project_id,
  ALTER COLUMN max_penalty SET NOT NULL;

ALTER TABLE penalty_policies
  ADD CONSTRAINT penalty_policies_applies_to_type_chk
    CHECK (applies_to_type IN ('ORG', 'ORGANIZATION', 'DEPARTMENT', 'TEAM', 'USER', 'PROJECT', 'PROGRAM')),
  ADD CONSTRAINT penalty_policies_target_chk
    CHECK (
      (applies_to_type IN ('ORG', 'ORGANIZATION') AND applies_to_id IS NULL AND target_user_id IS NULL) OR
      (applies_to_type = 'USER' AND target_user_id IS NOT NULL AND applies_to_id IS NULL) OR
      (applies_to_type IN ('DEPARTMENT', 'TEAM', 'PROJECT', 'PROGRAM') AND applies_to_id IS NOT NULL AND target_user_id IS NULL)
    );
