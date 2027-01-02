package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

// refusingTunnelProvider answers a tunnel creation the way the provider refuses one, with status.
type refusingTunnelProvider struct {
	*fakeTunnelProvider
	status     int
	unreadable bool
}

func (p *refusingTunnelProvider) CreateTunnel(context.Context, string) (tunnel.Tunnel, error) {
	return tunnel.Tunnel{}, &tunnel.Error{Provider: "cloudflare", Status: p.status, Message: "bad zone",
		Unreadable: p.unreadable}
}

type refusalHub struct {
	*testHub
	cloud  *fakeCloudProvider
	tunnel *refusingTunnelProvider
	// github answers every call to GitHub; a test that leaves it alone gets 401. It is atomic because a connection a
	// handler cut off leaves nothing that orders its last read before the next answerGitHub.
	github atomic.Pointer[http.HandlerFunc]
}

func (h *refusalHub) answerGitHub(f http.HandlerFunc) { h.github.Store(&f) }

// newRefusalHub is a server every route below can be refused on: a secrets key, a public URL, a cloud provider
// and a tunnel provider that are fakes, and a GitHub that is one too.
func newRefusalHub(t *testing.T) *refusalHub {
	t.Helper()
	fake := &refusalHub{tunnel: &refusingTunnelProvider{&fakeTunnelProvider{}, http.StatusForbidden, false}}
	fake.answerGitHub(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*fake.github.Load())(w, r)
	}))
	t.Cleanup(github.Close)
	provider := &fakeCloudProvider{servers: map[string]cloud.Server{}}
	h := newTestHub(t, func(c *hub.Config) {
		c.PublicURL, c.InstallerURL = "https://hub.example.com", "https://hub.example.com/install.sh"
		c.GitHubAPIBase = github.URL
		c.CloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil }
		c.TunnelProviders = func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
			return fake.tunnel, nil
		}
		c.DeployTimeout = time.Second
	})
	installSecretsKey(t, h.st)
	fake.testHub, fake.cloud = h, provider
	return fake
}

// made posts payload, requires it to be accepted and returns the new row's id.
func (h *testHub) made(t *testing.T, method, path string, payload any) string {
	t.Helper()
	resp := h.do(method, path, h.actToken, payload)
	if resp.StatusCode >= http.StatusMultipleChoices {
		t.Fatalf("%s %s: status = %d, body = %s", method, path, resp.StatusCode, body(t, resp))
	}
	id, _ := decode[map[string]any](t, resp)["id"].(string)
	return id
}

type refusalCase struct {
	name, method, path string
	payload            any
	want               string
}

type object = map[string]any

func (h *testHub) refused(t *testing.T, c refusalCase) {
	t.Helper()
	resp := h.do(c.method, c.path, h.actToken, c.payload)
	status := resp.StatusCode
	if got := errorMessage(t, resp); status != http.StatusBadRequest || got != c.want {
		t.Errorf("status = %d, error = %q, want 400 %q", status, got, c.want)
	}
}

