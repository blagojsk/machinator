package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/collect"
	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/api"
	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
	"github.com/blagojsk/machinator/v2/internal/hub/oauth"
	"github.com/blagojsk/machinator/v2/internal/hub/release"
	"github.com/blagojsk/machinator/v2/internal/hub/sshmode"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/uptime"
	"github.com/blagojsk/machinator/v2/internal/hub/web"
)

// registrationsPerWindow and registrationWindow limit POST /oauth/register per address as /login is limited.
const (
	registrationsPerWindow = 10
	registrationWindow     = 15 * time.Minute
)

// hostedEnv switches the paid product on for the hub and, because the
// management commands run in the same deployment and share its environment
// file, for `host add`'s plan limit as well.
const hostedEnv = "MACHINATOR_HUB_HOSTED"

// requireTwoFactorEnv makes a second factor mandatory for every person who
// signs in to the dashboard.
const requireTwoFactorEnv = "MACHINATOR_HUB_REQUIRE_TWO_FACTOR"

// invitationEmailsPerDay caps the invitation emails one organization is sent in 24 hours.
const invitationEmailsPerDay = 50

// requireTwoFactorFromEnv is requireTwoFactorEnv as a boolean: unset, empty
// and "0" are off, "1" is on, and anything else is an error. A security
// requirement that an operator typed as "true" must not quietly stay off.
func requireTwoFactorFromEnv() (bool, error) {
	switch v := envOr(requireTwoFactorEnv, ""); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("hub: refusing to start: %s=%q; set it to 1 to require a second factor, or to 0 or leave it empty",
			requireTwoFactorEnv, v)
	}
}

// hostedFromEnv is hostedEnv as a boolean: 1 and nothing else, so a variable
// set to "false" or to an empty string cannot accidentally read as on.
func hostedFromEnv() bool { return envOr(hostedEnv, "") == "1" }

