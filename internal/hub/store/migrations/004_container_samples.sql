-- 004_container_samples.sql -- container metrics (FUTURE 37).
--
-- One row per running container per interval. No primary key, like samples
-- and disk_samples: nothing addresses a single row, and an unkeyed table
-- needs no composite key that org_id would have to join.
--
-- org_id, the row-level security it is compared against, and the policy
-- text are exactly what 002_organizations.sql put on every other tenant
-- table: this table is created after organizations exist, so there is no
-- backfill default to add and drop again.

CREATE TABLE container_samples (
    org_id       TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id      TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    -- container_id and name are both kept, exactly as the containers table
    -- keeps them: a redeploy gives a container a new id under the same name,
    -- and a caller asking for a container's history by either one still
    -- wants it to survive that.
    container_id TEXT NOT NULL,
    name         TEXT NOT NULL DEFAULT '',
    at           TIMESTAMPTZ NOT NULL,
    cpu_percent  DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_used     BIGINT NOT NULL DEFAULT 0,
    mem_limit    BIGINT NOT NULL DEFAULT 0,
    net_rx       BIGINT NOT NULL DEFAULT 0,
    net_tx       BIGINT NOT NULL DEFAULT 0,
    restarts     INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX container_samples_host_container_at ON container_samples(host_id, container_id, at);
-- Retention deletes across all hosts by age, which the index above cannot serve.
CREATE INDEX container_samples_at ON container_samples(at);
-- Every read of this table also carries org_id, exactly like samples_org and
-- the other indexes 002_organizations.sql added for the tables that had none.
CREATE INDEX container_samples_org ON container_samples(org_id);

ALTER TABLE container_samples ENABLE ROW LEVEL SECURITY;
ALTER TABLE container_samples FORCE ROW LEVEL SECURITY;

CREATE POLICY container_samples_org ON container_samples
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
