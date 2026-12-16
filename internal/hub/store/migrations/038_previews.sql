-- 038_previews.sql -- preview deployments: the settings that turn them on and the record of each preview.
--
-- A preview is an application row of its own; previews says what it is a preview of and where it has got to. Neither
-- table holds a sealed value or a secret: names, numbers, times, a commit and error text. No existing column changes,
-- so the release before this one serves on the migrated schema.
--
-- host_id carries no foreign key, as applications.hosts carries none: deleting a host must not be refused here.
-- previews points at applications twice with NO ACTION, which PostgreSQL checks at the end of the statement: deleting
-- an organization, which cascades to applications and to previews in one statement, passes, while a delete of a
-- base or of a preview's own application with a live preview left is refused. RESTRICT would refuse the first too.
-- The column is commit_sha, not commit, for the reason 017 gives.

CREATE TABLE IF NOT EXISTS preview_settings (
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    application_id TEXT PRIMARY KEY REFERENCES applications(id) ON DELETE CASCADE,
    enabled        BOOLEAN NOT NULL DEFAULT FALSE,
    host_id        TEXT NOT NULL DEFAULT '',
    max_count      INTEGER NOT NULL DEFAULT 3 CHECK (max_count BETWEEN 1 AND 20),
    max_age_days   INTEGER NOT NULL DEFAULT 14 CHECK (max_age_days BETWEEN 1 AND 90),
    cpus           DOUBLE PRECISION NOT NULL DEFAULT 1 CHECK (cpus > 0 AND cpus <= 64),
    memory         BIGINT NOT NULL DEFAULT 536870912 CHECK (memory >= 16777216),
    polled_at      TIMESTAMPTZ,
    poll_error     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS preview_settings_org ON preview_settings(org_id);

CREATE TABLE IF NOT EXISTS previews (
    org_id              TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    id                  TEXT PRIMARY KEY,
    base_application_id TEXT NOT NULL REFERENCES applications(id),
    -- NULL once a kept pull request preview has no application any more.
    application_id      TEXT UNIQUE REFERENCES applications(id),
    kind                TEXT NOT NULL CHECK (kind IN ('pull_request', 'branch')),
    repository          TEXT NOT NULL DEFAULT '',
    number              BIGINT NOT NULL DEFAULT 0,
    label               TEXT NOT NULL DEFAULT '',
    ref                 TEXT NOT NULL DEFAULT '',
    commit_sha          TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('active', 'removing', 'dismissed', 'expired')),
    removal_reason      TEXT NOT NULL DEFAULT '' CHECK (removal_reason IN ('', 'closed', 'dismissed', 'expired', 'disabled')),
    attempts            INTEGER NOT NULL DEFAULT 0,
    last_error          TEXT NOT NULL DEFAULT '',
    claimed_at          TIMESTAMPTZ,
    downed_at           TIMESTAMPTZ,
    deployed_at         TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL,
    UNIQUE (base_application_id, kind, repository, number, label)
);

CREATE INDEX IF NOT EXISTS previews_status ON previews(status);
CREATE INDEX IF NOT EXISTS previews_org_base ON previews(org_id, base_application_id);

ALTER TABLE preview_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE preview_settings FORCE ROW LEVEL SECURITY;
ALTER TABLE previews ENABLE ROW LEVEL SECURITY;
ALTER TABLE previews FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS preview_settings_org ON preview_settings;
CREATE POLICY preview_settings_org ON preview_settings
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

DROP POLICY IF EXISTS previews_org ON previews;
CREATE POLICY previews_org ON previews
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
