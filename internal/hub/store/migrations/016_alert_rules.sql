-- 016_alert_rules.sql -- threshold alert rules and the state that keeps a
-- restart from re-firing one.
--
-- id is eight hex characters, like an organization's or a host's, rather
-- than the bigserial checks and status pages use: a rule is named by an AI
-- operator as often as by a person, and a short random id reads the same
-- either way a host id does.
--
-- host_id is nullable on purpose: NULL means every host in the organization,
-- which is why it is a plain nullable foreign key rather than a sentinel
-- value the evaluator would have to know about.
--
-- alert_rule_state is not the evaluator's cache -- it is the one thing that
-- must survive a restart, so a rule that has already fired does not fire
-- again the next time the hub starts and re-reads a breach that has been
-- sitting there for days. host_id there is never NULL: it names the one host
-- a row of state is about, whether the rule itself watches one host or every
-- host in the organization.

CREATE TABLE alert_rules (
    id          TEXT PRIMARY KEY,
    org_id      TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    host_id     TEXT REFERENCES hosts(id) ON DELETE CASCADE,
    metric      TEXT NOT NULL CHECK (metric IN ('cpu_percent', 'memory_percent', 'disk_max_percent', 'load1')),
    op          TEXT NOT NULL CHECK (op IN ('gt', 'lt')),
    threshold   DOUBLE PRECISION NOT NULL,
    for_seconds INTEGER NOT NULL DEFAULT 0,
    severity    TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE UNIQUE INDEX alert_rules_org_name_key ON alert_rules(org_id, name);

CREATE TABLE alert_rule_state (
    org_id         TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    rule_id        TEXT NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
    host_id        TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    -- NULL while nothing is currently breaching; set the moment a breach is
    -- first observed, and cleared the moment it stops, so the evaluator can
    -- tell "just started" from "has held long enough" by comparing against it.
    breached_since TIMESTAMPTZ,
    fired          BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (rule_id, host_id)
);

CREATE INDEX alert_rule_state_org ON alert_rule_state(org_id);

-- The second layer, the same policy every tenant table carries: app.org_id is
-- set with SET LOCAL by the organization-scoped handle, and app.across is the
-- deliberate exception the evaluator's own reload -- across every
-- organization at once, like the uptime checker's -- reads through.

ALTER TABLE alert_rules      ENABLE ROW LEVEL SECURITY;
ALTER TABLE alert_rule_state ENABLE ROW LEVEL SECURITY;

ALTER TABLE alert_rules      FORCE ROW LEVEL SECURITY;
ALTER TABLE alert_rule_state FORCE ROW LEVEL SECURITY;

CREATE POLICY alert_rules_org ON alert_rules
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

CREATE POLICY alert_rule_state_org ON alert_rule_state
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');
