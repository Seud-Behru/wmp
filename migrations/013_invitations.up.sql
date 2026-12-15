-- Phase 1: Invitation-only onboarding and target 5-role RBAC seeding (reversible, keeps existing data)

-- Seed target system roles alongside existing SRS roles
INSERT INTO roles (id, org_id, name, description, is_system) VALUES
  ('00000000-0000-0000-0000-000000000108', NULL, 'DEPARTMENT_HEAD', 'Manages teams, projects, tasks, invitations, and logs inside their department', true),
  ('00000000-0000-0000-0000-000000000109', NULL, 'TEAM_LEADER', 'Plans, assigns, and reviews team tasks and intern work logs', true),
  ('00000000-0000-0000-0000-000000000110', NULL, 'EMPLOYEE', 'Updates own tasks, logs work, comments, and views personal dashboards', true),
  ('00000000-0000-0000-0000-000000000111', NULL, 'INTERN', 'Logs work for review on joined projects and updates assigned tasks', true)
ON CONFLICT DO NOTHING;

-- Seed invitation permissions
INSERT INTO permissions (resource, action, description) VALUES
  ('invitations', 'create', 'Create user invitations'),
  ('invitations', 'read', 'List invitations'),
  ('invitations', 'update', 'Resend invitations'),
  ('invitations', 'delete', 'Revoke invitations')
ON CONFLICT (resource, action) DO NOTHING;

-- OWNER and ADMIN receive full invitation permissions across the organization
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'ORGANIZATION'
FROM roles r
JOIN permissions p ON p.resource = 'invitations'
WHERE r.is_system = true AND r.name IN ('OWNER', 'ADMIN')
ON CONFLICT DO NOTHING;

-- DEPARTMENT_HEAD permissions (department scope)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000108', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('roles', 'read', 'ORGANIZATION'),
  ('invitations', 'create', 'DEPARTMENT'),
  ('invitations', 'read', 'DEPARTMENT'),
  ('invitations', 'update', 'DEPARTMENT'),
  ('invitations', 'delete', 'DEPARTMENT'),
  ('users', 'create', 'DEPARTMENT'),
  ('users', 'read', 'ORGANIZATION'),
  ('users', 'update', 'DEPARTMENT'),
  ('teams', 'create', 'DEPARTMENT'),
  ('teams', 'read', 'ORGANIZATION'),
  ('teams', 'update', 'DEPARTMENT'),
  ('teams', 'delete', 'DEPARTMENT'),
  ('projects', 'create', 'DEPARTMENT'),
  ('projects', 'read', 'DEPARTMENT'),
  ('projects', 'update', 'DEPARTMENT'),
  ('projects', 'delete', 'DEPARTMENT'),
  ('tasks', 'create', 'DEPARTMENT'),
  ('tasks', 'read', 'DEPARTMENT'),
  ('tasks', 'update', 'DEPARTMENT'),
  ('tasks', 'delete', 'DEPARTMENT'),
  ('work_logs', 'create', 'OWN'),
  ('work_logs', 'read', 'DEPARTMENT'),
  ('work_logs', 'update', 'DEPARTMENT'),
  ('evaluations', 'create', 'DEPARTMENT'),
  ('evaluations', 'read', 'DEPARTMENT'),
  ('evaluations', 'update', 'DEPARTMENT'),
  ('reports', 'create', 'DEPARTMENT'),
  ('reports', 'read', 'DEPARTMENT'),
  ('reports', 'update', 'DEPARTMENT')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- Also grant invitations permissions to legacy MANAGER role at DEPARTMENT scope
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000103', p.id, 'DEPARTMENT'
FROM permissions p
WHERE p.resource = 'invitations'
ON CONFLICT DO NOTHING;

-- TEAM_LEADER permissions (team scope; no invitations, no role changes)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000109', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('users', 'read', 'TEAM'),
  ('teams', 'read', 'TEAM'),
  ('teams', 'update', 'TEAM'),
  ('projects', 'read', 'TEAM'),
  ('projects', 'update', 'TEAM'),
  ('tasks', 'create', 'TEAM'),
  ('tasks', 'read', 'TEAM'),
  ('tasks', 'update', 'TEAM'),
  ('tasks', 'delete', 'TEAM'),
  ('work_logs', 'create', 'OWN'),
  ('work_logs', 'read', 'TEAM'),
  ('work_logs', 'update', 'TEAM'),
  ('evaluations', 'create', 'TEAM'),
  ('reports', 'read', 'TEAM')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- EMPLOYEE permissions (own + joined projects)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000110', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('users', 'read', 'ORGANIZATION'),
  ('teams', 'read', 'ORGANIZATION'),
  ('projects', 'read', 'PROJECT'),
  ('tasks', 'create', 'PROJECT'),
  ('tasks', 'read', 'PROJECT'),
  ('tasks', 'update', 'OWN'),
  ('work_logs', 'create', 'OWN'),
  ('work_logs', 'read', 'OWN'),
  ('work_logs', 'update', 'OWN'),
  ('reports', 'read', 'OWN')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- INTERN permissions (own + joined projects; no project creation, no reports)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000111', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('users', 'read', 'ORGANIZATION'),
  ('teams', 'read', 'ORGANIZATION'),
  ('projects', 'read', 'PROJECT'),
  ('tasks', 'read', 'PROJECT'),
  ('tasks', 'update', 'OWN'),
  ('work_logs', 'create', 'OWN'),
  ('work_logs', 'read', 'OWN'),
  ('work_logs', 'update', 'OWN')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- Invitations table (SHA-256 token_hash only, org_id isolated)
CREATE TABLE IF NOT EXISTS invitations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  email text NOT NULL CHECK (email = lower(email)),
  role text NOT NULL CHECK (role IN ('ADMIN', 'DEPARTMENT_HEAD', 'TEAM_LEADER', 'EMPLOYEE', 'INTERN')),
  department_id uuid NOT NULL REFERENCES departments(id) ON DELETE RESTRICT,
  team_id uuid REFERENCES teams(id) ON DELETE SET NULL,
  invited_by uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
  token_hash text NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL,
  accepted_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS invitations_org_email_idx ON invitations (org_id, lower(email));
CREATE INDEX IF NOT EXISTS invitations_org_created_idx ON invitations (org_id, created_at DESC);
CREATE INDEX IF NOT EXISTS invitations_dept_idx ON invitations (department_id);
CREATE INDEX IF NOT EXISTS invitations_org_status_idx ON invitations (org_id, accepted_at, revoked_at, expires_at);
