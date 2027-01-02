// Package web is the hub's read-only dashboard: server-rendered html/template
// pages behind a session sign-in, HTMX for whatever a page shows live, and
// uPlot for the three charts on a host's page. Every page reads through
// hub.Service — the same door the API and MCP use — and nothing here ever
// calls /api/*; chart data comes from this package's own /ui/* endpoint under
// the same sign-in as the pages.
//
// A live fragment refreshes from /ui/stream, a Server-Sent Events feed of the
// viewer's organization (see handleStream in stream.go); a page's own inline
// script falls back to polling if the stream drops and cannot be reopened.
//
// A page reads on behalf of whoever is signed in, through the organization
// they are currently looking at, so the dashboard sees exactly what a token
// of that organization would and nothing else.
//
// New parses the embedded templates once and returns one http.Handler with
// its own mux; the caller mounts it wherever the hub wants the dashboard to
// live.
package web

import (
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/netaccess"
	"github.com/blagojsk/machinator/internal/hub/oauth"
)

// loginRateLimit and loginRateWindow are the sign-in form's own brute-force
// guard: no more than this many attempts, per email and per client address,
// inside this window.
const (
	loginRateLimit  = 10
	loginRateWindow = 15 * time.Minute
)

// server holds what every handler needs: the service to read through, the
// version the footer shows, a logger for what a page must never show a
// visitor, and the parsed templates.
type server struct {
	svc     *hub.Service
	version string
	log     *slog.Logger
	trusted netaccess.CIDRList // proxies allowed to set X-Forwarded-For; see netaccess

	templates map[string]*template.Template
	limiter   *netaccess.RateLimiter
	// signups is the sign-up form's own window, counted separately from the
	// sign-in one: a visitor who mistyped a password ten times should still
	// be able to create the account they were trying to reach.
	signups *netaccess.RateLimiter
	// oidc is the window of single sign-on's callback, its own so that neither way in can close the other.
	oidc    *netaccess.RateLimiter
	streams *streamLimiter
	// patterns is every pattern registered on either mux, in order.
	patterns []string
}

// New returns the dashboard handler. It parses the embedded templates — an
// error here means a broken template, not a runtime condition — and
// registers "/", "/hosts/{host}", the two tail pages, the two that open a
// terminal, "/events", "/checks", "/status-pages", "/status-pages/{id}",
// "/cloud", "/runbooks", "/runbooks/{id}/run", "/runbook-runs/{id}/approve",
// "/runbook-runs/{id}/reject", "/admin", "/admin/stacks" and its two writes, "/settings/sessions",
// "/settings/security" and its writes, the sign-in paths and the second step's, "/status/{slug}", "/ui/stream", the two "/ui/terminals/{id}/*" writes,
// "/ui/..." and "/static/..." on its own mux; the caller mounts it at "/".
//
// trusted is the same trusted-proxies list the IP allowlist reads: sign-in
// records the visitor's address on their session, and resolving that address
// behind a reverse proxy needs the same X-Forwarded-For translation the
// allowlist does, for the same reason.
//
// There is no shared password any more: a visitor signs in as a user created
// with `mach user add`, and what they see is decided by the organizations
// they are a member of.
func New(svc *hub.Service, version string, logger *slog.Logger, trusted netaccess.CIDRList) (http.Handler, error) {
	_, handler, err := newServer(svc, version, logger, trusted)
	return handler, err
}

