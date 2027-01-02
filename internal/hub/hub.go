// Package hub is the service the API, MCP and the dashboard all talk to. It
// owns ingest and the diffing that turns a report into events, the command
// broker that carries a log read to an agent and its result back, offline
// detection, retention, the sink every event leaves through, and the
// subscriber broker the dashboard's live stream reads from.
//
// It imports internal/model, internal/hub/store and -- for the hosted mode's
// checkout, webhook and reconcile sweep -- internal/hub/billing, and nothing
// else of the hub's own. Alerting arrives from above as an [EventHandler], so
// the notifier depends on the service and never the other way round, and a
// test can watch every event with a dozen lines of fake.
package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The errors a caller distinguishes. The API maps ErrHostUnreachable to 503 and
// ErrCommandTimeout to 504, so they are values to test with errors.Is and never
// text to match.
var (
	// ErrUnauthorized is returned when a presented secret resolves to nothing.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrHostUnreachable is returned when a command is asked of a host that is
	// not reporting: there is nothing polling for it to be handed to.
	ErrHostUnreachable = errors.New("host unreachable")
	// ErrCommandTimeout is returned when a command was handed over but no
	// result came back inside the timeout.
	ErrCommandTimeout = errors.New("command timed out")
	// ErrForbidden is returned when whoever asked did authenticate and may
	// not do this: the platform operator's page, asked for by someone who is
	// not the platform operator.
	ErrForbidden = errors.New("forbidden")
	// ErrInvalidSince is returned when a LogQuery's Since could not be
	// parsed as a duration, a day count, or an RFC 3339 time.
	ErrInvalidSince = errors.New("invalid since")
	// ErrOrganizationDisabled is returned when the credential resolved, and
	// the organization behind it has a lapsed subscription. The API, the
	// agent's own endpoints and MCP all answer it with 402: the request was
	// understood, nothing is wrong with the token, and what is missing is a
	// payment. The dashboard never sees it -- a customer has to be able to
	// sign in and pay.
	ErrOrganizationDisabled = errors.New("organization disabled: subscription lapsed")
	// ErrWebhookRefused is returned when an inbound billing webhook did not
	// authenticate. What exactly failed is logged and never answered with:
	// the caller is either the provider, which knows, or somebody guessing.
	ErrWebhookRefused = errors.New("webhook refused")
	// ErrNotAnUpgrade is returned when a checkout is asked for a plan that is
	// not above the one the organization is already on. Moving down is a
	// change to an existing subscription and not a second one to buy, so
	// selling it here would leave the organization paying for two.
	ErrNotAnUpgrade = errors.New("not an upgrade")
	// ErrReleasesUnavailable is returned when the hub was not given a
	// ReleaseSource: MACHINATOR_GITHUB_TOKEN and MACHINATOR_RELEASES_REPO
	// exist but nobody has to set them for the rest of the hub to work.
	ErrReleasesUnavailable = errors.New("releases are not configured")
	// ErrIncidentSubjectRequired is returned when IncidentSummary was asked
	// for neither a host nor a check.
	ErrIncidentSubjectRequired = errors.New("host or check is required")
	// ErrIncidentSubjectAmbiguous is returned when IncidentSummary was asked
	// for both a host and a check: exactly one names the subject.
	ErrIncidentSubjectAmbiguous = errors.New("host and check cannot both be given")
)

// defaultOSUpdatesMax is how long security updates or a required reboot may wait before their alert opens.
const defaultOSUpdatesMax = 168 * time.Hour

// Defaults for a zero-valued [Config]. They live here rather than in the CLI so
// that a Service built by a test behaves like the one a deployment builds.
const (
	defaultOfflineAfter  = 60 * time.Second
	defaultRetention     = 48 * time.Hour       // raw samples, check results and events
	defaultRetention5m   = 30 * 24 * time.Hour  // 5-minute rollups
	defaultRetention1h   = 400 * 24 * time.Hour // hourly rollups
	unusedClientKeep     = 30 * 24 * time.Hour  // a registered OAuth client no grant names
	defaultDiskThreshold = 90.0
	defaultRestartQuiet  = time.Hour
	defaultCertWarn      = 14 * 24 * time.Hour
	defaultLogsTimeout   = 15 * time.Second
)

