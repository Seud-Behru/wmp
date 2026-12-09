-- M7: Notifications preferences, transactional outbox, delivery status, and configurable digest hour (FR-NTF-01..07, BR-12)

ALTER TABLE notifications
  ADD COLUMN IF NOT EXISTS event_type text NOT NULL DEFAULT 'GENERAL',
  ADD COLUMN IF NOT EXISTS channel text NOT NULL DEFAULT 'in_app',
  ADD COLUMN IF NOT EXISTS is_security boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS metadata jsonb NOT NULL DEFAULT '{}'::jsonb;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'notifications_channel_chk') THEN
    ALTER TABLE notifications
      ADD CONSTRAINT notifications_channel_chk
      CHECK (channel IN ('in_app', 'email', 'telegram'));
  END IF;
END $$;

CREATE INDEX IF NOT EXISTS notifications_org_user_created_idx
  ON notifications (org_id, user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS notifications_org_user_unread_idx
  ON notifications (org_id, user_id, created_at DESC)
  WHERE read_at IS NULL;

ALTER TABLE org_settings
  ADD COLUMN IF NOT EXISTS digest_hour_eat int NOT NULL DEFAULT 8 CHECK (digest_hour_eat BETWEEN 0 AND 23);

CREATE TABLE IF NOT EXISTS notification_prefs (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_type text NOT NULL,
  channel text NOT NULL CHECK (channel IN ('in_app', 'email', 'telegram')),
  enabled boolean NOT NULL DEFAULT true,
  digest_frequency text NOT NULL DEFAULT 'NONE' CHECK (digest_frequency IN ('NONE', 'DAILY', 'WEEKLY')),
  quiet_start time,
  quiet_end time,
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, user_id, event_type, channel),
  CHECK ((quiet_start IS NULL AND quiet_end IS NULL) OR (quiet_start IS NOT NULL AND quiet_end IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS notification_prefs_user_idx ON notification_prefs (org_id, user_id);

CREATE TABLE IF NOT EXISTS outbox (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  recipient_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_type text NOT NULL,
  channel text NOT NULL CHECK (channel IN ('in_app', 'email', 'telegram')),
  subject text NOT NULL,
  body text NOT NULL,
  entity_type text NOT NULL DEFAULT '',
  entity_id text NOT NULL DEFAULT '',
  payload jsonb NOT NULL DEFAULT '{}'::jsonb,
  dedupe_key text,
  is_security boolean NOT NULL DEFAULT false,
  status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'PROCESSING', 'SENT', 'FAILED', 'DEAD', 'SKIPPED')),
  attempts int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  max_attempts int NOT NULL DEFAULT 5 CHECK (max_attempts >= 1),
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  last_error text,
  locked_by text,
  locked_at timestamptz,
  sent_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS outbox_pending_idx
  ON outbox (status, next_attempt_at)
  WHERE status IN ('PENDING', 'FAILED');
CREATE INDEX IF NOT EXISTS outbox_org_recipient_idx
  ON outbox (org_id, recipient_user_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS outbox_dedupe_uq
  ON outbox (org_id, recipient_user_id, channel, dedupe_key)
  WHERE dedupe_key IS NOT NULL AND status IN ('PENDING', 'PROCESSING', 'SENT');
