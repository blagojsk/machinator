package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// capturedRequest is one HTTP request a fake hub recorded: enough to assert
// the CLI sent the method, the path and the body a client would.
type capturedRequest struct {
	method string
	path   string
	body   []byte
}

// recordRequest reads r's body and pushes what matters about it onto seen. A
// buffered channel of one, read back after runCLI returns, is what makes
// reading it race-free: runCLI does not return until the handler that wrote
// to it has finished responding.
func recordRequest(t *testing.T, seen chan<- capturedRequest, r *http.Request) {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request body: %v", err)
	}
	seen <- capturedRequest{method: r.Method, path: r.URL.Path, body: body}
}

// jsonBody decodes a captured request's body into a field map, so a test can
// tell a key that was sent false from one that was left out entirely.
func jsonBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode request body %s: %v", body, err)
	}
	return decoded
}

// TestAppDomainAddTLS covers `app domain add`'s tls handling: --no-tls sends
// "tls": false, and leaving it out omits the key entirely so the hub's own
// default applies.
func TestAppDomainAddTLS(t *testing.T) {
	tests := []struct {
		name    string
		flags   []string
		wantKey bool
		wantVal bool
	}{
		{name: "default", flags: nil, wantKey: false},
		{name: "no-tls", flags: []string{"--no-tls"}, wantKey: true, wantVal: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seen := make(chan capturedRequest, 1)
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				recordRequest(t, seen, r)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(model.Domain{
					ID: "dom00001", Domain: "shop.example.com", Service: "web", Port: 8080, TLS: true,
				})
			}))
			defer hub.Close()

			args := append([]string{
				"app", "domain", "add", "shop.example.com",
				"--hub", hub.URL, "--token", "tok",
				"--project", "shop", "--env", "production", "--app", "storefront",
				"--host", "web-1", "--service", "web", "--port", "8080",
			}, tt.flags...)
			code, stdout, stderr := runCLI(t, args...)
			if code != exitOK {
				t.Fatalf("app domain add: exit %d, stderr: %s", code, stderr)
			}

			req := <-seen
			if req.method != http.MethodPost {
				t.Errorf("method = %s, want POST", req.method)
			}
			wantPath := "/api/projects/shop/environments/production/applications/storefront/domains"
			if req.path != wantPath {
				t.Errorf("path = %s, want %s", req.path, wantPath)
			}
			body := jsonBody(t, req.body)
			val, hasKey := body["tls"]
			if hasKey != tt.wantKey {
				t.Errorf("body has \"tls\" key = %v, want %v; body: %s", hasKey, tt.wantKey, req.body)
			}
			if tt.wantKey && val != tt.wantVal {
				t.Errorf("body tls = %v, want %v", val, tt.wantVal)
			}
			if !strings.Contains(stdout, "shop.example.com") || !strings.Contains(stdout, "web-1") {
				t.Errorf("app domain add printed:\n%s", stdout)
			}
		})
	}
}

// TestAppDomainAddRedirect covers a redirect domain's confirmation line,
// which names what the domain points at rather than a service and a port.
func TestAppDomainAddRedirect(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(model.Domain{
			ID: "dom00002", Domain: "old.example.com", RedirectTo: "dom00001", TLS: true,
		})
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "app", "domain", "add", "old.example.com",
		"--hub", hub.URL, "--token", "tok",
		"--project", "shop", "--env", "production", "--app", "storefront",
		"--host", "web-1", "--redirect-to", "shop.example.com")
	if code != exitOK {
		t.Fatalf("app domain add: exit %d, stderr: %s", code, stderr)
	}
	<-seen
	if !strings.Contains(stdout, "old.example.com") || !strings.Contains(stdout, "shop.example.com") {
		t.Errorf("app domain add (redirect) printed:\n%s", stdout)
	}
}