// Ticker periods. Offline detection runs four times inside the shortest
// sensible offline threshold; retention has an hour's worth of nothing to do;
// the rollup ticker runs often enough that a five-minute bucket is folded
// soon after it closes. ruleEvalInterval is defined in alertrules.go, beside
// the evaluator it drives.
const (
	offlineInterval   = 15 * time.Second
	retentionInterval = time.Hour
	rollupInterval    = 5 * time.Minute
	secretsInterval   = time.Hour
	keyReloadInterval = time.Minute
	// Nobody waits for a snooze to the second, and a minute is the shortest a person would notice.
	snoozeInterval = time.Minute
)

// Rollup delays. A raw sample is not folded into its five-minute bucket until
// the bucket is this old, and a five-minute bucket is not folded into its
// hour until it is this old -- long enough past the bucket's own close that
// every report belonging to it has certainly arrived, so a bucket is rolled
// up exactly once, complete, rather than once early and then patched.
const (
	rollup5mDelay = 10 * time.Minute
	rollup1hDelay = 2 * time.Hour
)

// EventHandler receives every event after the service has stored it, with the
// organization it belongs to. The alert notifier implements it.
//
// It is an interface and not a channel because the handler's failure is the
// service's to log, not to queue: an event that is on disk has already
// happened, whether or not anyone was told about it.
//
// The organization travels beside the event rather than inside it: an event is
// what the API and MCP hand to a client, and nothing a client reads should
// have to carry a key that only the hub's own bookkeeping uses.
type EventHandler interface {
	Handle(ctx context.Context, orgID string, e model.Event) error
}

// ChannelTester delivers a test notification directly to one channel,
// bypassing every route. The alert notifier implements it; TestChannel
// discovers the capability with a type assertion on the EventHandler it was
// given rather than importing internal/hub/alert, the same seam that keeps
// alerting downstream of the service and never the reverse. A handler that
// does not implement it — nil, or a test's own fake — makes TestChannel
// answer that there is no notifier to test with.
type ChannelTester interface {
	SendTest(ctx context.Context, orgID string, channelID int64) error
}

