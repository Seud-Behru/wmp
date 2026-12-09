-- M8: Cohort 1 Excel import batches, idempotency keys, Presentation Assessment tables, and admin-only RBAC permissions (FR-IMP-01, 02, 04, 05; FR-EVL-14; AT-22)

INSERT INTO permissions (resource, action, description) VALUES
  ('imports', 'create', 'Upload, commit, and roll back organization data imports'),
  ('imports', 'read', 'Read import dry-run and reconciliation reports')
ON CONFLICT (resource, action) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, scope)
SELECT r.id, p.id, 'ORGANIZATION'
FROM roles r
JOIN permissions p ON p.resource = 'imports'
WHERE r.name IN ('OWNER', 'ADMIN') AND r.is_system = true
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS import_batches (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  uploaded_by uuid NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
  source_filename text NOT NULL,
  file_sha256 text NOT NULL,
  status text NOT NULL DEFAULT 'DRY_RUN' CHECK (status IN ('DRY_RUN', 'COMMITTED', 'ROLLED_BACK', 'FAILED')),
  mapping_config jsonb NOT NULL DEFAULT '{}'::jsonb,
  parsed_payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  validation_report jsonb NOT NULL DEFAULT '{}'::jsonb,
  reconciliation_report jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_ids jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  committed_at timestamptz,
  rolled_back_at timestamptz
);

CREATE INDEX IF NOT EXISTS import_batches_org_idx ON import_batches (org_id, created_at DESC);

CREATE TABLE IF NOT EXISTS import_idempotency_keys (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  entity_type text NOT NULL,
  external_key text NOT NULL,
  target_id uuid NOT NULL,
  batch_id uuid NOT NULL REFERENCES import_batches(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, entity_type, external_key)
);

CREATE INDEX IF NOT EXISTS import_idempotency_batch_idx ON import_idempotency_keys (batch_id);

-- SRS 11.1 Presentation Assessment tables (FR-EVL-07, FR-IMP-02)
CREATE TABLE IF NOT EXISTS assessment_templates (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name text NOT NULL,
  criteria jsonb NOT NULL DEFAULT '[]'::jsonb,
  max_total numeric(6,2) NOT NULL DEFAULT 100 CHECK (max_total > 0),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS assessment_templates_org_name_uq ON assessment_templates (org_id, lower(name));

CREATE TABLE IF NOT EXISTS assessments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  template_id uuid NOT NULL REFERENCES assessment_templates(id) ON DELETE RESTRICT,
  title text NOT NULL,
  assessment_date date NOT NULL,
  status text NOT NULL DEFAULT 'COMPLETED' CHECK (status IN ('DRAFT', 'OPEN', 'COMPLETED')),
  created_by uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS assessments_org_idx ON assessments (org_id, assessment_date DESC);

CREATE TABLE IF NOT EXISTS assessment_participants (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  assessment_id uuid NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  topic text NOT NULL DEFAULT '',
  PRIMARY KEY (assessment_id, user_id)
);

CREATE TABLE IF NOT EXISTS assessment_scores (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  assessment_id uuid NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  evaluator_id uuid REFERENCES users(id) ON DELETE SET NULL,
  criteria_scores jsonb NOT NULL DEFAULT '{}'::jsonb,
  total_score numeric(6,2) NOT NULL CHECK (total_score >= 0),
  remark text NOT NULL DEFAULT '',
  is_estimated boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (assessment_id, user_id)
);
CREATE INDEX IF NOT EXISTS assessment_scores_org_user_idx ON assessment_scores (org_id, user_id);