// newServer is New with the server it built, whose patterns a test walks.
func newServer(svc *hub.Service, version string, logger *slog.Logger,
	trusted netaccess.CIDRList) (*server, http.Handler, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	staticRoot, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, nil, fmt.Errorf("web: static assets: %w", err)
	}
	hashes, err := hashStatic(staticRoot)
	if err != nil {
		return nil, nil, err
	}
	templates, err := parseTemplates(svc.Hosted(), svc.OAuthResource() != "", svc.SingleSignOnEnabled(), hashes)
	if err != nil {
		return nil, nil, err
	}

	s := &server{
		svc: svc, version: version, log: logger, trusted: trusted,
		templates: templates,
		limiter:   netaccess.NewRateLimiter(loginRateLimit, loginRateWindow),
		signups:   netaccess.NewRateLimiter(loginRateLimit, loginRateWindow),
		oidc:      netaccess.NewRateLimiter(loginRateLimit, loginRateWindow),
		streams:   newStreamLimiter(),
	}

	mux := newRouteMux(&s.patterns)
	mux.Handle("/static/", staticHandler(staticRoot, hashes))

	// A status page is public and unauthenticated by design (the
	// status-pages spec), so it is registered directly on the outer mux
	// rather than on pages below: requireViewer wraps only what is
	// mounted at "/", and net/http routes the more specific
	// "/status/{slug}" pattern to this handler before it ever falls
	// through to that catch-all.
	mux.HandleFunc("GET /status/{slug}", s.handleStatusPage)

	// The sign-in paths are the only ones outside the gate besides the status
	// page above; everything else goes through requireViewer, so a new page
	// is added to the second mux and never has to be taught how to
	// authenticate.
	mux.HandleFunc("GET /login", s.handleLoginForm)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.handleLogout)
	if svc.SingleSignOnEnabled() {
		mux.HandleFunc("GET "+hub.SingleSignOnPath, s.handleSingleSignOnStart)
		mux.HandleFunc("GET "+hub.SingleSignOnCallbackPath, s.handleSingleSignOnCallback)
	} else {
		// Answered explicitly for the reason /signup is, below.
		for _, path := range []string{hub.SingleSignOnPath, hub.SingleSignOnCallbackPath} {
			mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { notFound(w, "page") })
		}
	}
	mux.HandleFunc("GET "+hub.InvitationPath+"{token}", s.handleInviteForm)
	mux.HandleFunc("POST "+hub.InvitationPath+"{token}", s.handleInvite)
	mux.HandleFunc("GET /login/two-factor", s.handleTwoFactorForm)
	mux.HandleFunc("POST /login/two-factor", s.handleTwoFactor)
	mux.HandleFunc("GET /login/two-factor/enrol", s.handleEnrolPage)
	mux.HandleFunc("POST /login/two-factor/enrol", s.handleEnrolStart)
	mux.HandleFunc("POST /login/two-factor/enrol/confirm", s.handleEnrolConfirm)

	// Sign-up is outside the gate for the obvious reason -- a visitor with
	// no account has no session -- and exists at all only on a hosted hub.
	// A self-hosted one never registers the pattern, so /signup there is the
	// dashboard's own 404 and not a page that refuses politely.
	if svc.Hosted() {
		mux.HandleFunc("GET /signup", s.handleSignupForm)
		mux.HandleFunc("POST /signup", s.handleSignup)
	} else {
		// Answered explicitly, because the catch-all below would send a
		// visitor with no session to /login -- which reads as a sign-up page
		// behind a gate rather than as one that does not exist here.
		mux.HandleFunc("/signup", func(w http.ResponseWriter, _ *http.Request) { notFound(w, "page") })
	}

	// A hub with no public URL serves no authorization server, and says so as it does for /signup.
	if svc.OAuthResource() != "" {
		mux.HandleFunc("GET "+oauth.AuthorizePath, s.handleAuthorize)
	} else {
		mux.HandleFunc(oauth.AuthorizePath, func(w http.ResponseWriter, _ *http.Request) { notFound(w, "page") })
	}

	pages := newRouteMux(&s.patterns)
	pages.HandleFunc("GET /{$}", s.handleFleet)
	pages.HandleFunc("GET /projects", s.handleProjects)
	pages.HandleFunc("GET /hosts/{host}", s.handleHost)
	pages.HandleFunc("GET /hosts/{host}/units/{unit}/tail", s.handleTailUnit)
	pages.HandleFunc("GET /hosts/{host}/containers/{container}/tail", s.handleTailContainer)
	pages.HandleFunc("POST /hosts/{host}/terminal", s.requireOperator(s.handleOpenHostTerminal))
	pages.HandleFunc("POST /hosts/{host}/engines", s.requireOperator(s.handleSetEngine))
	pages.HandleFunc("POST /hosts/{host}/engines/{engine}/remove", s.requireOperator(s.handleRemoveEngine))
	pages.HandleFunc("POST /hosts/{host}/containers/{container}/terminal",
		s.requireOperator(s.handleOpenContainerTerminal))
	pages.HandleFunc("GET /events", s.handleEvents)
	pages.HandleFunc("GET /alerts", s.handleAlerts)
	pages.HandleFunc("POST /alerts/{id}/close", s.requireOperator(s.handleCloseAlert))
	pages.HandleFunc("GET /checks", s.handleChecks)
	pages.HandleFunc("GET /status-pages", s.handleStatusPagesList)
	pages.HandleFunc("POST /status-pages", s.requireOperator(s.handleCreateStatusPage))
	pages.HandleFunc("GET /status-pages/{id}", s.handleStatusPageEditor)
	pages.HandleFunc("POST /status-pages/{id}", s.requireOperator(s.handleUpdateStatusPage))
	pages.HandleFunc("POST /status-pages/{id}/delete", s.requireOperator(s.handleDeleteStatusPageForm))
	pages.HandleFunc("GET /cloud", s.handleCloud)
	pages.HandleFunc("POST /cloud", s.requireOperator(s.handleCreateCloudServer))
	pages.HandleFunc("POST /cloud/{id}/delete", s.requireOperator(s.handleDeleteCloudServer))
	pages.HandleFunc("POST /cloud/{id}/reboot", s.requireOperator(s.handleRebootCloudServer))
	pages.HandleFunc("GET /runbooks", s.handleRunbooks)
	pages.HandleFunc("POST /runbooks/{id}/run", s.requireOperator(s.handleRunRunbook))
	pages.HandleFunc("POST /runbook-runs/{id}/approve", s.requireOperator(s.handleApproveRun))
	pages.HandleFunc("POST /runbook-runs/{id}/reject", s.requireOperator(s.handleRejectRun))
	pages.HandleFunc("GET /deployments/{id}", s.handleDeployment)
	pages.HandleFunc("POST /applications/{id}/deploy", s.requireOperator(s.handleDeployApplication))
	pages.HandleFunc("POST /applications/{id}/rollback", s.requireOperator(s.handleRollbackApplication))
	pages.HandleFunc("POST /applications/{id}/domains", s.requireOperator(s.handleSetDomain))
	pages.HandleFunc("POST /applications/{id}/domains/{domain}/delete", s.requireOperator(s.handleRemoveDomain))
	pages.HandleFunc("POST /databases/{id}/backup", s.requireOperator(s.handleBackupDatabase))
	pages.HandleFunc("POST /backups/{id}/verify", s.requireOperator(s.handleVerifyBackup))
	pages.HandleFunc("POST /backups/{id}/restore", s.requireOperator(s.handleRestoreBackup))
	pages.HandleFunc("POST /applications/{id}/previews", s.handleCreatePreview)
	pages.HandleFunc("POST /applications/{id}/previews/settings", s.handlePreviewSettings)
	pages.HandleFunc("POST /previews/{id}/remove", s.handleRemovePreview)
	pages.HandleFunc("POST /applications/{id}/settings", s.requireOperator(s.handleApplicationSettings))
	pages.HandleFunc("POST /applications/{id}/tasks/{task}/run", s.requireOperator(s.handleRunApplicationTask))
	pages.HandleFunc("GET /admin", s.handleAdmin)
	pages.HandleFunc("GET /admin/stacks", s.handleStacks)
	pages.HandleFunc("POST /admin/stacks/databases/{id}/reapply", s.handleReapplyDatabase)
	pages.HandleFunc("POST /admin/stacks/tunnels/{host}/reapply", s.handleReapplyTunnel)
	pages.HandleFunc("GET /settings/members", s.requireManager(s.handleMembers))
	pages.HandleFunc("POST /settings/members/{user}/projects", s.requireManager(s.handleGrant))
	pages.HandleFunc("POST /settings/members/{user}/projects/{project}/revoke", s.requireManager(s.handleRevoke))
	pages.HandleFunc("POST /settings/members/invitations", s.requireManager(s.handleCreateInvitation))
	pages.HandleFunc("POST /settings/members/invitations/{id}/revoke", s.requireManager(s.handleRevokeInvitation))
	pages.HandleFunc("GET /settings/sessions", s.handleSessions)
	pages.HandleFunc("POST /settings/sessions/sign-out-everywhere", s.handleSignOutEverywhere)
	pages.HandleFunc("GET /settings/security", s.handleSecurity)
	pages.HandleFunc("POST /settings/security/two-factor/enrol", s.handleSecurityEnrol)
	pages.HandleFunc("POST /settings/security/two-factor/confirm", s.handleSecurityConfirm)
	pages.HandleFunc("POST /settings/security/two-factor/disable", s.handleSecurityDisable)
	pages.HandleFunc("POST /settings/security/two-factor/replace", s.handleSecurityReplace)
	pages.HandleFunc("POST /settings/security/recovery-codes", s.handleSecurityRecoveryCodes)
	pages.HandleFunc("POST /settings/security/members/{user}/reset-two-factor", s.handleResetMember)
	pages.HandleFunc("POST /organization", s.handleSwitchOrganization)
	if svc.OAuthResource() != "" {
		pages.HandleFunc("POST "+oauth.AuthorizePath, s.handleAuthorizeDecision)
		pages.HandleFunc("GET /settings/tokens", s.handleTokens)
		pages.HandleFunc("POST /settings/tokens/{id}/revoke", s.handleRevokeToken)
	}
	pages.HandleFunc("GET /ui/hosts/{host}/metrics.json", s.handleMetricsJSON)
	pages.HandleFunc("GET /ui/hosts/{host}/engines/{engine}/metrics.json", s.handleEngineMetricsJSON)
	pages.HandleFunc("GET /ui/stream", s.handleStream)
	pages.HandleFunc("POST /ui/terminals/{id}/input", s.requireOperator(s.handleTerminalInput))
	pages.HandleFunc("POST /ui/terminals/{id}/close", s.requireOperator(s.handleCloseTerminal))
	if svc.Hosted() {
		pages.HandleFunc("GET /settings/billing", s.handleBilling)
		pages.HandleFunc("POST /settings/billing/checkout", s.handleCheckout)
		pages.HandleFunc("POST /settings/billing/cancel", s.handleCancelSubscription)
	}
	mux.Handle("/", s.requireViewer(pages))

	return s, mux, nil
}
