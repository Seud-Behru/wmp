-- 018 down: Remove must_change_password from users.

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM users WHERE must_change_password) THEN
    RAISE EXCEPTION 'Cannot remove must_change_password while users still require a password change';
  END IF;
END
$$;

ALTER TABLE users
  DROP COLUMN IF EXISTS must_change_password;