// Config is everything the service needs beyond the store. Every zero value has
// a working default, so Config{} is a valid configuration.
type Config struct {
	OfflineAfter  time.Duration    // silence this long makes a host offline; <= 0 means 60s
	Retention     time.Duration    // raw samples, check results and events older than this are pruned; <= 0 means 48h
	Retention5m   time.Duration    // 5-minute rollups older than this are pruned; <= 0 means 30 days
	Retention1h   time.Duration    // hourly rollups older than this are pruned; <= 0 means 400 days
	DiskThreshold float64          // percent of the root filesystem that raises disk_high; <= 0 means 90
	CertWarn      time.Duration    // a certificate this close to its not_after raises cert_expiring; <= 0 means 336h
	RestartQuiet  time.Duration    // a restarted unit or container is steady after this long; <= 0 means 1h
	LogsTimeout   time.Duration    // how long a log fetch may take; <= 0 means 15s
	StreamMax     time.Duration    // how long one live stream may last; <= 0 means 30m
	Logger        *slog.Logger     // nil means a logger that discards everything
	Clock         func() time.Time // nil means time.Now

	// SecretsRotateEvery is how old the active data key may get before the hub starts a rotation of its own; <= 0
	// means it starts none and only finishes one that was begun.
	SecretsRotateEvery time.Duration

	// SecurityUpdatesMax is how long security updates may wait, from the agent's security_since, before
	// updates_pending; RebootMax is the same for reboot_required_since and reboot_pending. <= 0 means 168h.
	SecurityUpdatesMax time.Duration
	RebootMax          time.Duration

	// Hosted is the paid product's switch: sign-up, plans, billing and the
	// webhook. False -- the default, and every self-hosted hub -- means none
	// of it exists, on any of the three surfaces.
	Hosted bool
	// Billing is the payment side, required when Hosted and ignored
	// otherwise. It may hold no provider, which is a hosted hub that can be
	// run and looked at before an account exists.
	Billing *billing.Billing

	// RequireTwoFactor makes a TOTP second factor mandatory for every person
	// who signs in to the dashboard, the platform operator included. A token
	// is not a person and is not asked for one.
	RequireTwoFactor bool

	// SingleSignOn is the issuer people may sign in through, at <PublicURL>/login/oidc; nil leaves it off.
	SingleSignOn *SingleSignOn

	// Mailer sends an invitation's email; nil means no SMTP server is configured.
	Mailer Mailer
	// InvitationEmailsPerDay caps the invitation emails an organization is sent in 24 hours; <= 0 means no cap.
	InvitationEmailsPerDay int

	// PublicURL is the hub's own URL, which invitation links and single sign-on's callback are built from.
	PublicURL string
	// OAuthResource is the URL of the protected resource a consent names, <PublicURL>/mcp; the authorization server
	// is on only where it is set.
	OAuthResource string
	// MaxOAuthClients is how many registered clients the hub holds before it answers registration with 503; <= 0
	// means 10000.
	MaxOAuthClients int
	// Version is this hub's own build version, e.g. "v0.3.0". It is what
	// Releases marks Current against; "" marks nothing current.
	Version string
	// Releases is where GET /api/releases learns about published versions.
	// nil means the hub was not told to talk to GitHub at all -- every other
	// capability works regardless, but this answers ErrReleasesUnavailable.
	Releases ReleaseSource
	// AppLabels names the container labels, beyond Docker Compose's own
	// project label, that group a host's containers into the applications an
	// existing deployment tool already manages -- see DiscoverApplications.
	// Empty means only the compose label is recognised.
	AppLabels []string
	// AppUnits are path.Match globs of the systemd services that are applications; empty means none is.
	AppUnits []string
}

// ReleaseSource is what the hub asks about published machinator releases:
// the versions on record. *release.Source implements it against the GitHub
// API; a test satisfies it with a fake holding a dozen lines of Go.
type ReleaseSource interface {
	// Versions returns the known release tags, newest first.
	Versions(ctx context.Context) ([]string, error)
}

