# Hosted mode

## Purpose

Hosted mode is the paid product, as a mode of the same hub switched on by configuration: sign-up, seeded plans,
plan limits, checkout through the `payments` capability, the webhook that confirms it, and the lapse that follows
a subscription that stops being paid. Off is the default, and off is invisible.

## Requirements

### Requirement: Hosted mode is off by default and invisible

`MACHINATOR_HUB_HOSTED=1` or `--hosted` SHALL turn hosted mode on; off SHALL be the default, and off SHALL be
invisible — no sign-up page, no billing page, no webhook route, no plan limit, nothing on the router and nothing
enforced. The API, MCP and the dashboard SHALL each ask `Service.Hosted` rather than being told separately, so the
three surfaces cannot disagree about which mode they are in.

#### Scenario: A self-hosted hub exposes no hosted-mode surface
- **WHEN** a hub starts with neither `MACHINATOR_HUB_HOSTED=1` nor `--hosted`
- **THEN** no sign-up page, billing page or webhook route exists on the router
- **AND** no plan limit is enforced

#### Scenario: Every surface agrees on the mode
- **WHEN** the API, MCP and the dashboard each need to know whether hosted mode is on
- **THEN** each asks `Service.Hosted` rather than being configured separately

### Requirement: Sign-up creates a user, an organization and a membership atomically

`GET/POST /signup` SHALL take an email, a name, a password and an organization name, and create the user, the
organization and an `owner` membership in one transaction — a half-finished sign-up would leave an organization
nobody can reach. The new organization SHALL be on `free`, and the visitor SHALL be signed in with the same
session cookie `/login` sets.

#### Scenario: Sign-up leaves no half-finished organization
- **WHEN** `POST /signup` is submitted with a valid email, name, password and organization name
- **THEN** the user, the organization and the `owner` membership are created in one transaction
- **AND** the new organization is on the `free` plan
- **AND** the visitor is signed in with the same session cookie `/login` sets

### Requirement: Sign-up validates its fields and rate-limits attempts

Organization names SHALL stay unique across the hub, and a taken name or a taken email SHALL re-render the form
with that field's own message rather than one sentence for both. The password SHALL be the visitor's own, hashed
the way every password is; a password under 12 characters SHALL be refused. The form SHALL be rate-limited in the
hub's memory the way `/login` is — 10 attempts per 15 minutes, counted by email and by address, in its own window
so a mistyped sign-in does not spend the sign-up's budget. There SHALL be no email verification yet.

#### Scenario: A taken organization name is refused with its own message
- **WHEN** `POST /signup` names an organization name already in use
- **THEN** the form re-renders with a message on that field alone

#### Scenario: A taken email is refused with its own message
- **WHEN** `POST /signup` names an email already known to the hub
- **THEN** the form re-renders with a message on that field alone, distinct from the taken-name message

#### Scenario: A short password is refused
- **WHEN** `POST /signup` submits a password under 12 characters
- **THEN** sign-up is refused

#### Scenario: Sign-up attempts are rate-limited independently of sign-in
- **WHEN** an address or an email has made 10 sign-up attempts within 15 minutes
- **THEN** further sign-up attempts from it are refused within that window
- **AND** a mistyped sign-in against `/login` does not consume this budget

### Requirement: Seeded plans and their limits

Three plans SHALL be seeded, all with the provider reference `PLACEHOLDER` until an account exists to create the
payment links: `free` (2 hosts, 0), `starter` (10 hosts, 900 EUR-cents) and `fleet` (50 hosts, 2900 EUR-cents).
`host_limit` 0 SHALL mean unlimited. Prices SHALL be integer minor units in the store and SHALL become a
`payments.Money` value only at the provider boundary, where the currency's exponent is known —
`internal/hub/billing.PlanMoney` SHALL refuse a currency the adapter states no exponent for rather than scaling it
by a guess, the same refusal the adapter's own `amounts.go` makes — see the `payments` spec.

