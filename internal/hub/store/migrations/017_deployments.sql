-- 017_deployments.sql -- deployments and rollbacks (FUTURE 12).
--
-- A deploy brings one application up on the hosts it names; a rollback pins
-- an earlier deploy's image set back over it. Both are the same act recorded
-- once per host, because the host is what carried it out and a deploy over
-- three hosts either lands on all three or is three separate stories to tell:
-- one row per host, sharing the number that names the act.
--
-- host_id carries no foreign key on purpose. Everything else a host owns goes
-- with it when the host is removed; a deployment is the opposite -- the
-- record of what ran where, which a decommission must not be able to erase.
--
-- The column is commit_sha, not commit: commit is a reserved word in
-- PostgreSQL, and a column that needs quoting at every call site is the
-- mistake waiting to happen.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE deployments (
    id             TEXT PRIMARY KEY,                       -- eight hex characters
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    application_id TEXT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    host_id        TEXT NOT NULL,                          -- deliberately NOT a foreign key: see above
    number         INTEGER NOT NULL,                       -- per application, ascending from 1; one deploy over three hosts is three rows sharing one number
    kind           TEXT NOT NULL CHECK (kind IN ('deploy', 'rollback')),
    rollback_of    TEXT REFERENCES deployments(id) ON DELETE SET NULL,   -- NULL for a deploy
    commit_sha     TEXT NOT NULL DEFAULT '',
    image_set      JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(image_set) = 'object'),
    log            TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed')),
    actor          TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL,
    started_at     TIMESTAMPTZ,                            -- NULL while queued
    finished_at    TIMESTAMPTZ,                            -- NULL until it ends
    UNIQUE (org_id, application_id, number, host_id)
);

CREATE INDEX deployments_org ON deployments(org_id);
CREATE INDEX deployments_application ON deployments(org_id, application_id, number DESC);
-- The dispatcher's own read: what is waiting, oldest first, without scanning
-- every deployment that has already finished.
CREATE INDEX deployments_queued ON deployments(created_at) WHERE status = 'queued';

ALTER TABLE deployments ENABLE ROW LEVEL SECURITY;
ALTER TABLE deployments FORCE ROW LEVEL SECURITY;

CREATE POLICY deployments_org ON deployments
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- A webhook's signature is an HMAC keyed by the secret that made it, so the
-- verifier needs the secret itself back -- a SHA-256 of it, the way a token
-- or a host secret is kept, would verify nothing. It is sealed under the same
-- key 014_secrets.sql derives for every variable, which keeps it out of the
-- database in clear without hashing away the one thing a signature check has
-- to read back. NULL means the application has no hook.
ALTER TABLE applications ADD COLUMN hook_secret BYTEA;
