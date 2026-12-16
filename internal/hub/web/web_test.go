package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// wantStatusPageDays mirrors hub.statusPageDays, which is unexported: the
// bar a status page shows always covers this many trailing days.
const wantStatusPageDays = 90

// account is one of the fixture's users together with the password
// CreateUser returned: that is the only moment the password exists, so the
// fixture is where it has to be kept.
type account struct {
	user     model.User
	password string
}

// fixture is a dashboard handler over a real store holding two
// organizations. The first has a host that has reported twice -- samples, one
// failed unit, one running and one exited container, the events from the
// state change between the two reports, and a check with a result. The second
// has a host of its own and nothing else, which is everything a test of the
// tenant boundary needs it to have.
type fixture struct {
	handler http.Handler
	st      *store.Store
	svc     *hub.Service

	orgID    string
	org      *store.OrgStore
	hostName string

	otherOrgID    string
	otherOrg      *store.OrgStore
	otherHostName string

	owner    account // owner of the first organization only
	operator account // operator of the first organization only
	member   account // viewer of both
	admin    account // the platform operator, a member of neither

	statusPageSlug string // enabled, in the first organization
	disabledSlug   string // disabled, in the first organization
	ruleName       string // an alert rule scoped to hostName, in the first organization

	editPageID     int64 // a status page the editor tests create, edit and delete against
	editCheckID    int64 // on editPageID already, first in its order
	editCheck2ID   int64 // on editPageID already, second in its order
	addableCheckID int64 // in the organization but on no status page yet
}