func TestRefusalsAnswer400WithTheirSentence(t *testing.T) {
	h := newRefusalHub(t)
	ctx := context.Background()

	shop, env := h.createEnv(t, "shop")
	other, _ := h.createEnv(t, "other")
	envs := "/api/projects/" + shop.ID + "/environments"
	apps := applicationsPath(shop.ID, env.ID)
	staging := decode[model.Environment](t, h.do("GET", envs+"/staging", h.readToken, nil)).ID
	image := func(extra object) object {
		app := object{"name": "web", "kind": "image", "source": object{"image": "nginx"}, "hosts": []string{"web-1"}}
		for k, v := range extra {
			app[k] = v
		}
		return app
	}
	appID := h.made(t, "POST", apps, image(nil))
	app := apps + "/" + appID
	h.made(t, "POST", apps, image(object{"name": "api"}))
	db := h.createDatabase(t, env, "appdb")
	target := h.createStorageTarget(t, "s3")
	if _, err := h.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: db.ID, EveryHours: 24, Keep: 3, TargetID: target.ID,
	}); err != nil {
		t.Fatalf("SetBackupSchedule: %v", err)
	}

	check := object{"name": "home", "url": "http://example.com"}
	h.made(t, "POST", "/api/checks", check)
	credential := object{"provider": "hetzner", "name": "prod", "token": "sk"}
	h.made(t, "POST", "/api/cloud/credentials", credential)

	key := githubAppKeyPEM(t)
	githubApp := object{"name": "gh", "kind": "github_app", "app_id": "1", "installation_id": "2",
		"private_key": key, "webhook_secret": "s"}
	sourceID := h.made(t, "POST", "/api/git-sources", githubApp)
	registry := object{"name": "reg", "server": "registry.example.com", "username": "u", "password": "p"}
	registryID := h.made(t, "POST", "/api/registries", registry)
	h.made(t, "POST", apps, image(object{"name": "cloned", "kind": "compose", "source_id": sourceID,
		"registry_id": registryID, "source": object{"url": "https://github.com/acme/shop", "branch": "main"}}))

	cloudflare := cloudflareCredentialBody("cf")
	h.made(t, "POST", "/api/tunnel-credentials", cloudflare)
	for _, name := range []string{"edge", "reached"} {
		if _, _, err := h.org.AddHost(ctx, name); err != nil {
			t.Fatalf("AddHost(%s): %v", name, err)
		}
	}

	cases := []refusalCase{
		{"project without a name", "POST", "/api/projects", object{"name": " "}, "store: project name is required"},
		{"project name taken", "POST", "/api/projects", object{"name": "shop"},
			`store: add project "shop": project "shop" already exists`},
		{"project renamed to a taken name", "PUT", "/api/projects/" + other.ID, object{"name": "shop"},
			`store: update project "` + other.ID + `": project "shop" already exists`},
		{"environment name taken", "POST", envs, object{"name": "production"},
			`store: add environment "production": environment "production" already exists in this project`},
		{"environment renamed to a taken name", "PUT", envs + "/staging", object{"name": "production"},
			`store: update environment "` + staging + `": environment "production" already exists in this project`},
		{"application name taken", "POST", apps, image(nil),
			`store: add application "web": application "web" already exists in this environment`},
		{"application renamed to a taken name", "PUT", app, image(object{"name": "api"}),
			`store: update application "` + appID + `": application "api" already exists in this environment`},
		{"application kind", "POST", apps, image(object{"name": "k", "kind": "nope"}),
			`store: "nope" is not an application kind`},
		{"base directory", "POST", apps, image(object{"base_dir": "../x"}),
			`base directory "../x" is not a path inside the repository`},
		{"watch path", "POST", apps, image(object{"watch_paths": []string{"../x"}}),
			`watch path "../x" is not a path inside the repository`},
		{"dockerfile", "POST", apps, image(object{"source": object{"dockerfile": "../x"}}),
			`dockerfile "../x" is not a path inside the repository`},
		{"builder", "POST", apps, image(object{"source": object{"builder": "a b"}}),
			`builder "a b" is not an image reference`},
		{"build host without a registry", "POST", apps, image(object{"name": "n", "build_host_id": "edge"}),
			"n builds on another host and has nowhere to push the image: a build host needs a registry"},
		{"build host that runs it", "POST", apps,
			image(object{"name": "n", "build_host_id": "web-1", "registry_id": registryID}),
			"n builds on a host it also runs on: the build host cannot also run the application"},

		{"storage secret", "POST", "/api/storage-targets", object{"name": "t"},
			"a storage target needs a secret access key"},
		{"storage endpoint", "POST", "/api/storage-targets",
			object{"name": "t", "secret_access_key": "k", "endpoint": "ftp://x"},
			`storage endpoint "ftp://x" is not http or https`},
		{"storage bucket", "POST", "/api/storage-targets",
			object{"name": "t", "secret_access_key": "k", "endpoint": "https://x"}, "a storage target needs a bucket"},
		{"storage name", "POST", "/api/storage-targets",
			object{"secret_access_key": "k", "endpoint": "https://x", "bucket": "b"},
			"store: storage target name is required"},
		{"storage name taken", "POST", "/api/storage-targets",
			object{"name": "s3", "secret_access_key": "k", "endpoint": "https://x", "bucket": "b"},
			`store: add storage target "s3": storage target "s3" already exists`},
		{"storage target in use", "DELETE", "/api/storage-targets/" + target.ID, nil,
			`store: delete storage target "` + target.ID + `": 1 backup(s) and schedule(s) still name it`},

		{"check name", "POST", "/api/checks", object{"url": "http://x"}, "store: check name is required"},
		{"check url", "POST", "/api/checks", object{"name": "c"}, "store: check url is required"},
		{"check interval", "POST", "/api/checks", object{"name": "c", "url": "http://x", "interval_seconds": 1},
			"store: check interval must be at least 10 seconds"},
		{"check timeout", "POST", "/api/checks", object{"name": "c", "url": "http://x", "timeout_seconds": -1},
			"store: check timeout must be at least 1 second"},
		{"check timeout over interval", "POST", "/api/checks",
			object{"name": "c", "url": "http://x", "interval_seconds": 10, "timeout_seconds": 10},
			"store: check timeout must be shorter than its interval"},
		{"check name taken", "POST", "/api/checks", check, `store: add check "home": check "home" already exists`},

		{"variable scope", "PUT", "/api/variables", object{"scope": "galaxy", "name": "A"},
			`"galaxy" is not a variable scope`},
		{"variable name", "PUT", "/api/variables", object{"scope": "organization", "name": "a b"},
			`store: "a b" is not a variable name`},
		{"grant role", "POST", "/api/projects/" + shop.ID + "/members", object{"user": "a@example.com", "role": "owner"},
			`not a role a grant can carry: "owner": use admin, operator or viewer`},

		{"cloud provider", "POST", "/api/cloud/credentials", object{"provider": "aws", "name": "n", "token": "t"},
			`store: "aws" is not a cloud provider`},
		{"cloud token", "POST", "/api/cloud/credentials", object{"provider": "hetzner", "name": "n"},
			"store: credential token is required"},
		{"cloud credential name taken", "POST", "/api/cloud/credentials", credential,
			`store: add cloud credential "prod": credential "prod" already exists`},

		{"app id", "POST", "/api/git-sources", object{"name": "g", "kind": "github_app", "app_id": "x"},
			`app id "x" is not a number: wrong git source kind`},
		{"private key", "POST", "/api/git-sources",
			object{"name": "g", "kind": "github_app", "app_id": "1", "installation_id": "2", "private_key": "x"},
			"github app: the private key is not PEM"},
		{"private key body", "POST", "/api/git-sources",
			object{"name": "g", "kind": "github_app", "app_id": "1", "installation_id": "2",
				"private_key": pemKey([]byte("junk"))},
			"github app: the private key is neither PKCS#1 nor PKCS#8"},
		{"private key algorithm", "POST", "/api/git-sources",
			object{"name": "g", "kind": "github_app", "app_id": "1", "installation_id": "2",
				"private_key": ecdsaKey(t)},
			"github app: the private key is not RSA"},
		{"webhook secret", "POST", "/api/git-sources",
			object{"name": "g", "kind": "github_app", "app_id": "1", "installation_id": "2", "private_key": key},
			"a webhook secret is required: wrong git source kind"},
		{"git source name taken", "POST", "/api/git-sources", githubApp,
			`store: add git source "gh": git source "gh" already exists`},
		{"git source in use", "DELETE", "/api/git-sources/" + sourceID, nil,
			"gh is used by 1 application(s): the git source is still in use"},
		{"registry", "POST", "/api/registries", object{"name": "r"},
			"a registry needs a server like registry.example.com, a username and a password: invalid registry credential"},
		{"registry name taken", "POST", "/api/registries", registry,
			`store: add registry "reg": registry "reg" already exists`},
		{"registry in use", "DELETE", "/api/registries/" + registryID, nil,
			"reg is used by 1 application(s): the registry is still in use"},

		{"tunnel provider", "POST", "/api/tunnel-credentials", object{"provider": "relay", "name": "r"},
			"only a cloudflare credential is added by hand; a relay's key is generated by attaching it: " +
				"wrong tunnel provider"},
		{"tunnel credential name taken", "POST", "/api/tunnel-credentials", cloudflare,
			`store: add tunnel credential "cf": tunnel credential "cf" already exists`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}
}