// Service is the hub's whole behaviour and the only door to the store.
// It is safe for concurrent use.
type Service struct {
	st      *store.Store
	handler EventHandler
	log     *slog.Logger
	now     func() time.Time

	offlineAfter  time.Duration
	retention     time.Duration
	retention5m   time.Duration
	retention1h   time.Duration
	diskThreshold float64
	restartQuiet  time.Duration
	certWarn      time.Duration
	logsTimeout   time.Duration

	mailer                 Mailer
	mailTimeout            time.Duration
	invitationEmailsPerDay int

	version     string
	releases    ReleaseSource
	streamMax   time.Duration
	streamGrace time.Duration
	appLabels   []string
	appUnits    []string

	// The restart tracker, in restarts.go. A lock of its own, never held across a store call or an emit.
	restartMu     sync.Mutex
	restartLast   map[restartKey]time.Time
	restartSeeded map[hostKey]struct{}

	// The update alerts, in osupdates.go: the windows and each host's last reported os_updates. A lock of its own, never
	// held across a store call or an emit.
	securityUpdatesMax time.Duration
	rebootMax          time.Duration
	osMu               sync.Mutex
	osLast             map[hostKey]*model.OSUpdates

	// Since when each host's reports have named unknown units, in timers.go. A lock of its own, never held across a
	// store call or an emit.
	timerMu    sync.Mutex
	timerSince map[hostKey]time.Time

	// Each host's last report, in closealert.go. A lock of its own, never held across a store call or an emit.
	reportMu    sync.Mutex
	lastReports map[hostKey]lastReport
	// beforeCloseCheck runs between a close and the check after it. Only a test sets it.
	beforeCloseCheck func()

	hosted  bool
	billing *billing.Billing

	sso              *singleSignOn // nil when no issuer is configured
	requireTwoFactor bool
	// The pending sign-ins, in twofactor.go: in memory because there is one hub
	// process, as the login limiter's counts are. A lock of its own.
	pendingMu sync.Mutex
	pending   map[string]*pendingSignIn

	publicURL       string
	oauthResource   string
	maxOAuthClients int

	// The command broker, in broker.go. One mutex guards the whole map: what
	// it protects is a handful of slice and channel assignments, and a lock per
	// host would buy nothing but a way to take two of them in the wrong order.
	mu    sync.Mutex
	hosts map[string]*hostQueue

	// stopping is closed by Stop: whatever only waits for something to happen selects on it and ends.
	stopping chan struct{}
	stopOnce sync.Once

	// The subscriber broker, in subscribe.go, for /ui/stream. A mutex of its
	// own, never mu: Publish runs inside Emit and Ingest, and must never wait
	// on the command broker's lock or vice versa.
	subMu sync.Mutex
	subs  map[string][]chan Update

	// The stream registry, in streams.go. A lock of its own, taken before
	// subMu wherever a chunk is published and never after it, and never
	// together with mu at all.
	streamMu sync.Mutex
	streams  map[string]*liveStream

	// secretsRotating holds one token while no rotation of the secrets is in flight, and secretsRotateEvery is its
	// schedule: how old the active data key may get before the hub starts one; zero starts none.
	secretsRotating    chan struct{}
	secretsRotateEvery time.Duration
}