#### Scenario: The seeded plans and their limits
- **WHEN** a hosted hub is seeded for the first time
- **THEN** it holds `free` with a 2-host limit, `starter` with a 10-host limit and a price of 900 EUR-cents, and
  `fleet` with a 50-host limit and a price of 2900 EUR-cents
- **AND** each plan's provider reference is `PLACEHOLDER` until an account exists to create real payment links

#### Scenario: A host limit of zero means unlimited
- **WHEN** a plan's `host_limit` is 0
- **THEN** an organization on that plan may add any number of hosts

### Requirement: Plan limits are enforced when adding a host

Adding a host past the plan's `host_limit` — an agent host through `AddHost`, an SSH host through `AddSSHHost` —
SHALL be refused inside that call's own transaction, which takes the organization's row with `SELECT … FOR UPDATE
OF o` before it counts every host the organization holds, regardless of how it is reached: read committed would
let two `host add`s arriving together each read the same count, each find room and each insert, so the lock is
what makes the second one wait, count again and be refused. The refusal SHALL be a `model.PlanLimitError`
wrapping `model.ErrPlanLimit`, and it SHALL surface as the API's 402 and as a message from `mach host add`. The
enforcement SHALL be one field, `Store.EnforcePlanLimits` — a self-hosted hub compares nothing against anything,
so an organization sitting on `free` adds its hundredth host without being asked to pay for it.

#### Scenario: Two concurrent host adds cannot both bypass the limit
- **WHEN** two `host add` calls for an organization at one host below its limit arrive together
- **THEN** the row lock from `SELECT … FOR UPDATE OF o` makes the second call re-count after the first commits
- **AND** the second call is refused with `model.PlanLimitError` wrapping `model.ErrPlanLimit`

#### Scenario: A refused host add surfaces as 402
- **WHEN** an agent or SSH host add is refused for exceeding the plan's `host_limit`
- **THEN** the API answers 402
- **AND** `mach host add` reports the same refusal as a message

#### Scenario: A self-hosted hub enforces no plan limit
- **WHEN** `Store.EnforcePlanLimits` is not set, as on a self-hosted hub
- **THEN** an organization on `free` may add a hundredth host with no refusal

### Requirement: The hosted setting is recorded and read from the database

The hosted mode SHALL reach the management commands through the database. `MACHINATOR_HUB_HOSTED` or `--hosted`
SHALL still be what turns it on, and the hub SHALL record what it started as in the one-row `hub_settings` table;
`withStore` SHALL read it, so `mach host add` typed in a shell without that variable — a cron entry, an operator
on a support call — refuses exactly where the hub would. A hub started without the switch SHALL write that down
too, so turning the paid product off leaves no refusal behind. The row SHALL be written only once the listener is
up — after provider validation and every handler have succeeded — so a startup that fails partway through never
overwrites what a hub still running against the same database has recorded.

#### Scenario: A CLI command run without the hosted flag still enforces the recorded setting
- **WHEN** `mach host add` is run in a shell with no `MACHINATOR_HUB_HOSTED` set, against a database whose
  `hub_settings` row records hosted mode on
- **THEN** the command refuses a host add past the plan limit exactly as the running hub would

#### Scenario: A failed startup does not overwrite the recorded setting
- **WHEN** a hub fails to start partway through provider validation or handler setup
- **THEN** the `hub_settings` row is left as a hub still running against the same database has recorded it

### Requirement: A lapsed subscription disables the organization without deleting data

