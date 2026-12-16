-- 013_projects.sql -- projects, environments, applications and tags (FUTURE 25).
--
-- The hierarchy inside an organization. A project holds environments, an
-- environment holds applications, and an application names the hosts it runs
-- on. Nothing is added to hosts: an application points at its hosts through
-- applications.hosts, so a host stays what an agent reports about a machine
-- and a host's applications are found by asking this table.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.
-- These tables are created after organizations exist, so there is no backfill
-- default to add and drop again.

CREATE TABLE projects (
    -- Eight hex characters, like an organization or a host id.
    id          TEXT PRIMARY KEY,
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    -- Unique per organization, never across the hub: two customers both have
    -- a project called "api".
    UNIQUE (org_id, name)
);

CREATE TABLE environments (
    id         TEXT PRIMARY KEY,
    org_id     TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);

-- The unique constraint above starts with project_id, so it is no use to a
-- policy or a read that carries the organization; this is that index.
CREATE INDEX environments_org ON environments(org_id);

CREATE TABLE applications (
    id             TEXT PRIMARY KEY,
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    -- A placeholder vocabulary, closed here as well as in Go. Deploys will
    -- widen it, which is a new constant, a new value in this check added by
    -- the next migration, and something that runs it.
    kind           TEXT NOT NULL CHECK (kind IN ('compose', 'image', 'static')),
    -- Opaque to this schema beyond being an object: today {"kind", "ref"},
    -- tomorrow whatever a deploy needs, without an ALTER TABLE for each one.
    source         JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(source) = 'object'),
    -- Host ids. Not a foreign key -- PostgreSQL has none for an array
    -- element -- so a removed host leaves an id here that matches no host,
    -- which reads as "runs on nothing" rather than as a broken row.
    hosts          TEXT[] NOT NULL DEFAULT '{}',
    created_at     TIMESTAMPTZ NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL,
    UNIQUE (environment_id, name)
);

CREATE INDEX applications_org ON applications(org_id);
CREATE INDEX applications_project ON applications(project_id);
-- "Which applications run on this host?" is `$1 = ANY(hosts)`, which only a
-- GIN index over the array can answer without reading every row.
CREATE INDEX applications_hosts ON applications USING GIN (hosts);

CREATE TABLE tags (
    org_id    TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    kind      TEXT NOT NULL CHECK (kind IN ('project', 'environment', 'application', 'host')),
    -- No foreign key: target_id names a row in one of four tables, and the
    -- kind says which. A tag whose target is gone is a dangling label, which
    -- the delete of each target clears explicitly.
    target_id TEXT NOT NULL,
    tag       TEXT NOT NULL,
    PRIMARY KEY (org_id, kind, target_id, tag)
);

-- The cross-cutting view -- "everything tagged payments" -- reads by tag
-- rather than by target, which the primary key above cannot serve.
CREATE INDEX tags_org_tag ON tags(org_id, tag);

ALTER TABLE projects     ENABLE ROW LEVEL SECURITY;
ALTER TABLE environments ENABLE ROW LEVEL SECURITY;
ALTER TABLE applications ENABLE ROW LEVEL SECURITY;
ALTER TABLE tags         ENABLE ROW LEVEL SECURITY;

ALTER TABLE projects     FORCE ROW LEVEL SECURITY;
ALTER TABLE environments FORCE ROW LEVEL SECURITY;
ALTER TABLE applications FORCE ROW LEVEL SECURITY;
ALTER TABLE tags         FORCE ROW LEVEL SECURITY;

CREATE POLICY projects_org ON projects
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY environments_org ON environments
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY applications_org ON applications
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY tags_org ON tags
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