func newFixture(t *testing.T, tune ...func(*hub.Config)) *fixture {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	cfg := hub.Config{}
	for _, fn := range tune {
		fn(&cfg)
	}
	svc := hub.New(st, cfg, nil)
	ctx := context.Background()

	const hostName = "web-1"
	host, _, err := org.AddHost(ctx, hostName)
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	info := model.HostInfo{
		Hostname: "web-1.example.com", OS: "Ubuntu 24.04.1 LTS", Kernel: "6.8.0-45-generic",
		Arch: "arm64", CPUs: 4, MemTotal: 16 << 30, AgentVersion: "v0.1.0",
		BootTime: time.Now().Add(-48 * time.Hour),
	}

	// The first report is a healthy snapshot: nginx active, both containers
	// running. Ingest diffs against what came before, so a unit or container
	// has to be seen healthy once before failing it counts as a change and
	// not a host joining the fleet mid-incident.
	if _, err := svc.Ingest(ctx, host, model.Report{
		Host: info,
		Sample: model.Sample{
			CPUPercent: 12.5, MemUsed: 4 << 30, MemTotal: 16 << 30,
			DiskUsed: 10 << 30, DiskTotal: 100 << 30, Load1: 0.42,
		},
		Systemd: true,
		Units: []model.Unit{
			{Name: "nginx.service", Description: "the web server", LoadState: "loaded", ActiveState: "active", SubState: "running"},
		},
		Docker: true,
		Containers: []model.Container{
			{ID: "aaa", Name: "web", Image: "nginx:1.27", State: "running", Status: "Up 3 hours"},
			{ID: "bbb", Name: "worker", Image: "worker:1.0", State: "running", Status: "Up 3 hours"},
		},
	}); err != nil {
		t.Fatalf("Ingest (first report): %v", err)
	}

	// The second report is where api.service fails and worker exits -- the
	// event, the failed unit and the exited container every page test looks
	// for -- and carries a second mount and a container resource sample, so
	// the host page's mounts and containers tables have something to show.
	if _, err := svc.Ingest(ctx, host, model.Report{
		Host: info,
		Sample: model.Sample{
			CPUPercent: 40, MemUsed: 6 << 30, MemTotal: 16 << 30,
			DiskUsed: 12 << 30, DiskTotal: 100 << 30, Load1: 0.8,
			Mounts: []model.Mount{
				{Path: "/", FSType: "ext4", Total: 100 << 30, Used: 12 << 30},
				{Path: "/data", FSType: "xfs", Total: 100 << 30, Used: 95 << 30},
			},
		},
		Systemd: true,
		Units: []model.Unit{
			{Name: "nginx.service", Description: "the web server", LoadState: "loaded", ActiveState: "active", SubState: "running"},
			{Name: "api.service", Description: "the api server", LoadState: "loaded", ActiveState: "failed", SubState: "failed"},
		},
		Docker: true,
		Containers: []model.Container{
			{ID: "aaa", Name: "web", Image: "nginx:1.27", State: "running", Status: "Up 3 hours",
				Labels: map[string]string{"com.docker.compose.project": "storefront"}},
			{ID: "bbb", Name: "worker", Image: "worker:1.0", State: "exited", Status: "Exited (1) 5 seconds ago"},
		},
		ContainerSamples: []model.ContainerSample{
			{ContainerID: "aaa", Name: "web", CPUPercent: 3.5, MemUsed: 128 << 20, MemLimit: 512 << 20, Restarts: 1},
		},
		Processes: []model.Process{
			{PID: 100, PPID: 1, User: "www-data", Command: "nginx: master process", CPUPercent: 2.5, RSS: 8 << 20},
		},
		Listeners: []model.Listener{
			{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 100, Command: "nginx: master process"},
		},
	}); err != nil {
		t.Fatalf("Ingest (second report): %v", err)
	}

	check, err := org.AddCheck(ctx, model.Check{
		Name: "homepage", URL: "https://example.com", IntervalSeconds: 30, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if err := org.AddCheckResult(ctx, model.CheckResult{
		CheckID: check.ID, OK: true, Status: 200, LatencyMS: 42,
	}); err != nil {
		t.Fatalf("AddCheckResult: %v", err)
	}

	const statusPageSlug = "acme"
	if _, err := org.AddStatusPage(ctx, model.StatusPage{
		Slug: statusPageSlug, Title: "Acme Status", Description: "how our services are doing",
		Enabled: true, Checks: []int64{check.ID},
	}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}
	const disabledSlug = "retired"
	if _, err := org.AddStatusPage(ctx, model.StatusPage{
		Slug: disabledSlug, Title: "Retired", Enabled: false,
	}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	const ruleName = "high-cpu"
	if _, err := org.AddAlertRule(ctx, model.AlertRule{
		Name: ruleName, HostID: host.ID, Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 300, Severity: model.Warning, Enabled: true,
	}); err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}

	// A second and third check, and a page of its own the editor tests work
	// against, kept apart from statusPageSlug above so the editor's writes
	// never change what TestStatusPageContent counts.
	check2, err := org.AddCheck(ctx, model.Check{
		Name: "database", URL: "https://example.com/db", IntervalSeconds: 30, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck (database): %v", err)
	}
	check3, err := org.AddCheck(ctx, model.Check{
		Name: "cache", URL: "https://example.com/cache", IntervalSeconds: 30, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck (cache): %v", err)
	}
	editPage, err := org.AddStatusPage(ctx, model.StatusPage{
		Slug: "editme", Title: "Editable", Description: "for editor tests",
		Enabled: true, Checks: []int64{check.ID, check2.ID},
	})
	if err != nil {
		t.Fatalf("AddStatusPage (editme): %v", err)
	}

	// "other" sorts after "fixture", which is the order MembershipsForUser
	// returns them in and therefore which of the two a member of both is
	// looking at before they switch.
	otherOrganization, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherOrg := st.Org(otherOrganization.ID)
	const otherHostName = "web-2"
	if _, _, err := otherOrg.AddHost(ctx, otherHostName); err != nil {
		t.Fatalf("AddHost (other organization): %v", err)
	}

	handler, err := New(svc, "v0.1.0-test", nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	f := &fixture{
		handler:  handler,
		st:       st,
		svc:      svc,
		orgID:    orgID,
		org:      org,
		hostName: hostName,

		otherOrgID:    otherOrganization.ID,
		otherOrg:      otherOrg,
		otherHostName: otherHostName,

		statusPageSlug: statusPageSlug,
		disabledSlug:   disabledSlug,
		ruleName:       ruleName,

		editPageID:     editPage.ID,
		editCheckID:    check.ID,
		editCheck2ID:   check2.ID,
		addableCheckID: check3.ID,
	}
	f.owner = f.newAccount(t, "owner@example.com", false, map[string]model.Role{orgID: model.RoleOwner})
	f.operator = f.newAccount(t, "operator@example.com", false, map[string]model.Role{orgID: model.RoleOperator})
	f.member = f.newAccount(t, "member@example.com", false, map[string]model.Role{
		orgID: model.RoleViewer, otherOrganization.ID: model.RoleViewer,
	})
	f.admin = f.newAccount(t, "admin@example.com", true, nil)
	return f
}

// newAccount creates a user and the memberships they hold.
func (f *fixture) newAccount(t *testing.T, email string, admin bool, roles map[string]model.Role) account {
	t.Helper()
	ctx := context.Background()
	user, password, err := f.st.CreateUser(ctx, store.NewUser{Email: email, Name: email, IsAdmin: admin})
	if err != nil {
		t.Fatalf("CreateUser(%q): %v", email, err)
	}
	for orgID, role := range roles {
		if _, err := f.st.AddMembership(ctx, orgID, user.ID, role); err != nil {
			t.Fatalf("AddMembership(%q): %v", email, err)
		}
	}
	return account{user: user, password: password}
}

// get issues a GET carrying whatever cookies it is given, and none when it is
// given none.
func (f *fixture) get(t *testing.T, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

// post issues a form POST, which is how the dashboard's three writes -- sign
// in, sign out and the organization switcher -- are made.
func (f *fixture) post(t *testing.T, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

// signIn posts the sign-in form and returns the session cookie it set.
func (f *fixture) signIn(t *testing.T, a account) *http.Cookie {
	t.Helper()
	rec := f.post(t, "/login", url.Values{"email": {a.user.Email}, "password": {a.password}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login as %s = %d, want %d; body: %s", a.user.Email, rec.Code, http.StatusSeeOther, rec.Body)
	}
	c := cookieNamed(rec, sessionCookie)
	if c == nil || c.Value == "" {
		t.Fatalf("POST /login as %s set no %s cookie", a.user.Email, sessionCookie)
	}
	return c
}

// cookieNamed returns the cookie a response set under this name, or nil.
func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// preference is a cookie a browser presents rather than one the dashboard
// set, which is what a test of a tampered-with organization cookie needs.
func preference(name, value string) *http.Cookie {
	return &http.Cookie{Name: name, Value: value}
}

func TestSignIn(t *testing.T) {
	f := newFixture(t)

	t.Run("form", func(t *testing.T) {
		rec := f.get(t, "/login")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /login = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `name="password"`) {
			t.Errorf("GET /login does not render a password field: %s", rec.Body)
		}
	})

	t.Run("wrong password", func(t *testing.T) {
		rec := f.post(t, "/login", url.Values{
			"email": {f.owner.user.Email}, "password": {"not-the-password"},
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST /login with a wrong password = %d, want %d; body: %s",
				rec.Code, http.StatusUnauthorized, rec.Body)
		}
		if c := cookieNamed(rec, sessionCookie); c != nil && c.Value != "" {
			t.Errorf("a refused sign-in set a session cookie: %q", c.Value)
		}
	})

	t.Run("unknown email", func(t *testing.T) {
		rec := f.post(t, "/login", url.Values{
			"email": {"nobody@example.com"}, "password": {f.owner.password},
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST /login with an unknown email = %d, want %d; body: %s",
				rec.Code, http.StatusUnauthorized, rec.Body)
		}
	})

	t.Run("session works", func(t *testing.T) {
		session := f.signIn(t, f.owner)
		if !session.HttpOnly {
			t.Error("the session cookie is not HttpOnly")
		}
		if session.SameSite != http.SameSiteLaxMode {
			t.Errorf("the session cookie's SameSite = %v, want Lax", session.SameSite)
		}
		rec := f.get(t, "/", session)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / with a session = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), f.owner.user.Email) {
			t.Errorf("the page does not name who is signed in: %s", rec.Body)
		}
	})

	t.Run("already signed in", func(t *testing.T) {
		rec := f.get(t, "/login", f.signIn(t, f.owner))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("GET /login with a session = %d, want %d; body: %s",
				rec.Code, http.StatusSeeOther, rec.Body)
		}
	})

	t.Run("sign out", func(t *testing.T) {
		session := f.signIn(t, f.owner)
		out := f.post(t, "/logout", url.Values{}, session)
		if out.Code != http.StatusSeeOther {
			t.Fatalf("POST /logout = %d, want %d; body: %s", out.Code, http.StatusSeeOther, out.Body)
		}
		if c := cookieNamed(out, sessionCookie); c == nil || c.MaxAge >= 0 {
			t.Errorf("POST /logout did not expire the session cookie: %+v", c)
		}
		// The row goes, not only the cookie: presenting the same secret again
		// has to fail.
		after := f.get(t, "/", session)
		if after.Code != http.StatusSeeOther {
			t.Fatalf("GET / with a signed-out session = %d, want %d; body: %s",
				after.Code, http.StatusSeeOther, after.Body)
		}
	})
}

// TestLoginRateLimit is the sign-in form's own brute-force guard: the
// loginRateLimit'th attempt against one email still answers on its merits,
// and the one after that is refused before the password is even checked --
// with the right password included, since the point is that trying stops
// mattering once the limit is spent.
func TestLoginRateLimit(t *testing.T) {
	f := newFixture(t)

	for i := 0; i < loginRateLimit; i++ {
		rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {"wrong"}})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want %d; body: %s", i, rec.Code, http.StatusUnauthorized, rec.Body)
		}
	}
	rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt past the limit = %d, want %d; body: %s", rec.Code, http.StatusTooManyRequests, rec.Body)
	}
	if c := cookieNamed(rec, sessionCookie); c != nil && c.Value != "" {
		t.Error("a rate-limited attempt with the right password still signed in")
	}
}