// TestAppDomainList covers the table `app domain list` prints: one row per
// domain, the host id resolved to its name, and a redirect row naming its
// target domain rather than the target's id.
func TestAppDomainList(t *testing.T) {
	domains := []model.Domain{
		{ID: "dom00001", HostID: "host001", Domain: "shop.example.com", Service: "web", Port: 8080, TLS: true, Primary: true},
		{ID: "dom00002", HostID: "host001", Domain: "old.example.com", RedirectTo: "dom00001", TLS: true},
	}
	hosts := []model.Host{{ID: "host001", Name: "web-1"}}

	domainsPath := "/api/projects/shop/environments/production/applications/storefront/domains"
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == domainsPath:
			_ = json.NewEncoder(w).Encode(domains)
		case r.Method == http.MethodGet && r.URL.Path == "/api/hosts":
			_ = json.NewEncoder(w).Encode(hosts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "app", "domain", "list",
		"--hub", hub.URL, "--token", "tok",
		"--project", "shop", "--env", "production", "--app", "storefront")
	if code != exitOK {
		t.Fatalf("app domain list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{"DOMAIN", "shop.example.com", "web-1", "8080", "old.example.com"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("app domain list did not mention %q:\n%s", want, stdout)
		}
	}
	var redirectLine string
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, "old.example.com") {
			redirectLine = line
		}
	}
	if redirectLine == "" {
		t.Fatalf("no row for old.example.com:\n%s", stdout)
	}
	if !strings.Contains(redirectLine, "shop.example.com") {
		t.Errorf("redirect row did not name its target domain:\n%s", redirectLine)
	}
}

// TestAppDomainRemove covers `app domain remove`: it issues the DELETE
// against the domain named, whether that is its id or the domain itself.
func TestAppDomainRemove(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "app", "domain", "remove", "old.example.com",
		"--hub", hub.URL, "--token", "tok",
		"--project", "shop", "--env", "production", "--app", "storefront")
	if code != exitOK {
		t.Fatalf("app domain remove: exit %d, stderr: %s", code, stderr)
	}
	req := <-seen
	if req.method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", req.method)
	}
	wantPath := "/api/projects/shop/environments/production/applications/storefront/domains/old.example.com"
	if req.path != wantPath {
		t.Errorf("path = %s, want %s", req.path, wantPath)
	}
	if got := strings.TrimSpace(stdout); got != "removed old.example.com" {
		t.Errorf("app domain remove printed %q, want %q", got, "removed old.example.com")
	}
}

// TestHostProxyEnable covers `host proxy enable`: it sends enabled true with
// the email given, and prints the state the hub answered with.
func TestHostProxyEnable(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(model.ProxyState{
			HostID: "host001", Enabled: true, Email: "ops@example.com",
			Routes: []model.ProxyRoute{{Domain: "shop.example.com", Service: "web", Port: 8080}},
		})
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "host", "proxy", "enable", "web-1",
		"--hub", hub.URL, "--token", "tok", "--email", "ops@example.com")
	if code != exitOK {
		t.Fatalf("host proxy enable: exit %d, stderr: %s", code, stderr)
	}
	req := <-seen
	if req.method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.method)
	}
	if req.path != "/api/hosts/web-1/proxy" {
		t.Errorf("path = %s, want /api/hosts/web-1/proxy", req.path)
	}
	body := jsonBody(t, req.body)
	if body["enabled"] != true {
		t.Errorf("body enabled = %v, want true", body["enabled"])
	}
	if body["email"] != "ops@example.com" {
		t.Errorf("body email = %v, want ops@example.com", body["email"])
	}
	for _, want := range []string{"web-1", "on", "ops@example.com", "1 route", "proxy_configured", "proxy_failed"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("host proxy enable did not mention %q:\n%s", want, stdout)
		}
	}
}

// TestHostProxyDisable covers `host proxy disable`: it sends enabled false
// with no email, and prints the resulting state.
func TestHostProxyDisable(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(model.ProxyState{HostID: "host001", Enabled: false})
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "host", "proxy", "disable", "web-1", "--hub", hub.URL, "--token", "tok")
	if code != exitOK {
		t.Fatalf("host proxy disable: exit %d, stderr: %s", code, stderr)
	}
	req := <-seen
	if req.method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.method)
	}
	if req.path != "/api/hosts/web-1/proxy" {
		t.Errorf("path = %s, want /api/hosts/web-1/proxy", req.path)
	}
	body := jsonBody(t, req.body)
	if body["enabled"] != false {
		t.Errorf("body enabled = %v, want false", body["enabled"])
	}
	if _, hasEmail := body["email"]; hasEmail {
		t.Errorf("body carried an email on disable: %s", req.body)
	}
	for _, want := range []string{"web-1", "off", "0 route", "proxy_configured", "proxy_failed"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("host proxy disable did not mention %q:\n%s", want, stdout)
		}
	}
}

