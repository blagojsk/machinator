-- 021_databases.sql -- managed databases, scheduled backups and a verified
-- restore (FUTURE 14).
--
-- A managed database is one container on one host, brought up through the
-- same deploy path an application is, and dumped to S3-compatible storage on
-- a schedule. Four tables: what runs, where the dumps go, when they are
-- taken, and what each one produced.
--
-- host_id carries no foreign key, exactly as deployments.host_id does not:
-- removing a host must not silently erase the record of the database that
-- ran on it, and a host id matching no host reads as "runs on nothing"
-- rather than as a broken row.
--
-- Two secrets are sealed rather than hashed, the way applications.hook_secret
-- is: a database's password has to be handed back to whoever connects, and a
-- storage target's secret access key has to sign a request. A SHA-256 of
-- either would verify nothing at all. Both are AES-256-GCM under the key
-- 014_secrets.sql derives per organization, with the organization id as the
-- additional data.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE databases (
    id                     TEXT PRIMARY KEY,                    -- eight hex characters
    org_id                 TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id             TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id         TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    host_id                TEXT NOT NULL,                       -- deliberately NOT a foreign key: see above
    name                   TEXT NOT NULL,
    engine                 TEXT NOT NULL CHECK (engine IN ('postgresql', 'mysql', 'redis')),
    version                TEXT NOT NULL,                       -- the image tag, e.g. 18-alpine
    credentials_ciphertext BYTEA NOT NULL,                      -- the generated password, sealed
    public_port            INTEGER,                             -- NULL for a database published on no port
    status                 TEXT NOT NULL CHECK (status IN ('creating', 'running', 'stopped', 'failed')),
    created_at             TIMESTAMPTZ NOT NULL,
    UNIQUE (environment_id, name)
);

CREATE INDEX databases_org ON databases(org_id);
CREATE INDEX databases_environment ON databases(org_id, environment_id);

CREATE TABLE storage_targets (
    id                TEXT PRIMARY KEY,                         -- eight hex characters
    org_id            TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    endpoint          TEXT NOT NULL,
    region            TEXT NOT NULL,
    bucket            TEXT NOT NULL,
    access_key_id     TEXT NOT NULL,
    secret_ciphertext BYTEA NOT NULL,                           -- the secret access key, sealed
    path_style        BOOLEAN NOT NULL DEFAULT FALSE,
    created_at        TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, name)
);

CREATE INDEX storage_targets_org ON storage_targets(org_id);

-- One schedule per database, which is what makes POST .../schedule a replace
-- rather than a second row nobody meant.
CREATE TABLE backup_schedules (
    id          TEXT PRIMARY KEY,                               -- eight hex characters
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    database_id TEXT NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
    every_hours INTEGER NOT NULL CHECK (every_hours >= 1),
    at_minute   INTEGER NOT NULL CHECK (at_minute BETWEEN 0 AND 59),
    keep        INTEGER NOT NULL CHECK (keep >= 1),
    target_id   TEXT NOT NULL REFERENCES storage_targets(id) ON DELETE RESTRICT,
    last_run    TIMESTAMPTZ,                                    -- NULL until the ticker has run it once
    UNIQUE (org_id, database_id)
);

CREATE INDEX backup_schedules_org ON backup_schedules(org_id);

-- target_id restricts rather than cascades: deleting a target whose backups
-- are still recorded would leave rows naming objects nothing can find, and
-- the objects themselves behind. The prune is the only thing that removes a
-- backup, and it removes the object with the row.
CREATE TABLE backups (
    id          TEXT PRIMARY KEY,                               -- eight hex characters
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    database_id TEXT NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
    target_id   TEXT NOT NULL REFERENCES storage_targets(id) ON DELETE RESTRICT,
    key         TEXT NOT NULL,                                  -- the object key inside the target's bucket
    size_bytes  BIGINT NOT NULL DEFAULT 0,
    status      TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'verified')),
    log         TEXT NOT NULL DEFAULT '',
    started_at  TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,                                    -- NULL until it ends
    actor       TEXT NOT NULL DEFAULT ''
);

CREATE INDEX backups_org ON backups(org_id);
CREATE INDEX backups_database ON backups(org_id, database_id, started_at DESC);

ALTER TABLE databases ENABLE ROW LEVEL SECURITY;
ALTER TABLE databases FORCE ROW LEVEL SECURITY;
CREATE POLICY databases_org ON databases
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE storage_targets ENABLE ROW LEVEL SECURITY;
ALTER TABLE storage_targets FORCE ROW LEVEL SECURITY;
CREATE POLICY storage_targets_org ON storage_targets
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE backup_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE backup_schedules FORCE ROW LEVEL SECURITY;
CREATE POLICY backup_schedules_org ON backup_schedules
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE backups ENABLE ROW LEVEL SECURITY;
ALTER TABLE backups FORCE ROW LEVEL SECURITY;
CREATE POLICY backups_org ON backups
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
