-- 005_notification_channels.sql -- channels and routes, replacing the single
-- webhook URL. A channel is a destination; a route decides which events reach
-- it. Both are tenant tables that come into being after
-- 002_organizations.sql, so unlike the tables that predate it they carry
-- org_id, row-level security and a policy from their CREATE TABLE onward --
-- there is no already-there row to backfill and no DEFAULT to drop again.
--
-- config is JSONB rather than a column per possible field: the five kinds
-- this migration knows about (webhook, slack, discord, telegram, email) each
-- need different fields, and the vocabulary of kinds is expected to grow
-- before the schema for any one of them changes. Secrets inside it -- a
-- webhook URL, a bot token -- are stored as given; encrypting them at rest is
-- FUTURE 24/43.

CREATE TABLE channels (
    id         BIGSERIAL PRIMARY KEY,
    org_id     TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    -- A name is unique inside an organization, not across the hub -- the same
    -- rule 002_organizations.sql gives a host, a check and a token.
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('webhook', 'slack', 'discord', 'telegram', 'email')),
    config     JSONB NOT NULL DEFAULT '{}',
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, name)
);

CREATE TABLE routes (
    id           BIGSERIAL PRIMARY KEY,
    org_id       TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    channel_id   BIGINT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    -- An event kind such as unit_failed, or '' to match every kind. Unlike
    -- events.host_id and every other host_id in this schema, this column
    -- carries no foreign key: a route survives the host it names being
    -- removed, and simply stops matching anything once that host is gone.
    kind         TEXT NOT NULL DEFAULT '',
    host_id      TEXT NOT NULL DEFAULT '',
    min_severity TEXT NOT NULL CHECK (min_severity IN ('info', 'warning', 'critical'))
);

-- Every notification decides its channels by joining routes to channels on
-- this key; channels_org and routes_org serve the reads that go straight to
-- one organization's rows instead.
CREATE INDEX routes_channel_id ON routes(channel_id);
CREATE INDEX channels_org ON channels(org_id);
CREATE INDEX routes_org ON routes(org_id);

-- severity_rank orders the three severities from least to most urgent, so a
-- route's min_severity floor is a <= comparison instead of a CASE repeated at
-- every call site that needs one.
CREATE FUNCTION severity_rank(severity TEXT) RETURNS SMALLINT AS $$
    SELECT CASE severity
        WHEN 'critical' THEN 2
        WHEN 'warning' THEN 1
        ELSE 0
    END
$$ LANGUAGE SQL IMMUTABLE;

-- The second layer, the same shape 002_organizations.sql put around every
-- other tenant table: app.org_id compared by a FORCEd policy, with
-- app.across the deliberate exception for the tickers and the operator. See
-- that migration for why FORCE matters and why the comparison fails closed
-- when app.org_id is unset.
ALTER TABLE channels ENABLE ROW LEVEL SECURITY;
ALTER TABLE routes   ENABLE ROW LEVEL SECURITY;
ALTER TABLE channels FORCE ROW LEVEL SECURITY;
ALTER TABLE routes   FORCE ROW LEVEL SECURITY;

CREATE POLICY channels_org ON channels
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY routes_org ON routes
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