// TestSessionsPage covers what "/settings/sessions" shows -- the address and
// user agent CreateSession recorded -- and its one write, "sign out
// everywhere", which ends the very session making the request.
func TestSessionsPage(t *testing.T) {
	f := newFixture(t)

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{
		"email": {f.owner.user.Email}, "password": {f.owner.password},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "test-browser/1.0")
	req.RemoteAddr = "203.0.113.42:12345"
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
	}
	session := cookieNamed(rec, sessionCookie)
	if session == nil || session.Value == "" {
		t.Fatal("POST /login set no session cookie")
	}

	page := f.get(t, "/settings/sessions", session)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /settings/sessions = %d, want %d; body: %s", page.Code, http.StatusOK, page.Body)
	}
	if !strings.Contains(page.Body.String(), "203.0.113.42") {
		t.Errorf("sessions page does not show the address it was opened from: %s", page.Body)
	}
	if !strings.Contains(page.Body.String(), "test-browser/1.0") {
		t.Errorf("sessions page does not show the user agent it was opened with: %s", page.Body)
	}

	t.Run("sign out everywhere ends the session making the request", func(t *testing.T) {
		out := f.post(t, "/settings/sessions/sign-out-everywhere", url.Values{}, session)
		if out.Code != http.StatusSeeOther {
			t.Fatalf("sign-out-everywhere = %d, want %d; body: %s", out.Code, http.StatusSeeOther, out.Body)
		}
		if loc := out.Header().Get("Location"); loc != "/login" {
			t.Errorf("Location = %q, want /login", loc)
		}
		after := f.get(t, "/", session)
		if after.Code != http.StatusSeeOther {
			t.Fatalf("GET / with the session sign-out-everywhere just ended = %d, want %d", after.Code, http.StatusSeeOther)
		}
	})
}

// TestRequireViewer is the gate every path but the sign-in ones sits behind:
// a page redirects, and /ui/ answers 401 because a script fetches it and a
// redirect there would arrive as a successful response full of HTML.
func TestRequireViewer(t *testing.T) {
	f := newFixture(t)
	stale := preference(sessionCookie, "0123456789abcdef0123456789abcdef")

	tests := []struct {
		name       string
		path       string
		cookies    []*http.Cookie
		wantStatus int
	}{
		{"fleet, no session", "/", nil, http.StatusSeeOther},
		{"fleet, unknown session", "/", []*http.Cookie{stale}, http.StatusSeeOther},
		{"host, no session", "/hosts/web-1", nil, http.StatusSeeOther},
		{"events, no session", "/events", nil, http.StatusSeeOther},
		{"checks, no session", "/checks", nil, http.StatusSeeOther},
		{"admin, no session", "/admin", nil, http.StatusSeeOther},
		{"json, no session", "/ui/hosts/web-1/metrics.json", nil, http.StatusUnauthorized},
		{"json, unknown session", "/ui/hosts/web-1/metrics.json", []*http.Cookie{stale}, http.StatusUnauthorized},
		{"stream, no session", "/ui/stream", nil, http.StatusUnauthorized},
		{"stream, unknown session", "/ui/stream", []*http.Cookie{stale}, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.get(t, tt.path, tt.cookies...)
			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s = %d, want %d; body: %s", tt.path, rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantStatus == http.StatusSeeOther {
				if got := rec.Header().Get("Location"); got != "/login" {
					t.Errorf("Location = %q, want %q", got, "/login")
				}
			}
		})
	}
}

func TestStaticServedWithoutSignIn(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/static/htmx.min.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /static/htmx.min.js without a session = %d, want %d; body: %s",
			rec.Code, http.StatusOK, rec.Body)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache for a request with no version", cc)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(strings.ToLower(ct), "javascript") {
		t.Errorf("Content-Type = %q, want a JavaScript type", ct)
	}
}

func TestFleetPage(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/", f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, f.hostName) {
		t.Errorf("fleet page does not mention host %q", f.hostName)
	}
	if !strings.Contains(body, "1 / 1") {
		t.Errorf("fleet page does not show the online count as \"1 / 1\": %s", body)
	}
	if !strings.Contains(body, `<span class="tile-value">1</span><span class="tile-label">failed units</span>`) {
		t.Errorf("fleet page does not show one failed unit in its tiles")
	}
}

func TestHostPage(t *testing.T) {
	f := newFixture(t)

	principal := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed"}, Reach: model.ReachAll()}
	host, err := f.svc.ResolveHost(context.Background(), principal, f.hostName)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if _, err := f.svc.AddCleanupSchedule(context.Background(), principal, host, model.CleanupSchedule{
		Kinds: []model.PruneKind{model.PruneImages, model.PruneVolumes}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
	}); err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	rec := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hosts/%s = %d, want %d; body: %s", f.hostName, rec.Code, http.StatusOK, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "api.service") {
		t.Errorf("host page does not mention the failed unit api.service")
	}
	if !strings.Contains(body, "worker") {
		t.Errorf("host page does not mention the exited container worker")
	}
	if !strings.Contains(body, "storefront") {
		t.Errorf("host page does not mention the discovered application storefront")
	}
	if !strings.Contains(body, "uPlot.iife.min.js") {
		t.Errorf("host page does not load uPlot")
	}
	if !strings.Contains(body, "/data") {
		t.Errorf("host page does not mention the /data mount")
	}
	// /data is at 95%, over the default 90% disk threshold: its row must
	// carry the "warn" badge the way a failed unit carries "bad".
	if !strings.Contains(body, `badge warn">95.0%`) {
		t.Errorf("host page does not badge /data as over threshold: %s", body)
	}
	if !strings.Contains(body, "3.5%") {
		t.Errorf("host page does not show web's CPU sample of 3.5%%")
	}
	if !strings.Contains(body, "nginx: master process") {
		t.Errorf("host page does not mention the reported process's command")
	}
	if !strings.Contains(body, "443") {
		t.Errorf("host page does not mention the listener's port")
	}
	if !strings.Contains(body, "images, volumes") {
		t.Errorf("host page does not list the cleanup schedule's kinds: %s", body)
	}
	if !strings.Contains(body, "85%") {
		t.Errorf("host page does not show the cleanup schedule's disk threshold: %s", body)
	}
}

func TestHostPageUnknownHost(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/hosts/nope", f.signIn(t, f.owner))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /hosts/nope = %d, want %d; body: %s", rec.Code, http.StatusNotFound, rec.Body)
	}
}

func TestEventsPage(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/events", f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /events = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, model.EventUnitFailed) && !strings.Contains(body, model.EventContainerExited) {
		t.Errorf("events page does not mention either expected event kind: %s", body)
	}
}

func TestChecksPage(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/checks", f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /checks = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "homepage") {
		t.Errorf("checks page does not mention the check name")
	}
}

