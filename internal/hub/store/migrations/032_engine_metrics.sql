-- 032_engine_metrics.sql -- metrics from inside the programs a host runs: PostgreSQL and nginx.
--
-- engine_targets is one engine machinator is asked to read on a host. url_ciphertext is the operator's connection
-- URL sealed as a variable's value is (nonce || AES-256-GCM, the organization id as additional data), never returned
-- by any read; a managed database needs none, an nginx target with none is probed at its default. Each kind's own
-- shape is checked here and not left to the code that happens to write it.
--
-- alert_rules.metric is widened here to the ten engine metrics beside the four host ones, so a rule may name an
-- engine metric (owner, 2026-12-12). The release before this one writes only the four it knew, all of which the
-- wider check still admits: an expansion, safe for it to run against the migrated schema.
--
-- Every statement is guarded, so the file may run twice. It depends on no migration after 030: 031 belongs to
-- another change and the runner applies whatever files exist, in name order.

CREATE TABLE IF NOT EXISTS engine_targets (
    id             TEXT PRIMARY KEY,                       -- eight hex characters
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id        TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('postgresql', 'nginx')),
    name           TEXT NOT NULL,
    database_id    TEXT REFERENCES databases(id) ON DELETE CASCADE,
    url_ciphertext BYTEA,
    created_at     TIMESTAMPTZ NOT NULL,
    UNIQUE (host_id, name),
    CHECK ((kind = 'postgresql' AND num_nonnulls(database_id, url_ciphertext) = 1)
        OR (kind = 'nginx' AND database_id IS NULL))
);

CREATE INDEX IF NOT EXISTS engine_targets_org ON engine_targets(org_id);
CREATE INDEX IF NOT EXISTS engine_targets_database ON engine_targets(database_id) WHERE database_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS postgresql_samples (
    org_id                  TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id                 TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id               TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                      TIMESTAMPTZ NOT NULL,
    present                 BOOLEAN NOT NULL DEFAULT FALSE,
    connections_used        BIGINT NOT NULL DEFAULT 0,
    connections_max         BIGINT NOT NULL DEFAULT 0,
    database_bytes          BIGINT NOT NULL DEFAULT 0,
    xact_commit             BIGINT NOT NULL DEFAULT 0,
    xact_rollback           BIGINT NOT NULL DEFAULT 0,
    cache_hit_ratio         DOUBLE PRECISION,
    is_replica              BOOLEAN NOT NULL DEFAULT FALSE,
    replication_lag_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
    longest_query_seconds   DOUBLE PRECISION NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS postgresql_samples_host_target_at ON postgresql_samples(host_id, target_id, at);
CREATE INDEX IF NOT EXISTS postgresql_samples_org ON postgresql_samples(org_id);
CREATE INDEX IF NOT EXISTS postgresql_samples_at ON postgresql_samples(at);

CREATE TABLE IF NOT EXISTS nginx_samples (
    org_id             TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id            TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id          TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                 TIMESTAMPTZ NOT NULL,
    present            BOOLEAN NOT NULL DEFAULT FALSE,
    active_connections BIGINT NOT NULL DEFAULT 0,
    accepted           BIGINT NOT NULL DEFAULT 0,
    handled            BIGINT NOT NULL DEFAULT 0,
    requests           BIGINT NOT NULL DEFAULT 0,
    reading            BIGINT NOT NULL DEFAULT 0,
    writing            BIGINT NOT NULL DEFAULT 0,
    waiting            BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS nginx_samples_host_target_at ON nginx_samples(host_id, target_id, at);
CREATE INDEX IF NOT EXISTS nginx_samples_org ON nginx_samples(org_id);
CREATE INDEX IF NOT EXISTS nginx_samples_at ON nginx_samples(at);

CREATE TABLE IF NOT EXISTS postgresql_samples_5m (
    org_id                  TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id                 TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id               TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                      TIMESTAMPTZ NOT NULL,
    present                 BOOLEAN NOT NULL DEFAULT FALSE,
    connections_used        DOUBLE PRECISION NOT NULL DEFAULT 0,
    connections_max         DOUBLE PRECISION NOT NULL DEFAULT 0,
    database_bytes          DOUBLE PRECISION NOT NULL DEFAULT 0,
    xact_commit             DOUBLE PRECISION NOT NULL DEFAULT 0,
    xact_rollback           DOUBLE PRECISION NOT NULL DEFAULT 0,
    cache_hit_ratio         DOUBLE PRECISION,
    is_replica              BOOLEAN NOT NULL DEFAULT FALSE,
    replication_lag_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
    longest_query_seconds   DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_connections_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_connections_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_cache_hit_ratio     DOUBLE PRECISION,
    max_cache_hit_ratio     DOUBLE PRECISION,
    PRIMARY KEY (org_id, host_id, target_id, at)
);
CREATE INDEX IF NOT EXISTS postgresql_samples_5m_at ON postgresql_samples_5m(at);

CREATE TABLE IF NOT EXISTS nginx_samples_5m (
    org_id             TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id            TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id          TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                 TIMESTAMPTZ NOT NULL,
    present            BOOLEAN NOT NULL DEFAULT FALSE,
    active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    accepted           DOUBLE PRECISION NOT NULL DEFAULT 0,
    handled            DOUBLE PRECISION NOT NULL DEFAULT 0,
    requests           DOUBLE PRECISION NOT NULL DEFAULT 0,
    reading            DOUBLE PRECISION NOT NULL DEFAULT 0,
    writing            DOUBLE PRECISION NOT NULL DEFAULT 0,
    waiting            DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, host_id, target_id, at)
);
CREATE INDEX IF NOT EXISTS nginx_samples_5m_at ON nginx_samples_5m(at);

CREATE TABLE IF NOT EXISTS postgresql_samples_1h (
    org_id                  TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id                 TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id               TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                      TIMESTAMPTZ NOT NULL,
    present                 BOOLEAN NOT NULL DEFAULT FALSE,
    connections_used        DOUBLE PRECISION NOT NULL DEFAULT 0,
    connections_max         DOUBLE PRECISION NOT NULL DEFAULT 0,
    database_bytes          DOUBLE PRECISION NOT NULL DEFAULT 0,
    xact_commit             DOUBLE PRECISION NOT NULL DEFAULT 0,
    xact_rollback           DOUBLE PRECISION NOT NULL DEFAULT 0,
    cache_hit_ratio         DOUBLE PRECISION,
    is_replica              BOOLEAN NOT NULL DEFAULT FALSE,
    replication_lag_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
    longest_query_seconds   DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_connections_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_connections_used    DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_cache_hit_ratio     DOUBLE PRECISION,
    max_cache_hit_ratio     DOUBLE PRECISION,
    PRIMARY KEY (org_id, host_id, target_id, at)
);
CREATE INDEX IF NOT EXISTS postgresql_samples_1h_at ON postgresql_samples_1h(at);

CREATE TABLE IF NOT EXISTS nginx_samples_1h (
    org_id             TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    host_id            TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    target_id          TEXT NOT NULL REFERENCES engine_targets(id) ON DELETE CASCADE,
    at                 TIMESTAMPTZ NOT NULL,
    present            BOOLEAN NOT NULL DEFAULT FALSE,
    active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    accepted           DOUBLE PRECISION NOT NULL DEFAULT 0,
    handled            DOUBLE PRECISION NOT NULL DEFAULT 0,
    requests           DOUBLE PRECISION NOT NULL DEFAULT 0,
    reading            DOUBLE PRECISION NOT NULL DEFAULT 0,
    writing            DOUBLE PRECISION NOT NULL DEFAULT 0,
    waiting            DOUBLE PRECISION NOT NULL DEFAULT 0,
    min_active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_active_connections DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, host_id, target_id, at)
);
CREATE INDEX IF NOT EXISTS nginx_samples_1h_at ON nginx_samples_1h(at);

