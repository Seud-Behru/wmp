-- 022: Admin-configurable Telegram Bot settings per organization and user Telegram metadata.

CREATE TABLE IF NOT EXISTS telegram_configs (
  org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  bot_username text NOT NULL DEFAULT '',
  bot_token_enc text,
  webhook_secret_enc text,
  webhook_url text NOT NULL DEFAULT '/api/v1/telegram/webhook',
  webhook_status text NOT NULL DEFAULT 'DISABLED'
    CHECK (webhook_status IN ('VERIFIED', 'UNVERIFIED', 'ERROR', 'DISABLED')),
  last_verified_at timestamptz,
  last_error text,
  rate_limit_per_minute integer NOT NULL DEFAULT 30 CHECK (rate_limit_per_minute > 0 AND rate_limit_per_minute <= 1000),
  link_code_expiry_minutes integer NOT NULL DEFAULT 10 CHECK (link_code_expiry_minutes >= 1 AND link_code_expiry_minutes <= 1440),
  notify_task_assigned boolean NOT NULL DEFAULT true,
  notify_task_overdue boolean NOT NULL DEFAULT true,
  notify_work_log_review boolean NOT NULL DEFAULT true,
  notify_penalty_applied boolean NOT NULL DEFAULT true,
  allowed_commands jsonb NOT NULL DEFAULT '[]'::jsonb,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL
);

ALTER TABLE users
  ADD COLUMN IF NOT EXISTS telegram_username text,
  ADD COLUMN IF NOT EXISTS telegram_linked_at timestamptz;

INSERT INTO permissions (resource, action, description) VALUES
  ('integrations', 'read', 'Read organization integration settings'),
  ('integrations', 'update', 'Update organization integration settings')
ON CONFLICT (resource, action) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id, scope_type)
SELECT r.id, p.id, 'ORGANIZATION'
FROM roles r
JOIN permissions p ON p.resource = 'integrations' AND p.action IN ('read', 'update')
WHERE r.is_system = true AND r.name IN ('OWNER', 'ADMIN')
ON CONFLICT DO NOTHING;