func TestMetricsJSON(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)

	rec := f.get(t, "/ui/hosts/"+f.hostName+"/metrics.json?since=1h&step=60", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics.json = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
	}
	var out metricsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode metrics.json: %v; body: %s", err, rec.Body)
	}
	if len(out.T) != len(out.CPU) || len(out.T) != len(out.Mem) || len(out.T) != len(out.Disk) {
		t.Errorf("metrics.json arrays have unequal length: t=%d cpu=%d mem=%d disk=%d",
			len(out.T), len(out.CPU), len(out.Mem), len(out.Disk))
	}

	bad := f.get(t, "/ui/hosts/"+f.hostName+"/metrics.json?since=garbage", session)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("metrics.json with since=garbage = %d, want %d; body: %s",
			bad.Code, http.StatusBadRequest, bad.Body)
	}
}

// TestLiveRegions checks that every page's live region refreshes on the
// SSE-driven machinator:update event, in place of the old fixed poll. It
// deliberately does not carry a "load" trigger: htmx 2.0.10 re-fires "load"
// on every outerHTML self-swap, which turns this exact div-fetches-itself
// shape into an endless request loop -- confirmed against the vendored
// htmx.min.js before choosing to leave "load" off. The page's own render
// already carries fresh content, so nothing is lost.
func TestLiveRegions(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	pages := []string{"/", "/hosts/" + f.hostName, "/events", "/checks"}
	for _, p := range pages {
		t.Run(p, func(t *testing.T) {
			rec := f.get(t, p, session)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want %d; body: %s", p, rec.Code, http.StatusOK, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), `hx-trigger="machinator:update from:body"`) {
				t.Errorf("GET %s: missing the machinator:update from:body live region", p)
			}
			if strings.Contains(rec.Body.String(), `hx-trigger="load, machinator:update`) {
				t.Errorf("GET %s: carries a load trigger on a self-swapping div, which loops", p)
			}
		})
	}
}

// TestLiveRegionsLoadEventSourceScript checks that a signed-in page carries
// the inline script that opens /ui/stream, and that the public status page
// -- which has no session to open one with -- does not.
func TestLiveRegionsLoadEventSourceScript(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/", f.signIn(t, f.owner))
	if !strings.Contains(rec.Body.String(), `new EventSource("/ui/stream")`) {
		t.Errorf("a signed-in page does not open /ui/stream:\n%s", rec.Body)
	}

	status := f.get(t, "/status/"+f.statusPageSlug)
	if strings.Contains(status.Body.String(), "EventSource") {
		t.Errorf("the public status page opens an EventSource, which it has no session for:\n%s", status.Body)
	}
}

// TestChecksPageLinksStatusPages covers the one thing the status-pages spec
// promises the checks page in place of an editor: a link to every status
// page.
func TestChecksPageLinksStatusPages(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/checks", f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /checks = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `href="/status/`+f.statusPageSlug+`"`) {
		t.Errorf("checks page does not link the status page %q:\n%s", f.statusPageSlug, body)
	}
	if !strings.Contains(body, f.disabledSlug) {
		t.Errorf("checks page does not list the disabled status page %q", f.disabledSlug)
	}
}

// TestChecksPageListsAlertRules covers the read-only Rules table: the checks
// page shows the fixture's rule, the host it is scoped to, and its
// condition -- there is no editor here either, so this is as far as the
// dashboard goes; creating one stays with the API, MCP and the CLI.
func TestChecksPageListsAlertRules(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/checks", f.signIn(t, f.owner))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /checks = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, f.ruleName) {
		t.Errorf("checks page does not list the alert rule %q:\n%s", f.ruleName, body)
	}
	if !strings.Contains(body, f.hostName) {
		t.Errorf("checks page does not name the rule's host %q", f.hostName)
	}
	if !strings.Contains(body, "cpu_percent gt 90") {
		t.Errorf("checks page does not show the rule's condition:\n%s", body)
	}
}

// TestStatusPageIsPublic covers the one rule that matters most about
// /status/{slug}: it answers with no credentials at all, unlike every other
// page in this package, which redirects to /login without a session.
func TestStatusPageIsPublic(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/status/"+f.statusPageSlug)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status/%s with no credentials = %d, want 200; body: %s",
			f.statusPageSlug, rec.Code, rec.Body)
	}
}

