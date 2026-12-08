-- Step 1: Late-Submission Penalty schema, completion timestamp, RBAC permissions,
-- SRS evaluation core tables, exemptions, notifications, and final score SQL views.

-- 1. Server-managed completion timestamp on task_assignees (Rule 1)
ALTER TABLE task_assignees
  ADD COLUMN IF NOT EXISTS completed_at timestamptz;

CREATE INDEX IF NOT EXISTS task_assignees_completed_idx
  ON task_assignees (org_id, task_id)
  WHERE withdrawn_at IS NULL AND completed_at IS NOT NULL;

-- 2. Admin-only permissions for penalty_policies (Rule 8 / RBAC)
INSERT INTO permissions (resource, action, description) VALUES
  ('penalty_policies', 'create', 'Create late-submission penalty policies'),
  ('penalty_policies', 'read', 'Read late-submission penalty policies'),
  ('penalty_policies', 'update', 'Update late-submission penalty policies')
ON CONFLICT (resource, action) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'ORGANIZATION'
FROM roles r
JOIN permissions p ON p.resource = 'penalty_policies'
WHERE r.name IN ('OWNER', 'ADMIN') AND r.is_system = true
ON CONFLICT DO NOTHING;

-- 3. Penalty policies (Rule 3: configuration, not code)
CREATE TABLE IF NOT EXISTS penalty_policies (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  mode text NOT NULL CHECK (mode IN ('FIXED_PER_DAY', 'PERCENT_PER_DAY')),
  amount numeric(10,2) NOT NULL CHECK (amount >= 0),
  grace_hours int NOT NULL DEFAULT 0 CHECK (grace_hours >= 0),
  max_penalty numeric(10,2) NOT NULL DEFAULT 0 CHECK (max_penalty >= 0),
  applies_to_type text NOT NULL DEFAULT 'ORGANIZATION'
    CHECK (applies_to_type IN ('ORGANIZATION', 'PROJECT', 'TEAM', 'PROGRAM')),
  applies_to_id uuid,
  active boolean NOT NULL DEFAULT false,
  is_default boolean NOT NULL DEFAULT false,
  version int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (applies_to_type = 'ORGANIZATION' AND applies_to_id IS NULL) OR
    (applies_to_type <> 'ORGANIZATION' AND applies_to_id IS NOT NULL)
  )
);

CREATE INDEX IF NOT EXISTS penalty_policies_org_active_idx
  ON penalty_policies (org_id, applies_to_type, applies_to_id)
  WHERE active = true;

CREATE UNIQUE INDEX IF NOT EXISTS penalty_policies_org_default_uq
  ON penalty_policies (org_id)
  WHERE is_default = true;

-- Safe default policy per existing organization: OFF until an admin activates it
INSERT INTO penalty_policies (org_id, name, mode, amount, grace_hours, max_penalty, applies_to_type, active, is_default)
SELECT o.id, 'Default Late Submission Policy', 'FIXED_PER_DAY', 1.00, 0, 5.00, 'ORGANIZATION', false, true
FROM organizations o
WHERE NOT EXISTS (
  SELECT 1 FROM penalty_policies pp WHERE pp.org_id = o.id AND pp.is_default = true
);

-- 4. SRS Scoring Models & Score Entries (SRS 7.2, FR-EVL-01, FR-EVL-02, BR-05)
CREATE TABLE IF NOT EXISTS scoring_models (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  config jsonb NOT NULL,
  penalty_policy_id uuid REFERENCES penalty_policies(id) ON DELETE SET NULL,
  is_system boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (is_system = true OR org_id IS NOT NULL)
);

