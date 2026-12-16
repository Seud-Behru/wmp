-- 018: Add must_change_password flag to users for forced first-login password change.

ALTER TABLE users
  ADD COLUMN IF NOT EXISTS must_change_password boolean NOT NULL DEFAULT false;
