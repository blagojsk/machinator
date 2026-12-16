-- 001_initial.sql -- every table in "The store".
--
-- A migration that has shipped is never edited; the next change is the next
-- numbered file. Files apply in name order, each in its own transaction, and
-- all of them under one advisory lock so a hub and the management CLI starting
-- together cannot both create the same table.
--
-- Two encodings run through the whole schema. An instant is TIMESTAMPTZ, always
-- written in UTC; a column that can mean "never" -- first_seen before the first
-- report, last_used before the first request, resolved_at while an alert is
-- open -- is nullable, and NULL is what the store reads back as time.Time{}.
-- Everything a row cannot exist without (samples.at, events.at) is NOT NULL.

CREATE TABLE hosts (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    -- The SHA-256 of the host's token, hex-encoded. The token itself is shown
    -- once, when the host is added, and never stored.
    token_hash    TEXT NOT NULL UNIQUE,
    -- The HostInfo columns. A host that has never reported has them empty
    -- rather than absent, so a read needs no NULL handling.
    hostname      TEXT NOT NULL DEFAULT '',
    os            TEXT NOT NULL DEFAULT '',
    kernel        TEXT NOT NULL DEFAULT '',
    arch          TEXT NOT NULL DEFAULT '',
    cpus          INTEGER NOT NULL DEFAULT 0,
    mem_total     BIGINT NOT NULL DEFAULT 0,
    boot_time     TIMESTAMPTZ,
    agent_version TEXT NOT NULL DEFAULT '',
    first_seen    TIMESTAMPTZ,
    last_seen     TIMESTAMPTZ,
    online        BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE samples (
    host_id     TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    at          TIMESTAMPTZ NOT NULL,
    -- A percentage and a load average are fractions; everything measured in
    -- bytes is a counter, and BIGINT holds every byte count a machine can
    -- report for as long as it stays under eight exabytes.
    cpu_percent DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_used    BIGINT NOT NULL DEFAULT 0,
    mem_total   BIGINT NOT NULL DEFAULT 0,
    swap_used   BIGINT NOT NULL DEFAULT 0,
    swap_total  BIGINT NOT NULL DEFAULT 0,
    disk_used   BIGINT NOT NULL DEFAULT 0,
    disk_total  BIGINT NOT NULL DEFAULT 0,
    load1       DOUBLE PRECISION NOT NULL DEFAULT 0,
    load5       DOUBLE PRECISION NOT NULL DEFAULT 0,
    load15      DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx      BIGINT NOT NULL DEFAULT 0,
    net_tx      BIGINT NOT NULL DEFAULT 0
);

-- Every read of samples is one host over a window, and the newest sample of a
-- host is the same index read backwards.
CREATE INDEX samples_host_at ON samples(host_id, at);
-- Retention deletes across all hosts by age, which the index above cannot serve.
CREATE INDEX samples_at ON samples(at);

-- units and containers hold the current snapshot per host, replaced whole on
-- every report. There is no history here: what changed is an event.
CREATE TABLE units (
    host_id      TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    load_state   TEXT NOT NULL DEFAULT '',
    active_state TEXT NOT NULL DEFAULT '',
    sub_state    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (host_id, name)
);

-- The fleet status counts failed units across every host.
CREATE INDEX units_active_state ON units(active_state);

CREATE TABLE containers (
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    id      TEXT NOT NULL,
    name    TEXT NOT NULL DEFAULT '',
    image   TEXT NOT NULL DEFAULT '',
    state   TEXT NOT NULL DEFAULT '',
    status  TEXT NOT NULL DEFAULT '',
    created TIMESTAMPTZ,
    PRIMARY KEY (host_id, id)
);

CREATE INDEX containers_state ON containers(state);

CREATE TABLE events (
    id       BIGSERIAL PRIMARY KEY,
    at       TIMESTAMPTZ NOT NULL,
    -- NULL for an event that belongs to no host: a check going down, or an
    -- action on the hub's own configuration.
    host_id  TEXT REFERENCES hosts(id) ON DELETE CASCADE,
    kind     TEXT NOT NULL,
    subject  TEXT NOT NULL DEFAULT '',
    message  TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL,
    actor    TEXT NOT NULL DEFAULT ''
);

CREATE INDEX events_at ON events(at);
CREATE INDEX events_host_at ON events(host_id, at);
CREATE INDEX events_kind_at ON events(kind, at);

CREATE TABLE checks (
    id               BIGSERIAL PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    url              TEXT NOT NULL,
    interval_seconds INTEGER NOT NULL,
    timeout_seconds  INTEGER NOT NULL,
    -- 0 means any 2xx counts as success.
    expect_status    INTEGER NOT NULL DEFAULT 0,
    enabled          BOOLEAN NOT NULL DEFAULT TRUE
);

CREATE TABLE check_results (
    -- Nothing addresses a single probe, but two probes can share an instant,
    -- and Postgres has no implicit row id to break the tie with the way SQLite
    -- has rowid. The sequence is that tie-break.
    id         BIGSERIAL PRIMARY KEY,
    check_id   BIGINT NOT NULL REFERENCES checks(id) ON DELETE CASCADE,
    at         TIMESTAMPTZ NOT NULL,
    ok         BOOLEAN NOT NULL,
    status     INTEGER NOT NULL DEFAULT 0,
    latency_ms BIGINT NOT NULL DEFAULT 0,
    error      TEXT NOT NULL DEFAULT ''
);

CREATE INDEX check_results_check_at ON check_results(check_id, at);
CREATE INDEX check_results_at ON check_results(at);

CREATE TABLE alerts (
    id            BIGSERIAL PRIMARY KEY,
    key           TEXT NOT NULL,
    kind          TEXT NOT NULL,
    host_id       TEXT REFERENCES hosts(id) ON DELETE CASCADE,
    subject       TEXT NOT NULL DEFAULT '',
    opened_at     TIMESTAMPTZ NOT NULL,
    -- NULL while the alert is open. Resolved alerts stay as the history of what
    -- was raised and when it cleared.
    resolved_at   TIMESTAMPTZ,
    last_notified TIMESTAMPTZ
);

-- "One open alert per key" is the alerting rule, so the database enforces it: a
-- partial unique index constrains only the rows where resolved_at IS NULL, which
-- leaves any number of resolved alerts sharing a key. It is also what the
-- insert's ON CONFLICT clause infers, by repeating this predicate.
CREATE UNIQUE INDEX alerts_one_open_per_key ON alerts(key) WHERE resolved_at IS NULL;

CREATE TABLE tokens (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    -- Hex SHA-256 of the secret, like hosts.token_hash. The two tables are
    -- looked up by different functions so a host token can never authenticate
    -- an API request, or the reverse.
    hash       TEXT NOT NULL UNIQUE,
    -- The model.Scope values, e.g. {read,act}. An array rather than a join
    -- table: two possible values would otherwise cost three joins to answer
    -- "may this token act".
    scopes     TEXT[] NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    last_used  TIMESTAMPTZ
);