INSERT INTO scoring_models (id, org_id, name, config, is_system) VALUES
  ('00000000-0000-0000-0000-000000000201', NULL, 'Daily score 0-20, weekly total up to 100 (Monday to Friday)', '{"min":0,"max":20,"period":"week","cap_per_day":20,"days":[1,2,3,4,5]}'::jsonb, true),
  ('00000000-0000-0000-0000-000000000202', NULL, 'Rubric assessment with weighted criteria totalling 100', '{"min":0,"max":100,"period":"task","cap_per_day":100,"days":[1,2,3,4,5]}'::jsonb, true)
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS score_entries (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  model_id uuid NOT NULL REFERENCES scoring_models(id) ON DELETE RESTRICT,
  task_id uuid NOT NULL,
  user_id uuid NOT NULL,
  score_date date NOT NULL,
  score numeric(6,2) NOT NULL,
  remark text,
  is_estimated boolean NOT NULL DEFAULT false,
  scored_by uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
  version int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (model_id, task_id, user_id, score_date),
  FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS score_entries_org_user_date_idx
  ON score_entries (org_id, user_id, score_date);

-- 5. Score Adjustments (Rules 4 & 5: separate rows, composite FK to task_assignees, unique per kind)
CREATE TABLE IF NOT EXISTS score_adjustments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL,
  user_id uuid NOT NULL,
  policy_id uuid REFERENCES penalty_policies(id) ON DELETE RESTRICT,
  model_id uuid REFERENCES scoring_models(id) ON DELETE SET NULL,
  kind text NOT NULL DEFAULT 'LATE_PENALTY' CHECK (kind IN ('LATE_PENALTY')),
  days_late int NOT NULL DEFAULT 0 CHECK (days_late >= 0),
  amount numeric(10,2) NOT NULL DEFAULT 0 CHECK (amount >= 0),
  status text NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED', 'APPLIED', 'WAIVED')),
  is_provisional boolean NOT NULL DEFAULT false,
  exemption_reason text,
  applied_by uuid REFERENCES users(id) ON DELETE SET NULL,
  applied_at timestamptz,
  waived_by uuid REFERENCES users(id) ON DELETE SET NULL,
  waived_at timestamptz,
  waive_reason text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE RESTRICT,
  UNIQUE (task_id, user_id, kind),
  CHECK (status <> 'WAIVED' OR (waive_reason IS NOT NULL AND char_length(btrim(waive_reason)) > 0))
);

CREATE INDEX IF NOT EXISTS score_adjustments_org_status_idx
  ON score_adjustments (org_id, status);
CREATE INDEX IF NOT EXISTS score_adjustments_org_user_idx
  ON score_adjustments (org_id, user_id);

-- 6. Visibility policy (FR-EVL-11), Exemption tables (Rule 6), and Notifications (Rule 10)
CREATE TABLE IF NOT EXISTS evaluation_visibility_policies (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  scope_type text NOT NULL CHECK (scope_type IN ('ORGANIZATION', 'TEAM', 'PROGRAM')),
  scope_id uuid,
  level text NOT NULL DEFAULT 'HIDDEN' CHECK (level IN ('HIDDEN', 'REMARKS_ONLY', 'TOTALS_ONLY', 'FULL')),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (scope_type = 'ORGANIZATION' AND scope_id IS NULL) OR
    (scope_type <> 'ORGANIZATION' AND scope_id IS NOT NULL)
  )
);

CREATE UNIQUE INDEX IF NOT EXISTS eval_visibility_scope_uq
  ON evaluation_visibility_policies (org_id, scope_type, COALESCE(scope_id, '00000000-0000-0000-0000-000000000000'::uuid));

CREATE TABLE IF NOT EXISTS task_dependencies (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  depends_on_task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (task_id, depends_on_task_id),
  CHECK (task_id <> depends_on_task_id)
);