A subscription that expires, exhausts dunning, or reaches the end of a period it was cancelled at SHALL disable
the organization; it SHALL never delete it. `disabled_at` SHALL be set, `/api/*`, `/api/agent/*` and `/mcp` SHALL
answer 402 for its credentials, and the data SHALL be kept. A signed deploy hook SHALL check the same gate
directly, since it authenticates by its own signature rather than through either door, so a disabled
organization's existing hook SHALL answer 402 too rather than queuing a deployment. An SSH host presents no
credential at all, so there is no door for the gate to sit behind: `SSHHostsAcrossOrganizations` SHALL exclude a
disabled organization's hosts at the query itself, and `sshmode.Poller`'s reload loop SHALL read that list on its
own schedule, so a lapse SHALL simply stop the hosts from being seen — their connections closed exactly as a
removed host's would be — and reactivating the organization SHALL let the next reload find them again. The
dashboard SHALL NOT be gated: every page SHALL still render and SHALL carry a banner linking to billing, because a
customer has to be able to sign in and pay. A payment that succeeds afterwards SHALL clear `disabled_at` on its
own.

#### Scenario: A lapsed organization's API and MCP credentials answer 402
- **WHEN** an organization's subscription lapses and `disabled_at` is set
- **THEN** `/api/*`, `/api/agent/*` and `/mcp` answer 402 for that organization's credentials
- **AND** the organization's data is kept, not deleted

#### Scenario: A disabled organization's signed deploy hook answers 402
- **WHEN** a signed deploy hook is posted for a disabled organization's application
- **THEN** it answers 402 rather than queuing a deployment

#### Scenario: A lapse stops an SSH host from being seen without a credential check
- **WHEN** an organization with an SSH host lapses
- **THEN** `SSHHostsAcrossOrganizations` excludes that organization's hosts
- **AND** the poller's reload loop closes those connections, the same as a removed host's

#### Scenario: The dashboard stays reachable during a lapse
- **WHEN** a disabled organization's owner signs in to the dashboard
- **THEN** every page still renders, carrying a banner that links to billing

#### Scenario: A later payment clears the disabled flag
- **WHEN** a disabled organization's subscription is paid successfully afterward
- **THEN** `disabled_at` is cleared

### Requirement: Lapse and reactivation are paired events with an empty subject

Both transitions SHALL be events on the organization — `subscription_activated` (info) and `subscription_lapsed`
(critical) — so alerting routes them like every other state change, and neither SHALL be written anywhere but
through the service's one event sink. Both SHALL carry an empty `subject`, deliberately never the plan:
`alert.Notifier` pairs an opening event and its resolution by the exact `(kind, host, subject)` key, in its own
`eventPairs`, and an organization that lapses on one plan and reactivates on another must still clear the alert
the lapse opened.

#### Scenario: A lapse on one plan is cleared by reactivation on another
- **WHEN** an organization lapses while on one plan and later reactivates on a different plan
- **THEN** the `subscription_lapsed` alert the lapse opened is resolved by the `subscription_activated` event,
  because both carry an empty `subject` and pair on `(kind, host, subject)` alone

### Requirement: The billing page and its guards

`GET /settings/billing` SHALL be reachable by owners and admins; anyone else SHALL get a 403 page in the
dashboard's own HTML rather than a 404, because the page exists and they know it does. It SHALL show the current
plan, hosts used against the limit, the subscription's status and period end, and one button per plan that ranks
above the one the organization is on. With no provider configured, or one without a webhook secret, the page
SHALL render with the plans and say so — two different notices, so an operator who set a key and forgot the
secret is told which is missing — and the cancel button SHALL carry the same guard as the checkout buttons: with
checkout not ready, neither SHALL render, since posting either could only answer 502.

#### Scenario: A non-owner, non-admin viewer gets 403, not 404
- **WHEN** a viewer or operator role requests `GET /settings/billing`
- **THEN** the dashboard answers 403 in its own HTML

#### Scenario: A misconfigured provider is reported by name
- **WHEN** the payments provider has an API key but no webhook secret configured
- **THEN** the billing page renders with the plans and a notice naming the missing webhook secret, distinct from
  the notice shown when no provider key is configured at all
- **AND** neither the checkout buttons nor the cancel button render

### Requirement: Starting a checkout

