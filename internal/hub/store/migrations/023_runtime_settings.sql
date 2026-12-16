-- 023_runtime_settings.sql -- application runtime settings and scheduled
-- tasks (FUTURE 27).
--
-- Two halves of one idea: what an application's containers are allowed to be,
-- and what it is asked to do on a schedule inside them.
--
-- settings is its own column and not another key in source. source is what an
-- application is built from and a deploy reads it whole; settings is what the
-- application's containers are limited to and it is written by one call of its
-- own. Keeping them apart is what lets UpdateApplication replace an
-- application wholesale without a body that predates settings erasing them.

ALTER TABLE applications
    ADD COLUMN settings JSONB NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(settings) = 'object');

-- A task is part of an application's definition: a name, the service to run
-- in, the argv to run, and when. It is never a command a request carries --
-- the API and MCP name a task by id and the hub reads the argv out of this
-- table, which is the whole difference between this and the arbitrary-command
-- endpoint machinator does not have (FUTURE 10, CUT).
--
-- argv is TEXT[] and not TEXT: a single string would have to be split by
-- something, and whatever split it would be a shell nobody meant to run.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.
CREATE TABLE application_tasks (
    id             TEXT PRIMARY KEY,                       -- eight hex characters
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    application_id TEXT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    -- The compose service to run inside; '' means the application's only
    -- service, which is what an image application has.
    service        TEXT NOT NULL DEFAULT '',
    argv           TEXT[] NOT NULL,
    -- "every <n>m", "every <n>h" or "daily at HH:MM", in UTC. Parsed in Go by
    -- model.ParseSchedule, which is the one reader of it.
    schedule       TEXT NOT NULL,
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    -- When a run was last started. It is also the claim: the sweep that finds
    -- a task due compares the value it read before moving it forward, so two
    -- hubs cannot start the same task twice.
    last_run_at    TIMESTAMPTZ,
    last_status    TEXT NOT NULL DEFAULT '' CHECK (last_status IN ('', 'succeeded', 'failed')),
    created_at     TIMESTAMPTZ NOT NULL,
    CHECK (cardinality(argv) > 0),
    UNIQUE (application_id, name)
);

CREATE INDEX application_tasks_org ON application_tasks(org_id);
-- The sweep's own read: every enabled task, whatever organization it is in.
CREATE INDEX application_tasks_enabled ON application_tasks(created_at) WHERE enabled;

ALTER TABLE application_tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE application_tasks FORCE ROW LEVEL SECURITY;

CREATE POLICY application_tasks_org ON application_tasks
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
