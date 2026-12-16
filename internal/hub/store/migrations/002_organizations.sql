-- 002_organizations.sql -- the tenant, and the boundary around it.
--
-- Three things happen here, in this order. The tables above tenancy are
-- created: organizations, the users who sign in, their memberships, the
-- invitations that will offer one, and the dashboard's sessions. Every table
-- that holds a tenant's data gains org_id, and v0.1's rows are given to one
-- default organization. Then row-level security is switched on over all of
-- them, so the boundary holds in the database and not only in the code above
-- it.
--
-- org_id is denormalised onto every tenant table on purpose, samples and
-- check_results included, even though each could reach an organization
-- through its host or its check. A policy is then a comparison of one column
-- on the row being read or written, with no join for the planner to get wrong
-- and nothing to recurse into.

CREATE TABLE organizations (
    -- Eight hex characters, like a host id: short enough to read in a URL and
    -- in a log line, random so it says nothing about how many there are.
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    -- Lower-cased before it is written, so "A@b.com" and "a@b.com" cannot
    -- both exist and sign-in needs no case-insensitive index.
    email         TEXT NOT NULL UNIQUE,
    name          TEXT NOT NULL DEFAULT '',
    -- PBKDF2-SHA256, salt and iteration count inside the string. Unlike a
    -- token, a password is something a person chose, so it gets a slow hash.
    password_hash TEXT NOT NULL,
    -- The platform operator. Not a role in any organization: an admin sees
    -- every organization and is a member of none by virtue of this column.
    is_admin      BOOLEAN NOT NULL DEFAULT FALSE,
    -- A user is deactivated, never deleted: their events still name them.
    active        BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL
);

CREATE TABLE memberships (
    org_id     TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- The vocabulary is closed here as well as in Go: a role the database
    -- does not recognise cannot be written by any path.
    role       TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (org_id, user_id)
);

-- "Which organizations may this user see?" is the question every page load
-- asks, and the primary key above cannot serve it.
CREATE INDEX memberships_user ON memberships(user_id);

CREATE TABLE invitations (
    id          TEXT PRIMARY KEY,
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    email       TEXT NOT NULL,
    role        TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'operator', 'viewer')),
    -- Hex SHA-256 of the secret in the acceptance link, like every other
    -- secret here. The link is shown once, when the invitation is created.
    token_hash  TEXT NOT NULL UNIQUE,
    expires_at  TIMESTAMPTZ NOT NULL,
    -- NULL while the invitation is outstanding.
    accepted_at TIMESTAMPTZ
);

CREATE INDEX invitations_org ON invitations(org_id);

