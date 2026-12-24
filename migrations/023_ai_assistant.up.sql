-- 023: AI Assistant settings, request/usage log, proposals, and opt-out flags (SRS 3.15, 7.2).

CREATE TABLE IF NOT EXISTS ai_settings (
  org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  provider text NOT NULL DEFAULT 'openai_compatible',
  model text NOT NULL DEFAULT '',
  enabled_features jsonb NOT NULL DEFAULT '["chat","read_tools","proposals"]'::jsonb,
  monthly_token_budget bigint NOT NULL DEFAULT 1000000 CHECK (monthly_token_budget >= 0),
  per_user_daily_requests integer NOT NULL DEFAULT 50 CHECK (per_user_daily_requests >= 0),
  allowed_data_classes jsonb NOT NULL DEFAULT '["tasks","projects","work_logs","dashboards"]'::jsonb,
  store_content boolean NOT NULL DEFAULT false,
  retention_days integer NOT NULL DEFAULT 30 CHECK (retention_days >= 1 AND retention_days <= 3650),
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS ai_requests (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider text NOT NULL DEFAULT '',
  model text NOT NULL DEFAULT '',
  prompt_text text,
  answer_text text,
  prompt_tokens integer NOT NULL DEFAULT 0 CHECK (prompt_tokens >= 0),
  completion_tokens integer NOT NULL DEFAULT 0 CHECK (completion_tokens >= 0),
  total_tokens integer NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
  tool_calls_count integer NOT NULL DEFAULT 0 CHECK (tool_calls_count >= 0),
  status text NOT NULL DEFAULT 'OK'
    CHECK (status IN ('OK', 'ERROR', 'TIMEOUT', 'RATE_LIMITED', 'BUDGET_EXCEEDED')),
  error_code text,
  feedback_rating smallint CHECK (feedback_rating IN (-1, 1)),
  feedback_note text,
  expires_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_ai_requests_org_created
  ON ai_requests (org_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_ai_requests_org_user_created
  ON ai_requests (org_id, user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS ai_proposals (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  action text NOT NULL,
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  preview jsonb NOT NULL DEFAULT '{}'::jsonb,
  status text NOT NULL DEFAULT 'PENDING'
    CHECK (status IN ('PENDING', 'CONFIRMED', 'REJECTED', 'EXPIRED')),
  expires_at timestamptz NOT NULL,
  confirmed_at timestamptz,
  rejected_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_ai_proposals_org_user_status
  ON ai_proposals (org_id, user_id, status);

CREATE INDEX IF NOT EXISTS idx_ai_proposals_expires_at
  ON ai_proposals (expires_at)
  WHERE status = 'PENDING';

ALTER TABLE users
  ADD COLUMN IF NOT EXISTS ai_opt_out boolean NOT NULL DEFAULT false;

ALTER TABLE projects
  ADD COLUMN IF NOT EXISTS no_external_ai boolean NOT NULL DEFAULT false;