// New builds a service over st. handler may be nil, which means events are
// stored and nothing more — the shape of a hub started without a webhook.
func New(st *store.Store, cfg Config, handler EventHandler) *Service {
	if cfg.OfflineAfter <= 0 {
		cfg.OfflineAfter = defaultOfflineAfter
	}
	if cfg.Retention <= 0 {
		cfg.Retention = defaultRetention
	}
	if cfg.Retention5m <= 0 {
		cfg.Retention5m = defaultRetention5m
	}
	if cfg.Retention1h <= 0 {
		cfg.Retention1h = defaultRetention1h
	}
	if cfg.DiskThreshold <= 0 {
		cfg.DiskThreshold = defaultDiskThreshold
	}
	if cfg.RestartQuiet <= 0 {
		cfg.RestartQuiet = defaultRestartQuiet
	}
	if cfg.SecurityUpdatesMax <= 0 {
		cfg.SecurityUpdatesMax = defaultOSUpdatesMax
	}
	if cfg.RebootMax <= 0 {
		cfg.RebootMax = defaultOSUpdatesMax
	}
	if cfg.CertWarn <= 0 {
		cfg.CertWarn = defaultCertWarn
	}
	if cfg.LogsTimeout <= 0 {
		cfg.LogsTimeout = defaultLogsTimeout
	}
	if cfg.StreamMax <= 0 {
		cfg.StreamMax = defaultStreamMax
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if !cfg.Hosted {
		// A billing side on a hub that is not hosted would be a provider
		// nothing routes to and a sweep nothing starts; dropping it here is
		// what makes "invisible when off" one decision instead of five.
		cfg.Billing = nil
	}
	s := &Service{
		st:                     st,
		handler:                handler,
		hosted:                 cfg.Hosted,
		pending:                make(map[string]*pendingSignIn),
		billing:                cfg.Billing,
		requireTwoFactor:       cfg.RequireTwoFactor,
		sso:                    newSingleSignOn(cfg.SingleSignOn, cfg.PublicURL, cfg.Clock),
		log:                    cfg.Logger,
		now:                    cfg.Clock,
		offlineAfter:           cfg.OfflineAfter,
		retention:              cfg.Retention,
		retention5m:            cfg.Retention5m,
		retention1h:            cfg.Retention1h,
		diskThreshold:          cfg.DiskThreshold,
		restartQuiet:           cfg.RestartQuiet,
		certWarn:               cfg.CertWarn,
		restartLast:            make(map[restartKey]time.Time),
		restartSeeded:          make(map[hostKey]struct{}),
		timerSince:             make(map[hostKey]time.Time),
		lastReports:            make(map[hostKey]lastReport),
		osLast:                 make(map[hostKey]*model.OSUpdates),
		logsTimeout:            cfg.LogsTimeout,
		mailer:                 cfg.Mailer,
		mailTimeout:            invitationMailTimeout,
		invitationEmailsPerDay: cfg.InvitationEmailsPerDay,
		publicURL:              cfg.PublicURL,
		oauthResource:          cfg.OAuthResource,
		maxOAuthClients:        cfg.MaxOAuthClients,
		version:                cfg.Version,
		releases:               cfg.Releases,
		streamMax:              cfg.StreamMax,
		streamGrace:            streamStartGrace,
		appLabels:              cfg.AppLabels,
		appUnits:               cfg.AppUnits,
		hosts:                  make(map[string]*hostQueue),
		stopping:               make(chan struct{}),
		subs:                   make(map[string][]chan Update),
		streams:                make(map[string]*liveStream),
		secretsRotating:        make(chan struct{}, 1),
		secretsRotateEvery:     cfg.SecretsRotateEvery,
	}
	s.secretsRotating <- struct{}{}
	s.securityUpdatesMax, s.rebootMax = cfg.SecurityUpdatesMax, cfg.RebootMax
	return s
}

// Run drives the tickers the hub owns — offline detection, retention, the rollup that feeds it, the alert rule
// evaluator, the release of ended snoozes, the secrets key and its rotation, and the hosted mode's subscriptions
// reconcile sweep — and returns nil when ctx is done. None of them acts on a host or at a provider. Everything else
// the service does happens on the goroutine of whoever calls it.
func (s *Service) Run(ctx context.Context) error {
	offline := time.NewTicker(offlineInterval)
	defer offline.Stop()
	retention := time.NewTicker(retentionInterval)
	defer retention.Stop()
	rollup := time.NewTicker(rollupInterval)
	defer rollup.Stop()
	// A ticker either way, so the select below has one shape; a hub that is
	// not hosted simply has nothing to do when it fires.
	subscriptions := time.NewTicker(hostedTicker)
	defer subscriptions.Stop()
	rules := time.NewTicker(ruleEvalInterval)
	defer rules.Stop()
	snoozes := time.NewTicker(snoozeInterval)
	defer snoozes.Stop()
	secrets := time.NewTicker(secretsInterval)
	defer secrets.Stop()
	keyReload := time.NewTicker(keyReloadInterval)
	defer keyReload.Stop()

	// Once at start: a hub that was down over a weekend should not carry a
	// weekend of unrolled samples, or a weekend of rows past their retention,
	// for the first several minutes it is back up.
	s.rollup(ctx)
	s.prune(ctx)
	s.failUnfinishedWork(ctx)
	s.startSecretsRotation(ctx)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-offline.C:
			s.checkOffline(ctx)
		case <-rollup.C:
			s.rollup(ctx)
		case <-retention.C:
			s.prune(ctx)
		case <-subscriptions.C:
			s.reconcile(ctx)
		case <-rules.C:
			s.evaluateAlertRules(ctx)
		case <-snoozes.C:
			s.releaseEndedSnoozes(ctx)
		case <-secrets.C:
			s.startSecretsRotation(ctx)
		case <-keyReload.C:
			s.reloadSecretsKeys(ctx)
		}
	}
}

