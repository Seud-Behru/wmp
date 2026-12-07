-- M1: Roles, permissions, scoped role grants, and SRS 3.3 default matrix (FR-RBAC-01 to 06, BR-01)

CREATE TABLE IF NOT EXISTS roles (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  is_system boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (is_system = true OR org_id IS NOT NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS roles_org_name_uq
  ON roles (COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::uuid), upper(name));
CREATE INDEX IF NOT EXISTS roles_org_idx ON roles (org_id) WHERE org_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS permissions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  resource text NOT NULL,
  action text NOT NULL,
  description text NOT NULL DEFAULT '',
  UNIQUE (resource, action)
);

CREATE TABLE IF NOT EXISTS role_permissions (
  role_id uuid NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  permission_id uuid NOT NULL REFERENCES permissions(id) ON DELETE CASCADE,
  scope text NOT NULL CHECK (scope IN ('ORGANIZATION', 'DEPARTMENT', 'TEAM', 'PROJECT', 'OWN')),
  PRIMARY KEY (role_id, permission_id)
);

CREATE INDEX IF NOT EXISTS role_permissions_perm_idx ON role_permissions (permission_id);

CREATE TABLE IF NOT EXISTS user_roles (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role_id uuid NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  scope_type text NOT NULL DEFAULT 'ORGANIZATION'
    CHECK (scope_type IN ('ORGANIZATION', 'DEPARTMENT', 'TEAM', 'PROJECT')),
  scope_id uuid,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS user_roles_unique_grant_uq
  ON user_roles (
    org_id,
    user_id,
    role_id,
    scope_type,
    COALESCE(scope_id, '00000000-0000-0000-0000-000000000000'::uuid)
  );
CREATE INDEX IF NOT EXISTS user_roles_user_idx ON user_roles (org_id, user_id);
CREATE INDEX IF NOT EXISTS user_roles_role_idx ON user_roles (role_id);

-- Seed the 7 built-in SRS roles (FR-RBAC-01)
INSERT INTO roles (id, org_id, name, description, is_system) VALUES
  ('00000000-0000-0000-0000-000000000101', NULL, 'OWNER', 'Organization owner with full access', true),
  ('00000000-0000-0000-0000-000000000102', NULL, 'ADMIN', 'Organization administrator with full operational access', true),
  ('00000000-0000-0000-0000-000000000103', NULL, 'MANAGER', 'Department head or project manager', true),
  ('00000000-0000-0000-0000-000000000104', NULL, 'TEAM_LEAD', 'Plans and assigns work for their team', true),
  ('00000000-0000-0000-0000-000000000105', NULL, 'MEMBER', 'Employee, intern or contractor', true),
  ('00000000-0000-0000-0000-000000000106', NULL, 'GUEST', 'External person with access to explicitly shared items only', true),
  ('00000000-0000-0000-0000-000000000107', NULL, 'VIEWER', 'Executive with read-only access to aggregated reports', true)
ON CONFLICT DO NOTHING;

-- Seed granular resource/action permissions covering SRS 3.3
INSERT INTO permissions (resource, action, description) VALUES
  ('organization', 'create', 'Create organization units or settings'),
  ('organization', 'read', 'Read organization settings'),
  ('organization', 'update', 'Update organization settings'),
  ('organization', 'delete', 'Delete organization settings'),

  ('roles', 'create', 'Create custom roles'),
  ('roles', 'read', 'Read roles and permissions'),
  ('roles', 'update', 'Update roles and assign user roles'),
  ('roles', 'delete', 'Delete custom roles'),

  ('users', 'create', 'Create or invite users'),
  ('users', 'read', 'Read people directory'),
  ('users', 'update', 'Update or deactivate users'),
  ('users', 'delete', 'Remove users'),

  ('teams', 'create', 'Create teams, groups, departments, programs'),
  ('teams', 'read', 'Read teams, groups, departments, programs'),
  ('teams', 'update', 'Update teams, groups, departments, programs'),
  ('teams', 'delete', 'Delete or remove members from teams/groups/programs'),

  ('projects', 'create', 'Create projects'),
  ('projects', 'read', 'Read projects'),
  ('projects', 'update', 'Update projects, members, and milestones'),
  ('projects', 'delete', 'Archive or delete projects'),

  ('tasks', 'create', 'Create tasks'),
  ('tasks', 'read', 'Read tasks'),
  ('tasks', 'update', 'Update tasks, assignees, and checklists'),
  ('tasks', 'delete', 'Archive or delete tasks'),

  ('work_logs', 'create', 'Create work logs and time entries'),
  ('work_logs', 'read', 'Read work logs and time entries'),
  ('work_logs', 'update', 'Update work logs or lock periods'),
  ('work_logs', 'delete', 'Delete work logs'),

  ('evaluations', 'create', 'Create evaluations and scores'),
  ('evaluations', 'read', 'Read confidential evaluation data'),
  ('evaluations', 'update', 'Update evaluations and scores'),
  ('evaluations', 'delete', 'Delete evaluations'),

  ('reports', 'create', 'Create reports'),
  ('reports', 'read', 'Read dashboards and reports'),
  ('reports', 'update', 'Update reports'),
  ('reports', 'delete', 'Delete reports'),

  ('audit_log', 'read', 'Read append-only audit log')
ON CONFLICT (resource, action) DO NOTHING;

-- Helper mapping for OWNER and ADMIN: full CRUD / read on all resources at ORGANIZATION scope
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'ORGANIZATION'
FROM roles r
CROSS JOIN permissions p
WHERE r.name IN ('OWNER', 'ADMIN') AND r.is_system = true
ON CONFLICT DO NOTHING;

-- MANAGER permissions per SRS 3.3 (scoped to DEPARTMENT/TEAM/PROJECT where applicable)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000103', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('roles', 'read', 'ORGANIZATION'),
  ('users', 'create', 'DEPARTMENT'),
  ('users', 'read', 'ORGANIZATION'),
  ('users', 'update', 'DEPARTMENT'),
  ('teams', 'create', 'DEPARTMENT'),
  ('teams', 'read', 'ORGANIZATION'),
  ('teams', 'update', 'DEPARTMENT'),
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
  ('reports', 'update', 'DEPARTMENT'),
  ('audit_log', 'read', 'DEPARTMENT')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- TEAM_LEAD permissions per SRS 3.3
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000104', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('users', 'read', 'TEAM'),
  ('users', 'update', 'TEAM'),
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
  ('work_logs', 'update', 'OWN'),
  ('reports', 'read', 'TEAM')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- MEMBER permissions per SRS 3.3
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000105', p.id, v.scope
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

-- GUEST permissions per SRS 3.3 (shared items only, no people directory)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000106', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('projects', 'read', 'PROJECT'),
  ('tasks', 'read', 'PROJECT'),
  ('tasks', 'update', 'PROJECT'),
  ('work_logs', 'create', 'OWN'),
  ('work_logs', 'read', 'OWN'),
  ('work_logs', 'update', 'OWN')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- VIEWER permissions per SRS 3.3 (read-only executive access)
INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT '00000000-0000-0000-0000-000000000107', p.id, v.scope
FROM permissions p
JOIN (VALUES
  ('organization', 'read', 'ORGANIZATION'),
  ('users', 'read', 'ORGANIZATION'),
  ('teams', 'read', 'ORGANIZATION'),
  ('projects', 'read', 'ORGANIZATION'),
  ('tasks', 'read', 'ORGANIZATION'),
  ('work_logs', 'read', 'ORGANIZATION'),
  ('evaluations', 'read', 'ORGANIZATION'),
  ('reports', 'read', 'ORGANIZATION')
) AS v(resource, action, scope)
  ON p.resource = v.resource AND p.action = v.action
ON CONFLICT DO NOTHING;

-- Assign OWNER to the earliest user of any existing org that has no role assignments yet
INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
SELECT u.org_id, u.id, '00000000-0000-0000-0000-000000000101', 'ORGANIZATION'
FROM (
  SELECT DISTINCT ON (org_id) id, org_id
  FROM users
  ORDER BY org_id, created_at ASC
) u
WHERE NOT EXISTS (
  SELECT 1 FROM user_roles ur WHERE ur.org_id = u.org_id
)
ON CONFLICT DO NOTHING;
