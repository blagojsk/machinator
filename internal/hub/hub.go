// Package hub is the service the API, MCP and the dashboard all talk to. It
// owns ingest and the diffing that turns a report into events, the command
// broker that carries an action to an agent and its result back, offline
// detection, retention, the cleanup scheduler, the sink every event leaves
// through, and the subscriber broker the dashboard's live stream reads from.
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
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/hub/billing"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/release"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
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
	// ErrPublicURLRequired is returned by ProvisionServer when no public URL
	// is configured: cloud-init has nowhere to tell the new agent to report
	// to, so provisioning refuses rather than creating a server that can
	// never reach this hub.
	ErrPublicURLRequired = errors.New("hub: MACHINATOR_HUB_PUBLIC_URL (or --public-url) is required to provision a server")
	// ErrReleasesUnavailable is returned when the hub was not given a
	// ReleaseSource: MACHINATOR_GITHUB_TOKEN and MACHINATOR_RELEASES_REPO
	// exist but nobody has to set them for the rest of the hub to work.
	ErrReleasesUnavailable = errors.New("releases are not configured")
	// ErrReleaseNotFound is returned when an asked-for version or
	// architecture is not among the releases GitHub reports.
	ErrReleaseNotFound = errors.New("release not found")
	// ErrReleaseDownloading is returned when the hub has not finished downloading a release within releaseWait. The
	// download goes on, so asking again is the answer.
	ErrReleaseDownloading = errors.New("the hub is still downloading this release: try again in a minute")
	// ErrReleaseTooSlow is returned when the hub gave a release's download up.
	ErrReleaseTooSlow = fmt.Errorf("the hub's download of this release took longer than %s", release.DownloadTimeout)
	// ErrIncidentSubjectRequired is returned when IncidentSummary was asked
	// for neither a host nor a check.
	ErrIncidentSubjectRequired = errors.New("host or check is required")
	// ErrIncidentSubjectAmbiguous is returned when IncidentSummary was asked
	// for both a host and a check: exactly one names the subject.
	ErrIncidentSubjectAmbiguous = errors.New("host and check cannot both be given")
)

// DefaultInstallerURL is where cloud-init fetches deploy/install.sh from
// when no other location is configured.
const DefaultInstallerURL = "https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh"

// defaultOSUpdatesMax is how long security updates or a required reboot may wait before their alert opens.
const defaultOSUpdatesMax = 168 * time.Hour

// Defaults for a zero-valued [Config]. They live here rather than in the CLI so
// that a Service built by a test behaves like the one a deployment builds.
const (
	defaultOfflineAfter   = 60 * time.Second
	defaultRetention      = 48 * time.Hour       // raw samples, check results and events
	defaultRetention5m    = 30 * 24 * time.Hour  // 5-minute rollups
	defaultRetention1h    = 400 * 24 * time.Hour // hourly rollups
	unusedClientKeep      = 30 * 24 * time.Hour  // a registered OAuth client no grant names
	defaultDiskThreshold  = 90.0
	defaultRestartQuiet   = time.Hour
	defaultCertWarn       = 14 * 24 * time.Hour
	defaultCommandTimeout = 30 * time.Second
	defaultLogsTimeout    = 15 * time.Second
	// defaultUpdateTimeout is longer than defaultCommandTimeout: a
	// self_update command includes a download from the hub, not just a
	// systemctl or a Docker call.
	defaultUpdateTimeout = 60 * time.Second
	// A deploy clones a repository and pulls images, which is minutes. This
	// is deliberately longer than the agent's own bound on one, so the hub
	// is still waiting when the agent gives up and records why.
	defaultDeployTimeout = 20 * time.Minute
	// Configuring a proxy pulls the Caddy image the first time and asks a
	// certificate authority for a certificate after that. Longer than the
	// agent's own bound on one, for the same reason the deploy timeout is:
	// the hub is still waiting when the agent gives up and records why.
	defaultProxyTimeout = 6 * time.Minute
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
	cloudInterval     = 30 * time.Second
	secretsInterval   = time.Hour
	keyReloadInterval = time.Minute
	// previewInterval is how often the hub polls GitHub for pull requests and sweeps the previews waiting to be
	// removed. Once a minute is 60 listings an hour per repository against GitHub's 5,000 requests an hour.
	previewInterval = time.Minute
	// Deploys queued by a request are dispatched by that request; this
	// ticker is for the ones nothing handed over -- the management CLI's,
	// and whatever a restart left behind -- so it runs often enough that
	// `mach app deploy` feels like a command and not a cron job.
	dispatchInterval = 5 * time.Second
)

