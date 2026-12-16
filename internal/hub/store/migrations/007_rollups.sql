-- 007_rollups.sql -- downsampled history (FUTURE 3).
--
-- Two rollup tiers per time series table: a 5-minute average of raw rows, and
-- an hourly average of the 5-minute ones. Every numeric column raw carries is
-- averaged, and the columns a chart most wants the shape of a spike from --
-- cpu_percent for samples and container_samples, mem_used and disk_used for
-- samples, used for disk_samples -- also get their min and max over the
-- bucket, so a rollup can be told apart from a flat line that happens to
-- share its average. The read path (Samples, MountSeries, ContainerSeries)
-- does not select these min/max columns today; they are here for the chart
-- that will.
--
-- Every rollup table is keyed the way its source is read: (org_id, host_id,
-- at), a path or a container_id joining the two where the source itself
-- carries one. The key is a real PRIMARY KEY here, unlike samples and its
-- siblings, because the rollup ticker's INSERT ... ON CONFLICT DO UPDATE is
-- how it stays idempotent -- a bucket recomputed after a restart overwrites
-- itself instead of doubling.
--
-- rollup_marks is the high-water mark: one row per (destination table,
-- organization, host) naming the instant every source row at or before which
-- has already been rolled into it. "table" is reserved in PostgreSQL, so the
-- column is table_name; the concept is the one FUTURE 3 named.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE samples_5m (
    org_id          TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id         TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    at              TIMESTAMPTZ NOT NULL, -- the bucket's start
    cpu_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_used        DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_total       DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_used       DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_total      DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_used       DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_total      DOUBLE PRECISION NOT NULL DEFAULT 0,
    load1           DOUBLE PRECISION NOT NULL DEFAULT 0,
    load5           DOUBLE PRECISION NOT NULL DEFAULT 0,
    load15          DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx          DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_tx          DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_mem_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_mem_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_disk_used   DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_disk_used   DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, host_id, at)
);

-- Retention deletes across every host by age; the primary key leads with
-- org_id and host_id and cannot serve that scan.
CREATE INDEX samples_5m_at ON samples_5m(at);

CREATE TABLE samples_1h (LIKE samples_5m INCLUDING DEFAULTS);
ALTER TABLE samples_1h ADD PRIMARY KEY (org_id, host_id, at);
ALTER TABLE samples_1h ADD FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE samples_1h ADD FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;
CREATE INDEX samples_1h_at ON samples_1h(at);

CREATE TABLE disk_samples_5m (
    org_id   TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id  TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    path     TEXT NOT NULL,
    at       TIMESTAMPTZ NOT NULL,
    total    DOUBLE PRECISION NOT NULL DEFAULT 0,
    used     DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_used DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_used DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, host_id, path, at)
);

CREATE INDEX disk_samples_5m_at ON disk_samples_5m(at);

CREATE TABLE disk_samples_1h (LIKE disk_samples_5m INCLUDING DEFAULTS);
ALTER TABLE disk_samples_1h ADD PRIMARY KEY (org_id, host_id, path, at);
ALTER TABLE disk_samples_1h ADD FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE disk_samples_1h ADD FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;
CREATE INDEX disk_samples_1h_at ON disk_samples_1h(at);

CREATE TABLE container_samples_5m (
    org_id          TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id         TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_id    TEXT NOT NULL,
    -- The container's name in the bucket, same idea as container_samples.name:
    -- kept so a caller can still ask for this series by name after a redeploy.
    name            TEXT NOT NULL DEFAULT '',
    at              TIMESTAMPTZ NOT NULL,
    cpu_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_used        DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_limit       DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx          DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_tx          DOUBLE PRECISION NOT NULL DEFAULT 0,
    -- The monotonic counter's peak in the bucket, not its average -- exactly
    -- what bucketedContainerSeries already does for a raw-table read.
    restarts        INTEGER NOT NULL DEFAULT 0,
    min_cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_mem_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_mem_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, host_id, container_id, at)
);

CREATE INDEX container_samples_5m_at ON container_samples_5m(at);

CREATE TABLE container_samples_1h (LIKE container_samples_5m INCLUDING DEFAULTS);
ALTER TABLE container_samples_1h ADD PRIMARY KEY (org_id, host_id, container_id, at);
ALTER TABLE container_samples_1h ADD FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE container_samples_1h ADD FOREIGN KEY (host_id) REFERENCES hosts(id) ON DELETE CASCADE;
CREATE INDEX container_samples_1h_at ON container_samples_1h(at);

CREATE TABLE rollup_marks (
    -- Which destination table this mark tracks: "samples_5m", "samples_1h",
    -- "disk_samples_5m", and so on for every rollup table above.
    table_name TEXT NOT NULL,
    org_id     TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id    TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    -- Every source row at or before this instant has already been folded into
    -- table_name for this host. The next run starts here, which is what makes
    -- a restart resume instead of re-rolling everything since the beginning.
    through    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (table_name, org_id, host_id)
);

ALTER TABLE samples_5m           ENABLE ROW LEVEL SECURITY;
ALTER TABLE samples_1h           ENABLE ROW LEVEL SECURITY;
ALTER TABLE disk_samples_5m      ENABLE ROW LEVEL SECURITY;
ALTER TABLE disk_samples_1h      ENABLE ROW LEVEL SECURITY;
ALTER TABLE container_samples_5m ENABLE ROW LEVEL SECURITY;
ALTER TABLE container_samples_1h ENABLE ROW LEVEL SECURITY;
ALTER TABLE rollup_marks         ENABLE ROW LEVEL SECURITY;

ALTER TABLE samples_5m           FORCE ROW LEVEL SECURITY;
ALTER TABLE samples_1h           FORCE ROW LEVEL SECURITY;
ALTER TABLE disk_samples_5m      FORCE ROW LEVEL SECURITY;
ALTER TABLE disk_samples_1h      FORCE ROW LEVEL SECURITY;
ALTER TABLE container_samples_5m FORCE ROW LEVEL SECURITY;
ALTER TABLE container_samples_1h FORCE ROW LEVEL SECURITY;
ALTER TABLE rollup_marks         FORCE ROW LEVEL SECURITY;

CREATE POLICY samples_5m_org ON samples_5m
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY samples_1h_org ON samples_1h
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY disk_samples_5m_org ON disk_samples_5m
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY disk_samples_1h_org ON disk_samples_1h
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY container_samples_5m_org ON container_samples_5m
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY container_samples_1h_org ON container_samples_1h
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY rollup_marks_org ON rollup_marks
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
