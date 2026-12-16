-- 003_disk_mounts.sql -- per-mount disk usage (FUTURE 2).
--
-- One row per mount per sample, alongside the root-only figures samples
-- still carries. No primary key, like samples itself: nothing addresses a
-- single row, and an unkeyed table needs no composite key that org_id would
-- have to join.
--
-- org_id, the row-level security it is compared against, and the policy
-- text are exactly what 002_organizations.sql put on every other tenant
-- table: this table is created after organizations exist, so there is no
-- backfill default to add and drop again.

CREATE TABLE disk_samples (
    org_id  TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    at      TIMESTAMPTZ NOT NULL,
    path    TEXT NOT NULL,
    fstype  TEXT NOT NULL DEFAULT '',
    total   BIGINT NOT NULL DEFAULT 0,
    used    BIGINT NOT NULL DEFAULT 0
);

-- Every read of disk_samples is one host and one mount over a window, and the
-- latest usage of a mount is the same index read backwards.
CREATE INDEX disk_samples_host_path_at ON disk_samples(host_id, path, at);
-- Retention deletes across all hosts by age, which the index above cannot serve.
CREATE INDEX disk_samples_at ON disk_samples(at);
-- Every read of this table also carries org_id, exactly like samples_org and
-- the other indexes 002_organizations.sql added for the tables that had none.
CREATE INDEX disk_samples_org ON disk_samples(org_id);

ALTER TABLE disk_samples ENABLE ROW LEVEL SECURITY;
ALTER TABLE disk_samples FORCE ROW LEVEL SECURITY;

CREATE POLICY disk_samples_org ON disk_samples
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
