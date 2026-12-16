-- 010_cleanup.sql -- scheduled Docker cleanup per host (FUTURE 31, the disk
-- cleanup half; the other half, cron-like commands inside an application's
-- container, moved to FUTURE 27 with applications).
--
-- One row per host per schedule; a host may hold more than one, each with
-- its own kinds and thresholds. org_id, the row-level security it is
-- compared against, and the policy text are exactly what
-- 002_organizations.sql put on every other tenant table.

CREATE TABLE cleanup_schedules (
    id             BIGSERIAL PRIMARY KEY,
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id        TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    kinds          TEXT[] NOT NULL,
    every_hours    INTEGER NOT NULL,
    -- NULL means the root filesystem crossing a percentage never triggers
    -- this schedule on its own; only every_hours does.
    when_disk_over INTEGER,
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    last_run       TIMESTAMPTZ
);

-- The scheduler ticker reads every schedule of every host each sweep, and a
-- host page reads one host's own.
CREATE INDEX cleanup_schedules_host_id ON cleanup_schedules(host_id);
-- Every read of this table also carries org_id, exactly like samples_org and
-- the other indexes 002_organizations.sql added for the tables that had none.
CREATE INDEX cleanup_schedules_org ON cleanup_schedules(org_id);

ALTER TABLE cleanup_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE cleanup_schedules FORCE ROW LEVEL SECURITY;

CREATE POLICY cleanup_schedules_org ON cleanup_schedules
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