// cloudRequestTimeout bounds one call to a cloud provider: long enough for a
// slow API, short enough that a stuck provider never holds up the ticker's
// next host.
const cloudRequestTimeout = 30 * time.Second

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
	OfflineAfter   time.Duration    // silence this long makes a host offline; <= 0 means 60s
	Retention      time.Duration    // raw samples, check results and events older than this are pruned; <= 0 means 48h
	Retention5m    time.Duration    // 5-minute rollups older than this are pruned; <= 0 means 30 days
	Retention1h    time.Duration    // hourly rollups older than this are pruned; <= 0 means 400 days
	DiskThreshold  float64          // percent of the root filesystem that raises disk_high; <= 0 means 90
	CertWarn       time.Duration    // a certificate this close to its not_after raises cert_expiring; <= 0 means 336h
	RestartQuiet   time.Duration    // a restarted unit or container is steady after this long; <= 0 means 1h
	CommandTimeout time.Duration    // how long a restart may take; <= 0 means 30s
	LogsTimeout    time.Duration    // how long a log fetch may take; <= 0 means 15s
	UpdateTimeout  time.Duration    // how long a self_update command may take; <= 0 means 60s
	DeployTimeout  time.Duration    // how long a deploy may take; <= 0 means 20m
	StreamMax      time.Duration    // how long one live stream may last; <= 0 means 30m
	ProxyTimeout   time.Duration    // how long configuring a host's proxy may take; <= 0 means 6m
	Logger         *slog.Logger     // nil means a logger that discards everything
	Clock          func() time.Time // nil means time.Now

	// SecretsRotateEvery is how old the active data key may get before the hub starts a rotation of its own; <= 0
	// means it starts none and only finishes one that was begun.
	SecretsRotateEvery time.Duration
	// QueueOnly makes the Service write what is asked of it and leave carrying it out to the running hub: no deploy
	// and no preview sweep starts. The management CLI runs this way, as its other deploy commands do.
	QueueOnly bool

	// CloudPollInterval is how often a cloud server still creating or deleting is looked at; <= 0 means 30s.
	CloudPollInterval time.Duration

	// PreviewInterval is how often GitHub is polled for pull requests and the previews waiting to be removed are
	// swept; <= 0 means a minute.
	PreviewInterval time.Duration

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

	// PublicURL is the URL a provisioned server's agent reaches this hub at
	// -- baked into its cloud-init. Empty refuses ProvisionServer with
	// ErrPublicURLRequired: there is no point creating a server whose agent
	// has nowhere to report to.
	PublicURL string
	// OAuthResource is the URL of the protected resource a consent names, <PublicURL>/mcp; the authorization server
	// is on only where it is set.
	OAuthResource string
	// MaxOAuthClients is how many registered clients the hub holds before it answers registration with 503; <= 0
	// means 10000.
	MaxOAuthClients int
	// InstallerURL is where cloud-init fetches deploy/install.sh from; empty
	// means DefaultInstallerURL.
	InstallerURL string
	// GitHubToken is sent to the installer as --github-token, for a private
	// deployment of machinator's own repository; empty means the installer
	// is not given one.
	GitHubToken string
	// CloudProviders builds the client that reaches one provider account.
	// nil means the real Hetzner and DigitalOcean APIs over net/http; a test
	// overrides it with a fake provider so the ticker's transitions are
	// exercised with no network at all.
	CloudProviders func(provider model.CloudProvider, token string) (cloud.Provider, error)
	// TunnelProviders builds the client that reaches one tunnel provider
	// account. nil means the real Cloudflare API over net/http; a test
	// overrides it with a fake so attaching and detaching a tunnel are
	// exercised with no network at all. The relay provider never reaches
	// this: a relay is another machinator host, reached through a command.
	TunnelProviders func(provider model.TunnelProvider, config model.TunnelCredentialConfig) (tunnel.Provider, error)
	// Version is this hub's own build version, e.g. "v0.3.0". It is what
	// Releases marks Current against; "" marks nothing current.
	Version string
	// Releases is where GET /api/releases and an agent's own
	// GET /api/agent/release/{version}/{arch} learn about published
	// versions. nil means the hub was not told to talk to GitHub at all --
	// every other capability works regardless, but both of these answer
	// ErrReleasesUnavailable.
	Releases ReleaseSource
	// AppLabels names the container labels, beyond Docker Compose's own
	// project label, that group a host's containers into the applications an
	// existing deployment tool already manages -- see DiscoverApplications.
	// Empty means only the compose label is recognised.
	AppLabels []string
	// AppUnits are path.Match globs of the systemd services that are applications; empty means none is.
	AppUnits []string

	// GitHubAPIBase is where a GitHub App source's installation tokens are
	// minted; "" means [DefaultGitHubAPIBase]. GitHubClient is what that
	// exchange goes out over; nil means a client with this package's own
	// timeout. Both exist so a test drives the exchange against an httptest
	// server rather than the internet.
	GitHubAPIBase string
	GitHubClient  *http.Client
}

