-- 019_cloud.sql -- cloud provisioning (FUTURE 35): creating a server at a
-- cloud provider with the agent installed by cloud-init, and deleting it
-- again.
--
-- cloud_credentials holds one provider account's token, encrypted the same
-- way a variable's value is (internal/hub/store/secrets.go) -- under a key
-- derived per organization from MACHINATOR_SECRETS_KEY, with the
-- organization id as the AEAD's additional data. The token is never
-- returned by any read; a credential is shown by its name and provider
-- only.
--
-- cloud_servers records what the hub asked a provider to create and, once it
-- exists, the machinator host it reports as. host_id is nullable and
-- ON DELETE SET NULL rather than a hard foreign key that cascades: deleting
-- the server's host (Service.DeleteServer's own last step) must not also
-- erase the row that remembers the server ever existed, exactly as a revoked
-- token's row survives losing its secret. credential_id follows the same
-- rule, so removing a credential never orphans the history of what it once
-- provisioned.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE cloud_credentials (
    -- Eight hex characters, like a host, a project or a variable id.
    id               TEXT PRIMARY KEY,
    org_id           TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    -- The whole vocabulary is two providers today; a third is a new value
    -- here and in model.CloudProviders together.
    provider         TEXT NOT NULL CHECK (provider IN ('hetzner', 'digitalocean')),
    name             TEXT NOT NULL,
    -- nonce || AES-256-GCM ciphertext, exactly as variables.value_ciphertext
    -- holds one. Never returned by any read.
    token_ciphertext BYTEA NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL,
    -- Unique per organization, never across the hub: two customers may both
    -- call a credential "prod".
    UNIQUE (org_id, name)
);

CREATE TABLE cloud_servers (
    id            TEXT PRIMARY KEY,
    org_id        TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    credential_id TEXT REFERENCES cloud_credentials(id) ON DELETE SET NULL,
    -- Denormalised off the credential so a server's provider is still known
    -- once its credential is gone.
    provider      TEXT NOT NULL CHECK (provider IN ('hetzner', 'digitalocean')),
    -- The id the provider itself assigned; empty for the moment between the
    -- host being created and the provider answering the create call.
    provider_id   TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL,
    region        TEXT NOT NULL,
    size          TEXT NOT NULL,
    image         TEXT NOT NULL,
    ipv4          TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL CHECK (status IN ('creating', 'running', 'deleting', 'deleted', 'failed')),
    host_id       TEXT REFERENCES hosts(id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    -- NULL while the server is live, exactly as hosts.first_seen is NULL
    -- before a first report: an instant that has not happened yet.
    deleted_at    TIMESTAMPTZ
);

CREATE INDEX cloud_servers_org ON cloud_servers(org_id);
-- The ticker's own read: every row still creating or deleting, across every
-- organization.
CREATE INDEX cloud_servers_status ON cloud_servers(status);

ALTER TABLE cloud_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE cloud_servers     ENABLE ROW LEVEL SECURITY;

ALTER TABLE cloud_credentials FORCE ROW LEVEL SECURITY;
ALTER TABLE cloud_servers     FORCE ROW LEVEL SECURITY;

CREATE POLICY cloud_credentials_org ON cloud_credentials
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY cloud_servers_org ON cloud_servers
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
