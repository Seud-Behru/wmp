-- 017 down: Revert optional department_id and expanded invite role check.

DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM invitations
    WHERE department_id IS NULL
       OR role NOT IN ('ADMIN', 'DEPARTMENT_HEAD', 'TEAM_LEADER', 'EMPLOYEE', 'INTERN')
  ) THEN
    RAISE EXCEPTION 'Cannot roll back invitation migration while invitations require the expanded role or optional department schema';
  END IF;
END $$;

ALTER TABLE invitations
  DROP CONSTRAINT IF EXISTS invitations_dept_required_chk,
  DROP CONSTRAINT IF EXISTS invitations_role_chk,
  DROP CONSTRAINT IF EXISTS invitations_team_required_chk,
  DROP CONSTRAINT IF EXISTS invitations_team_department_chk;

ALTER TABLE invitations
  ALTER COLUMN department_id SET NOT NULL;

ALTER TABLE invitations
  DROP CONSTRAINT IF EXISTS invitations_role_check;

ALTER TABLE invitations
  ADD CONSTRAINT invitations_role_check
    CHECK (role IN ('ADMIN', 'DEPARTMENT_HEAD', 'TEAM_LEADER', 'EMPLOYEE', 'INTERN'));
