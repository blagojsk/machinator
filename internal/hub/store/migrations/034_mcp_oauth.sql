-- 034_mcp_oauth.sql -- the hub as an OAuth authorization server: the clients that register, the codes a person's consent
-- writes, and five columns that make one tokens row one grant.
--
-- Every statement is guarded, so the file may run twice, and every change only adds: the previous release's inserts
-- name none of the new columns and keep working.

CREATE TABLE IF NOT EXISTS oauth_clients (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    redirect_uris TEXT[] NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    last_used     TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS oauth_codes (
    hash           TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id        TEXT NOT NULL,
    scopes         TEXT[] NOT NULL,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource       TEXT NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (org_id, user_id) REFERENCES memberships(org_id, user_id) ON DELETE CASCADE
);

ALTER TABLE oauth_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE oauth_codes FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS oauth_codes_org ON oauth_codes;
CREATE POLICY oauth_codes_org ON oauth_codes
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE tokens ADD COLUMN IF NOT EXISTS client_id TEXT REFERENCES oauth_clients(id);
ALTER TABLE tokens ADD COLUMN IF NOT EXISTS user_id TEXT;
ALTER TABLE tokens ADD COLUMN IF NOT EXISTS refresh_hash TEXT;
ALTER TABLE tokens ADD COLUMN IF NOT EXISTS refresh_family_hash TEXT;
ALTER TABLE tokens ADD COLUMN IF NOT EXISTS refresh_expires_at TIMESTAMPTZ;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'tokens_member_fk') THEN
        ALTER TABLE tokens ADD CONSTRAINT tokens_member_fk
            FOREIGN KEY (org_id, user_id) REFERENCES memberships(org_id, user_id) ON DELETE CASCADE;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'tokens_grant_check') THEN
        ALTER TABLE tokens ADD CONSTRAINT tokens_grant_check CHECK ((user_id IS NULL) = (client_id IS NULL));
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS tokens_refresh_hash ON tokens(refresh_hash) WHERE refresh_hash IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS tokens_refresh_family_hash ON tokens(refresh_family_hash)
    WHERE refresh_family_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS oauth_codes_expires ON oauth_codes(expires_at);