A checkout button SHALL start `Provider.StartCheckout` with a recurring `PaymentIntent` naming that plan's
`provider_plan_ref` as `PlanRef`, the checkout attempt's own id as the merchant reference, `org_id` in the
metadata, and an absolute `CallbackURL` — `MACHINATOR_HUB_PUBLIC_URL` plus `/api/billing/webhook/agentaos` — and
SHALL redirect the browser to the provider. The reference SHALL be the attempt's and not the organization's
because the AgentaOS adapter sends it as the idempotency key: a second checkout on the same organization must get
its own session rather than the first attempt's back. The callback URL SHALL be built from the hub's own
configured address and never from the request, which a proxy or a browser's own origin cannot be trusted to
state; without one, checkout SHALL be refused naming `MACHINATOR_HUB_PUBLIC_URL`. The return URLs SHALL come back
to `/settings/billing?checkout=success` and `?checkout=cancelled`, built from the request's own host. A "cancel
at period end" button SHALL ask the provider to stop billing when the paid period runs out; access SHALL NOT be
taken away there, since the customer has paid for that time. Checkout SHALL need both an API key and a webhook
secret: a provider with a key alone still reconciles and cancels, since neither call takes an inbound signature,
but a checkout it opened would confirm through nothing — the reconcile sweep only polls a subscription that
already carries a `provider_ref`, and a fresh checkout never gets one without the webhook that names it.

#### Scenario: Each checkout attempt gets its own idempotency reference
- **WHEN** an organization starts a second checkout after an earlier one
- **THEN** the new attempt's own id, not the organization's id, is sent as the merchant reference and idempotency
  key, so the second checkout gets its own session

#### Scenario: Checkout is refused with no public URL configured
- **WHEN** a checkout is started with `MACHINATOR_HUB_PUBLIC_URL` empty
- **THEN** checkout is refused, naming `MACHINATOR_HUB_PUBLIC_URL`

#### Scenario: Cancelling at period end does not remove access immediately
- **WHEN** an organization clicks "cancel at period end"
- **THEN** the provider is asked to stop billing at the period's end
- **AND** the organization keeps access until that period ends

### Requirement: Only an upgrade may be checked out

Plans SHALL rank by `sort_order`, with price breaking a tie, and `Service.StartCheckout` SHALL refuse anything not
strictly above the organization's own plan with `hub.ErrNotAnUpgrade` — a 400 page saying so, checked before the
provider is reached, so a form posted by hand is refused in the same words as a button that was never drawn. A
checkout SHALL create a second subscription, so selling one for the same plan or a smaller one would leave the
organization paying twice; moving down SHALL be a plan change on the subscription that already exists, which the
provider owns and which arrives here as `SubscriptionPlanChanged`.

#### Scenario: Checking out the current or a lower plan is refused
- **WHEN** a checkout is requested for a plan not strictly above the organization's current plan
- **THEN** `Service.StartCheckout` refuses it with `hub.ErrNotAnUpgrade` before the provider is reached

#### Scenario: A hand-posted downgrade form is refused the same way a hidden button would be
- **WHEN** a form is posted by hand naming a plan not above the organization's current one
- **THEN** it is refused in the same words as if the (never-drawn) button had been clicked

### Requirement: The billing webhook is verified before it is parsed

`POST /api/billing/webhook/{provider}` SHALL be unauthenticated by token and verified by the provider's own
signature through `Provider.HandleWebhook` — verification SHALL happen before anything is parsed, and a body that
does not authenticate SHALL be a 400. It SHALL be idempotent on the event id, claimed with an insert into
`billing_events`, so a redelivery loses that race and changes nothing; a verified delivery naming a subscription
no organization holds SHALL be logged and answered 204. `{provider}` MUST be the configured provider's id.

#### Scenario: An unverifiable webhook body is refused before parsing
- **WHEN** `POST /api/billing/webhook/{provider}` receives a body that fails signature verification
- **THEN** the request is answered 400 before the body is parsed

