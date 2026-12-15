-- 0016_customer_passwords: customer accounts with a phone number and a password
-- (R107(3): there is no SMS provider, so the one-time code cannot be the only way
-- in).
--
-- users.password_hash, until now staff only, also holds a customer's bcrypt
-- hash (cost 12, never the password).
--
-- phone_verified_at: when the customer proved they control users.phone. A
-- one-time code proves it, and so does a successful mobile-money top-up paid
-- from that same number. A password-registered account starts unverified and
-- cannot start a charging session until it is verified. Backfill: every
-- existing customer signed in with a one-time code (the only way in before this
-- migration), so they are verified as of their creation. Staff rows are left
-- NULL.
--
-- must_change_password: set by the admin-assisted recovery (Task 18: a one-time
-- temporary password); while true every customer endpoint except the password
-- change, /auth/me, /auth/refresh and /auth/logout answers
-- password_change_required.
--
-- token_version: the generation of the user's access tokens, carried in every
-- token ("tv") and compared on every request. Bumping it (password change, a
-- one-time code claiming an unverified account, admin recovery) rejects every
-- access token issued before, whatever second it was issued in (R116).
--
-- password_failed_attempts / password_locked_until: the progressive lockout of
-- the customer password sign-in (5 wrong passwords lock it for 15 minutes,
-- every further 5 double the lock, up to 24 hours). A successful sign-in
-- resets both.

-- +goose Up
ALTER TABLE users
    ADD COLUMN phone_verified_at        timestamptz,
    ADD COLUMN must_change_password     boolean NOT NULL DEFAULT false,
    ADD COLUMN password_changed_at      timestamptz,
    ADD COLUMN password_failed_attempts integer NOT NULL DEFAULT 0
        CONSTRAINT users_password_failed_attempts_nonnegative CHECK (password_failed_attempts >= 0),
    ADD COLUMN password_locked_until    timestamptz,
    ADD COLUMN token_version            integer NOT NULL DEFAULT 0
        CONSTRAINT users_token_version_nonnegative CHECK (token_version >= 0);

UPDATE users SET phone_verified_at = created_at
WHERE role = 'customer' AND phone IS NOT NULL AND phone_verified_at IS NULL;

-- +goose Down
ALTER TABLE users
    DROP COLUMN token_version,
    DROP COLUMN password_locked_until,
    DROP COLUMN password_failed_attempts,
    DROP COLUMN password_changed_at,
    DROP COLUMN must_change_password,
    DROP COLUMN phone_verified_at;
