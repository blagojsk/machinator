-- 026_build_packs.sql -- the kinds a deploy can build, the registry
-- credentials it reaches images with, and the host it may build on.
--
-- Three kinds join compose and image: dockerfile builds the repository's own
-- Dockerfile, buildpack builds source that has none, and static -- refused
-- until now -- builds a generated Dockerfile that serves a directory. All
-- three end at the same generated one-service compose file kind image already
-- brings up, so runtime settings, the proxy's routes and rollback by digest
-- keep working with nothing new under them.
--
-- (012, 015, 018, 020, 021, 024 and 025 are in flight on other branches; the
-- migration runner applies whatever files exist, in name order.)

ALTER TABLE applications DROP CONSTRAINT applications_kind_check;
ALTER TABLE applications
    ADD CONSTRAINT applications_kind_check
    CHECK (kind IN ('compose', 'image', 'static', 'dockerfile', 'buildpack'));

-- A registry credential is sealed and not hashed, the fourth thing in
-- machinator that is, beside a variable's value, a hook secret and a git
-- source's configuration -- and for the same reason: `docker login` takes the
-- password itself, and a SHA-256 of it logs in nowhere. The ciphertext is
-- AES-256-GCM under the organization's own derived key with the organization
-- id as the additional data, exactly as 014_secrets.sql seals a variable.
--
-- server and username are deliberately in clear: they are printed by every
-- listing, they prefix and namespace an image reference, and neither is a
-- secret. There is no column for the password beyond the ciphertext, and no
-- read anywhere returns it.
CREATE TABLE registries (
    id                TEXT PRIMARY KEY,                       -- eight hex characters
    org_id            TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    server            TEXT NOT NULL,
    username          TEXT NOT NULL,
    secret_ciphertext BYTEA NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, name),
    -- The pair the applications foreign key below points at, so an
    -- application can only ever name a registry of its own organization: the
    -- primary key alone would let one row reach across the boundary every
    -- other table in this schema holds.
    UNIQUE (org_id, id)
);

CREATE INDEX registries_org ON registries(org_id);

ALTER TABLE registries ENABLE ROW LEVEL SECURITY;
ALTER TABLE registries FORCE ROW LEVEL SECURITY;

CREATE POLICY registries_org ON registries
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- registry_id is nullable: an application running a public image, or one
-- built on the host that runs it, names no registry and never has to.
--
-- ON DELETE RESTRICT for the same reason a git source's is: removing a
-- registry an application still pulls from or pushes to would turn its next
-- deploy into an unauthenticated one, failing far from the act that caused
-- it. The store refuses the delete with a sentence naming the applications.
ALTER TABLE applications ADD COLUMN registry_id TEXT;

ALTER TABLE applications
    ADD CONSTRAINT applications_registry
    FOREIGN KEY (org_id, registry_id) REFERENCES registries(org_id, id) ON DELETE RESTRICT;

CREATE INDEX applications_registry ON applications(org_id, registry_id) WHERE registry_id IS NOT NULL;

-- build_host_id is a host id and carries no foreign key, exactly as
-- applications.hosts does not: removing a host must not be refused because an
-- application still names it as its builder, and a deploy that cannot reach
-- the builder says so in its own build log rather than in a delete far away.
-- It is meaningful only alongside registry_id -- an image built on one machine
-- and run on another has to travel through a registry -- which the service
-- refuses before the row is written.
ALTER TABLE applications ADD COLUMN build_host_id TEXT;