CREATE TABLE sessions (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX sessions_user ON sessions(user_id);

-- The organization v0.1's rows move into. Its id is fixed rather than random
-- because a migration has to produce the same database everywhere it runs:
-- an id from crypto/rand at migration time would differ between two hubs that
-- applied the same file, and nothing downstream could name it.
INSERT INTO organizations (id, name, created_at) VALUES ('00000000', 'default', now());

-- Every tenant table gains org_id. The DEFAULT is what backfills the rows
-- that are already there, and it is dropped again immediately: after this
-- migration an insert names its organization or fails.
ALTER TABLE hosts          ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE samples        ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE units          ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE containers     ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE events         ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE checks         ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE check_results  ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE alerts         ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE tokens         ADD COLUMN org_id TEXT NOT NULL DEFAULT '00000000' REFERENCES organizations(id) ON DELETE CASCADE;

ALTER TABLE hosts         ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE samples       ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE units         ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE containers    ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE events        ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE checks        ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE check_results ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE alerts        ALTER COLUMN org_id DROP DEFAULT;
ALTER TABLE tokens        ALTER COLUMN org_id DROP DEFAULT;

-- A name is unique inside an organization, not across the hub: two customers
-- both call a host "web-1", and one of them registering it must not tell the
-- other that the name is taken.
ALTER TABLE hosts  DROP CONSTRAINT hosts_name_key;
ALTER TABLE checks DROP CONSTRAINT checks_name_key;
ALTER TABLE tokens DROP CONSTRAINT tokens_name_key;
ALTER TABLE hosts  ADD CONSTRAINT hosts_org_name_key  UNIQUE (org_id, name);
ALTER TABLE checks ADD CONSTRAINT checks_org_name_key UNIQUE (org_id, name);
ALTER TABLE tokens ADD CONSTRAINT tokens_org_name_key UNIQUE (org_id, name);

-- token_hash and hash stay unique across the whole table: a secret resolves
-- to its principal before any organization is known, which is how the
-- organization is discovered in the first place.

-- "One open alert per key" is per organization now, for the same reason.
DROP INDEX alerts_one_open_per_key;
CREATE UNIQUE INDEX alerts_one_open_per_key ON alerts(org_id, key) WHERE resolved_at IS NULL;

-- An index that starts with org_id for the tables that have none: every read
-- of these carries the organization, and the indexes 001 created start with a
-- host, a check or an instant instead. hosts, checks and tokens need no such
-- index -- the unique constraints above are one.
CREATE INDEX samples_org       ON samples(org_id);
CREATE INDEX units_org         ON units(org_id);
CREATE INDEX containers_org    ON containers(org_id);
CREATE INDEX events_org_at     ON events(org_id, at);
CREATE INDEX check_results_org ON check_results(org_id);
CREATE INDEX alerts_org        ON alerts(org_id);

-- The second layer. Every query above this file already carries org_id in its
-- WHERE clause; these policies are what holds when one does not.
--
-- app.org_id is set with SET LOCAL by the organization-scoped handle, so it
-- lives for one transaction and cannot leak onto the next borrower of a
-- pooled connection. Unset, current_setting(..., true) is NULL, NULL = org_id
-- is NULL rather than true, and the table reads as empty: the policy fails
-- closed, which is the property worth having when a new table is added and
-- someone forgets a WHERE clause.
--
-- app.across is the deliberate exception, set by the handle the tickers and
-- the operator use -- retention, offline detection, `mach host list`, and the
-- two lookups that resolve a secret to the organization it belongs to.
--
-- FORCE is what makes this worth switching on at all: without it the policies
-- would not apply to the role that owns the tables, which on a self-hosted
-- hub is the role the hub connects as. Superusers and roles with BYPASSRLS
-- are outside RLS entirely, by PostgreSQL's own rules -- a hub that connects
-- as one has the WHERE clauses and nothing beneath them.

ALTER TABLE hosts         ENABLE ROW LEVEL SECURITY;
ALTER TABLE samples       ENABLE ROW LEVEL SECURITY;
ALTER TABLE units         ENABLE ROW LEVEL SECURITY;
ALTER TABLE containers    ENABLE ROW LEVEL SECURITY;
ALTER TABLE events        ENABLE ROW LEVEL SECURITY;
ALTER TABLE checks        ENABLE ROW LEVEL SECURITY;
ALTER TABLE check_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE alerts        ENABLE ROW LEVEL SECURITY;
ALTER TABLE tokens        ENABLE ROW LEVEL SECURITY;

ALTER TABLE hosts         FORCE ROW LEVEL SECURITY;
ALTER TABLE samples       FORCE ROW LEVEL SECURITY;
ALTER TABLE units         FORCE ROW LEVEL SECURITY;
ALTER TABLE containers    FORCE ROW LEVEL SECURITY;
ALTER TABLE events        FORCE ROW LEVEL SECURITY;
ALTER TABLE checks        FORCE ROW LEVEL SECURITY;
ALTER TABLE check_results FORCE ROW LEVEL SECURITY;
ALTER TABLE alerts        FORCE ROW LEVEL SECURITY;
ALTER TABLE tokens        FORCE ROW LEVEL SECURITY;

CREATE POLICY hosts_org ON hosts
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY samples_org ON samples
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY units_org ON units
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY containers_org ON containers
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY events_org ON events
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY checks_org ON checks
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY check_results_org ON check_results
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY alerts_org ON alerts
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY tokens_org ON tokens
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
