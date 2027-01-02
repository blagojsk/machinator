package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

var (
	tagRe       = regexp.MustCompile(`<([a-z][a-z0-9]*)((?:\s+[^\s=>"]+(?:="[^"]*")?)*)\s*/?>`)
	attributeRe = regexp.MustCompile(`([^\s=>"]+)="([^"]*)"`)
	scriptRe    = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	// scriptPathRe is a string of a script that is a path of the hub.
	scriptPathRe = regexp.MustCompile(`"(/[^"]*)"`)
)

// address is one place a page sends its reader or itself to, and the method it goes there with.
type address struct{ method, target string }

// addresses is every address in a page: its links, its forms, what htmx fetches, what it loads and what its own
// scripts fetch.
func addresses(body string) []address {
	var out []address
	for _, tag := range tagRe.FindAllStringSubmatch(scriptRe.ReplaceAllString(body, ""), -1) {
		attrs := map[string]string{}
		for _, a := range attributeRe.FindAllStringSubmatch(tag[2], -1) {
			attrs[a[1]] = html.UnescapeString(a[2])
		}
		for name, value := range attrs {
			switch name {
			case "href", "src", "hx-get":
				out = append(out, address{http.MethodGet, value})
			case "hx-post", "hx-put", "hx-patch", "hx-delete":
				out = append(out, address{strings.ToUpper(strings.TrimPrefix(name, "hx-")), value})
			case "action", "formaction":
				method := http.MethodGet
				if m := attrs["method"] + attrs["formmethod"]; m != "" {
					method = strings.ToUpper(m)
				}
				out = append(out, address{method, value})
			}
		}
	}
	for _, script := range scriptRe.FindAllStringSubmatch(body, -1) {
		for _, path := range scriptPathRe.FindAllStringSubmatch(script[1], -1) {
			out = append(out, address{http.MethodGet, path[1]})
		}
	}
	return out
}

// pageVisit is one way to open a page: where, and as whom.
type pageVisit struct {
	path    string
	cookies []*http.Cookie
}

// visits opens every page of testdata/stays.txt on a hub with everything on and the rows of an earlier release: for
// each GET route the ways to render it.
func visits(t *testing.T, f *fixture) map[string][]pageVisit {
	t.Helper()
	var sessions []*http.Cookie
	for _, a := range []account{f.owner, f.operator, f.member, f.admin} {
		sessions = append(sessions, f.signIn(t, a))
	}
	signedIn := func(path string) []pageVisit {
		var out []pageVisit
		for _, session := range sessions {
			out = append(out, pageVisit{path, []*http.Cookie{session}})
		}
		return out
	}
	// A second factor on an account of its own, for the page that asks for its code.
	twoFactor := f.newAccount(t, "second@example.com", false, nil)
	(&tfFixture{fixture: f}).enrol(t, twoFactor, f.signIn(t, twoFactor))
	login := f.post(t, "/login", url.Values{"email": {twoFactor.user.Email}, "password": {twoFactor.password}})
	editor := "/status-pages/" + strconv.FormatInt(f.editPageID, 10)
	host := "/hosts/" + f.hostName
	client := f.registerClient(t, "Assistant", "https://app.example/cb")
	var invitations []pageVisit
	for _, email := range []string{"new@example.com", f.admin.user.Email} {
		invitations = append(invitations, pageVisit{path: "/invite/" + f.invite(t, email)})
	}
	return map[string][]pageVisit{
		"GET /status/{slug}":                  {{path: "/status/" + f.statusPageSlug}},
		"GET /login":                          {{path: "/login"}},
		"GET /invite/{token}":                 invitations,
		"GET /login/two-factor":               {{"/login/two-factor", []*http.Cookie{cookieNamed(login, pendingCookie)}}},
		"GET /signup":                         {{path: "/signup"}},
		"GET /oauth/authorize":                signedIn(authorizeURI(authorizeValues(client, "https://app.example/cb"))),
		"GET /{$}":                            signedIn("/"),
		"GET /projects":                       signedIn("/projects"),
		"GET /hosts/{host}":                   append(signedIn(host), signedIn("/hosts/relay-1")...),
		"GET /hosts/{host}/units/{unit}/tail": signedIn(host + "/units/api.service/tail"),
		"GET /hosts/{host}/containers/{container}/tail": signedIn(host + "/containers/web/tail"),
		"GET /events":            signedIn("/events?since=90000h"),
		"GET /alerts":            signedIn("/alerts"),
		"GET /checks":            signedIn("/checks"),
		"GET /status-pages":      signedIn("/status-pages"),
		"GET /status-pages/{id}": signedIn(editor),
		"GET /admin":             signedIn("/admin"),
		"GET /settings/members":  signedIn("/settings/members"),
		"GET /settings/sessions": signedIn("/settings/sessions"),
		"GET /settings/security": signedIn("/settings/security"),
		"GET /settings/tokens":   signedIn("/settings/tokens"),
		"GET /settings/billing":  signedIn("/settings/billing"),
	}
}