ALTER TABLE engine_targets ENABLE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples ENABLE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples ENABLE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples_5m ENABLE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples_1h ENABLE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples_5m ENABLE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples_1h ENABLE ROW LEVEL SECURITY;

ALTER TABLE engine_targets FORCE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples FORCE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples FORCE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples_5m FORCE ROW LEVEL SECURITY;
ALTER TABLE postgresql_samples_1h FORCE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples_5m FORCE ROW LEVEL SECURITY;
ALTER TABLE nginx_samples_1h FORCE ROW LEVEL SECURITY;

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY[
            'engine_targets',
            'postgresql_samples',
            'nginx_samples',
            'postgresql_samples_5m',
            'postgresql_samples_1h',
            'nginx_samples_5m',
            'nginx_samples_1h'] LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_policies WHERE schemaname = current_schema() AND tablename = t
                       AND policyname = t || '_org') THEN
            EXECUTE format('CREATE POLICY %I ON %I
                USING (org_id = current_setting(''app.org_id'', true) OR current_setting(''app.across'', true) = ''on'')
                WITH CHECK (org_id = current_setting(''app.org_id'', true)
                    OR current_setting(''app.across'', true) = ''on'')', t || '_org', t);
        END IF;
    END LOOP;
END $$;

-- 016_alert_rules.sql wrote the check inline, so it carries the name PostgreSQL gave it. It is replaced only when the
-- one in place does not yet name the engine metrics, so a second run finds the work done.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_check'
                     AND pg_get_constraintdef(oid) LIKE '%nginx.waiting%') THEN
        ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_check;
        ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_check CHECK (metric IN (
            'cpu_percent', 'memory_percent', 'disk_max_percent', 'load1',
            'postgresql.connections_used', 'postgresql.connections_used_percent', 'postgresql.database_bytes',
            'postgresql.cache_hit_ratio', 'postgresql.replication_lag_seconds', 'postgresql.longest_query_seconds',
            'nginx.active_connections', 'nginx.reading', 'nginx.writing', 'nginx.waiting'));
    END IF;
END $$;