// TestStatusPageContent checks the pieces the status-pages spec promises
// are on the page: the title, the overall line, the check's name, current
// state, uptime and latency, and the 90-day bar.
func TestStatusPageContent(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/status/"+f.statusPageSlug)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status/%s = %d, want 200; body: %s", f.statusPageSlug, rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Acme Status", "how our services are doing", "All systems operational",
		"homepage", "up", "42 ms", "100.0%",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("status page does not contain %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, `class="day `); n != wantStatusPageDays {
		t.Errorf("status page has %d day cells, want %d", n, wantStatusPageDays)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=30" {
		t.Errorf("Cache-Control = %q, want %q", cc, "public, max-age=30")
	}
	if !strings.Contains(body, `hx-trigger="every 60s"`) {
		t.Errorf("status page is missing its hx-trigger=\"every 60s\" live region")
	}
	// A public page shares the stylesheet but not the internal nav: its
	// links lead to pages a visitor holds no session for.
	if !strings.Contains(body, `href="/static/app.css?v=`+wantHash(t, "app.css")+`"`) {
		t.Error("status page does not link app.css")
	}
	if strings.Contains(body, `class="nav"`) {
		t.Error("status page shows the internal nav")
	}
}

func TestStatusPageJSON(t *testing.T) {
	f := newFixture(t)
	rec := f.get(t, "/status/"+f.statusPageSlug+".json")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status/%s.json = %d, want 200; body: %s", f.statusPageSlug, rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=30" {
		t.Errorf("Cache-Control = %q, want %q", cc, "public, max-age=30")
	}
	var out statusPageJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode status page json: %v; body: %s", err, rec.Body)
	}
	if out.Title != "Acme Status" || !out.Operational {
		t.Errorf("status page json = %+v, want Acme Status and operational", out)
	}
	if len(out.Checks) != 1 || out.Checks[0].Name != "homepage" || !out.Checks[0].Up || out.Checks[0].LatencyMS != 42 {
		t.Fatalf("checks = %+v, want one up check named homepage at 42ms", out.Checks)
	}
	if len(out.Checks[0].Days) != wantStatusPageDays {
		t.Errorf("days = %d, want %d", len(out.Checks[0].Days), wantStatusPageDays)
	}
}

// TestStatusPageNotFound covers the rule that a visitor cannot tell an
// unknown slug from a disabled one: both are a plain 404, on the page and on
// its JSON sibling alike.
func TestStatusPageNotFound(t *testing.T) {
	f := newFixture(t)
	slugs := map[string]string{"unknown": "nope", "disabled": f.disabledSlug}
	for name, slug := range slugs {
		t.Run(name, func(t *testing.T) {
			rec := f.get(t, "/status/"+slug)
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET /status/%s = %d, want 404; body: %s", slug, rec.Code, rec.Body)
			}
			recJSON := f.get(t, "/status/"+slug+".json")
			if recJSON.Code != http.StatusNotFound {
				t.Errorf("GET /status/%s.json = %d, want 404; body: %s", slug, recJSON.Code, recJSON.Body)
			}
			if ct := recJSON.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
		})
	}
}

// TestStatusPageCrossesOrganizations covers the one legitimate
// cross-organization read: the public page renders another organization's
// status page just as readily, with no session or token at all.
func TestStatusPageCrossesOrganizations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	page, err := f.otherOrg.AddStatusPage(ctx, model.StatusPage{Slug: "other-status", Title: "Other Status", Enabled: true})
	if err != nil {
		t.Fatalf("AddStatusPage (other organization): %v", err)
	}
	rec := f.get(t, "/status/"+page.Slug)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status/%s with no credentials = %d, want 200; body: %s", page.Slug, rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "Other Status") {
		t.Errorf("status page does not show the other organization's title: %s", rec.Body)
	}
}

// TestForeignOrganizationIsNotFound is the tenant boundary from the
// dashboard's side: a host of an organization the viewer is not a member of
// is not refused, it does not exist.
func TestForeignOrganizationIsNotFound(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)

	paths := []string{
		"/hosts/" + f.otherHostName,
		"/ui/hosts/" + f.otherHostName + "/metrics.json",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			rec := f.get(t, p, session)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d, want %d; body: %s", p, rec.Code, http.StatusNotFound, rec.Body)
			}
		})
	}

	t.Run("fleet", func(t *testing.T) {
		rec := f.get(t, "/", session)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		if strings.Contains(rec.Body.String(), f.otherHostName) {
			t.Errorf("the fleet page names the other organization's host %q", f.otherHostName)
		}
	})

	// The organization cookie is a preference, not a credential: one naming
	// an organization the viewer is not a member of selects nothing.
	t.Run("cookie naming a foreign organization", func(t *testing.T) {
		rec := f.get(t, "/", session, preference(orgCookie, f.otherOrgID))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if strings.Contains(body, f.otherHostName) {
			t.Errorf("an organization cookie the viewer is not a member of was honoured: %s", body)
		}
		if !strings.Contains(body, f.hostName) {
			t.Errorf("the fleet page fell back to no organization at all: %s", body)
		}
	})
}

// TestOrganizationSwitcher drives a member of two organizations from one to
// the other: the switcher writes a preference, and every page then reads
// through whichever organization that preference selects.
func TestOrganizationSwitcher(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.member)

	first := f.get(t, "/", session)
	if first.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want %d; body: %s", first.Code, http.StatusOK, first.Body)
	}
	if !strings.Contains(first.Body.String(), f.hostName) {
		t.Fatalf("a member of two organizations does not start in the first: %s", first.Body)
	}
	if !strings.Contains(first.Body.String(), `name="org"`) {
		t.Errorf("a member of two organizations is not offered the switcher: %s", first.Body)
	}

	switched := f.post(t, "/organization", url.Values{"org": {f.otherOrgID}}, session)
	if switched.Code != http.StatusSeeOther {
		t.Fatalf("POST /organization = %d, want %d; body: %s", switched.Code, http.StatusSeeOther, switched.Body)
	}
	chosen := cookieNamed(switched, orgCookie)
	if chosen == nil || chosen.Value != f.otherOrgID {
		t.Fatalf("POST /organization set %+v, want the %s cookie to name %q", chosen, orgCookie, f.otherOrgID)
	}

	after := f.get(t, "/", session, chosen)
	if after.Code != http.StatusOK {
		t.Fatalf("GET / after switching = %d, want %d; body: %s", after.Code, http.StatusOK, after.Body)
	}
	body := after.Body.String()
	if !strings.Contains(body, f.otherHostName) {
		t.Errorf("after switching, the fleet page does not show %q: %s", f.otherHostName, body)
	}
	if strings.Contains(body, f.hostName) {
		t.Errorf("after switching, the fleet page still shows %q: %s", f.hostName, body)
	}

	// The boundary moves with the switch: the host of the organization no
	// longer selected is now the one that does not exist.
	gone := f.get(t, "/hosts/"+f.hostName, session, chosen)
	if gone.Code != http.StatusNotFound {
		t.Fatalf("GET /hosts/%s after switching away = %d, want %d; body: %s",
			f.hostName, gone.Code, http.StatusNotFound, gone.Body)
	}
}

// TestAdminPage checks the platform operator's one page: every organization
// with its host count, and nothing at all for a visitor who is not one.
func TestAdminPage(t *testing.T) {
	f := newFixture(t)

	t.Run("admin", func(t *testing.T) {
		rec := f.get(t, "/admin", f.signIn(t, f.admin))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /admin as the platform operator = %d, want %d; body: %s",
				rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		for _, want := range []string{"fixture", "other", f.orgID, f.otherOrgID} {
			if !strings.Contains(body, want) {
				t.Errorf("the admin page does not mention %q: %s", want, body)
			}
		}
	})

	// A person who may not see the page is told it does not exist, which is
	// the answer every resource that is not theirs gives.
	t.Run("not an admin", func(t *testing.T) {
		rec := f.get(t, "/admin", f.signIn(t, f.owner))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /admin as a member = %d, want %d; body: %s",
				rec.Code, http.StatusNotFound, rec.Body)
		}
	})

	// The admin page is the only place the boundary lifts: an admin who is a
	// member of no organization has an empty fleet, not everyone's.
	t.Run("admin sees no fleet", func(t *testing.T) {
		rec := f.get(t, "/", f.signIn(t, f.admin))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / as the platform operator = %d, want %d; body: %s",
				rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if strings.Contains(body, f.hostName) || strings.Contains(body, f.otherHostName) {
			t.Errorf("the platform operator's fleet page shows hosts they are not a member of: %s", body)
		}
	})
}

// TestStatusPagesListPage covers "/status-pages": every page the
// organization holds, and the "New page" form for a role that may write,
// which a viewer does not see at all -- the organizations spec's role rule.
func TestStatusPagesListPage(t *testing.T) {
	f := newFixture(t)
	editorLink := `href="/status-pages/` + strconv.FormatInt(f.editPageID, 10) + `"`

	t.Run("owner sees the list and the new-page form", func(t *testing.T) {
		rec := f.get(t, "/status-pages", f.signIn(t, f.owner))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /status-pages = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if !strings.Contains(body, f.statusPageSlug) {
			t.Errorf("status pages list does not mention %q:\n%s", f.statusPageSlug, body)
		}
		if !strings.Contains(body, editorLink) {
			t.Errorf("status pages list does not link the editor for page %d:\n%s", f.editPageID, body)
		}
		if !strings.Contains(body, `name="slug"`) {
			t.Errorf("an owner is not offered the new-page form:\n%s", body)
		}
	})

	t.Run("viewer sees the list with no form", func(t *testing.T) {
		rec := f.get(t, "/status-pages", f.signIn(t, f.member))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /status-pages as viewer = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if !strings.Contains(body, f.statusPageSlug) {
			t.Errorf("status pages list does not mention %q for a viewer:\n%s", f.statusPageSlug, body)
		}
		if strings.Contains(body, `name="slug"`) {
			t.Errorf("a viewer was offered the new-page form:\n%s", body)
		}
	})

	// The platform operator is a member of nothing, so its list is as empty
	// as every other page's -- the same rule TestAdminPage covers for the
	// fleet.
	t.Run("platform admin sees an empty list", func(t *testing.T) {
		rec := f.get(t, "/status-pages", f.signIn(t, f.admin))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /status-pages as the platform operator = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body)
		}
		body := rec.Body.String()
		if strings.Contains(body, f.statusPageSlug) || strings.Contains(body, "Editable") {
			t.Errorf("the platform operator's status pages list shows pages of an organization it is not a member of:\n%s", body)
		}
	})
}

// TestCreateStatusPage covers "POST /status-pages": owner and operator may
// create a page and land on its editor; a bad slug is refused and echoes
// what was typed back; a viewer is refused outright.
func TestCreateStatusPage(t *testing.T) {
	f := newFixture(t)

	t.Run("owner creates a page and lands on its editor", func(t *testing.T) {
		session := f.signIn(t, f.owner)
		rec := f.post(t, "/status-pages", url.Values{
			"slug": {"brand-new"}, "title": {"Brand New"}, "description": {"fresh"},
		}, session)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /status-pages = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
		}
		loc := rec.Header().Get("Location")
		if !strings.HasPrefix(loc, "/status-pages/") {
			t.Fatalf("Location = %q, want a prefix of /status-pages/", loc)
		}
		editor := f.get(t, loc, session)
		if editor.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want %d; body: %s", loc, editor.Code, http.StatusOK, editor.Body)
		}
		if !strings.Contains(editor.Body.String(), "Brand New") {
			t.Errorf("the new page's editor does not show its title:\n%s", editor.Body)
		}
	})

	t.Run("operator may also create", func(t *testing.T) {
		rec := f.post(t, "/status-pages", url.Values{
			"slug": {"ops-made-this"}, "title": {"Ops Made This"},
		}, f.signIn(t, f.operator))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /status-pages as operator = %d, want %d; body: %s", rec.Code, http.StatusSeeOther, rec.Body)
		}
	})

	t.Run("a bad slug is refused and echoes the title back", func(t *testing.T) {
		rec := f.post(t, "/status-pages", url.Values{
			"slug": {"Not A Slug"}, "title": {"Whatever"},
		}, f.signIn(t, f.owner))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /status-pages with a bad slug = %d, want %d; body: %s", rec.Code, http.StatusBadRequest, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "Whatever") {
			t.Errorf("a rejected submission does not echo the title back:\n%s", rec.Body)
		}
	})

	t.Run("viewer is refused", func(t *testing.T) {
		rec := f.post(t, "/status-pages", url.Values{
			"slug": {"viewer-made-this"}, "title": {"Nope"},
		}, f.signIn(t, f.member))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /status-pages as viewer = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body)
		}
	})
}

// TestStatusPageEditorViewerIsReadOnly covers the role rule on the editor
// itself: a viewer sees the page's fields and its checks with no form at
// all, and a write is refused outright rather than by hiding the page.
func TestStatusPageEditorViewerIsReadOnly(t *testing.T) {
	f := newFixture(t)
	id := strconv.FormatInt(f.editPageID, 10)
	session := f.signIn(t, f.member)

	rec := f.get(t, "/status-pages/"+id, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status-pages/%s as viewer = %d, want %d; body: %s", id, rec.Code, http.StatusOK, rec.Body)
	}
	// The nav's own organization switcher and sign-out forms render on every
	// page regardless of role; what must be absent is the editor's write
	// form, which is unique in naming a "slug" field.
	body := rec.Body.String()
	if strings.Contains(body, `name="slug"`) {
		t.Errorf("a viewer's editor rendered the write form:\n%s", body)
	}
	if !strings.Contains(body, "database") || !strings.Contains(body, "homepage") {
		t.Errorf("a viewer's read-only editor does not list the page's checks:\n%s", body)
	}

	rec2 := f.post(t, "/status-pages/"+id, url.Values{"slug": {"editme"}, "title": {"hacked"}}, session)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("POST /status-pages/%s as viewer = %d, want %d; body: %s", id, rec2.Code, http.StatusForbidden, rec2.Body)
	}
}

// TestStatusPageEditorReorder drives the editor's move-up button -- the
// no-JavaScript half of reordering, the only half a table-driven HTTP test
// can exercise -- and checks the new order is what the store holds, not
// only what the response rendered.
func TestStatusPageEditorReorder(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	id := strconv.FormatInt(f.editPageID, 10)
	homepage, database := strconv.FormatInt(f.editCheckID, 10), strconv.FormatInt(f.editCheck2ID, 10)

	before := f.get(t, "/status-pages/"+id, session)
	if before.Code != http.StatusOK {
		t.Fatalf("GET /status-pages/%s = %d, want %d; body: %s", id, before.Code, http.StatusOK, before.Body)
	}
	body := before.Body.String()
	if i, j := strings.Index(body, "homepage"), strings.Index(body, "database"); i == -1 || j == -1 || i > j {
		t.Fatalf("editor does not start with homepage before database:\n%s", body)
	}

	rec := f.post(t, "/status-pages/"+id, url.Values{
		"slug": {"editme"}, "title": {"Editable"}, "description": {"for editor tests"},
		"checks":  {homepage, database},
		"move_up": {database},
	}, session)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages/%s (move_up) = %d, want %d; body: %s", id, rec.Code, http.StatusSeeOther, rec.Body)
	}

	after := f.get(t, "/status-pages/"+id, session)
	body = after.Body.String()
	if i, j := strings.Index(body, "database"), strings.Index(body, "homepage"); i == -1 || j == -1 || i > j {
		t.Errorf("database was not moved ahead of homepage:\n%s", body)
	}

	page, err := f.org.StatusPageByID(context.Background(), f.editPageID)
	if err != nil {
		t.Fatalf("StatusPageByID: %v", err)
	}
	if len(page.Checks) != 2 || page.Checks[0] != f.editCheck2ID || page.Checks[1] != f.editCheckID {
		t.Errorf("page.Checks = %v, want [%d %d]", page.Checks, f.editCheck2ID, f.editCheckID)
	}
}

// TestStatusPageEditorAddAndRemoveCheck covers the other two check-list
// actions: "Add" from the organization's other checks, and "Remove" from
// the page's own list, both persisted the moment they are clicked.
func TestStatusPageEditorAddAndRemoveCheck(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	id := strconv.FormatInt(f.editPageID, 10)
	homepage, database, cache := strconv.FormatInt(f.editCheckID, 10), strconv.FormatInt(f.editCheck2ID, 10), strconv.FormatInt(f.addableCheckID, 10)

	add := f.post(t, "/status-pages/"+id, url.Values{
		"slug": {"editme"}, "title": {"Editable"}, "description": {"for editor tests"},
		"checks":     {homepage, database},
		"add":        {cache},
		"add_submit": {"1"},
	}, session)
	if add.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages/%s (add) = %d, want %d; body: %s", id, add.Code, http.StatusSeeOther, add.Body)
	}
	page, err := f.org.StatusPageByID(context.Background(), f.editPageID)
	if err != nil {
		t.Fatalf("StatusPageByID: %v", err)
	}
	if len(page.Checks) != 3 || page.Checks[2] != f.addableCheckID {
		t.Fatalf("page.Checks after add = %v, want the added check last", page.Checks)
	}

	remove := f.post(t, "/status-pages/"+id, url.Values{
		"slug": {"editme"}, "title": {"Editable"}, "description": {"for editor tests"},
		"checks": {homepage, database, cache},
		"remove": {homepage},
	}, session)
	if remove.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages/%s (remove) = %d, want %d; body: %s", id, remove.Code, http.StatusSeeOther, remove.Body)
	}
	page, err = f.org.StatusPageByID(context.Background(), f.editPageID)
	if err != nil {
		t.Fatalf("StatusPageByID: %v", err)
	}
	if len(page.Checks) != 2 || page.Checks[0] != f.editCheck2ID || page.Checks[1] != f.addableCheckID {
		t.Errorf("page.Checks after remove = %v, want [%d %d]", page.Checks, f.editCheck2ID, f.addableCheckID)
	}
}

// TestStatusPageEditorCrossOrganization404 is the tenant boundary on the
// editor: a page another organization holds does not exist, on every verb
// the editor answers, the same as a host of another organization's does.
func TestStatusPageEditorCrossOrganization404(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	foreign, err := f.otherOrg.AddStatusPage(ctx, model.StatusPage{Slug: "foreign-page", Title: "Foreign", Enabled: true})
	if err != nil {
		t.Fatalf("AddStatusPage (other organization): %v", err)
	}
	session := f.signIn(t, f.owner) // a member of the first organization only
	id := strconv.FormatInt(foreign.ID, 10)

	if rec := f.get(t, "/status-pages/"+id, session); rec.Code != http.StatusNotFound {
		t.Errorf("GET /status-pages/%s (foreign) = %d, want %d; body: %s", id, rec.Code, http.StatusNotFound, rec.Body)
	}
	if rec := f.post(t, "/status-pages/"+id, url.Values{"slug": {"foreign-page"}, "title": {"Foreign"}}, session); rec.Code != http.StatusNotFound {
		t.Errorf("POST /status-pages/%s (foreign) = %d, want %d; body: %s", id, rec.Code, http.StatusNotFound, rec.Body)
	}
	if rec := f.post(t, "/status-pages/"+id+"/delete", url.Values{}, session); rec.Code != http.StatusNotFound {
		t.Errorf("POST /status-pages/%s/delete (foreign) = %d, want %d; body: %s", id, rec.Code, http.StatusNotFound, rec.Body)
	}
}

// TestDeleteStatusPage covers "POST /status-pages/{id}/delete": a viewer is
// refused, and an owner's delete removes the page from the list and leaves
// its id answering 404.
func TestDeleteStatusPage(t *testing.T) {
	f := newFixture(t)
	id := strconv.FormatInt(f.editPageID, 10)

	t.Run("viewer is refused", func(t *testing.T) {
		rec := f.post(t, "/status-pages/"+id+"/delete", url.Values{}, f.signIn(t, f.member))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST delete as viewer = %d, want %d; body: %s", rec.Code, http.StatusForbidden, rec.Body)
		}
	})

	t.Run("owner deletes it", func(t *testing.T) {
		session := f.signIn(t, f.owner)
		rec := f.post(t, "/status-pages/"+id+"/delete", url.Values{}, session)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("POST /status-pages/%s/delete = %d, want %d; body: %s", id, rec.Code, http.StatusSeeOther, rec.Body)
		}
		if loc := rec.Header().Get("Location"); loc != "/status-pages" {
			t.Errorf("Location = %q, want /status-pages", loc)
		}
		if gone := f.get(t, "/status-pages/"+id, session); gone.Code != http.StatusNotFound {
			t.Errorf("GET /status-pages/%s after delete = %d, want %d", id, gone.Code, http.StatusNotFound)
		}
		if list := f.get(t, "/status-pages", session); strings.Contains(list.Body.String(), "Editable") {
			t.Errorf("the deleted page still appears in the list:\n%s", list.Body)
		}
	})
}

// TestStatusPageWritesRecordActionEvents covers CLAUDE.md's rule that every
// create, edit or delete writes an action event naming the actor --
// Service's status-page methods already do this, so this is only proof the
// dashboard's handlers call them rather than the store directly.
func TestStatusPageWritesRecordActionEvents(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	ctx := context.Background()

	created := f.post(t, "/status-pages", url.Values{"slug": {"audited"}, "title": {"Audited"}}, session)
	if created.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages = %d, want %d; body: %s", created.Code, http.StatusSeeOther, created.Body)
	}
	id := strings.TrimPrefix(created.Header().Get("Location"), "/status-pages/")

	if rec := f.post(t, "/status-pages/"+id, url.Values{"slug": {"audited"}, "title": {"Audited Again"}}, session); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages/%s (update) = %d, want %d; body: %s", id, rec.Code, http.StatusSeeOther, rec.Body)
	}
	if rec := f.post(t, "/status-pages/"+id+"/delete", url.Values{}, session); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /status-pages/%s/delete = %d, want %d; body: %s", id, rec.Code, http.StatusSeeOther, rec.Body)
	}

	events, err := f.org.Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var added, updated, removed bool
	for _, e := range events {
		if e.Actor != f.owner.user.Email || !strings.Contains(e.Message, "audited") {
			continue
		}
		switch {
		case strings.Contains(e.Message, "added by"):
			added = true
		case strings.Contains(e.Message, "updated by"):
			updated = true
		case strings.Contains(e.Message, "removed by"):
			removed = true
		}
	}
	if !added || !updated || !removed {
		t.Errorf("action events = added=%v updated=%v removed=%v, want all true; events: %+v", added, updated, removed, events)
	}
}

// TestHostPageOSUpdates covers the update block of the host header: absent while the host has reported no
// os_updates, the counts when it has, and the reboot with its time and packages only while one is required.
func TestHostPageOSUpdates(t *testing.T) {
	since := time.Date(2026, 12, 1, 4, 30, 0, 0, time.UTC)
	offset := since.In(time.FixedZone("CEST", 2*60*60))
	tests := []struct {
		name   string
		report *model.OSUpdates
		want   []string
		absent []string
	}{
		{"no os_updates reported", nil, nil, []string{"pending,", "security</span>", "Reboot</dt>"}},
		{
			"updates and no reboot",
			&model.OSUpdates{Pending: new(12), Security: new(5), SecuritySince: &since, RebootPackages: []string{}},
			[]string{"12 pending", `badge warn">5 security`, "since 2026-12-01 04:30 UTC", "not required"},
			[]string{"required</span>"},
		},
		{
			"nothing pending",
			&model.OSUpdates{Pending: new(0), Security: new(0), RebootPackages: []string{}},
			[]string{"0 pending", `badge ok">0 security`, "not required"},
			[]string{"required</span>", "since 20"},
		},
		{
			"times in the agent's own offset are shown in UTC",
			&model.OSUpdates{
				Pending: new(1), Security: new(1), SecuritySince: &offset, RebootRequiredSince: &offset,
				RebootPackages: []string{},
			},
			[]string{"since 2026-12-01 04:30 UTC"},
			[]string{"06:30"},
		},
		{
			"unknown counts",
			&model.OSUpdates{RebootPackages: []string{}, CheckedAt: &since},
			[]string{"unknown (last checked 2026-12-01 04:30 UTC)", "not required"},
			[]string{"pending,", "security</span>"},
		},
		{
			"a reboot is required",
			&model.OSUpdates{
				Pending: new(1), Security: new(1), SecuritySince: &since, RebootRequiredSince: &since,
				RebootPackages: []string{"linux-image-6.8.0-50-generic", "libc6"},
			},
			[]string{`badge warn">required</span> since 2026-12-01 04:30 UTC for linux-image-6.8.0-50-generic, libc6`},
			[]string{"not required"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			principal := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed"}, Reach: model.ReachAll()}
			host, err := f.svc.ResolveHost(context.Background(), principal, f.hostName)
			if err != nil {
				t.Fatalf("ResolveHost: %v", err)
			}
			if _, err := f.svc.Ingest(context.Background(), host, model.Report{
				Host: model.HostInfo{Hostname: "web-1.internal"}, OSUpdates: tt.report,
			}); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			rec := f.get(t, "/hosts/"+f.hostName, f.signIn(t, f.owner))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /hosts/%s = %d; body: %s", f.hostName, rec.Code, rec.Body)
			}
			body := rec.Body.String()
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("host page does not contain %q: %s", w, body)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(body, a) {
					t.Errorf("host page contains %q", a)
				}
			}
		})
	}
}