// ReleaseSource is what the hub asks about published machinator releases:
// the versions on record, and one release's binary for a host's
// architecture. *release.Source implements it against the GitHub API; a
// test satisfies it with a fake holding a dozen lines of Go.
type ReleaseSource interface {
	// Versions returns the known release tags, newest first.
	Versions(ctx context.Context) ([]string, error)
	// AgentBinary returns one release's agent binary for arch, and its own
	// SHA-256 hex digest.
	AgentBinary(ctx context.Context, version, arch string) (data []byte, sha256hex string, err error)
}

// Service is the hub's whole behaviour and the only door to the store.
// It is safe for concurrent use.
type Service struct {
	// bgCount is how many goroutines the service has started for work that outlives the call that asked for it (see
	// background). A counter under a lock rather than a WaitGroup, because work may start while a test waits.
	bgMu    sync.Mutex
	bgIdle  sync.Cond
	bgCount int

	st      *store.Store
	handler EventHandler
	log     *slog.Logger
	now     func() time.Time

	offlineAfter   time.Duration
	retention      time.Duration
	retention5m    time.Duration
	retention1h    time.Duration
	diskThreshold  float64
	restartQuiet   time.Duration
	certWarn       time.Duration
	commandTimeout time.Duration
	logsTimeout    time.Duration
	deployTimeout  time.Duration
	deferWork      bool
	proxyTimeout   time.Duration
	updateTimeout  time.Duration

	cloudPollInterval time.Duration
	previewEvery      time.Duration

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

	// The databases being restored, in databases.go. A lock of its own, never held across a store call or an emit.
	restoreMu sync.Mutex
	restoring map[string]struct{}
	// The databases being destroyed, in databases.go: written only with restoreMu and reapplyMu both held, in that
	// order, and read under either. removalEndMu makes a destroy's ok end and ingest's reading of a vanished
	// database container each one whole step; it is held with no other lock.
	removing     map[string]struct{}
	removalEndMu sync.Mutex
	// beforeRemovalEnd, when a test sets it, runs on each side of removalEndMu just before it is taken.
	beforeRemovalEnd func(side string)
	// removalRules are the rules removedOnPurpose asks besides the built-in ones; a test sets them.
	removalRules []removalRule
	// finishedRemovals is the previews and databases the hub finished removing and when, under removalEndMu.
	finishedRemovals map[finishedKey]time.Time

	hosted  bool
	billing *billing.Billing

	sso              *singleSignOn // nil when no issuer is configured
	requireTwoFactor bool
	// The pending sign-ins, in twofactor.go: in memory because there is one hub
	// process, as the login limiter's counts are. A lock of its own.
	pendingMu sync.Mutex
	pending   map[string]*pendingSignIn

	githubAPIBase string
	github        *http.Client

	publicURL       string
	oauthResource   string
	maxOAuthClients int
	installerURL    string
	githubToken     string
	cloudProviders  func(model.CloudProvider, string) (cloud.Provider, error)
	tunnelProviders func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error)

	// The command broker, in broker.go. One mutex guards the whole map: what
	// it protects is a handful of slice and channel assignments, and a lock per
	// host would buy nothing but a way to take two of them in the wrong order.
	mu    sync.Mutex
	hosts map[string]*hostQueue

	// stopping is closed by Stop: whatever only waits for something to happen selects on it and ends.
	stopping chan struct{}
	stopOnce sync.Once

	// The proxy's own locks, in proxy.go: one per host, so a host's route
	// set is read and sent under the same lock and the last change is the
	// one that stays. Never taken while mu or subMu is held.
	proxyMu    sync.Mutex
	proxyLocks map[string]*sync.Mutex

	// The stacks being re-applied, keyed by StackKey, in stacks.go. A mutex of its own, never held across a store
	// call or a command.
	reapplyMu  sync.Mutex
	reapplying map[string]bool

	// The engine configuration guard and its per-host locks, in engines.go. A mutex of its own, never mu, and never
	// held across a store call or a command.
	engineMu     sync.Mutex
	engineGuards map[string]*engineGuard
	engineLocks  map[string]*sync.Mutex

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
	// deployStreams is deployment id to stream id, so a deployment being
	// read can say where its build log is arriving live. It is memory and
	// never a column: a stream belongs to the hub process running the deploy.
	deployStreams map[string]string

	// The terminal registry, in terminals.go. A lock of its own, taken before
	// streamMu wherever both are needed -- a terminal ends its stream, never
	// the other way round -- and never together with mu.
	terminalMu sync.Mutex
	terminals  map[string]*liveTerminal

	// cloudPolling holds one token while no cloud poll is in flight -- see
	// startCloudPoll. A provider slow enough to still be running when the
	// next tick fires is never piled onto with a second sweep, and Run's own
	// select never waits to take the token itself.
	cloudPolling chan struct{}

	// secretsRotating is cloudPolling's twin for the secrets rotation, and secretsRotateEvery its schedule: how
	// old the active data key may get before the hub starts a rotation; zero starts none.
	secretsRotating    chan struct{}
	secretsRotateEvery time.Duration
	// previewPolling and previewSweeping each hold one token while no poll of GitHub, or no removal sweep, is in
	// flight, as cloudPolling does for the cloud poll: a slow GitHub or a slow host is never piled onto.
	previewPolling  chan struct{}
	previewSweeping chan struct{}
	// previewSkips remembers which skipped pull requests were already said so, per process, so a poll that finds
	// the same pull request over the cap every minute writes one event and not sixty an hour.
	previewSkips sync.Map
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
	if cfg.CommandTimeout <= 0 {
		cfg.CommandTimeout = defaultCommandTimeout
	}
	if cfg.LogsTimeout <= 0 {
		cfg.LogsTimeout = defaultLogsTimeout
	}
	if cfg.UpdateTimeout <= 0 {
		cfg.UpdateTimeout = defaultUpdateTimeout
	}
	if cfg.DeployTimeout <= 0 {
		cfg.DeployTimeout = defaultDeployTimeout
	}
	if cfg.StreamMax <= 0 {
		cfg.StreamMax = defaultStreamMax
	}
	if cfg.ProxyTimeout <= 0 {
		cfg.ProxyTimeout = defaultProxyTimeout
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
	if cfg.GitHubAPIBase == "" {
		cfg.GitHubAPIBase = DefaultGitHubAPIBase
	}
	if cfg.InstallerURL == "" {
		cfg.InstallerURL = DefaultInstallerURL
	}
	if cfg.CloudProviders == nil {
		cfg.CloudProviders = defaultCloudProviders
	}
	if cfg.TunnelProviders == nil {
		cfg.TunnelProviders = defaultTunnelProviders(cfg.Logger)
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
		finishedRemovals:       make(map[finishedKey]time.Time),
		osLast:                 make(map[hostKey]*model.OSUpdates),
		commandTimeout:         cfg.CommandTimeout,
		logsTimeout:            cfg.LogsTimeout,
		mailer:                 cfg.Mailer,
		mailTimeout:            invitationMailTimeout,
		invitationEmailsPerDay: cfg.InvitationEmailsPerDay,
		publicURL:              cfg.PublicURL,
		oauthResource:          cfg.OAuthResource,
		maxOAuthClients:        cfg.MaxOAuthClients,
		installerURL:           cfg.InstallerURL,
		githubToken:            cfg.GitHubToken,
		cloudProviders:         cfg.CloudProviders,
		tunnelProviders:        cfg.TunnelProviders,
		updateTimeout:          cfg.UpdateTimeout,
		version:                cfg.Version,
		releases:               cfg.Releases,
		deployTimeout:          cfg.DeployTimeout,
		deferWork:              cfg.QueueOnly,
		streamMax:              cfg.StreamMax,
		streamGrace:            streamStartGrace,
		proxyTimeout:           cfg.ProxyTimeout,
		appLabels:              cfg.AppLabels,
		appUnits:               cfg.AppUnits,
		githubAPIBase:          cfg.GitHubAPIBase,
		github:                 cfg.GitHubClient,
		hosts:                  make(map[string]*hostQueue),
		stopping:               make(chan struct{}),
		proxyLocks:             make(map[string]*sync.Mutex),
		reapplying:             make(map[string]bool),
		engineGuards:           make(map[string]*engineGuard),
		engineLocks:            make(map[string]*sync.Mutex),
		subs:                   make(map[string][]chan Update),
		streams:                make(map[string]*liveStream),
		deployStreams:          make(map[string]string),
		terminals:              make(map[string]*liveTerminal),
		cloudPolling:           make(chan struct{}, 1),
		secretsRotating:        make(chan struct{}, 1),
		secretsRotateEvery:     cfg.SecretsRotateEvery,
		previewPolling:         make(chan struct{}, 1),
		previewSweeping:        make(chan struct{}, 1),
	}
	s.bgIdle.L = &s.bgMu
	s.cloudPollInterval = cfg.CloudPollInterval
	s.previewEvery = cfg.PreviewInterval
	s.cloudPolling <- struct{}{}
	s.secretsRotating <- struct{}{}
	s.previewPolling <- struct{}{}
	s.previewSweeping <- struct{}{}
	s.securityUpdatesMax, s.rebootMax = cfg.SecurityUpdatesMax, cfg.RebootMax
	return s
}

