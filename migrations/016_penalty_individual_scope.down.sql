-- 016 down: Revert INDIVIDUAL (USER) and DEPARTMENT scopes from penalty_policies.

DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM penalty_policies
    WHERE applies_to_type IN ('USER', 'DEPARTMENT')
  ) THEN
    RAISE EXCEPTION 'Cannot roll back penalty scope migration while USER or DEPARTMENT policies exist; migrate or remove those policies first';
  END IF;
END $$;

DELETE FROM role_permissions
WHERE role_id = (SELECT id FROM roles WHERE name = 'DEPARTMENT_HEAD' LIMIT 1)
  AND permission_id IN (SELECT id FROM permissions WHERE resource = 'penalty_policies');

DROP INDEX IF EXISTS penalty_policies_org_target_user_idx;

ALTER TABLE penalty_policies
  DROP CONSTRAINT IF EXISTS penalty_policies_target_chk,
  DROP CONSTRAINT IF EXISTS penalty_policies_applies_to_type_chk;

UPDATE penalty_policies
SET applies_to_type = 'ORGANIZATION'
WHERE applies_to_type = 'ORG';

ALTER TABLE penalty_policies
  DROP COLUMN IF EXISTS target_user_id;

ALTER TABLE penalty_policies
  ADD CONSTRAINT penalty_policies_applies_to_type_check
    CHECK (applies_to_type IN ('ORGANIZATION', 'PROJECT', 'TEAM', 'PROGRAM')),
  ADD CONSTRAINT penalty_policies_check
    CHECK (
      (applies_to_type = 'ORGANIZATION' AND applies_to_id IS NULL) OR
      (applies_to_type <> 'ORGANIZATION' AND applies_to_id IS NOT NULL)
    );
