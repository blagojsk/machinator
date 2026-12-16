-- 011_token_expiry.sql -- token lifecycle, and where a session was opened
-- from.
--
-- Two independent hardenings share a file because both are columns added to
-- tables 001 and 002 already created, and a hub upgrading through this file
-- should not stop twice.
--
-- Tokens gain an optional expiry and a revoked_at that retires a token
-- without deleting its row: RevokeToken now marks this column instead of
-- issuing a DELETE, so an event that named the token as its actor still
-- resolves the row afterwards. expires_at NULL means the token never
-- expires, which is every token 002 already created and every one CreateToken
-- makes without --expires.
--
-- The unique constraint on (org_id, name) becomes partial -- true only among
-- rows with no revoked_at -- so RotateToken can insert the replacement under
-- the same name once the old row has been marked revoked, the same way
-- alerts_one_open_per_key lets a closed alert keep its key while a new one
-- opens under it.
ALTER TABLE tokens ADD COLUMN expires_at TIMESTAMPTZ;
ALTER TABLE tokens ADD COLUMN revoked_at TIMESTAMPTZ;

ALTER TABLE tokens DROP CONSTRAINT tokens_org_name_key;
CREATE UNIQUE INDEX tokens_org_name_key ON tokens(org_id, name) WHERE revoked_at IS NULL;

-- Sessions gain where they were opened from: an address and a user agent,
-- recorded once at sign-in, which is what a signed-in user's own
-- "sign out everywhere" page has to show them in order to mean anything.
-- NOT NULL DEFAULT '' rather than nullable -- empty is itself a fact worth
-- keeping distinct from NULL nowhere else does: a session this migration
-- backfills has genuinely lost the address it was opened from, and that is
-- exactly what an empty string here says.
ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
