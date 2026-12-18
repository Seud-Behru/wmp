ALTER TABLE users DROP CONSTRAINT IF EXISTS users_telegram_link_token_pair_chk;
DROP INDEX IF EXISTS users_telegram_link_token_hash_uq;
DROP INDEX IF EXISTS users_telegram_chat_id_uq;
DROP INDEX IF EXISTS users_telegram_user_id_uq;
ALTER TABLE users
  DROP COLUMN IF EXISTS telegram_link_expires_at,
  DROP COLUMN IF EXISTS telegram_link_token_hash,
  DROP COLUMN IF EXISTS telegram_chat_id,
  DROP COLUMN IF EXISTS telegram_user_id;