// Emit stores e, publishes it to every /ui/stream subscriber in orgID, and
// hands it to the handler. A handler that fails is logged and not returned:
// the event happened, and an alert that could not be sent is not a reason to
// fail the report that produced it.
//
// This is the sink the uptime checker writes through as well, which is why it
// takes a whole event rather than the pieces of one. Publishing happens right
// after the store write and before the handler runs, so a subscriber is fed
// only what is already on disk, and never depends on whether alerting
// succeeds.
func (s *Service) Emit(ctx context.Context, orgID string, e model.Event) error {
	if e.At.IsZero() {
		e.At = s.now()
	}
	stored, err := s.st.Org(orgID).AddEvent(ctx, e)
	if err != nil {
		return err
	}
	s.afterEvent(ctx, orgID, stored)
	return nil
}

// afterEvent hands an event already on disk to the subscribers and the handler.
func (s *Service) afterEvent(ctx context.Context, orgID string, stored model.Event) {
	s.publish(orgID, Update{Event: &stored})
	if s.handler == nil {
		return
	}
	if err := s.handler.Handle(ctx, orgID, stored); err != nil {
		s.log.Error("hub: event handler failed", "kind", stored.Kind, "subject", stored.Subject, "error", err)
	}
}

// RotateHostToken replaces an agent host's token, records who did it and returns the new token. The management CLI
// is the only caller, which is why it takes an actor rather than a principal.
func (s *Service) RotateHostToken(ctx context.Context, host model.Host, actor string) (string, error) {
	secret, stored, err := s.st.Org(host.OrgID).RotateHostToken(ctx, host.ID, model.Event{
		At:       s.now(),
		HostID:   host.ID,
		Kind:     model.EventAction,
		Subject:  host.Name,
		Message:  fmt.Sprintf("rotated the token of host %s", host.Name),
		Severity: model.Info,
		Actor:    actor,
	})
	if err != nil {
		return "", err
	}
	s.afterEvent(ctx, host.OrgID, stored)
	return secret, nil
}

// emit is Emit for the paths that have nothing to do with a failure. Ingest has
// already written the report by the time it diffs; abandoning the rest of the
// diff because the event log refused one row would lose the others too.
// It writes under a context that outlives the request: an event records something that already happened.
func (s *Service) emit(ctx context.Context, orgID string, e model.Event) {
	if err := s.Emit(context.WithoutCancel(ctx), orgID, e); err != nil {
		s.log.Error("hub: store event", "kind", e.Kind, "subject", e.Subject, "error", err)
	}
}

// checkOffline marks every host that has gone silent offline and says so once.
// It is one sweep over every organization, because it is one ticker; each host
// carries the organization its event is written into.
// SilentHostsAcrossOrganizations returns only hosts still marked online, so the
// second pass over a host that is still silent finds nothing and emits nothing.
func (s *Service) checkOffline(ctx context.Context) {
	now := s.now()
	silent, err := s.st.Across().SilentHostsAcrossOrganizations(ctx, now.Add(-s.offlineAfter))
	if err != nil {
		s.log.Error("hub: find silent hosts", "error", err)
		return
	}
	for _, h := range silent {
		if err := s.st.Org(h.OrgID).SetHostOnline(ctx, h.ID, false); err != nil {
			s.log.Error("hub: mark host offline", "host", h.Name, "error", err)
			continue
		}
		s.emit(ctx, h.OrgID, model.Event{
			At:       now,
			HostID:   h.ID,
			Kind:     model.EventHostOffline,
			Message:  fmt.Sprintf("%s has not reported since %s", h.Name, h.LastSeen.Format(time.RFC3339)),
			Severity: model.Critical,
		})
	}
}

