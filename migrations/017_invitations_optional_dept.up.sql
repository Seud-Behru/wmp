-- 017: Allow optional department_id on invitations (e.g. ADMIN) and expand allowed invite roles (all system roles except OWNER).

ALTER TABLE invitations
  ALTER COLUMN department_id DROP NOT NULL;

DO $$
DECLARE
  c record;
BEGIN
  FOR c IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'invitations'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) ILIKE '%role%'
  LOOP
    EXECUTE format('ALTER TABLE invitations DROP CONSTRAINT IF EXISTS %I', c.conname);
  END LOOP;
END $$;

-- A previous attempt may have completed some DDL before the migration was marked dirty.
ALTER TABLE invitations
  DROP CONSTRAINT IF EXISTS invitations_team_department_chk;

ALTER TABLE invitations
  ADD CONSTRAINT invitations_role_chk
    CHECK (role IN ('ADMIN', 'MANAGER', 'DEPARTMENT_HEAD', 'TEAM_LEAD', 'TEAM_LEADER', 'MEMBER', 'EMPLOYEE', 'INTERN', 'GUEST', 'VIEWER')),
  ADD CONSTRAINT invitations_dept_required_chk
    CHECK (role IN ('ADMIN', 'GUEST', 'VIEWER') OR department_id IS NOT NULL) NOT VALID,
  ADD CONSTRAINT invitations_team_required_chk
    CHECK (role NOT IN ('TEAM_LEAD', 'TEAM_LEADER') OR team_id IS NOT NULL) NOT VALID,
  ADD CONSTRAINT invitations_team_department_chk
    CHECK (team_id IS NULL OR department_id IS NOT NULL);