CREATE TABLE IF NOT EXISTS task_extensions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  task_id uuid NOT NULL,
  user_id uuid NOT NULL,
  extended_until date NOT NULL,
  status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED')),
  approved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  reason text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (task_id, user_id) REFERENCES task_assignees(task_id, user_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS task_extensions_lookup_idx
  ON task_extensions (org_id, task_id, user_id, status);

CREATE TABLE IF NOT EXISTS user_absences (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  start_date date NOT NULL,
  end_date date NOT NULL,
  status text NOT NULL DEFAULT 'APPROVED' CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED')),
  reason text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (end_date >= start_date)
);

CREATE INDEX IF NOT EXISTS user_absences_user_dates_idx
  ON user_absences (org_id, user_id, start_date, end_date)
  WHERE status = 'APPROVED';

CREATE TABLE IF NOT EXISTS notifications (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind text NOT NULL,
  title text NOT NULL,
  body text NOT NULL,
  entity_type text NOT NULL DEFAULT '',
  entity_id text NOT NULL DEFAULT '',
  read_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- Prevent duplicate reminder notifications for the same user/entity/kind (Rule 10)
CREATE UNIQUE INDEX IF NOT EXISTS notifications_idempotent_uq
  ON notifications (org_id, user_id, kind, entity_id)
  WHERE kind = 'TASK_DUE_SOON_REMINDER';

-- 7. Computed Final Score SQL Views (Rule 4 + SRS 7.3: never store final score, respect cap and floor at model min)
CREATE OR REPLACE VIEW v_daily_totals AS
SELECT s.org_id,
       s.model_id,
       s.user_id,
       s.score_date,
       SUM(s.score)::numeric(10,2) AS raw_total,
       LEAST(COALESCE((m.config->>'cap_per_day')::numeric, 1e9), SUM(s.score))::numeric(10,2) AS day_total
FROM score_entries s
JOIN scoring_models m ON m.id = s.model_id
GROUP BY s.org_id, s.model_id, s.user_id, s.score_date, m.config;

CREATE OR REPLACE VIEW v_task_final_scores AS
SELECT se.org_id,
       se.model_id,
       se.task_id,
       se.user_id,
       COALESCE(SUM(se.score), 0)::numeric(10,2) AS raw_score,
       LEAST(
         COALESCE((m.config->>'cap_per_day')::numeric, COALESCE((m.config->>'max')::numeric, 1e9)),
         COALESCE(SUM(se.score), 0)
       )::numeric(10,2) AS capped_raw_score,
       COALESCE((
         SELECT SUM(sa.amount)
         FROM score_adjustments sa
         WHERE sa.org_id = se.org_id
           AND sa.task_id = se.task_id
           AND sa.user_id = se.user_id
           AND sa.status = 'APPLIED'
           AND (sa.model_id IS NULL OR sa.model_id = se.model_id)
       ), 0)::numeric(10,2) AS applied_penalty,
       GREATEST(
         COALESCE((m.config->>'min')::numeric, 0),
         LEAST(
           COALESCE((m.config->>'cap_per_day')::numeric, COALESCE((m.config->>'max')::numeric, 1e9)),
           COALESCE(SUM(se.score), 0)
         ) - COALESCE((
           SELECT SUM(sa.amount)
           FROM score_adjustments sa
           WHERE sa.org_id = se.org_id
             AND sa.task_id = se.task_id
             AND sa.user_id = se.user_id
             AND sa.status = 'APPLIED'
             AND (sa.model_id IS NULL OR sa.model_id = se.model_id)
         ), 0)
       )::numeric(10,2) AS final_score
FROM score_entries se
JOIN scoring_models m ON m.id = se.model_id
GROUP BY se.org_id, se.model_id, se.task_id, se.user_id, m.config;

CREATE OR REPLACE VIEW v_daily_final_scores AS
SELECT dt.org_id,
       dt.model_id,
       dt.user_id,
       dt.score_date,
       dt.raw_total,
       dt.day_total AS capped_day_total,
       COALESCE((
         SELECT SUM(sa.amount)
         FROM score_adjustments sa
         JOIN task_assignees ta ON ta.task_id = sa.task_id AND ta.user_id = sa.user_id
         JOIN organizations o ON o.id = sa.org_id
         WHERE sa.org_id = dt.org_id
           AND sa.user_id = dt.user_id
           AND sa.status = 'APPLIED'
           AND (sa.model_id IS NULL OR sa.model_id = dt.model_id)
           AND (COALESCE(ta.completed_at, sa.applied_at) AT TIME ZONE o.timezone)::date = dt.score_date
       ), 0)::numeric(10,2) AS applied_penalty,
       GREATEST(
         COALESCE((m.config->>'min')::numeric, 0),
         dt.day_total - COALESCE((
           SELECT SUM(sa.amount)
           FROM score_adjustments sa
           JOIN task_assignees ta ON ta.task_id = sa.task_id AND ta.user_id = sa.user_id
           JOIN organizations o ON o.id = sa.org_id
           WHERE sa.org_id = dt.org_id
             AND sa.user_id = dt.user_id
             AND sa.status = 'APPLIED'
             AND (sa.model_id IS NULL OR sa.model_id = dt.model_id)
             AND (COALESCE(ta.completed_at, sa.applied_at) AT TIME ZONE o.timezone)::date = dt.score_date
         ), 0)
       )::numeric(10,2) AS final_day_score
FROM v_daily_totals dt
JOIN scoring_models m ON m.id = dt.model_id;
