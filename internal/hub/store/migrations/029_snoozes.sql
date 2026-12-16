-- 029_snoozes.sql -- holding notifications: a snooze says "do not notify about
-- this, until then", and the alert it holds remembers which snooze did.
--
-- A snooze has a level. org covers every alert of the organization; host
-- covers the alerts of one host; subject covers one unit, container or check
-- (host_id empty for a check, whose events carry no host). A mode of unsnooze
-- is the explicit "do not snooze": at a narrower level it lets a notification
-- through whatever a broader level says. until is required, and bounded in Go
-- (model.MaxSnooze) rather than here, so the bound can move without a
-- migration. min_severity, when set, is a floor that still notifies at or
-- above it.
--
-- host_id is a foreign key that cascades: removing a host removes its
-- snoozes, and an alert they held is decided again by the release sweep.
--
-- alerts gains what a release needs. Events are pruned after 48 hours while a
-- snooze lasts up to 30 days, so an alert records its own severity and message
-- when it opens. held_by is the id of the snooze holding the alert, and has no
-- foreign key on purpose: a snooze that has ended and been removed must never
-- block anything, and the sweep reads a missing snooze as ended. Alerts opened
-- before this migration keep empty values and a NULL held_by: nothing ever
-- holds them, so nothing ever reads the empty values.
--
-- org_id, the row-level security it is compared against, and the policy text
-- are exactly what 002_organizations.sql put on every other tenant table.

CREATE TABLE IF NOT EXISTS snoozes (
    id           TEXT PRIMARY KEY,                       -- eight hex characters
    org_id       TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    level        TEXT NOT NULL CHECK (level IN ('org', 'host', 'subject')),
    host_id      TEXT REFERENCES hosts(id) ON DELETE CASCADE,
    subject      TEXT,
    mode         TEXT NOT NULL CHECK (mode IN ('snooze', 'unsnooze')),
    until        TIMESTAMPTZ NOT NULL,
    reason       TEXT,
    min_severity TEXT CHECK (min_severity IN ('warning', 'critical')),
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS snoozes_org_until ON snoozes(org_id, until);

ALTER TABLE snoozes ENABLE ROW LEVEL SECURITY;
ALTER TABLE snoozes FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS snoozes_org ON snoozes;
CREATE POLICY snoozes_org ON snoozes
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE alerts ADD COLUMN IF NOT EXISTS severity TEXT NOT NULL DEFAULT '';
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS message  TEXT NOT NULL DEFAULT '';
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS held_by  TEXT;

-- The release sweep's own read: the open alerts a snooze holds.
CREATE INDEX IF NOT EXISTS alerts_held_by ON alerts(held_by) WHERE held_by IS NOT NULL AND resolved_at IS NULL;
