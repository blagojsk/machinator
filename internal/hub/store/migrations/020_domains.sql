-- 020_domains.sql -- domains and the proxy on each host (FUTURE 13).
--
-- A domain is one hostname served on one host for one application. The hub
-- keeps them; the agent keeps nothing, because a configure_proxy command
-- carries the host's whole route set every time -- the same reason a report
-- is a snapshot and never a delta.
--
-- host_id carries a foreign key, unlike deployments.host_id: a deployment is
-- the record of what ran where and must outlive the host, while a domain is
-- configuration for a machine and means nothing once that machine is gone.
--
-- The column is is_primary, not primary: PRIMARY is a reserved word in
-- PostgreSQL, and a column that needs quoting at every call site is the
-- mistake waiting to happen -- the same reason deployments has commit_sha.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE domains (
    id             TEXT PRIMARY KEY,                       -- eight hex characters
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    application_id TEXT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    host_id        TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    domain         TEXT NOT NULL,
    -- The compose service the request is proxied to. Docker Compose gives
    -- every service a network alias of its own name, so this is what
    -- resolves once the proxy is connected to the project's network.
    service        TEXT NOT NULL DEFAULT '',
    port           INTEGER NOT NULL DEFAULT 0 CHECK (port >= 0 AND port < 65536),
    is_primary     BOOLEAN NOT NULL DEFAULT FALSE,
    -- The domain this one answers 308 to; NULL for a proxied domain. A
    -- redirect still needs its own certificate, which is why it is a row
    -- here and not a field on the domain it points at.
    redirect_to    TEXT REFERENCES domains(id) ON DELETE SET NULL,
    tls            BOOLEAN NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL,
    -- One host answers one name once. hosts.id is unique across the hub, so
    -- this is unique per organization as well without saying so.
    UNIQUE (host_id, domain)
);

CREATE INDEX domains_org ON domains(org_id);
CREATE INDEX domains_application ON domains(org_id, application_id);

ALTER TABLE domains ENABLE ROW LEVEL SECURITY;
ALTER TABLE domains FORCE ROW LEVEL SECURITY;

CREATE POLICY domains_org ON domains
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- The proxy is a property of the host, not of the fleet: one host may serve
-- domains while another only reports. proxy_email is NULL for a host whose
-- proxy has never been turned on, and for one turned on with no address --
-- which is what an internal-only route set needs, since nothing asks a
-- certificate authority for anything.
ALTER TABLE hosts ADD COLUMN proxy_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE hosts ADD COLUMN proxy_email   TEXT;
