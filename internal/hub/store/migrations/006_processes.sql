-- 006_processes.sql -- process and port inventory (FUTURE 6).
--
-- Two tables, both current snapshots per host, replaced whole on every
-- report exactly as units and containers already are in 001_initial.sql --
-- except neither is diffed the way units and containers are. A process
-- inventory is not a state machine: there is no "process failed", only what
-- is running right now, so processes carries no history and raises no event.
-- A listener is worth one bit of history -- whether it is there or not --
-- which is exactly what listener_opened and listener_closed say; the table
-- itself still only ever holds the current snapshot.
--
-- org_id, the row-level security it is compared against, and the policy
-- text are exactly what 002_organizations.sql put on every other tenant
-- table: both tables are created after organizations exist, so there is no
-- backfill default to add and drop again, exactly as container_samples in
-- 004_container_samples.sql.

CREATE TABLE processes (
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id     TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    pid         INTEGER NOT NULL,
    ppid        INTEGER NOT NULL DEFAULT 0,
    -- Quoted throughout this file and in every query against it: unquoted,
    -- user reads as the SQL keyword equivalent to CURRENT_USER, not as this
    -- column's name.
    "user"      TEXT NOT NULL DEFAULT '',
    command     TEXT NOT NULL DEFAULT '',
    cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    rss         BIGINT NOT NULL DEFAULT 0,
    -- NULL when the agent could not read /proc/uptime to turn the kernel's
    -- own boot-relative starttime into a wall-clock instant.
    started_at  TIMESTAMPTZ,
    PRIMARY KEY (host_id, pid)
);

CREATE INDEX processes_org ON processes(org_id);

CREATE TABLE listeners (
    org_id  TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    proto   TEXT NOT NULL,
    address TEXT NOT NULL DEFAULT '',
    port    INTEGER NOT NULL,
    -- 0 when the agent could not determine which process holds the socket
    -- open -- no permission to read another user's file descriptors, most
    -- often -- which is a fact about the read, not a reason to drop the row.
    pid     INTEGER NOT NULL DEFAULT 0,
    command TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (host_id, proto, address, port)
);

CREATE INDEX listeners_org ON listeners(org_id);

ALTER TABLE processes ENABLE ROW LEVEL SECURITY;
ALTER TABLE processes FORCE ROW LEVEL SECURITY;
ALTER TABLE listeners ENABLE ROW LEVEL SECURITY;
ALTER TABLE listeners FORCE ROW LEVEL SECURITY;

CREATE POLICY processes_org ON processes
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY listeners_org ON listeners
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
