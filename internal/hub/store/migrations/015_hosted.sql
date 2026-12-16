-- 015_hosted.sql -- the hosted mode: the plans a hosted hub sells, the one
-- subscription an organization holds, the checkouts that produce one, the
-- webhook deliveries already applied, the mode the hub last started in, and
-- the two columns an organization gains.
--
-- Three of these tables are deliberately outside tenancy, and the schema test
-- in this package names each with its reason. `plans` is the price list: the
-- same rows for every organization, read by the billing page and by the host
-- limit, written by the operator alone. `billing_events` is the provider's own
-- delivery ledger, keyed by the provider's event id, which arrives before any
-- organization has been resolved from it -- scoping it would mean deciding
-- whose it was in order to find out whether it had already been handled.
-- `hub_settings` is the one row the running hub writes about itself, so a
-- management command typed in the same deployment knows which mode it is in.
-- `subscriptions` and `checkout_attempts` ARE tenant data and carry org_id,
-- row-level security and 002_organizations.sql's own policy like every other
-- table below tenancy.
--
-- Nothing here exists on a self-hosted hub except as rows nobody reads: the
-- switch is configuration (MACHINATOR_HUB_HOSTED), the routes and the limits
-- are off without it, and every organization sits on `free` with no
-- subscription row and no disabled_at.

CREATE TABLE plans (
    -- A slug, not a number: it is what --plan takes, what a subscription row
    -- points at, and what the billing page's button names.
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    -- 0 means unlimited, which is the value a self-hosted hub would want if
    -- it ever read this table.
    host_limit        INTEGER NOT NULL DEFAULT 0,
    -- Minor units of currency, integer. Money in this repository does no
    -- arithmetic (CLAUDE.md), and an integer count of cents is the one shape
    -- that survives a database round trip without a rounding rule; it becomes
    -- a payments.Money at the provider boundary and nowhere else.
    price_minor       INTEGER NOT NULL DEFAULT 0,
    currency          TEXT NOT NULL DEFAULT 'EUR',
    -- The provider's payment link for this plan. Empty until somebody has
    -- created one: the adapter machinator ships can only start a subscription
    -- against a link that already exists.
    provider_plan_ref TEXT NOT NULL DEFAULT '',
    active            BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order        INTEGER NOT NULL DEFAULT 0
);

-- Placeholders, in both senses: the prices are the ones SPECS.md records, and
-- every provider_plan_ref is the literal PLACEHOLDER until an account exists
-- to create the payment links (FUTURE 46). `mach plan set` is how they are
-- corrected; a checkout against PLACEHOLDER is a refusal from the provider,
-- which is the right failure for a plan nobody has finished configuring.
INSERT INTO plans (id, name, host_limit, price_minor, currency, provider_plan_ref, active, sort_order) VALUES
    ('free',    'Free',     2,     0, 'EUR', 'PLACEHOLDER', TRUE, 0),
    ('starter', 'Starter', 10,   900, 'EUR', 'PLACEHOLDER', TRUE, 1),
    ('fleet',   'Fleet',   50,  2900, 'EUR', 'PLACEHOLDER', TRUE, 2);

-- Every organization is on a plan, including every one that existed before
-- this migration and every one a self-hosted hub will ever create. `free` is
-- the default because a hub that is not hosted never looks at the column, and
-- one that is has to give a new sign-up something.
ALTER TABLE organizations ADD COLUMN plan_id TEXT NOT NULL DEFAULT 'free' REFERENCES plans(id);

-- NULL while the organization is open. A lapsed subscription sets it, and
-- payment succeeding again clears it: an organization is disabled, never
-- deleted, so its history is still there when the card is.
ALTER TABLE organizations ADD COLUMN disabled_at TIMESTAMPTZ;

