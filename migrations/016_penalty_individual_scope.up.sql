-- 016: Add INDIVIDUAL (USER) and DEPARTMENT scopes to penalty_policies, plus DEPARTMENT_HEAD permissions.

ALTER TABLE penalty_policies
  ADD COLUMN IF NOT EXISTS target_user_id uuid REFERENCES users(id);

DO $$
DECLARE
  c record;
BEGIN
  FOR c IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'penalty_policies'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%applies_to_type%'
  LOOP
    EXECUTE format('ALTER TABLE penalty_policies DROP CONSTRAINT IF EXISTS %I', c.conname);
  END LOOP;
END $$;

UPDATE penalty_policies
SET applies_to_type = 'ORG'
WHERE applies_to_type = 'ORGANIZATION';

ALTER TABLE penalty_policies
  ADD CONSTRAINT penalty_policies_applies_to_type_chk
    CHECK (applies_to_type IN ('ORG', 'ORGANIZATION', 'DEPARTMENT', 'TEAM', 'USER', 'PROJECT', 'PROGRAM')),
  ADD CONSTRAINT penalty_policies_target_chk
    CHECK (
      (applies_to_type IN ('ORG', 'ORGANIZATION') AND applies_to_id IS NULL AND target_user_id IS NULL) OR
      (applies_to_type = 'USER' AND target_user_id IS NOT NULL AND applies_to_id IS NULL) OR
      (applies_to_type IN ('DEPARTMENT', 'TEAM', 'PROJECT', 'PROGRAM') AND applies_to_id IS NOT NULL AND target_user_id IS NULL)
    );

CREATE INDEX IF NOT EXISTS penalty_policies_org_target_user_idx
  ON penalty_policies (org_id, target_user_id)
  WHERE target_user_id IS NOT NULL;

INSERT INTO role_permissions (role_id, permission_id, scope_type)
SELECT r.id, p.id, 'DEPARTMENT'
FROM roles r
JOIN permissions p ON p.resource = 'penalty_policies' AND p.action IN ('read', 'create', 'update')
WHERE r.name = 'DEPARTMENT_HEAD'
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, scope_type)
SELECT r.id, p.id, 'DEPARTMENT'
FROM roles r
JOIN permissions p ON p.resource IN ('departments', 'teams', 'users') AND p.action = 'read'
WHERE r.name = 'DEPARTMENT_HEAD'
ON CONFLICT DO NOTHING;