func TestEventsPageListsActiveSnoozes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cookie := f.signIn(t, f.owner)
	if body := f.get(t, "/events", cookie).Body.String(); strings.Contains(body, "Snoozed") {
		t.Errorf("events page shows a snooze section with none set: %s", body)
	}
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if _, err := f.org.AddSnooze(ctx, model.Snooze{
		Level: model.SnoozeHost, HostID: host.ID, Mode: model.SnoozeOn, Until: time.Now().Add(time.Hour),
		Reason: "planned upgrade", CreatedBy: "ops",
	}); err != nil {
		t.Fatalf("AddSnooze: %v", err)
	}
	body := f.get(t, "/events", cookie).Body.String()
	for _, want := range []string{"Snoozed", f.hostName, "planned upgrade", "ops", "host"} {
		if !strings.Contains(body, want) {
			t.Errorf("events page does not mention %q: %s", want, body)
		}
	}
	if strings.Contains(body, "snooze-add") || strings.Contains(body, `method="post" action="/snooze`) {
		t.Error("events page offers a way to change snoozes, want read-only")
	}
}

// TestHostPageStacks reads a host whose compose project is partly down: the stack, its state and its services sit
// above the Containers heading, a cleanup schedule is named beside them, the discovered row carries the state, and
// the page offers no stack verb.
func TestHostPageStacks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	principal := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed"}, Reach: model.ReachAll()}
	host, err := f.svc.ResolveHost(ctx, principal, f.hostName)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if _, err := f.svc.Ingest(ctx, host, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true,
		Containers: []model.Container{
			{ID: "s1", Name: "shop-web-1", State: "running", Labels: map[string]string{
				"com.docker.compose.project": "shop", "com.docker.compose.service": "web"}},
			{ID: "s2", Name: "shop-cache-1", State: "exited", Labels: map[string]string{
				"com.docker.compose.project": "shop", "com.docker.compose.service": "cache"}},
		},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	session := f.signIn(t, f.owner)

	t.Run("the stack sits above the containers", func(t *testing.T) {
		body := f.get(t, "/hosts/"+f.hostName, session).Body.String()
		stacks, containers := strings.Index(body, "<h2>Stacks</h2>"), strings.Index(body, "<h2>Containers</h2>")
		if stacks < 0 || containers < 0 || stacks > containers {
			t.Fatalf("Stacks heading at %d, Containers at %d, want Stacks first", stacks, containers)
		}
		section := body[stacks:containers]
		for _, want := range []string{"<td>shop</td>", "partial", "cache, web", "discovered"} {
			if !strings.Contains(section, want) {
				t.Errorf("stacks section does not contain %q: %s", want, section)
			}
		}
		if strings.Contains(section, "<form") || strings.Contains(section, "cleanup schedule") {
			t.Errorf("stacks section offers a form or names a schedule that does not exist: %s", section)
		}
		if !strings.Contains(body[:stacks], `<td>partial`) && !strings.Contains(body[:stacks], `warn">partial`) {
			t.Errorf("the discovered application row does not carry the stack's state")
		}
	})
	t.Run("a cleanup schedule is named in the section", func(t *testing.T) {
		if _, err := f.svc.AddCleanupSchedule(ctx, principal, host, model.CleanupSchedule{
			Kinds: []model.PruneKind{model.PruneContainers}, EveryHours: 24, Enabled: true,
		}); err != nil {
			t.Fatalf("AddCleanupSchedule: %v", err)
		}
		body := f.get(t, "/hosts/"+f.hostName, session).Body.String()
		stacks, containers := strings.Index(body, "<h2>Stacks</h2>"), strings.Index(body, "<h2>Containers</h2>")
		section := body[stacks:containers]
		if !strings.Contains(section, "1 cleanup schedule on this host (containers)") ||
			!strings.Contains(section, `href="#cleanup-schedules"`) {
			t.Errorf("stacks section does not name the schedule and link to it: %s", section)
		}
	})
	t.Run("a host with no stacks shows the empty row", func(t *testing.T) {
		if _, err := f.svc.Ingest(ctx, host, model.Report{Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true}); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
		if body := f.get(t, "/hosts/"+f.hostName, session).Body.String(); !strings.Contains(body, "no compose stacks") {
			t.Errorf("host page does not show the empty stacks row")
		}
	})
	t.Run("another organization's host is the page's 404", func(t *testing.T) {
		if rec := f.get(t, "/hosts/"+f.otherHostName, session); rec.Code != http.StatusNotFound {
			t.Errorf("GET other organization's host = %d, want 404", rec.Code)
		}
	})
}
