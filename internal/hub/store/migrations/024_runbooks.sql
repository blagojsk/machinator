-- 024_runbooks.sql -- runbooks and their runs.
--
-- A runbook is a plan somebody wrote down: an ordered list of the act
-- operations the hub already offers, each naming what it acts on. steps is
-- JSONB and not a table of its own because a step has no identity outside the
-- plan that contains it and is never addressed on its own -- what runs is the
-- list, in order, as one thing. The vocabulary inside it is closed and is
-- validated in Go by model.RunbookStep.Validate before a row is written and
-- again before a step reaches a host.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.
CREATE TABLE runbooks (
    id          TEXT PRIMARY KEY,                       -- eight hex characters
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    steps       JSONB NOT NULL CHECK (jsonb_typeof(steps) = 'array'),
    created_by  TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (org_id, name)
);

CREATE INDEX runbooks_org ON runbooks(org_id);

ALTER TABLE runbooks ENABLE ROW LEVEL SECURITY;
ALTER TABLE runbooks FORCE ROW LEVEL SECURITY;

CREATE POLICY runbooks_org ON runbooks
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- One run of one runbook. pending_approval is both the state a run waits in
-- and the queue it waits in: approved_by is set when a person allows it, and
-- the hub that owns the command channel claims the row into running -- the
-- same shape a queued deployment takes, so a run approved from the management
-- CLI against a database is picked up by whichever hub is serving it.
--
-- results holds one entry per executed step, appended as each finishes, so a
-- run that stopped halfway says exactly how far it got and what it printed.
CREATE TABLE runbook_runs (
    id           TEXT PRIMARY KEY,                      -- eight hex characters
    org_id       TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    runbook_id   TEXT NOT NULL REFERENCES runbooks(id) ON DELETE CASCADE,
    status       TEXT NOT NULL
                 CHECK (status IN ('pending_approval', 'running', 'succeeded', 'failed', 'rejected')),
    requested_by TEXT NOT NULL DEFAULT '',
    approved_by  TEXT NOT NULL DEFAULT '',
    current_step INTEGER NOT NULL DEFAULT 0,
    results      JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(results) = 'array'),
    created_at   TIMESTAMPTZ NOT NULL,
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ
);

CREATE INDEX runbook_runs_org ON runbook_runs(org_id);
CREATE INDEX runbook_runs_runbook ON runbook_runs(runbook_id, created_at DESC);
-- The dispatcher's own read: the runs a person has allowed that no hub has
-- claimed yet, whatever organization they are in.
CREATE INDEX runbook_runs_pending ON runbook_runs(created_at) WHERE status = 'pending_approval';

ALTER TABLE runbook_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE runbook_runs FORCE ROW LEVEL SECURITY;

CREATE POLICY runbook_runs_org ON runbook_runs
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
