-- 030_two_factor.sql -- a TOTP second factor for the dashboard sign-in.
--
-- A second factor belongs to the person, not to an organization, so it is
-- columns on users and a table above tenancy beside sessions: no org_id, no
-- row-level security, no policy.
--
-- totp_secret_ciphertext is nonce || AES-256-GCM, sealed under a key derived
-- per user from MACHINATOR_SECRETS_KEY (internal/hub/store/twofactor.go).
-- totp_enabled stays false until a code made from the secret is confirmed, and
-- an unconfirmed secret expires ten minutes after totp_started_at.
-- totp_last_step is the 30-second step of the last code accepted: a code is
-- good only for a greater step. totp_failures counts consecutive wrong values
-- at the second step, and totp_locked_until is how long it then refuses all.
--
-- recovery_codes holds the hex HMAC-SHA256 of each code under a key derived
-- from the same master key, never the code.
--
-- Every addition is nullable or defaulted, so the previous release still
-- serves on the migrated schema.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS totp_secret_ciphertext BYTEA,
    ADD COLUMN IF NOT EXISTS totp_enabled           BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS totp_started_at        TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS totp_last_step         BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS totp_failures          INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS totp_locked_until      TIMESTAMPTZ;

ALTER TABLE users
    DROP CONSTRAINT IF EXISTS users_totp_enabled_has_secret,
    ADD CONSTRAINT users_totp_enabled_has_secret
        CHECK (NOT totp_enabled OR totp_secret_ciphertext IS NOT NULL);

CREATE TABLE IF NOT EXISTS recovery_codes (
    user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash TEXT NOT NULL,
    used_at   TIMESTAMPTZ,
    PRIMARY KEY (user_id, code_hash)
);
