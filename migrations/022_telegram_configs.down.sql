-- 022 down: Revert telegram_configs table and user Telegram metadata columns.

DELETE FROM role_permissions
WHERE permission_id IN (SELECT id FROM permissions WHERE resource = 'integrations');

DELETE FROM permissions WHERE resource = 'integrations';

ALTER TABLE users
  DROP COLUMN IF EXISTS telegram_linked_at,
  DROP COLUMN IF EXISTS telegram_username;

DROP TABLE IF EXISTS telegram_configs;