// runHub serves the API, the MCP endpoint and the dashboard. It is the only
// place the hub's packages are wired together: the store is opened, the
// notifier is built over it, the service over both, and the three HTTP surfaces
// over the service.
func runHub(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "hub", "[flags]")
	dsn := fs.String("database-url", envOr("MACHINATOR_DATABASE_URL", ""), "PostgreSQL URL (MACHINATOR_DATABASE_URL)")
	listen := fs.String("listen", envOr("MACHINATOR_HUB_LISTEN", "127.0.0.1:8080"), "address to listen on (MACHINATOR_HUB_LISTEN)")
	webhook := fs.String("webhook", envOr("MACHINATOR_HUB_WEBHOOK", ""), "alert webhook URL; without one alerts are recorded and not sent (MACHINATOR_HUB_WEBHOOK)")
	smtpURL := fs.String("smtp-url", envOr("MACHINATOR_SMTP_URL", ""), "smtp://user:pass@host:port?from=addr (or smtps://) for email channels and invitation email; without one an email channel fails every delivery and an invitation is created but not sent (MACHINATOR_SMTP_URL)")
	retentionDefault, err := envDuration("MACHINATOR_HUB_RETENTION", 48*time.Hour)
	if err != nil {
		return err
	}
	retention := fs.Duration("retention", retentionDefault, "how long raw samples, check results and events are kept (MACHINATOR_HUB_RETENTION)")
	retention5mDefault, err := envDuration("MACHINATOR_HUB_RETENTION_5M", 30*24*time.Hour)
	if err != nil {
		return err
	}
	retention5m := fs.Duration("retention-5m", retention5mDefault, "how long 5-minute rollups are kept (MACHINATOR_HUB_RETENTION_5M)")
	retention1hDefault, err := envDuration("MACHINATOR_HUB_RETENTION_1H", 400*24*time.Hour)
	if err != nil {
		return err
	}
	retention1h := fs.Duration("retention-1h", retention1hDefault, "how long hourly rollups are kept (MACHINATOR_HUB_RETENTION_1H)")
	offlineDefault, err := envDuration("MACHINATOR_HUB_OFFLINE_AFTER", 60*time.Second)
	if err != nil {
		return err
	}
	offlineAfter := fs.Duration("offline-after", offlineDefault, "silence this long marks a host offline (MACHINATOR_HUB_OFFLINE_AFTER)")
	diskDefault, err := envFloat("MACHINATOR_HUB_DISK_THRESHOLD", 90)
	if err != nil {
		return err
	}
	diskThreshold := fs.Float64("disk-threshold", diskDefault, "percent of the root filesystem that raises an alert (MACHINATOR_HUB_DISK_THRESHOLD)")
	restartQuietDefault, err := envDuration("MACHINATOR_HUB_RESTART_QUIET", time.Hour)
	if err != nil {
		return err
	}
	restartQuiet := fs.Duration("restart-quiet", restartQuietDefault,
		"how long a unit or container must go without a restart before its alert resolves (MACHINATOR_HUB_RESTART_QUIET)")
	certWarnDefault, err := envDuration("MACHINATOR_HUB_CERT_WARN", 336*time.Hour)
	if err != nil {
		return err
	}
	certWarn := fs.Duration("cert-warn", certWarnDefault,
		"how long before a certificate's not_after it raises cert_expiring (MACHINATOR_HUB_CERT_WARN)")
	streamMaxDefault, err := envDuration("MACHINATOR_HUB_STREAM_MAX", 30*time.Minute)
	if err != nil {
		return err
	}
	streamMax := fs.Duration("stream-max", streamMaxDefault,
		"how long one live log stream may last before the hub ends it (MACHINATOR_HUB_STREAM_MAX)")
	sshIntervalDefault, err := envDuration("MACHINATOR_HUB_SSH_INTERVAL", 10*time.Second)
	if err != nil {
		return err
	}
	sshInterval := fs.Duration("ssh-interval", sshIntervalDefault,
		"how often the hub collects a report from each SSH host (MACHINATOR_HUB_SSH_INTERVAL)")
	securityUpdatesMaxDefault, err := envDuration("MACHINATOR_HUB_SECURITY_UPDATES_MAX", 168*time.Hour)
	if err != nil {
		return err
	}
	securityUpdatesMax := fs.Duration("security-updates-max", securityUpdatesMaxDefault,
		"how long security updates may wait, from the agent's first sight of them, before an alert "+
			"(MACHINATOR_HUB_SECURITY_UPDATES_MAX)")
	rebootMaxDefault, err := envDuration("MACHINATOR_HUB_REBOOT_MAX", 168*time.Hour)
	if err != nil {
		return err
	}
	rebootMax := fs.Duration("reboot-max", rebootMaxDefault,
		"how long a required reboot may wait, from the agent's first sight of it, before an alert "+
			"(MACHINATOR_HUB_REBOOT_MAX)")
	secretsKey := secretsKeyFlag(fs)
	secretsKeyNext := fs.String("secrets-key-next-file", envOr("MACHINATOR_SECRETS_KEY_NEXT_FILE", ""),
		"a second key file the hub re-wraps its data keys under; promote it once the hub has restarted with it "+
			"(MACHINATOR_SECRETS_KEY_NEXT_FILE)")
	secretsRotateDefault, err := envDuration("MACHINATOR_HUB_SECRETS_ROTATE_EVERY", 0)
	if err != nil {
		return err
	}
	secretsRotate := fs.Duration("secrets-rotate-every", secretsRotateDefault,
		"how old the active data key may get before the hub rotates it; unset starts no rotation "+
			"(MACHINATOR_HUB_SECRETS_ROTATE_EVERY)")
	level := fs.String("log-level", envOr("MACHINATOR_LOG_LEVEL", "info"), "debug, info, warn or error (MACHINATOR_LOG_LEVEL)")
	releasesRepo := fs.String("releases-repo", envOr("MACHINATOR_RELEASES_REPO", release.DefaultRepo),
		"owner/repo GET /api/releases is read from (MACHINATOR_RELEASES_REPO)")
	apiAllowFlag := fs.String("api-allow", envOr("MACHINATOR_HUB_API_ALLOW", ""),
		"comma-separated CIDRs allowed to reach /api/* (except /api/agent/*) and /mcp; empty means everyone (MACHINATOR_HUB_API_ALLOW)")
	dashboardAllowFlag := fs.String("dashboard-allow", envOr("MACHINATOR_HUB_DASHBOARD_ALLOW", ""),
		"comma-separated CIDRs allowed to reach the dashboard, /login included; empty means everyone (MACHINATOR_HUB_DASHBOARD_ALLOW)")
	trustedProxiesFlag := fs.String("trusted-proxies", envOr("MACHINATOR_HUB_TRUSTED_PROXIES", ""),
		"comma-separated CIDRs of reverse proxies trusted to set X-Forwarded-For (MACHINATOR_HUB_TRUSTED_PROXIES)")
	appLabelsFlag := fs.String("app-labels", envOr("MACHINATOR_HUB_APP_LABELS", ""),
		"comma-separated container label keys that group a host's containers into an existing tool's applications, "+
			"beyond Docker Compose's own project label; empty means compose only (MACHINATOR_HUB_APP_LABELS)")
	appUnitsFlag := fs.String("app-units", envOr("MACHINATOR_HUB_APP_UNITS", ""),
		"comma-separated path.Match globs of the systemd services listed as applications; empty means none "+
			"(MACHINATOR_HUB_APP_UNITS)")
	requireTwoFactorDefault, err := requireTwoFactorFromEnv()
	if err != nil {
		return err
	}
	hosted := fs.Bool("hosted", hostedFromEnv(),
		"run as the paid product: sign-up, plans, billing and the provider webhook ("+hostedEnv+"=1)")
	requireTwoFactor := fs.Bool("require-two-factor", requireTwoFactorDefault,
		"require every person who signs in to the dashboard, the platform operator included, to have a second factor ("+
			requireTwoFactorEnv+"=1)")
	paymentsProvider := fs.String("payments-provider", envOr("MACHINATOR_HUB_PAYMENTS_PROVIDER", ""),
		"payment provider for the hosted mode: agentaos, or empty for none (MACHINATOR_HUB_PAYMENTS_PROVIDER)")
	agentaosKey := fs.String("agentaos-key", envOr("MACHINATOR_HUB_AGENTAOS_KEY", ""),
		"AgentaOS API key (MACHINATOR_HUB_AGENTAOS_KEY)")
	agentaosSecret := fs.String("agentaos-webhook-secret", envOr("MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET", ""),
		"AgentaOS webhook signing secret (MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET)")
	agentaosURL := fs.String("agentaos-url", envOr("MACHINATOR_HUB_AGENTAOS_URL", ""),
		"AgentaOS base URL; empty means the adapter's own (MACHINATOR_HUB_AGENTAOS_URL)")
	publicURL := publicURLFlag(fs)
	// What earlier releases read for a feature that is gone is still read, so a hub set up for one of those starts.
	installerURL := fs.String("installer-url", envOr("MACHINATOR_HUB_INSTALLER_URL", ""),
		"ignored: the hub creates no server (MACHINATOR_HUB_INSTALLER_URL)")
	githubToken := githubTokenFlag(fs)
	singleSignOn := singleSignOnFlags(fs)

	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "hub takes flags only; org, user, host and token are top-level commands")
	}
	if *dsn == "" {
		return usagef(fs.Usage, "--database-url is required (or MACHINATOR_DATABASE_URL)")
	}
	logger, err := newLogger(e.stderr, *level)
	if err != nil {
		return usagef(fs.Usage, "%v", err)
	}
	if *securityUpdatesMax <= 0 {
		return usagef(fs.Usage, "--security-updates-max: %s is not a positive duration", *securityUpdatesMax)
	}
	if *rebootMax <= 0 {
		return usagef(fs.Usage, "--reboot-max: %s is not a positive duration", *rebootMax)
	}
	apiAllow, err := netaccess.ParseCIDRList(*apiAllowFlag)
	if err != nil {
		return usagef(fs.Usage, "--api-allow: %v", err)
	}
	dashboardAllow, err := netaccess.ParseCIDRList(*dashboardAllowFlag)
	if err != nil {
		return usagef(fs.Usage, "--dashboard-allow: %v", err)
	}
	trustedProxies, err := netaccess.ParseCIDRList(*trustedProxiesFlag)
	if err != nil {
		return usagef(fs.Usage, "--trusted-proxies: %v", err)
	}
	appLabels := parseAppLabels(*appLabelsFlag)
	appUnits, err := parseAppUnits(*appUnitsFlag)
	if err != nil {
		return usagef(fs.Usage, "--app-units: %v", err)
	}
	sso, err := singleSignOn.resolve(*publicURL, *hosted)
	if err != nil {
		return err
	}

	if *installerURL != "" {
		// The value is left out: a URL may carry a password.
		logger.Warn("hub: --installer-url (MACHINATOR_HUB_INSTALLER_URL) is ignored: the hub only monitors")
	}

	// Resolved once, here, rather than inside internal/update: a self-update
	// touches files beside this binary, and internal/agent's own Config
	// takes the same path as a parameter for exactly the reason this does --
	// a test points it at a scratch file instead of the test binary itself.
	// A binary that cannot even locate itself still serves; it just cannot
	// update itself or notice a marker from an update that already ran.
	exePath, exeErr := os.Executable()
	if exeErr != nil {
		logger.Warn("hub: locate the running binary; self-update marker handling is disabled", "error", exeErr)
		exePath = ""
	}
	hadMarker := false
	if exePath != "" {
		hadMarker, err = checkHubUpdateMarker(exePath, logger)
		if err != nil {
			return err
		}
	}

	st, err := store.Open(ctx, *dsn)
	if err != nil {
		return err
	}
	// Deferred, and therefore closed after the drain at the end of this
	// function: the store outlives every goroutine that reads through it.
	defer st.Close()

	// The second layer of "Organizations" only holds for a role RLS actually
	// binds: a superuser or one with BYPASSRLS sits outside every policy
	// 002_organizations.sql created, by PostgreSQL's own rules. The override
	// exists for the one legitimate reason to run as one anyway -- a
	// development database whose only role is the fixture's own superuser --
	// and is never the default.
	if envOr("MACHINATOR_HUB_ALLOW_BYPASSRLS", "") != "1" {
		if err := st.CheckRoleSecurity(ctx); err != nil {
			return fmt.Errorf("hub: refusing to start: %w (set MACHINATOR_HUB_ALLOW_BYPASSRLS=1 for development)", err)
		}
	}
	st.Logger = logger
	if err := useHubKeys(ctx, st, secretsKey, *secretsKeyNext, *secretsRotate, logger); err != nil {
		return err
	}
	if err := checkTwoFactorKey(ctx, st, *requireTwoFactor); err != nil {
		return err
	}

	// The one thing the hosted switch changes below the service: a plan's
	// host limit is compared against nothing on a self-hosted hub.
	st.EnforcePlanLimits = *hosted

	var payments *billing.Billing
	if *hosted {
		billingCfg := billing.Config{
			Provider:      *paymentsProvider,
			Key:           *agentaosKey,
			WebhookSecret: *agentaosSecret,
			BaseURL:       *agentaosURL,
		}
		provider, err := billing.NewProvider(billingCfg)
		if err != nil {
			return err
		}
		switch {
		case provider == nil:
			logger.Warn("hub: hosted mode with no payments provider; checkout is unavailable")
		case !billingCfg.CheckoutReady():
			logger.Warn("hub: payments provider has no webhook secret; checkout is unavailable until one is set")
		}
		payments = billing.New(st, provider, billingCfg.CheckoutReady(), *publicURL, logger, nil)
	}

	// The implicit channel is created once, before the notifier ever reads
	// channels and routes: a hub started with MACHINATOR_HUB_WEBHOOK set and
	// no channel of that name yet gets one with a warning-and-up route, so
	// upgrading from the single webhook URL changes nothing an operator
	// notices.
	if err := alert.EnsureDefaultWebhookChannel(ctx, st, *webhook); err != nil {
		return err
	}
	notifier, err := alert.New(st, alert.Config{SMTPURL: *smtpURL, Logger: logger})
	if err != nil {
		return err
	}
	// A nil *alert.Mailer in the interface would be a mailer that panics, so none is passed as a bare nil.
	var mailer hub.Mailer
	if m := notifier.Mailer(); m != nil {
		mailer = m
	}
	releases := release.New(release.Config{Repo: *releasesRepo, Token: *githubToken, Logger: logger})
	svc := hub.New(st, hub.Config{
		OfflineAfter:           *offlineAfter,
		Retention:              *retention,
		Retention5m:            *retention5m,
		Retention1h:            *retention1h,
		DiskThreshold:          *diskThreshold,
		RestartQuiet:           *restartQuiet,
		CertWarn:               *certWarn,
		SecurityUpdatesMax:     *securityUpdatesMax,
		RebootMax:              *rebootMax,
		StreamMax:              *streamMax,
		Logger:                 logger,
		Hosted:                 *hosted,
		Billing:                payments,
		PublicURL:              *publicURL,
		OAuthResource:          oauthResource(*publicURL),
		Mailer:                 mailer,
		InvitationEmailsPerDay: invitationEmailsPerDay,
		RequireTwoFactor:       *requireTwoFactor,
		SingleSignOn:           sso,
		SecretsRotateEvery:     *secretsRotate,
		Version:                version,
		Releases:               releases,
		AppLabels:              appLabels,
		AppUnits:               appUnits,
	}, notifier)
	checker := uptime.New(st, svc, uptime.Config{Logger: logger, UserAgent: "machinator/" + version})
	// SSH hosts are collected from here rather than reported to here. The
	// service does not know the difference: the poller hands it the same
	// report over the same Ingest.
	poller := sshmode.New(st, svc, sshmode.Config{Interval: *sshInterval, Version: version, Logger: logger})

	handler, err := newHubHandler(svc, version, logger, hubRoutes{
		Hosted: *hosted, PublicURL: *publicURL,
		APIAllow: apiAllow, DashboardAllow: dashboardAllow, TrustedProxies: trustedProxies,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout on purpose. The agent's long-poll parks on
		// /api/agent/commands with the response open for up to 30 seconds
		// waiting for a command, and a write deadline would cut every poll off
		// mid-wait.
	}

	srv.RegisterOnShutdown(svc.Stop)

	// The listener is built here rather than by ListenAndServe so the address
	// logged below is the one actually bound: with a port of 0 the kernel picks
	// it, and the log line is then how the caller learns which.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}

	// Recorded only now that startup has actually succeeded -- provider
	// validation, every handler, and the listener all came up -- because the
	// management commands open this database directly rather than asking the
	// hub: without the row, `mach host add` typed without
	// MACHINATOR_HUB_HOSTED in its environment would add a host the hub
	// itself would have refused. Written before that instead, a startup that
	// later failed would leave the row saying a hub that never ran is the one
	// managing this database -- worst of all a failed self-hosted attempt
	// against a database a hosted hub is already using, which would flip it
	// to false and let a host limit be bypassed.
	if err := st.SetHubHosted(ctx, *hosted); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// named so a drain that times out can say which of the four is still
	// running, rather than just that something is.
	type outcome struct {
		name string
		err  error
	}
	const parts = 4 // the service's tickers, the uptime checker, the SSH poller, the server
	// Buffered by the number of goroutines: after the first failure decides the
	// shutdown, the other three still report and exit rather than block forever.
	results := make(chan outcome, parts)
	go func() { results <- outcome{"service", svc.Run(runCtx)} }()
	go func() { results <- outcome{"uptime checker", checker.Run(runCtx)} }()
	go func() { results <- outcome{"SSH poller", poller.Run(runCtx)} }()
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil // Shutdown below is how this one is meant to end
		}
		results <- outcome{"server", err}
	}()

	logger.Info("hub listening", "addr", ln.Addr().String(), "version", version,
		"hosted", *hosted, "billing", svc.BillingConfigured(), "require_two_factor", *requireTwoFactor)

	logSingleSignOn(logger, sso, *publicURL, *requireTwoFactor)

	if hadMarker {
		go watchHubUpdateHealth(runCtx, st, svc, exePath, logger)
	}

	pending := []string{"service", "uptime checker", "SSH poller", "server"}
	remove := func(name string) {
		for i, n := range pending {
			if n == name {
				pending = append(pending[:i], pending[i+1:]...)
				return
			}
		}
	}

	// Whichever comes first stops everything: a signal (ctx), or one of the
	// four failing.
	var first error
	select {
	case <-runCtx.Done():
	case r := <-results:
		first = r.err
		remove(r.name)
	}
	cancel()

	if err := stopServer(context.WithoutCancel(ctx), srv, hubStopGrace); err != nil && first == nil {
		first = err
	}

	// The drain is bounded the same way Shutdown is above it: a goroutine
	// that has not stopped within a few seconds of being cancelled is
	// logged and left to the process exit rather than held open for, which
	// is what an SSH poller gathering from a wedged host could otherwise do
	// to every deploy and every test that starts a hub.
	drainDeadline := time.NewTimer(5 * time.Second)
	defer drainDeadline.Stop()
