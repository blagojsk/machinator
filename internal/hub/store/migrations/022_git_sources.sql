-- 022_git_sources.sql -- credentials the hub holds for a git repository, and
-- the application columns that use them.
--
-- A git source is one credential: a deploy key the hub generated, or a GitHub
-- App installation it can mint a token against. Both are stored the way a
-- webhook secret is and not the way a token is -- sealed rather than hashed --
-- because a deploy has to hand the material itself to a host or to GitHub, and
-- a SHA-256 of a private key signs nothing. One ciphertext column holds
-- whichever fields the kind uses, sealed under the organization's own derived
-- key with the organization id as the additional data, exactly as
-- 014_secrets.sql seals a variable's value.
--
-- public_key is the deploy key's public half and is deliberately in clear:
-- it is the line an operator pastes into a repository's deploy keys, and a
-- public key is not a secret. It is empty for a GitHub App.
--
-- (009, 012, 015, 018, 020 and 021 are in flight on other branches; the
-- migration runner applies whatever files exist, in name order.)

CREATE TABLE git_sources (
    id                TEXT PRIMARY KEY,                       -- eight hex characters
    org_id            TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    kind              TEXT NOT NULL CHECK (kind IN ('github_app', 'deploy_key')),
    name              TEXT NOT NULL,
    config_ciphertext BYTEA NOT NULL,
    public_key        TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, name),
    -- The pair the applications foreign key below points at, so an
    -- application can only ever name a source of its own organization: the
    -- primary key alone would let one row reach across the boundary every
    -- other table in this schema holds.
    UNIQUE (org_id, id)
);

CREATE INDEX git_sources_org ON git_sources(org_id);

ALTER TABLE git_sources ENABLE ROW LEVEL SECURITY;
ALTER TABLE git_sources FORCE ROW LEVEL SECURITY;

CREATE POLICY git_sources_org ON git_sources
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- source_id is nullable: an application whose repository is public, or whose
-- key is already on its hosts, names no source and never has to.
--
-- ON DELETE RESTRICT rather than SET NULL: removing a source an application
-- still clones with would silently turn its next deploy into an
-- unauthenticated one, which fails far from the act that caused it. The store
-- refuses the delete with a sentence naming the applications instead.
ALTER TABLE applications ADD COLUMN source_id TEXT;
ALTER TABLE applications ADD COLUMN base_dir TEXT NOT NULL DEFAULT '';
ALTER TABLE applications ADD COLUMN watch_paths TEXT[] NOT NULL DEFAULT '{}';

ALTER TABLE applications
    ADD CONSTRAINT applications_source
    FOREIGN KEY (org_id, source_id) REFERENCES git_sources(org_id, id) ON DELETE RESTRICT;

CREATE INDEX applications_source ON applications(org_id, source_id) WHERE source_id IS NOT NULL;

-- The ref a deploy was asked for, overriding the application's own for that
-- one deployment: a branch, a tag or a commit. It lives on the row and not
-- only in the command, because the row is the queue -- `mach app deploy --ref`
-- writes one straight into the database and the hub that picks it up minutes
-- later has nowhere else to read what was asked for. Empty is the
-- application's own ref, which is every deployment before this migration.
ALTER TABLE deployments ADD COLUMN ref TEXT NOT NULL DEFAULT '';