// cloudRequestClient is shared by every real provider client New builds:
// one client, one timeout, reused across every call rather than one built
// per request.
var cloudRequestClient = &http.Client{Timeout: cloudRequestTimeout}

// defaultCloudProviders is Config.CloudProviders' default: the real Hetzner
// and DigitalOcean APIs, reached over net/http. cloud.NewHetzner and
// cloud.NewDigitalOcean never fail to build a client -- there is no dial
// before the first call -- so this never returns an error itself; the error
// return is CloudProviders' own shape, for a test's fake to use.
func defaultCloudProviders(provider model.CloudProvider, token string) (cloud.Provider, error) {
	switch provider {
	case model.Hetzner:
		return cloud.NewHetzner(cloud.HetznerBaseURL, token, cloudRequestClient), nil
	case model.DigitalOcean:
		return cloud.NewDigitalOcean(cloud.DigitalOceanBaseURL, token, cloudRequestClient), nil
	}
	return nil, fmt.Errorf("%q is not a cloud provider", provider)
}

// defaultTunnelProviders is Config.TunnelProviders' default: the real
// Cloudflare API, reached over net/http and sharing cloudRequestClient, since
// both are one bounded JSON call to somebody else's API.
//
// The relay provider is refused rather than built. It is not a provider at
// all -- a relay is a second machinator host, reached through the same
// command channel every host is -- and a caller that reached here for one
// asked the wrong question.
func defaultTunnelProviders(log *slog.Logger) func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
	return func(provider model.TunnelProvider, config model.TunnelCredentialConfig) (tunnel.Provider, error) {
		if provider == model.CloudflareTunnel {
			return tunnel.NewCloudflare(tunnel.CloudflareBaseURL, config, cloudRequestClient, log), nil
		}
		return nil, fmt.Errorf("%q has no provider client", provider)
	}
}

