ALTER TABLE users
  ADD COLUMN telegram_user_id bigint,
  ADD COLUMN telegram_chat_id bigint,
  ADD COLUMN telegram_link_token_hash text,
  ADD COLUMN telegram_link_expires_at timestamptz;

CREATE UNIQUE INDEX users_telegram_user_id_uq
  ON users (telegram_user_id)
  WHERE telegram_user_id IS NOT NULL;

CREATE UNIQUE INDEX users_telegram_chat_id_uq
  ON users (telegram_chat_id)
  WHERE telegram_chat_id IS NOT NULL;

CREATE UNIQUE INDEX users_telegram_link_token_hash_uq
  ON users (telegram_link_token_hash)
  WHERE telegram_link_token_hash IS NOT NULL;

ALTER TABLE users
  ADD CONSTRAINT users_telegram_link_token_pair_chk
  CHECK ((telegram_link_token_hash IS NULL) = (telegram_link_expires_at IS NULL));
