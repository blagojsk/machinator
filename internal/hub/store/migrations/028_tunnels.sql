-- 028_tunnels.sql -- hosts without a public address (FUTURE 34): reaching an
-- application on a host behind NAT, either through a Cloudflare Tunnel or
-- through a second machinator host that relays for it.
--
-- tunnel_credentials holds one way of reaching such a host. For the
-- cloudflare provider that is an account id, a zone id and an API token,
-- sealed together the way a git source's configuration is
-- (internal/hub/store/secrets.go) -- under a key derived per organization
-- from MACHINATOR_SECRETS_KEY, with the organization id as the AEAD's
-- additional data. For the relay provider it is the private half of an
-- ed25519 keypair the hub generated for one pair of hosts; the public half is
-- public_key, deliberately in clear, because it is the line the relay's own
-- authorized_keys carries and a public key is not a secret.
--
-- A relay credential is not something anyone adds: Service.AttachRelay
-- creates it for the pair, which is why relay_host_id lives here rather than
-- on the host. relay_host_id ON DELETE CASCADE is what makes removing a relay
-- host remove the credentials that pointed at it, and hosts.tunnel_id's own
-- ON DELETE SET NULL then detaches every host that relayed through it -- a
-- machine that is gone relays for nobody.
--
-- What the forward listens on is not a column at all: it is the Unix socket
-- model.RelaySocketPath names after the host's own id, so there is nothing to
-- allocate and nothing two hosts can collide on.
--
-- hosts.tunnel_id carries a single-column foreign key rather than the
-- (org_id, id) pair applications.source_id carries, for the same reason
-- cloud_servers.credential_id does: SET NULL on a composite key would null
-- org_id too, which is NOT NULL. The organization is enforced by the scoped
-- handle and by row-level security, and nothing ever writes an id it did not
-- read inside the organization first.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.
--
-- (018 is in flight on another branch; the migration runner applies whatever
-- files exist, in name order.)

CREATE TABLE tunnel_credentials (
    id                TEXT PRIMARY KEY,                       -- eight hex characters
    org_id            TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    -- The whole vocabulary is two providers; a third is a new value here and
    -- in model.TunnelProviders together.
    provider          TEXT NOT NULL CHECK (provider IN ('cloudflare', 'relay')),
    name              TEXT NOT NULL,
    -- nonce || AES-256-GCM ciphertext, exactly as git_sources.config_ciphertext
    -- holds one. Never returned by any read.
    config_ciphertext BYTEA NOT NULL,
    -- The relay key's public half, the one line that goes into the relay's
    -- authorized_keys. Empty for a cloudflare credential.
    public_key        TEXT NOT NULL DEFAULT '',
    -- The machinator host that relays for the host holding this credential.
    -- NULL for cloudflare.
    relay_host_id     TEXT REFERENCES hosts(id) ON DELETE CASCADE,
    created_at        TIMESTAMPTZ NOT NULL,
    -- Unique per organization, never across the hub: two customers may both
    -- call a credential "prod".
    UNIQUE (org_id, name)
);

CREATE INDEX tunnel_credentials_org ON tunnel_credentials(org_id);
-- The relay's own read: every credential forwarding to one relay host, which
-- is what composes that host's route set.
CREATE INDEX tunnel_credentials_relay ON tunnel_credentials(org_id, relay_host_id)
    WHERE relay_host_id IS NOT NULL;

ALTER TABLE tunnel_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE tunnel_credentials FORCE ROW LEVEL SECURITY;

CREATE POLICY tunnel_credentials_org ON tunnel_credentials
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- The tunnel is a property of the host, the way the proxy is: one host is
-- behind NAT while another has an address of its own. NULL is a host reached
-- directly, which is every host before this migration.
ALTER TABLE hosts ADD COLUMN tunnel_id TEXT REFERENCES tunnel_credentials(id) ON DELETE SET NULL;
-- The public name the tunnel serves, kept in step with the host's domains so
-- a listing can name it without recomputing the ingress.
ALTER TABLE hosts ADD COLUMN tunnel_hostname TEXT NOT NULL DEFAULT '';
-- The provider's own id for this host's tunnel, and empty for a relay, which
-- has none. It is here and not on the credential because one Cloudflare
-- account credential serves a whole fleet and each host gets a tunnel of its
-- own. The connector token that goes with it is deliberately not stored
-- anywhere: it is read from the provider when a configure_tunnel is built, so
-- there is one copy of it and it is Cloudflare's.
ALTER TABLE hosts ADD COLUMN tunnel_provider_id TEXT NOT NULL DEFAULT '';
