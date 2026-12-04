CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Enforce valid user and project statuses (FR-ORG-08, FR-PRJ-01)
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'users_status_chk') THEN
    ALTER TABLE users
      ADD CONSTRAINT users_status_chk
      CHECK (status IN ('INVITED', 'ACTIVE', 'ON_LEAVE', 'DEACTIVATED'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'projects_status_chk') THEN
    ALTER TABLE projects
      ADD CONSTRAINT projects_status_chk
      CHECK (status IN ('PLANNED', 'ACTIVE', 'ON_HOLD', 'COMPLETED', 'ARCHIVED'));
  END IF;
END $$;

-- Enforce org_id isolation on team_members (BR-01, SRS 6.3) and add reverse index
ALTER TABLE team_members
  ADD COLUMN IF NOT EXISTS org_id uuid REFERENCES organizations(id);

UPDATE team_members tm
SET org_id = t.org_id
FROM teams t
WHERE tm.team_id = t.id AND tm.org_id IS NULL;

ALTER TABLE team_members
  ALTER COLUMN org_id SET NOT NULL;

CREATE INDEX IF NOT EXISTS team_members_user_idx ON team_members (user_id);
CREATE INDEX IF NOT EXISTS team_members_org_idx ON team_members (org_id);

-- Lookup / foreign-key indexes for baseline tables (NFR-SCAL-01)
CREATE INDEX IF NOT EXISTS users_org_idx ON users (org_id);
CREATE INDEX IF NOT EXISTS users_manager_idx ON users (manager_id) WHERE manager_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS teams_org_idx ON teams (org_id);
CREATE INDEX IF NOT EXISTS projects_org_idx ON projects (org_id);
CREATE INDEX IF NOT EXISTS projects_owner_idx ON projects (owner_id) WHERE owner_id IS NOT NULL;

-- Append-only audit log (BR-08, FR-AUD-01, FR-AUD-02, SRS 7.2)
CREATE TABLE IF NOT EXISTS audit_log (
  id bigserial PRIMARY KEY,
  at timestamptz NOT NULL DEFAULT now(),
  org_id uuid REFERENCES organizations(id),
  user_id uuid REFERENCES users(id),
  channel text NOT NULL DEFAULT 'web' CHECK (channel IN ('web', 'telegram', 'ai', 'api', 'system')),
  action text NOT NULL,
  entity text NOT NULL,
  entity_id text,
  before jsonb,
  after jsonb,
  ip inet,
  request_id text
);
CREATE INDEX IF NOT EXISTS audit_log_org_at_idx ON audit_log (org_id, at DESC);
CREATE INDEX IF NOT EXISTS audit_log_user_at_idx ON audit_log (user_id, at DESC);
CREATE INDEX IF NOT EXISTS audit_log_entity_idx ON audit_log (entity, entity_id);