// prune runs retention. It is the only thing in the hub that deletes.
func (s *Service) prune(ctx context.Context) {
	now := s.now()
	rawBefore := now.Add(-s.retention)
	fiveMinBefore := now.Add(-s.retention5m)
	hourlyBefore := now.Add(-s.retention1h)
	n, err := s.st.Across().PruneAcrossOrganizations(ctx, rawBefore, fiveMinBefore, hourlyBefore)
	if err != nil {
		s.log.Error("hub: prune", "error", err)
		return
	}
	codes, err := s.st.Across().DeleteExpiredOAuthCodesAcrossOrganizations(ctx, now)
	if err != nil {
		s.log.Error("hub: prune oauth codes", "error", err)
	}
	clients, err := s.st.Across().DeleteUnusedOAuthClientsAcrossOrganizations(ctx, now.Add(-unusedClientKeep))
	if err != nil {
		s.log.Error("hub: prune oauth clients", "error", err)
	}
	n += codes + clients
	s.log.Info("hub: pruned", "rows", n, "raw_before", rawBefore, "5m_before", fiveMinBefore, "1h_before", hourlyBefore)
}

// rollup folds raw samples into 5-minute buckets and 5-minute buckets into
// hourly ones, for every host of every organization. Enumeration crosses
// organizations because the ticker itself belongs to none; each host's own
// write runs through that organization's handle, so app.org_id is set for it
// exactly as it would be for a request the organization made itself.
//
// A failure on one host is logged and does not stop the sweep: the next tick
// tries it again from the same mark, and the other hosts' rollups are not
// held hostage to one host's failing query.
func (s *Service) rollup(ctx context.Context) {
	now := s.now()
	through5m := now.Add(-rollup5mDelay).Truncate(5 * time.Minute)
	through1h := now.Add(-rollup1hDelay).Truncate(time.Hour)

	hosts, err := s.st.Across().HostsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: roll up: list hosts", "error", err)
		return
	}
	var total int64
	for _, h := range hosts {
		org := s.st.Org(h.OrgID)
		n, err := org.RollupToFiveMinutes(ctx, h.ID, through5m)
		if err != nil {
			s.log.Error("hub: roll up to 5 minutes", "host", h.Name, "error", err)
			continue
		}
		total += n
		n, err = org.RollupToHourly(ctx, h.ID, through1h)
		if err != nil {
			s.log.Error("hub: roll up to hourly", "host", h.Name, "error", err)
			continue
		}
		total += n
	}
	s.log.Info("hub: rolled up", "rows", total, "hosts", len(hosts))
}

// Now is the service's clock: the instant a relative since is measured from, so the window a read asks for and the
// tier that answers it come from one reading of one clock.
func (s *Service) Now() time.Time { return s.now() }

// tierFor decides which tier answers a read reaching back to since: raw
// while since is still inside the raw retention window, the 5-minute rollup
// while it is inside that one, the hourly rollup beyond both. It compares
// against the service's own retention windows and clock, so a test that
// moves the clock by hand sees the same tier a deployment would at the same
// age, and a read never reaches for a tier that has already been pruned.
//
// The zero time is "no lower bound" everywhere else in this package, and it
// stays raw here rather than falling through to the coarsest tier: a caller
// asking for whatever history remains means whatever the finest table still
// holds, exactly as it did before there was more than one table to ask.
func (s *Service) tierFor(since time.Time) model.Tier {
	if since.IsZero() {
		return model.TierRaw
	}
	now := s.now()
	if !since.Before(now.Add(-s.retention)) {
		return model.TierRaw
	}
	if !since.Before(now.Add(-s.retention5m)) {
		return model.Tier5m
	}
	return model.Tier1h
}

// ParseSince turns what a client puts in a since parameter into a lower bound:
// a Go duration ("30m", "24h"), a count of days ("7d"), or an RFC 3339 instant.
// An empty string returns the zero time, which every store method reads as "no
// lower bound".
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	// "7d" is what an operator types and what time.ParseDuration refuses: its
	// largest unit is the hour, because a day is not always 24 of them. Over a
	// retention window it is, so the conversion is safe here and nowhere near
	// calendar arithmetic.
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.ParseFloat(days, 64); err == nil {
			return now.Add(-time.Duration(n * float64(24*time.Hour))), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		// "-30m" and "30m" name the same window. A caller who signed the
		// duration meant to look back, not forward.
		if d < 0 {
			d = -d
		}
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("hub: %q is not a duration or an RFC 3339 time", s)
}
