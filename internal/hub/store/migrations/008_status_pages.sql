-- 008_status_pages.sql -- public status pages: a curated, ordered list of
-- checks shown at /status/{slug} with no authentication.
--
-- id is a plain bigserial rather than the slug itself, the same choice
-- checks.id makes: renaming a page should not mean moving what points at it.
--
-- Both tables carry org_id, denormalised the same way 002_organizations.sql
-- denormalised it onto samples and check_results: a policy is then a
-- comparison of one column on the row, with no join for the planner to get
-- wrong. slug stays unique across the whole hub, not per organization --
-- /status/{slug} carries no organization segment, so two organizations
-- cannot both claim the same slug. That a status_page_checks row names a
-- check in its own organization is enforced by the store when a page is
-- added or updated, the same way an unknown check id is: a composite foreign
-- key would need a unique (org_id, id) on checks that nothing else wants.

CREATE TABLE status_pages (
    id          BIGSERIAL PRIMARY KEY,
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    -- Lowercase letters, digits and hyphens, enforced by the store before an
    -- insert ever reaches here: the constraint that matters is the one a
    -- client's error message can explain.
    slug        TEXT NOT NULL UNIQUE,
    title       TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX status_pages_org ON status_pages(org_id);

CREATE TABLE status_page_checks (
    org_id   TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    page_id  BIGINT NOT NULL REFERENCES status_pages(id) ON DELETE CASCADE,
    check_id BIGINT NOT NULL REFERENCES checks(id) ON DELETE CASCADE,
    -- Display order on the page: the index of check_id in the caller's list,
    -- through the API, the CLI's --checks flag or an MCP client.
    position INTEGER NOT NULL,
    PRIMARY KEY (page_id, check_id)
);

CREATE INDEX status_page_checks_org ON status_page_checks(org_id);

-- The second layer, the same policy 002_organizations.sql wrote for every
-- other tenant table: app.org_id is set with SET LOCAL by the
-- organization-scoped handle, and app.across is the deliberate exception the
-- public status page reads through -- the one legitimate cross-organization
-- read, visible by its own name on AcrossStore.

ALTER TABLE status_pages       ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_checks ENABLE ROW LEVEL SECURITY;

ALTER TABLE status_pages       FORCE ROW LEVEL SECURITY;
ALTER TABLE status_page_checks FORCE ROW LEVEL SECURITY;

CREATE POLICY status_pages_org ON status_pages
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY status_page_checks_org ON status_page_checks
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
