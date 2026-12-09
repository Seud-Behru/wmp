DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS notification_prefs;

ALTER TABLE org_settings DROP COLUMN IF EXISTS digest_hour_eat;

DROP INDEX IF EXISTS notifications_org_user_unread_idx;
DROP INDEX IF EXISTS notifications_org_user_created_idx;
ALTER TABLE notifications DROP CONSTRAINT IF EXISTS notifications_channel_chk;
ALTER TABLE notifications
  DROP COLUMN IF EXISTS metadata,
  DROP COLUMN IF EXISTS is_security,
  DROP COLUMN IF EXISTS channel,
  DROP COLUMN IF EXISTS event_type;
