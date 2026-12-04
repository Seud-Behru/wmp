DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS otp_codes;

ALTER TABLE users
  DROP COLUMN IF EXISTS updated_at,
  DROP COLUMN IF EXISTS locked_until,
  DROP COLUMN IF EXISTS failed_window_start,
  DROP COLUMN IF EXISTS failed_login_count,
  DROP COLUMN IF EXISTS email_verified_at;