-- One row per organization, replaced in place. A subscription that ends is
-- updated rather than appended to -- the event log is the history, and the
-- question this table answers is "what is true now".
CREATE TABLE subscriptions (
    org_id               TEXT PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    plan_id              TEXT NOT NULL REFERENCES plans(id),
    -- payments.SubscriptionStatus's own vocabulary, closed here as well as in
    -- Go so a status no consumer models cannot be written by any path.
    status               TEXT NOT NULL CHECK (status IN (
                             'ACTIVE', 'TRIALING', 'PAST_DUE', 'CANCELLED',
                             'EXPIRED', 'PAUSED', 'INCOMPLETE', 'UNKNOWN')),
    -- The adapter that reported it, matching payments.Provider's ID.
    provider             TEXT NOT NULL,
    -- The provider's subscription id, empty between starting a checkout and
    -- the first subscription webhook that names one.
    provider_ref         TEXT NOT NULL DEFAULT '',
    -- The provider's identifier for the subscriber. It is what binds that
    -- first webhook -- which carries no metadata of ours -- to the
    -- organization whose checkout produced it.
    customer_ref         TEXT NOT NULL DEFAULT '',
    current_period_end   TIMESTAMPTZ,
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
    -- When the fact this row states was true at the provider: an event's
    -- occurredAt or a snapshot's observedAt, NULL while nothing has said.
    -- Delivery is unordered and the reconcile sweep races it, so a fact older
    -- than this one is logged and dropped rather than written; without the
    -- column a renewal delivered late would undo the expiry that followed it.
    observed_at          TIMESTAMPTZ,
    -- A plan change the provider scheduled for the end of the paid period.
    -- Applying it the moment the event arrives would take away capability the
    -- subscriber has already paid for, so it waits here until pending_at has
    -- passed and the next event or reconcile sweep moves it into plan_id.
    pending_plan_id      TEXT REFERENCES plans(id),
    pending_at           TIMESTAMPTZ,
    updated_at           TIMESTAMPTZ NOT NULL
);

-- The webhook path's own lookup: a renewal names a subscription and nothing
-- else, so the organization is found through this index and not through a
-- scan. Partial, because an unbound row's empty ref matches every other one's.
CREATE INDEX subscriptions_provider_ref ON subscriptions(provider, provider_ref) WHERE provider_ref <> '';

ALTER TABLE subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE subscriptions FORCE ROW LEVEL SECURITY;

CREATE POLICY subscriptions_org ON subscriptions
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- One visit to the provider's hosted checkout, written before the browser is
-- redirected and never touched again once it has produced a subscription.
--
-- It is a separate table because `subscriptions` holds what an organization
-- currently pays for, and an attempt is not that: a buyer who upgrades and
-- then closes the tab has changed nothing, and writing the attempt into the
-- subscription row would have left the one they are still paying for
-- unreconcilable -- no provider reference, and a status nothing at the
-- gateway agrees with. The attempt carries what the promotion needs instead,
-- and the subscription row is replaced only when the provider has confirmed
-- the new subscription.
CREATE TABLE checkout_attempts (
    id           TEXT PRIMARY KEY,
    org_id       TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    plan_id      TEXT NOT NULL REFERENCES plans(id),
    provider     TEXT NOT NULL,
    -- The provider's handle for the checkout, empty until StartCheckout has
    -- answered with one.
    checkout_ref TEXT NOT NULL DEFAULT '',
    -- Who the checkout was opened for. The adapter's subscription payloads
    -- carry no metadata of ours, only a customer, so this is what the first
    -- subscription event finds the attempt by.
    customer_ref TEXT NOT NULL DEFAULT '',
    -- open: redirected, nothing heard. paid: a completed checkout arrived.
    -- completed: promoted into subscriptions. failed: the provider refused to
    -- start it, so no browser ever went anywhere.
    status       TEXT NOT NULL CHECK (status IN ('open', 'paid', 'completed', 'failed')),
    created_at   TIMESTAMPTZ NOT NULL
);

-- The binding lookup: a provider and a customer, among the attempts that
-- could still become a subscription. Partial, because a completed or failed
-- attempt must never claim the next one's event.
CREATE INDEX checkout_attempts_customer ON checkout_attempts(provider, lower(customer_ref))
    WHERE status IN ('open', 'paid');

ALTER TABLE checkout_attempts ENABLE ROW LEVEL SECURITY;
ALTER TABLE checkout_attempts FORCE ROW LEVEL SECURITY;

CREATE POLICY checkout_attempts_org ON checkout_attempts
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

-- Idempotency for the webhook endpoint. A provider redelivers, and applying a
-- renewal twice would move a period end that had already moved; the primary
-- key is the whole mechanism, and an insert that conflicts is a delivery
-- already handled. The claim is taken in the same transaction as the writes it
-- covers, so a delivery whose effects failed is not recorded as handled.
CREATE TABLE billing_events (
    provider   TEXT NOT NULL,
    event_id   TEXT NOT NULL,
    handled_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider, event_id)
);

-- What the running hub is, for the commands typed beside it. `mach host add`
-- enforces a plan's host limit exactly where the hub would, and it cannot ask
-- the hub -- it opens the database directly -- so the hub writes its mode here
-- at startup and the management commands read it. The environment variable
-- still turns the mode on; this is how a command run without it in the
-- environment nevertheless knows.
--
-- One row, forever: the primary key is a boolean that can only be true.
CREATE TABLE hub_settings (
    id         BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    hosted     BOOLEAN NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