drain:
	for len(pending) > 0 {
		select {
		case r := <-results:
			if r.err != nil && first == nil {
				first = r.err
			}
			remove(r.name)
		case <-drainDeadline.C:
			break drain
		}
	}
	if len(pending) > 0 {
		logger.Warn("hub: shutdown timed out waiting for these to stop", "still running", pending)
	}

	logger.Info("hub stopped")
	return first
}

// hubStopGrace is how long a request that is doing something may still take once the hub was told to stop.
const hubStopGrace = 10 * time.Second

// stopServer closes the listener and waits up to grace for the open requests, then cuts what is left and says so.
func stopServer(ctx context.Context, srv *http.Server, grace time.Duration) error {
	ctx, done := context.WithTimeout(ctx, grace)
	defer done()
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("requests still open %s after the hub was told to stop: %w", grace, err)
	}
	return nil
}

// parseAppLabels turns "deploy.app,stack.name" into the label keys
// DiscoverApplications checks beyond Docker Compose's own project label. An
// empty string is no custom keys at all, not a mistake in the invocation.
func parseAppLabels(list string) []string {
	list = strings.TrimSpace(list)
	if list == "" {
		return nil
	}
	var keys []string
	for _, field := range strings.Split(list, ",") {
		if key := strings.TrimSpace(field); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// parseAppUnits reads the globs of the services that are applications and refuses one that ends in neither .service nor *,
// since a bare name such as shop-api matches nothing.
func parseAppUnits(list string) ([]string, error) {
	globs, err := collect.ParseUnitGlobs(list)
	if err != nil {
		return nil, err
	}
	for _, g := range globs {
		if !strings.HasSuffix(g, ".service") && !strings.HasSuffix(g, "*") {
			return nil, fmt.Errorf("unit glob %q must end in .service or *", g)
		}
	}
	return globs, nil
}

// hubRefusal is how a hub says it will not start.
func hubRefusal(format string, args ...any) error {
	return fmt.Errorf("hub: refusing to start: "+format, args...)
}

// useHubKeys puts the hub's store in the mode its database is in and moves a hub that was given a key file to
// wrapped mode. A wrapped hub unwraps its data keys with the key file; a hub in direct mode seals under
// MACHINATOR_SECRETS_KEY, or under the key file when that is all it has.
func useHubKeys(ctx context.Context, st *store.Store, args *secretsKeyArgs, nextPath string,
	rotateEvery time.Duration, logger *slog.Logger) error {
	if rotateEvery < 0 {
		return hubRefusal("--secrets-rotate-every must be a positive duration, got %s", rotateEvery)
	}
	env := *args.env
	if env != "" {
		logger.Warn("MACHINATOR_SECRETS_KEY is set in the environment; move the key to a file " +
			"(MACHINATOR_SECRETS_KEY_FILE)")
	}
	var file, next []byte
	var err error
	if *args.file != "" {
		if file, err = readSecretsKeyFile(*args.file, logger); err != nil {
			return hubRefusal("%v", err)
		}
	}
	if nextPath != "" {
		if file == nil {
			return hubRefusal("--secrets-key-next-file needs --secrets-key-file")
		}
		if next, err = readSecretsKeyFile(nextPath, logger); err != nil {
			return hubRefusal("%v", err)
		}
	}
	wrapped, err := st.Wrapped(ctx)
	if err != nil {
		return err
	}
	if rotateEvery > 0 && env != "" {
		return hubRefusal("--secrets-rotate-every is set while MACHINATOR_SECRETS_KEY is still in the environment")
	}

	if !wrapped {
		switch {
		case next != nil:
			return hubRefusal("--secrets-key-next-file needs a hub in wrapped mode")
		case rotateEvery > 0 && file == nil:
			return hubRefusal("--secrets-rotate-every needs a key file (MACHINATOR_SECRETS_KEY_FILE)")
		case file == nil:
			return useDirectKey(ctx, st, env)
		}
		if _, err := st.AdoptKeyFile(ctx, file, env); err != nil {
			return hubRefusal("%v", lockText(err))
		}
	}
	if file == nil {
		return hubRefusal("%v", store.ErrNoKeyFile)
	}
	if next != nil {
		if err := st.RewrapKeys(ctx, file, next); err != nil {
			return hubRefusal("%v", lockText(err))
		}
		err = st.UseKeyFiles(ctx, file, next)
	} else {
		err = st.UseKeyFiles(ctx, file)
	}
	if err != nil {
		return hubRefusal("%v", err)
	}
	return nil
}

// lockText is an error with the rotation lock's own wording where the lock was why, whatever ended the wait.
func lockText(err error) error {
	if errors.Is(err, store.ErrLockHeld) {
		return store.ErrLockHeld
	}
	return err
}

// useDirectKey installs the master key of a hub in direct mode with no key file, and refuses to start a hub that
// holds a sealed value and has no key.
//
// Refusing at the door rather than at the first read: a hub that started without the key would serve every page and
// every endpoint until someone asked for a sealed value, and would then report a database failure for what is a
// missing environment variable. A hub with none and no key is ordinary -- nothing has needed one yet.
func useDirectKey(ctx context.Context, st *store.Store, key string) error {
	if key != "" {
		return st.UseSecretsKey(key)
	}
	counts, err := st.Across().CountSealedAcrossOrganizations(ctx)
	if err != nil {
		return err
	}
	var held []string
	for _, c := range counts {
		if c.Count > 0 {
			held = append(held, fmt.Sprintf("%d %s", c.Count, c.Kind))
		}
	}
	if len(held) > 0 {
		return fmt.Errorf("MACHINATOR_SECRETS_KEY (or MACHINATOR_SECRETS_KEY_FILE) is required: the database holds %s",
			strings.Join(held, ", "))
	}
	return nil
}

// checkTwoFactorKey refuses to start a hub that requires a second factor, or
// whose database holds one, and has no key to seal or open a secret with: with
// the requirement on nobody could enrol, and nobody could sign in either.
func checkTwoFactorKey(ctx context.Context, st *store.Store, require bool) error {
	if st.HasSecretsKey() {
		return nil
	}
	if require {
		return fmt.Errorf("hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY")
	}
	secrets, err := st.CountTOTPSecrets(ctx)
	if err != nil {
		return err
	}
	if secrets > 0 {
		return fmt.Errorf("hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset")
	}
	return nil
}

// publicURLFlag registers --public-url, the one place it is spelled: the hub and `user invite` both read it.
func publicURLFlag(fs *flag.FlagSet) *string {
	return fs.String("public-url", envOr("MACHINATOR_HUB_PUBLIC_URL", ""),
		"the hub's own URL, e.g. https://hub.example.com -- in invitation links and used to build checkout's "+
			"webhook callback (MACHINATOR_HUB_PUBLIC_URL)")
}

// githubTokenFlag registers the token the releases client reads GitHub with.
func githubTokenFlag(fs *flag.FlagSet) *string {
	return fs.String("github-token", envOr("MACHINATOR_GITHUB_TOKEN", ""),
		"GitHub token for the releases API, for a private repository or a higher rate limit (MACHINATOR_GITHUB_TOKEN)")
}

// hubRoutes is what newHubHandler needs beyond the service: the modes and the three address lists.
type hubRoutes struct {
	Hosted         bool
	PublicURL      string
	APIAllow       netaccess.CIDRList
	DashboardAllow netaccess.CIDRList
	TrustedProxies netaccess.CIDRList
}

// newHubHandler is the hub's one mux: the API, MCP, the authorization server where a public URL is set, and the
// dashboard.
func newHubHandler(svc *hub.Service, version string, logger *slog.Logger, c hubRoutes) (http.Handler, error) {
	apiAllow, dashboardAllow, trustedProxies := c.APIAllow, c.DashboardAllow, c.TrustedProxies
	dashboard, err := web.New(svc, version, logger, trustedProxies)
	if err != nil {
		return nil, err
	}
	// Each handler registers the paths a client actually requests, so they are
	// mounted rather than stripped. The dashboard takes "/" and is therefore
	// the fallback; the more specific patterns win where they match.
	apiHandler := api.New(svc, version, logger)
	mux := http.NewServeMux()
	// /api/agent/ is registered ahead of, and more specifically than, /api/:
	// ServeMux gives the longer pattern the request, so an agent's own
	// endpoints reach apiHandler directly and everything else under /api/
	// passes through the allowlist first. Agents connect from wherever their
	// host is, never from an office or an operator's own address, so they are
	// the one door under /api/* the allowlist never gates.
	mux.Handle("/api/agent/", apiHandler)
	// The provider's webhook is outside the allowlist for the same reason an
	// agent's endpoints are: it arrives from wherever the gateway happens to
	// call from, and it authenticates by signing its own body rather than by
	// being on a known network. It is registered only in the hosted mode --
	// api.New puts nothing behind this path otherwise, so a self-hosted hub
	// answers 404 here.
	if c.Hosted {
		mux.Handle("/api/billing/", apiHandler)
	}
	mux.Handle("/api/", netaccess.Middleware(apiAllow, trustedProxies, netaccess.WriteJSONForbidden, apiHandler))
	// /version lives outside the /api/ prefix — a deploy polls it before any
	// token exists on the box being rolled out — but it is the same handler,
	// which routes it internally next to the endpoints that do carry one. It
	// answers with no bearer at all, so it is outside the allowlist too.
	mux.Handle("/version", apiHandler)
	var mcpOptions mcpserver.Options
	if issuer := svc.Issuer(); issuer != "" && svc.OAuthResource() != "" {
		mcpOptions.ResourceMetadataURL = oauth.ResourceMetadataURL(issuer)
		authorizationServer := oauth.Handler(svc, issuer, trustedProxies,
			netaccess.NewRateLimiter(registrationsPerWindow, registrationWindow), logger)
		for _, path := range oauth.Paths {
			mux.Handle(path, netaccess.Middleware(apiAllow, trustedProxies, netaccess.WriteJSONForbidden, authorizationServer))
		}
	} else {
		// Answered here, because the dashboard's catch-all would send a visitor with no session to /login.
		for _, path := range oauth.Paths {
			mux.Handle(path, http.NotFoundHandler())
		}
	}
	mux.Handle(mcpserver.Path, netaccess.Middleware(apiAllow, trustedProxies, netaccess.WriteJSONForbidden,
		mcpserver.HandlerWithOptions(svc, version, logger, mcpOptions)))
	// /status/ is ahead of "/" for the same reason /api/agent/ is ahead of
	// /api/: a status page is public by design (the status-pages spec),
	// so the operator's own IP allowlist for the dashboard must never gate
	// the one dashboard path a visitor with no credentials is meant to reach.
	mux.Handle("/status/", dashboard)
	mux.Handle("/", netaccess.Middleware(dashboardAllow, trustedProxies, netaccess.WritePlainForbidden, dashboard))

	return mux, nil
}

// oauthResource is the protected resource the authorization server names, which is where a public URL is configured.
func oauthResource(publicURL string) string {
	if publicURL == "" {
		return ""
	}
	return strings.TrimRight(publicURL, "/") + mcpserver.Path
}