#### Scenario: A redelivered event changes nothing
- **WHEN** the same event id is delivered to the webhook a second time
- **THEN** the insert into `billing_events` loses the race
- **AND** no transition runs a second time

#### Scenario: A verified event naming an unknown subscription is logged and acknowledged
- **WHEN** a verified webhook names a subscription no organization holds
- **THEN** it is logged
- **AND** the webhook is answered 204

### Requirement: A billing event's claim and its effects commit together

`Store.Across().ClaimBillingEventAcrossOrganizations` SHALL insert the event id and run the transition on the same
transaction, through a `BillingTx` handle that carries the reads the decision needs and the writes it makes. A
transition that fails SHALL take the claim down with it, so the provider's next retry is free to do the work — a
claim that outlived a failed transition would have every retry answered "already handled" and the change lost for
good. The provider SHALL never be called from inside that transaction: a subscription an upgrade replaced SHALL be
cancelled after the commit.

#### Scenario: A failed transition rolls back its claim
- **WHEN** the transition run inside `ClaimBillingEventAcrossOrganizations` fails
- **THEN** the event-id claim is rolled back with it
- **AND** the provider's next retry of that event is processed as new

#### Scenario: Cancelling a replaced subscription happens after the commit
- **WHEN** an upgrade replaces an organization's subscription
- **THEN** the old subscription is cancelled at the provider only after the transaction has committed

### Requirement: A checkout attempt is not a subscription

Starting a checkout SHALL write a `checkout_attempts` row — org, plan, provider, checkout handle, customer,
status, created_at, scoped and with the same policy as every tenant table — and SHALL never touch `subscriptions`.
The organization SHALL keep paying for whatever it was paying for: a call the gateway refuses, or a checkout the
buyer abandons, SHALL leave that row with its `provider_ref` and its real status rather than an `INCOMPLETE` one
nothing at the provider agrees with. An attempt SHALL be `open` once redirected, `paid` when a completed checkout
arrives for an organization that already holds a bound subscription, `completed` when it has been promoted into
`subscriptions`, and `failed` when the provider refused to start it.

#### Scenario: Starting a checkout does not touch the subscription
- **WHEN** an organization starts a checkout
- **THEN** a `checkout_attempts` row is written
- **AND** the organization's existing `subscriptions` row, if any, is unchanged

#### Scenario: An abandoned checkout keeps its real status
- **WHEN** a buyer abandons a checkout the gateway had accepted
- **THEN** the attempt's row keeps its `provider_ref` and real status rather than being marked `INCOMPLETE`

### Requirement: Binding a completed checkout to an organization

A completed checkout carrying `org_id` in its metadata SHALL be the authoritative path: it SHALL find the attempt
by the provider's checkout handle and promote it, because a customer who has paid should not wait on an event that
may never come. The one exception SHALL be an organization that already holds a subscription the provider has
named: that is an upgrade, the attempt SHALL be marked `paid`, and the promotion SHALL wait, because replacing the
row now would leave the subscription still being billed with nothing pointing at it. Every later event SHALL name
only the subscription and find its organization through `provider_ref`. The first subscription event may carry
neither: the merchant reference SHALL be preferred wherever the provider echoes it back, since it names the exact
checkout attempt — and therefore the exact organization — that produced it, unlike a customer, which is only an
email and does not rule out a second organization checking out under the same one. Only when no reference was
echoed SHALL the binding fall back to the customer: the unbound row a completed checkout wrote for that customer,
and failing that the single open attempt for that provider and customer. Promotion SHALL be the only thing that
replaces the subscription row, and when the row it replaced named a different `provider_ref` that subscription
SHALL be cancelled at the provider, immediately, once the transaction has committed: the customer is now paying
for its replacement. A cancellation that fails SHALL be logged, not retried.

#### Scenario: A completed checkout with `org_id` promotes immediately
- **WHEN** a completed checkout event carries `org_id` in its metadata and the organization holds no subscription
  the provider has named yet
