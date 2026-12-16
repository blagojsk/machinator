-- 014_secrets.sql -- variables and secrets (FUTURE 24).
--
-- One table for both: a secret is a variable whose value is never shown
-- again, not a different kind of row. Every value is encrypted at rest
-- whether or not `secret` is set, so there is one write path and one read
-- path and no row whose protection depends on a boolean having been right.
--
-- The column is BYTEA and holds nonce || AES-256-GCM ciphertext. The key is
-- derived per organization from MACHINATOR_SECRETS_KEY, and the organization
-- id is the additional data, so a ciphertext moved into another
-- organization's row fails to open rather than decrypting into it.

CREATE TABLE variables (
    id               TEXT PRIMARY KEY,
    org_id           TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    scope            TEXT NOT NULL CHECK (scope IN ('organization', 'project', 'environment', 'application')),
    -- The project, environment or application the variable is set on. The
    -- organization scope carries none: the row's own org_id is the scope.
    scope_id         TEXT NOT NULL DEFAULT '',
    name             TEXT NOT NULL,
    value_ciphertext BYTEA NOT NULL,
    secret           BOOLEAN NOT NULL DEFAULT FALSE,
    build_time       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ NOT NULL,
    updated_at       TIMESTAMPTZ NOT NULL,
    -- One value per name per scope: setting it again is an update, which is
    -- what makes `var set` idempotent and an import re-runnable.
    UNIQUE (org_id, scope, scope_id, name),
    -- The pairing of the two columns, in the database as well as in Go: an
    -- organization variable with a scope_id, or a narrower one without, would
    -- be a row nothing could resolve.
    CONSTRAINT variables_scope_id_matches_scope
        CHECK ((scope = 'organization') = (scope_id = ''))
);

-- No index beyond the unique constraint: it starts with org_id and continues
-- with scope and scope_id, which is every read this table has -- one scope's
-- variables, and the four scopes resolution merges for an application.

ALTER TABLE variables ENABLE ROW LEVEL SECURITY;
ALTER TABLE variables FORCE ROW LEVEL SECURITY;

CREATE POLICY variables_org ON variables
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