// notPages is the GET routes that render no page of their own on a hub where nobody waits for a second factor to be
// set up: single sign-on redirects, the rest is data. The enrolment page is opened apart.
var notPages = []string{"GET /login/oidc", "GET /login/oidc/callback", "GET /login/two-factor/enrol",
	"GET /ui/hosts/{host}/metrics.json", "GET /ui/stream"}

// openEveryPage renders every page for everyone who may read it and hands each body to check.
func openEveryPage(t *testing.T, check func(t *testing.T, body string)) {
	t.Helper()
	everything := allPages(t)
	f := newFixture(t, everything)
	f.reportStacks(t, f.earlier(t))
	pages := visits(t, f)
	for _, route := range pagesThatStay() {
		if !strings.HasPrefix(route, "GET ") || strings.Contains(strings.Join(notPages, "\n")+"\n", route+"\n") {
			continue
		}
		t.Run(route, func(t *testing.T) {
			rendered := 0
			for _, v := range pages[route] {
				rec := f.get(t, v.path, v.cookies...)
				if rec.Code == http.StatusOK {
					rendered++
					check(t, rec.Body.String())
				}
			}
			if rendered == 0 {
				t.Fatal("no visit renders this page")
			}
		})
	}
	t.Run("GET /login/two-factor/enrol", func(t *testing.T) {
		var cfg hub.Config
		everything(&cfg)
		cfg.RequireTwoFactor = true
		handler, err := New(hub.New(f.st, cfg, nil), "test", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		f.handler = handler
		rec := f.post(t, "/login", url.Values{"email": {f.owner.user.Email}, "password": {f.owner.password}})
		page := f.get(t, "/login/two-factor/enrol", cookieNamed(rec, pendingCookie))
		if page.Code != http.StatusOK {
			t.Fatalf("GET /login/two-factor/enrol = %d, want 200", page.Code)
		}
		check(t, page.Body.String())
	})
}

// TestNoPageHasADeadLink follows nothing: it holds every address of every page against the routes that stay. The
// route "/" is left out of them, since it takes any path.
func TestNoPageHasADeadLink(t *testing.T) {
	routes := http.NewServeMux()
	for _, route := range pagesThatStay() {
		if route != "/" {
			routes.Handle(route, http.NotFoundHandler())
		}
	}
	openEveryPage(t, func(t *testing.T, body string) {
		found := addresses(body)
		if len(found) < 3 {
			t.Fatalf("only %d addresses found in a page that loads its styles and its script:\n%s", len(found), body)
		}
		for _, a := range found {
			if strings.HasPrefix(a.target, "otpauth:") {
				continue
			}
			if !strings.HasPrefix(a.target, "/") {
				t.Errorf("%s %q leaves the hub", a.method, a.target)
				continue
			}
			if _, route := routes.Handler(httptest.NewRequest(a.method, a.target, nil)); route == "" {
				t.Errorf("%s %s is no route of the dashboard", a.method, a.target)
			}
		}
	})
}

// gone is what the pages named of the features that went.
var gone = regexp.MustCompile(`(?i)deploy|roll(ed)? ?back|preview|domain|proxy|tunnel|database|backup|runbook|cloud|` +
	`engine|terminal|shell|variable|registr|git source|cleanup|restart polic|scheduled task|\bbuil[dt]\b|` +
	`example\.test|CURRENCY|LOG_LEVEL`)

// TestNoPageNamesWhatWent reads every page for a word of a feature that went. What is left out is text the rows
// themselves carry in something that stays.
func TestNoPageNamesWhatWent(t *testing.T) {
	stored := strings.NewReplacer(
		"deployed by an earlier release", "", // the description of both projects
		"<h3>preview", "", "<td>preview</td>", "", // the environment the previews were in
		// The alert of the run that waited, which the hub resolves when it starts.
		"runbook_pending", "", "run 9dba5e9e of runbook release requested by operator needs approval: deploy_application", "",
		"<td>database</td>", "", // the owner of a stack, which the Stacks table names
		// The checks the fixture names so.
		">database<", "", "Move database", "", "Remove database", "", "example.com/db", "",
		"hub.example.test", "", // the hub's own address
	)
	openEveryPage(t, func(t *testing.T, body string) {
		for _, line := range strings.Split(stored.Replace(scriptRe.ReplaceAllString(body, "")), "\n") {
			if word := gone.FindString(line); word != "" {
				t.Errorf("a page says %q: %s", word, line)
			}
		}
	})
}