func pemKey(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func ecdsaKey(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	return pemKey(der)
}

// A failure that is not the caller's, behind a route that refuses requests, is a 500 that shows no cause; the
// cause goes to the log.
func TestAnUntypedFailureBehindARequestRouteIsALogged500(t *testing.T) {
	h := newRefusalHub(t)
	h.made(t, "POST", "/api/cloud/credentials", object{"provider": "hetzner", "name": "prod", "token": "sk"})
	h.made(t, "POST", "/api/projects", object{"name": "kept"})
	storetest.Exec(t, h.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$;
		CREATE TRIGGER fail_write BEFORE INSERT OR UPDATE ON projects FOR EACH ROW EXECUTE FUNCTION fail_write();
		CREATE TRIGGER fail_write BEFORE INSERT ON tunnel_credentials FOR EACH ROW EXECUTE FUNCTION fail_write()`)

	var logged bytes.Buffer
	server := httptest.NewServer(New(h.svc, testVersion, slog.New(slog.NewTextHandler(&logged, nil))))
	t.Cleanup(server.Close)
	h.server = server

	cases := []struct {
		name, method, path, cause string
		payload                   any
		cloud                     error
	}{
		{name: "store insert", method: "POST", path: "/api/projects", payload: object{"name": "shop"},
			cause: "disk on fire"},
		{name: "store update", method: "PUT", path: "/api/projects/kept", payload: object{"name": "renamed"},
			cause: "disk on fire"},
		{name: "wrapped by a service", method: "POST", path: "/api/tunnel-credentials",
			payload: cloudflareCredentialBody("cf"), cause: "disk on fire"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logged.Reset()
			h.cloud.createErr = c.cloud
			resp := h.do(c.method, c.path, h.actToken, c.payload)
			status := resp.StatusCode
			if got := errorMessage(t, resp); status != http.StatusInternalServerError || got != "internal error" {
				t.Errorf("status = %d, error = %q, want 500 internal error", status, got)
			}
			if !strings.Contains(logged.String(), c.cause) {
				t.Errorf("log = %q, want the cause %q", logged.String(), c.cause)
			}
		})
	}
}

// failingWrites makes every insert and update of the tables named fail, as a broken store would, and returns what
// the server logs from then on.
func (h *testHub) failingWrites(t *testing.T, tables ...string) *bytes.Buffer {
	t.Helper()
	storetest.Exec(t, h.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$`)
	for _, table := range tables {
		storetest.Exec(t, h.st, `CREATE TRIGGER fail_write BEFORE INSERT OR UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	}
	logged := &bytes.Buffer{}
	server := httptest.NewServer(New(h.svc, testVersion, slog.New(slog.NewTextHandler(logged, nil))))
	t.Cleanup(server.Close)
	h.server = server
	return logged
}

func TestChannelRouteRuleScheduleAndPageWrites(t *testing.T) {
	h := newTestHub(t)
	discord := func(name string) object {
		return object{"name": name, "kind": "discord", "config": object{"webhook_url": "https://example.com/h"}}
	}
	channel := decode[model.Channel](t, h.do("POST", "/api/channels", h.actToken, discord("ops"))).ID
	rule := func(extra object) object {
		r := object{"name": "cpu", "metric": "cpu_percent", "op": "gt", "severity": "warning", "threshold": 90}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	h.made(t, "POST", "/api/alert-rules", rule(nil))
	page := func(slug, title string, checks ...int64) object {
		return object{"slug": slug, "title": title, "checks": checks}
	}
	h.made(t, "POST", "/api/status-pages", page("one", "One"))
	second := decode[model.StatusPage](t, h.do("POST", "/api/status-pages", h.actToken, page("two", "Two")))
	pagePath := fmt.Sprintf("/api/status-pages/%d", second.ID)

	cases := []refusalCase{
		{"channel without a name", "POST", "/api/channels", discord(" "), "store: channel name is required"},
		{"channel kind", "POST", "/api/channels", object{"name": "c", "kind": "x"},
			`store: unknown channel kind "x"`},
		{"channel config", "POST", "/api/channels", object{"name": "c", "kind": "discord"},
			`store: channel kind "discord" requires config field "webhook_url"`},
		{"channel name taken", "POST", "/api/channels", discord("ops"),
			`store: add channel "ops": channel "ops" already exists`},
		{"route severity", "POST", "/api/routes", object{"channel_id": channel, "min_severity": "loud"},
			`store: unknown min_severity "loud"`},
		{"route to no channel", "POST", "/api/routes", object{"channel_id": 999, "min_severity": "info"},
			`channel 999: store: channel 999: not found`},
		{"rule without a name", "POST", "/api/alert-rules", rule(object{"name": " "}),
			"store: alert rule name is required"},
		{"rule metric", "POST", "/api/alert-rules", rule(object{"metric": "x"}),
			`invalid rule metric: unknown metric "x"`},
		{"rule op", "POST", "/api/alert-rules", rule(object{"op": "="}), `store: unknown op "="`},
		{"rule severity", "POST", "/api/alert-rules", rule(object{"severity": "loud"}),
			`store: unknown severity "loud"`},
		{"rule duration", "POST", "/api/alert-rules", rule(object{"for_seconds": -1}),
			"store: for_seconds cannot be negative"},
		{"rule name taken", "POST", "/api/alert-rules", rule(nil),
			`store: add alert rule "cpu": alert rule "cpu" already exists`},
		{"page without a slug", "POST", "/api/status-pages", page("", "T"), "store: status page slug is required"},
		{"page slug", "POST", "/api/status-pages", page("No!", "T"),
			"store: status page slug must be lowercase letters, digits and hyphens"},
		{"page without a title", "PUT", pagePath, page("two", ""), "store: status page title is required"},
		{"page check twice", "POST", "/api/status-pages", page("x", "X", 7, 7),
			`store: add status page "x": store: check 7 is listed twice`},
		{"page check missing", "PUT", pagePath, page("two", "Two", 7),
			fmt.Sprintf("store: update status page %d: store: one or more checks do not exist", second.ID)},
		{"page slug taken", "POST", "/api/status-pages", page("one", "T"),
			`store: add status page "one": status page "one" already exists`},
		{"page renamed to a taken slug", "PUT", pagePath, page("one", "T"),
			fmt.Sprintf(`store: update status page %d: status page "one" already exists`, second.ID)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}

	for _, c := range []refusalCase{
		{name: "rule for no host", method: "POST", path: "/api/alert-rules", payload: rule(object{"host": "nope"})},
		{name: "no such page", method: "PUT", path: "/api/status-pages/999", payload: page("z", "Z")},
	} {
		resp := h.do(c.method, c.path, h.actToken, c.payload)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", c.name, resp.StatusCode)
		}
	}

	logged := h.failingWrites(t, "channels", "routes", "alert_rules", "status_pages")
	for _, c := range []refusalCase{
		{name: "channel", method: "POST", path: "/api/channels", payload: discord("new")},
		{name: "route", method: "POST", path: "/api/routes",
			payload: object{"channel_id": channel, "min_severity": "info"}},
		{name: "alert rule", method: "POST", path: "/api/alert-rules", payload: rule(object{"name": "new"})},
		{name: "new status page", method: "POST", path: "/api/status-pages", payload: page("new", "N")},
		{name: "status page", method: "PUT", path: pagePath, payload: page("two", "Again")},
	} {
		t.Run("failing store: "+c.name, func(t *testing.T) {
			logged.Reset()
			resp := h.do(c.method, c.path, h.actToken, c.payload)
			status := resp.StatusCode
			if got := errorMessage(t, resp); status != http.StatusInternalServerError || got != "internal error" {
				t.Errorf("status = %d, error = %q, want 500 internal error", status, got)
			}
			if !strings.Contains(logged.String(), "disk on fire") {
				t.Errorf("log = %q, want the cause", logged.String())
			}
		})
	}
}

// A duplicate that gets past the read before the insert is refused by the constraint, and reads the same.
func TestANameTakenByARaceIsStillARefusal(t *testing.T) {
	h := newTestHub(t)
	storetest.Exec(t, h.st, `CREATE FUNCTION taken() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE unique_violation USING CONSTRAINT = TG_ARGV[0]; END $$`)
	for table, constraint := range map[string]string{"channels": "channels_org_id_name_key",
		"alert_rules": "alert_rules_org_name_key", "status_pages": "status_pages_slug_key"} {
		storetest.Exec(t, h.st, `CREATE TRIGGER taken BEFORE INSERT OR UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION taken('`+constraint+`')`)
	}
	for _, c := range []refusalCase{
		{"channel", "POST", "/api/channels", object{"name": "ops", "kind": "discord",
			"config": object{"webhook_url": "https://example.com/h"}},
			`store: add channel "ops": channel "ops" already exists`},
		{"alert rule", "POST", "/api/alert-rules", object{"name": "cpu", "metric": "cpu_percent", "op": "gt",
			"severity": "warning"}, `store: add alert rule "cpu": alert rule "cpu" already exists`},
		{"status page", "POST", "/api/status-pages", object{"slug": "one", "title": "One"},
			`store: add status page "one": status page "one" already exists`},
	} {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}
}
