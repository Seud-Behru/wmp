CREATE TABLE IF NOT EXISTS evaluation_period_states (
  org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'OPEN'
    CHECK (status IN ('OPEN', 'IN_REVIEW', 'FINALIZED')),
  reopen_reason text,
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS evaluation_model_overrides (
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  model_id uuid NOT NULL REFERENCES scoring_models(id) ON DELETE CASCADE,
  model_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  min_score numeric(10,2) NOT NULL,
  max_score numeric(10,2) NOT NULL,
  cap_per_day numeric(10,2) NOT NULL,
  max_per_period numeric(10,2) NOT NULL,
  cap_policy text NOT NULL DEFAULT 'CAP' CHECK (cap_policy IN ('CAP', 'REJECT')),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, model_id),
  CHECK (min_score >= 0 AND min_score <= max_score),
  CHECK (cap_per_day >= min_score AND cap_per_day <= max_score),
  CHECK (max_per_period >= min_score)
);

INSERT INTO permissions (resource, action, description) VALUES
  ('evaluations', 'create', 'Create evaluations and scores'),
  ('evaluations', 'read', 'Read confidential evaluation data'),
  ('evaluations', 'update', 'Update evaluations and scores')
ON CONFLICT (resource, action) DO NOTHING;