- **THEN** the attempt is found by checkout handle and promoted into `subscriptions` at once

#### Scenario: An upgrade's completed checkout waits to promote
- **WHEN** a completed checkout event names an organization that already holds a subscription the provider has
  named
- **THEN** the attempt is marked `paid`
- **AND** promotion waits rather than replacing the existing subscription row immediately

#### Scenario: The merchant reference is preferred over the customer for binding
- **WHEN** a subscription event echoes back the merchant reference
- **THEN** binding uses that reference, naming the exact checkout attempt, rather than falling back to the
  customer

#### Scenario: Replacing a subscription cancels the old one after commit
- **WHEN** promotion replaces a subscription row that named a different `provider_ref`
- **THEN** that old subscription is cancelled at the provider once the transaction has committed
- **AND** a cancellation failure is logged, not retried

### Requirement: Ambiguous customer binding is refused, not guessed

Where more than one organization has an open attempt for the same customer, the customer fallback SHALL refuse —
`store.ErrAmbiguousCustomer` — rather than picking whichever is newest: it SHALL be logged, both attempts SHALL be
left open, and the reconcile sweep or a later event carrying an attempt id is what settles it.

#### Scenario: Two organizations with open attempts for one customer are not guessed between
- **WHEN** a subscription event with no merchant reference names a customer with open attempts in two
  organizations
- **THEN** binding refuses with `store.ErrAmbiguousCustomer`
- **AND** it is logged
- **AND** both attempts are left open

### Requirement: The newest observation wins

Delivery SHALL be unordered and the sweep races it, so a subscription row SHALL carry `observed_at` — an event's
`occurredAt`, a snapshot's `observedAt` — and anything observed before it SHALL be logged and dropped, the
delivery still acknowledged. A promotion SHALL be exempt: it is a different subscription, and two subscriptions'
observation times are not comparable. The read that decides SHALL be locked `SELECT … FOR UPDATE` in the same
transaction as the write, so two deliveries racing the same row cannot both read the old `observed_at`, both pass
the check, and have the older one commit last.

#### Scenario: A late renewal does not undo a later expiry
- **WHEN** a renewal event with an `occurredAt` earlier than the row's current `observed_at` is delivered after a
  later expiry has already been applied
- **THEN** the renewal is logged and dropped
- **AND** the delivery is still acknowledged

#### Scenario: Two racing deliveries cannot both win
- **WHEN** two events for the same subscription row are delivered concurrently
- **THEN** the locked `SELECT … FOR UPDATE` read ensures only the one with the newer `observed_at` commits its
  change

### Requirement: A plan change at period end is deferred

`SubscriptionPlanChanged` with `TimingAtPeriodEnd` SHALL write `pending_plan_id` and `pending_at` (`EffectiveAt`)
and SHALL leave `plan_id` alone, because applying it when the event lands would take away hosts the subscriber has
paid to keep. The pending plan SHALL move into `plan_id` on the first change of any kind after its date — the
next event, or the hourly reconcile sweep, which applies a due change even when the provider cannot be reached at
all, since a date arriving is not a fact the gateway holds. `TimingImmediate` SHALL apply at once.

#### Scenario: A downgrade at period end does not take away hosts immediately
- **WHEN** `SubscriptionPlanChanged` arrives with `TimingAtPeriodEnd`
- **THEN** `pending_plan_id` and `pending_at` are written
- **AND** `plan_id` is left unchanged

#### Scenario: A due pending plan change applies even without reaching the provider
- **WHEN** the hourly reconcile sweep runs and a pending plan change's date has passed
- **THEN** the pending plan moves into `plan_id`, whether or not the provider can be reached

#### Scenario: An immediate timing applies at once
- **WHEN** `SubscriptionPlanChanged` arrives with `TimingImmediate`
- **THEN** the plan change applies immediately

### Requirement: Hourly reconciliation