// TestHostWildcardSet covers `host wildcard HOST DOMAIN`: it POSTs the
// domain and prints what the hub answered it was set to.
func TestHostWildcardSet(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"domain":"apps.web-1.example.com"}`))
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "host", "wildcard", "web-1", "apps.web-1.example.com",
		"--hub", hub.URL, "--token", "tok")
	if code != exitOK {
		t.Fatalf("host wildcard: exit %d, stderr: %s", code, stderr)
	}
	req := <-seen
	if req.method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.method)
	}
	if req.path != "/api/hosts/web-1/wildcard" {
		t.Errorf("path = %s, want /api/hosts/web-1/wildcard", req.path)
	}
	body := jsonBody(t, req.body)
	if body["domain"] != "apps.web-1.example.com" {
		t.Errorf("body domain = %v, want %v", body["domain"], "apps.web-1.example.com")
	}
	if got := strings.TrimSpace(stdout); got != "wildcard domain on web-1 set to apps.web-1.example.com" {
		t.Errorf("host wildcard printed %q", got)
	}
}

// TestHostWildcardClear covers `host wildcard HOST -`: it sends an empty
// domain and prints that it was cleared rather than what it was set to.
func TestHostWildcardClear(t *testing.T) {
	seen := make(chan capturedRequest, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordRequest(t, seen, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"domain":""}`))
	}))
	defer hub.Close()

	code, stdout, stderr := runCLI(t, "host", "wildcard", "web-1", "-", "--hub", hub.URL, "--token", "tok")
	if code != exitOK {
		t.Fatalf("host wildcard: exit %d, stderr: %s", code, stderr)
	}
	req := <-seen
	body := jsonBody(t, req.body)
	if body["domain"] != "" {
		t.Errorf("body domain = %v, want empty", body["domain"])
	}
	if got := strings.TrimSpace(stdout); got != "wildcard domain on web-1 cleared" {
		t.Errorf("host wildcard printed %q", got)
	}
}

// TestDomainProxyUsageErrors checks that a missing --hub or --token, or an
// unknown subcommand, is a usage error (exit 2) rather than a request
// against a hub that was never named.
func TestDomainProxyUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"domain add with no hub", []string{"app", "domain", "add", "d.example.com", "--token", "t",
			"--project", "p", "--env", "e", "--app", "a", "--host", "h"}},
		{"domain add with no token", []string{"app", "domain", "add", "d.example.com", "--hub", "http://x",
			"--project", "p", "--env", "e", "--app", "a", "--host", "h"}},
		{"domain add with no project/env/app/host", []string{"app", "domain", "add", "d.example.com",
			"--hub", "http://x", "--token", "t"}},
		{"domain list with no hub", []string{"app", "domain", "list", "--token", "t",
			"--project", "p", "--env", "e", "--app", "a"}},
		{"domain remove with no token", []string{"app", "domain", "remove", "d.example.com", "--hub", "http://x",
			"--project", "p", "--env", "e", "--app", "a"}},
		{"proxy enable with no hub", []string{"host", "proxy", "enable", "h", "--token", "t"}},
		{"proxy disable with no token", []string{"host", "proxy", "disable", "h", "--hub", "http://x"}},
		{"wildcard with no hub", []string{"host", "wildcard", "h", "d.example.com", "--token", "t"}},
		{"wildcard with no token", []string{"host", "wildcard", "h", "d.example.com", "--hub", "http://x"}},
		{"wildcard with only a host", []string{"host", "wildcard", "h", "--hub", "http://x", "--token", "t"}},
		{"unknown domain subcommand", []string{"app", "domain", "frobnicate"}},
		{"unknown proxy subcommand", []string{"host", "proxy", "frobnicate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Env vars a developer's shell might carry must not silently
			// supply what the test means to leave out.
			t.Setenv("MACHINATOR_HUB_URL", "")
			t.Setenv("MACHINATOR_API_TOKEN", "")
			code, _, stderr := runCLI(t, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d (usage error); stderr: %s", code, exitUsage, stderr)
			}
		})
	}
}