// Run drives the tickers the hub owns — offline detection, retention, the
// rollup that feeds it, the deploy and runbook dispatch, the cleanup
// scheduler, the backup scheduler, the application task scheduler, which on its
// one-minute tick also decides again the alerts a snooze that has ended held,
// the alert rule evaluator, the hosted mode's subscriptions reconcile sweep, the sweep
// that ends a web terminal past one of its limits, and cloud provisioning's
// own poll of a server still creating or deleting — and returns nil when ctx
// is done. Everything else the service does happens on the goroutine of
// whoever calls it.
//
// Every tick but the cloud one runs inline, on this same goroutine, because
// none of them can block on anything but the database. The cloud tick is
// different: it calls a provider over the network, on a timeout long enough
// that a slow or unreachable one would otherwise hold this select, and with
// it every other ticker, hostage until it answers -- see startCloudPoll.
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
	dispatch := time.NewTicker(dispatchInterval)
	defer dispatch.Stop()
	cleanup := time.NewTicker(cleanupInterval)
	defer cleanup.Stop()
	backups := time.NewTicker(backupInterval)
	defer backups.Stop()
	tasks := time.NewTicker(taskInterval)
	defer tasks.Stop()
	terminals := time.NewTicker(terminalSweep)
	defer terminals.Stop()
	cloudEvery := s.cloudPollInterval
	if cloudEvery <= 0 {
		cloudEvery = cloudInterval
	}
	cloudTicker := time.NewTicker(cloudEvery)
	defer cloudTicker.Stop()
	secrets := time.NewTicker(secretsInterval)
	defer secrets.Stop()
	keyReload := time.NewTicker(keyReloadInterval)
	defer keyReload.Stop()
	previewEvery := s.previewEvery
	if previewEvery <= 0 {
		previewEvery = previewInterval
	}
	previewTicker := time.NewTicker(previewEvery)
	defer previewTicker.Stop()

	// Once at start: a hub that was down over a weekend should not carry a
	// weekend of unrolled samples, or a weekend of rows past their retention,
	// for the first several minutes it is back up. The dispatch is here for
	// the opposite reason — a deploy queued while the hub was down should
	// start now, not in five seconds.
	s.rollup(ctx)
	s.prune(ctx)
	s.dispatchDeployments(ctx)
	// A run of a runbook is carried out by one hub's goroutine, so a row
	// still marked running when this hub starts is one a stopped hub left
	// behind and nothing is coming to finish.
	s.failRunningRunbookRuns(ctx)
	s.startSecretsRotation(ctx)
	// A removal a stopped hub left in the middle resumes from its columns, so the sweep starts now and not a
	// minute from now.
	s.startPreviewSweep(ctx)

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
		case <-dispatch.C:
			s.dispatchDeployments(ctx)
			s.dispatchRunbookRuns(ctx)
		case <-cleanup.C:
			s.runDueCleanups(ctx)
		case <-backups.C:
			s.runDueBackups(ctx)
		case <-tasks.C:
			s.runDueTasks(ctx)
			s.releaseEndedSnoozes(ctx)
		case <-terminals.C:
			s.expireTerminals(ctx)
		case <-cloudTicker.C:
			s.startCloudPoll(ctx)
		case <-secrets.C:
			s.startSecretsRotation(ctx)
		case <-keyReload.C:
			s.reloadSecretsKeys(ctx)
		case <-previewTicker.C:
			s.startPreviewPoll(ctx)
			s.startPreviewSweep(ctx)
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

// background runs fn on a goroutine the service counts. The work a deploy, a route change or a sweep sets going
// outlives the call that asked for it; counting it is what lets a test wait for the work to finish rather than for
// one of its writes to appear.
func (s *Service) background(fn func()) {
	s.bgMu.Lock()
	s.bgCount++
	s.bgMu.Unlock()
	go func() {
		defer s.backgroundDone()
		fn()
	}()
}

func (s *Service) backgroundDone() {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	s.bgCount--
	if s.bgCount == 0 {
		s.bgIdle.Broadcast()
	}
}

// waitBackground returns once no work started through background is running, including work that work started
// and work started while it waited.
func (s *Service) waitBackground() {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	for s.bgCount > 0 {
		s.bgIdle.Wait()
	}
}