Every hour in the hosted mode, `Provider.Reconcile` SHALL run for every organization with a `provider_ref`,
through `Store.Across().SubscriptionsAcrossOrganizations`, applying each snapshot. It SHALL be what makes a
webhook that never arrived, or arrived out of order, stop mattering, and it SHALL be the only thing that notices a
cancellation whose period end has passed or a plan change whose date has come. A snapshot whose status the
adapter does not recognize (`StatusUnknown`) SHALL leave the row's own status exactly as it was — never a fact
this hub disables an organization on.

#### Scenario: Reconcile catches a plan change whose date has arrived
- **WHEN** the hourly sweep runs and a subscription's pending plan change date has passed with no new event having
  arrived
- **THEN** `Reconcile` applies it

#### Scenario: An unrecognized status leaves the row untouched
- **WHEN** `Reconcile` applies a snapshot whose status is `StatusUnknown`
- **THEN** the subscription row's status is left exactly as it was

### Requirement: Hosted-mode payments configuration

`MACHINATOR_HUB_PAYMENTS_PROVIDER` (`agentaos`, the only value; empty in the hosted mode means checkout is
disabled and the pages say so, which is how the mode is run before an account exists),
`MACHINATOR_HUB_AGENTAOS_KEY`, `MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET` and `MACHINATOR_HUB_AGENTAOS_URL` SHALL
all be in the Profiles table, in `deploy/hub.env.example` and in `deploy/compose.env.example` — see the
`configuration` spec.
`MACHINATOR_HUB_PUBLIC_URL` SHALL be the same setting cloud provisioning writes for itself — see the
`cloud-provisioning` spec — and checkout SHALL read it too, for the same reason: it is this hub's own address, and
neither a request nor a provider callback should be trusted to state it. No provider key SHALL ever be logged.

#### Scenario: An empty payments provider disables checkout before an account exists
- **WHEN** `MACHINATOR_HUB_PAYMENTS_PROVIDER` is empty in a hosted hub
- **THEN** checkout is disabled
- **AND** the billing pages say so

#### Scenario: The public URL setting is shared with cloud provisioning
- **WHEN** checkout builds its callback URL
- **THEN** it reads the same `MACHINATOR_HUB_PUBLIC_URL` value cloud provisioning uses for its own agent callback

### Requirement: Management commands for plans and organizations

`mach plan list`, `mach plan set`, `mach org plan` and `mach org enable` SHALL manage plans and an organization's
plan or lapse from the command line, and SHALL exist whether or not hosted mode is on — see the `cli` spec.

#### Scenario: An operator overrides an organization's plan from the command line
- **WHEN** `mach org plan <org> <plan>` is run
- **THEN** the organization is moved onto that plan with no payment taken, as the `cli` spec describes

### Requirement: The hosted service monitors itself as an ordinary status page

The hosted service's own status page, at the hosted product's own domain, SHALL be an ordinary status page the
operator creates on the hosted hub, with checks against the hub itself; there SHALL be no dedicated code for it —
see the `status-pages` spec.

#### Scenario: The service's own status is not special-cased
- **WHEN** the operator sets up monitoring of the hosted service itself
- **THEN** it is configured as an ordinary status page and checks, with no code written specifically for it

### Requirement: The plans' provider references are placeholders pending a real account

The seeded plans' `provider_plan_ref` values SHALL be the literal placeholder string `PLACEHOLDER`, not a real
payment link, until the AgentaOS adapter has exchanged a request with a real AgentaOS account — see the
`payments` spec. No deployment of hosted mode SHALL be treated as taking real money while that placeholder
stands.

#### Scenario: A plan's provider reference is a placeholder, not a real link
- **WHEN** a hosted hub is seeded before an AgentaOS account exists
- **THEN** each plan's `provider_plan_ref` is the placeholder string `PLACEHOLDER`
- **AND** starting a checkout against it does not represent a verified, real payment flow
