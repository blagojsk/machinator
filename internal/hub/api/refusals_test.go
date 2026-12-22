package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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
	status int
}

func (p *refusingTunnelProvider) CreateTunnel(context.Context, string) (tunnel.Tunnel, error) {
	return tunnel.Tunnel{}, &tunnel.Error{Provider: "cloudflare", Status: p.status, Message: "bad zone"}
}

type refusalHub struct {
	*testHub
	cloud  *fakeCloudProvider
	tunnel *refusingTunnelProvider
	// github answers every call to GitHub; a test that leaves it alone gets 401.
	github http.HandlerFunc
}

// newRefusalHub is a server every route below can be refused on: a secrets key, a public URL, a cloud provider
// and a tunnel provider that are fakes, and a GitHub that is one too.
func newRefusalHub(t *testing.T) *refusalHub {
	t.Helper()
	fake := &refusalHub{tunnel: &refusingTunnelProvider{&fakeTunnelProvider{}, http.StatusForbidden}}
	fake.github = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fake.github(w, r) }))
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

func TestRefusalsAnswer400WithTheirSentence(t *testing.T) {
	h := newRefusalHub(t)
	ctx := context.Background()

	shop, env := h.createEnv(t, "shop")
	other, _ := h.createEnv(t, "other")
	long, longEnv := h.createEnv(t, strings.Repeat("a", 50))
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
	task := object{"name": "nightly", "argv": []string{"true"}, "schedule": "every 1h"}
	h.made(t, "POST", app+"/tasks", task)
	h.made(t, "POST", app+"/domains", object{"domain": "a.example.com", "host": "web-1", "port": 80})
	h.made(t, "POST", app+"/domains", object{"domain": "b.example.com", "host": "web-1", "redirect_to": "a.example.com"})

	db := h.createDatabase(t, env, "appdb")
	dbs := dbPath(env, "")
	spare := h.createStorageTarget(t, "spare")
	target := h.createStorageTarget(t, "s3")
	schedule := dbPath(env, "/"+db.ID+"/schedule")
	h.made(t, "POST", schedule, object{"every_hours": 24, "keep": 3, "target": target.ID})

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

	runbook := object{"name": "restart", "steps": []object{{"kind": "restart_unit", "host": "web-1", "unit": "x"}}}
	h.made(t, "POST", "/api/runbooks", runbook)
	second := h.made(t, "POST", "/api/runbooks",
		object{"name": "second", "steps": []object{{"kind": "restart_unit", "host": "web-1", "unit": "x"}}})

	// The cloned application takes previews, on a host that serves a wildcard domain.
	clonedID := ""
	for _, a := range decode[[]model.Application](t, h.do("GET", apps, h.readToken, nil)) {
		if a.Name == "cloned" {
			clonedID = a.ID
		}
	}
	if err := h.org.SetHostWildcard(ctx, h.host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := h.org.SetHostProxy(ctx, h.host.ID, true, "ops@example.com"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	h.made(t, "PUT", apps+"/"+clonedID+"/previews/settings", object{"enabled": true, "host": "web-1"})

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
		{"task name taken", "POST", app + "/tasks", task,
			`store: add task "nightly": task "nightly" already exists on this application`},
		{"ref", "POST", app + "/deploy", object{"ref": "a b"},
			`"a b" is not a branch, a tag or a commit: invalid ref`},
		{"redirect to itself", "POST", app + "/domains",
			object{"domain": "a.example.com", "host": "web-1", "redirect_to": "a.example.com"},
			"a.example.com cannot redirect to itself"},
		{"redirect loop", "POST", app + "/domains",
			object{"domain": "a.example.com", "host": "web-1", "redirect_to": "b.example.com"},
			"a.example.com cannot redirect to b.example.com: it would loop back to a.example.com"},
		{"domain port", "POST", app + "/domains", object{"domain": "c.example.com", "host": "web-1", "port": -1},
			"port -1 is not a port the service could listen on: invalid port"},
		{"domain host", "POST", app + "/domains", object{"domain": "c.example.com", "host": "edge", "port": 80},
			"edge is not one of web's hosts: the application does not run on that host"},

		{"database engine", "POST", dbs, object{"name": "d", "engine": "oracle", "host": "web-1"},
			`"oracle" is not a database engine: use postgresql, mysql, mariadb, redis`},
		{"database name", "POST", dbs, object{"name": "A-b", "engine": "redis", "host": "web-1"},
			`"A-b" is not a database name: use lower-case letters, digits and _, starting with a letter`},
		{"database version", "POST", dbs, object{"name": "d", "engine": "redis", "host": "web-1", "version": "a b"},
			`"a b" is not an image tag`},
		{"database public_port", "POST", dbs,
			object{"name": "d", "engine": "redis", "host": "web-1", "public_port": 70000}, "70000 is not a port"},
		{"database compose name", "POST", dbPath(longEnv, ""), object{"name": "d", "engine": "redis", "host": "web-1"},
			`compose project name "` + long.Name + `-production-db-00000000" is not usable: the project, environment ` +
				"and application names must be lower-case letters, digits, - and _, and the four together must fit " +
				"in 63 characters"},
		{"database name taken", "POST", dbs, object{"name": "appdb", "engine": "redis", "host": "web-1"},
			`store: add database "appdb": database "appdb" already exists in this environment`},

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
		{"schedule every_hours", "POST", schedule, object{"keep": 1, "target": spare.ID},
			"store: a backup schedule runs at least once every hour"},
		{"schedule at_minute", "POST", schedule,
			object{"every_hours": 1, "at_minute": 60, "keep": 1, "target": spare.ID},
			"store: 60 is not a minute of the hour"},
		{"schedule keep", "POST", schedule, object{"every_hours": 1, "target": spare.ID},
			"store: a backup schedule keeps at least one backup"},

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
		{"server name taken", "POST", "/api/cloud/servers", object{"credential": "prod", "name": "web-1"},
			`store: add host "web-1": host "web-1" already exists`},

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
		{"installation refused", "POST", apps + "/" + clonedID + "/previews", object{"pull_request": 1},
			"github app: installation 2: 401 Unauthorized"},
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
		{"provider refuses the tunnel", "POST", "/api/hosts/edge/tunnel", object{"credential": "cf"},
			"cloudflare: bad zone (status 403)"},
		{"relay for itself", "POST", "/api/hosts/edge/tunnel", object{"relay": "edge"},
			"edge cannot relay for itself: the host cannot relay"},
		{"relay without a proxy", "POST", "/api/hosts/reached/tunnel", object{"relay": "edge"},
			"edge serves nothing until its proxy is on: the host cannot relay"},
		{"no tunnel", "DELETE", "/api/hosts/edge/tunnel", nil, "edge is not reached through a tunnel: the host has no tunnel"},

		{"runbook name taken", "POST", "/api/runbooks", runbook,
			`store: add runbook "restart": runbook "restart" already exists`},
		{"runbook renamed to a taken name", "PUT", "/api/runbooks/" + second, runbook,
			`store: update runbook "` + second + `": runbook "restart" already exists`},
	}
	refused := func(t *testing.T, c refusalCase) {
		t.Helper()
		resp := h.do(c.method, c.path, h.actToken, c.payload)
		status := resp.StatusCode
		if got := errorMessage(t, resp); status != http.StatusBadRequest || got != c.want {
			t.Errorf("status = %d, error = %q, want 400 %q", status, got, c.want)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { refused(t, c) })
	}

	t.Run("provider refuses the server", func(t *testing.T) {
		h.cloud.createErr = &cloud.Error{Provider: "hetzner", Status: http.StatusUnprocessableEntity, Message: "no size"}
		defer func() { h.cloud.createErr = nil }()
		refused(t, refusalCase{method: "POST", path: "/api/cloud/servers",
			payload: object{"credential": "prod", "name": "new"}, want: "hetzner: no size (status 422)"})
	})

	t.Run("tunnel credential in use", func(t *testing.T) {
		relayed := h.do("POST", "/api/hosts/web-1/proxy", h.actToken, object{"enabled": true})
		relayed.Body.Close()
		h.made(t, "POST", "/api/hosts/reached/tunnel", object{"relay": "web-1"})
		creds := decode[[]model.TunnelCredential](t, h.do("GET", "/api/tunnel-credentials", h.readToken, nil))
		for _, cred := range creds {
			if cred.Provider == model.RelayTunnel {
				refused(t, refusalCase{method: "DELETE", path: "/api/tunnel-credentials/" + cred.ID,
					want: `the tunnel credential is still in use: store: delete tunnel credential "` + cred.ID +
						`": it still reaches reached`})
				return
			}
		}
		t.Fatal("no relay credential")
	})

	t.Run("nothing to restore", func(t *testing.T) {
		backup := h.made(t, "POST", dbPath(env, "/"+db.ID+"/backup"), object{"target": target.ID})
		storetest.Exec(t, h.st, `UPDATE backups SET status = 'failed' WHERE id = $1`, backup)
		refused(t, refusalCase{method: "POST", path: "/api/backups/" + backup + "/restore",
			want: "backup " + backup + " is failed: the backup has nothing to restore"})
	})

	t.Run("no storage target named", func(t *testing.T) {
		fresh := h.createDatabase(t, env, "fresh")
		refused(t, refusalCase{method: "POST", path: dbPath(env, "/"+fresh.ID+"/backup"),
			want: "no storage target: name one of the 2 configured"})
	})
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

func TestAHubWithoutAPublicURLRefusesToProvision(t *testing.T) {
	h := newTestHub(t)
	resp := h.do("POST", "/api/cloud/servers", h.actToken, object{"credential": "c", "name": "n"})
	want := "hub: MACHINATOR_HUB_PUBLIC_URL (or --public-url) is required to provision a server"
	status := resp.StatusCode
	if got := errorMessage(t, resp); status != http.StatusBadRequest || got != want {
		t.Errorf("status = %d, error = %q, want 400 %q", status, got, want)
	}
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
		{name: "provider unreachable", method: "POST", path: "/api/cloud/servers",
			payload: object{"credential": "prod", "name": "new"},
			cloud:   errors.New("cloud: request: dial tcp 10.0.0.1: refused"), cause: "dial tcp 10.0.0.1"},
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

// A provider's own rate limit or server failure is a 502 a caller may retry, never a refusal of the request.
func TestAProviderOutageIsA502(t *testing.T) {
	h := newRefusalHub(t)
	h.made(t, "POST", "/api/tunnel-credentials", cloudflareCredentialBody("cf"))
	if _, _, err := h.org.AddHost(context.Background(), "edge"); err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		h.tunnel.status = status
		resp := h.do("POST", "/api/hosts/edge/tunnel", h.actToken, object{"credential": "cf"})
		got := resp.StatusCode
		want := fmt.Sprintf("cloudflare: bad zone (status %d)", status)
		if msg := errorMessage(t, resp); got != http.StatusBadGateway || !strings.HasSuffix(msg, want) {
			t.Errorf("tunnel %d: status = %d, error = %q, want 502 ending %q", status, got, msg, want)
		}
	}
}

// GitHub's refusal is the caller's to fix, its rate limit or server failure is a 502, and anything else is a logged
// 500 whose log holds neither the token nor a word of the answer.
func TestAGitHubFailureIsSortedByWhoseItIs(t *testing.T) {
	h := newRefusalHub(t)
	ctx := context.Background()
	shop, env := h.createEnv(t, "shop")
	apps := applicationsPath(shop.ID, env.ID)
	source := h.made(t, "POST", "/api/git-sources", object{"name": "gh", "kind": "github_app", "app_id": "1",
		"installation_id": "2", "private_key": githubAppKeyPEM(t), "webhook_secret": "s"})
	app := h.made(t, "POST", apps, object{"name": "cloned", "kind": "compose", "source_id": source,
		"hosts": []string{"web-1"}, "source": object{"url": "https://github.com/acme/shop", "branch": "main"}})
	if err := h.org.SetHostWildcard(ctx, h.host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := h.org.SetHostProxy(ctx, h.host.ID, true, "ops@example.com"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	h.made(t, "PUT", apps+"/"+app+"/previews/settings", object{"enabled": true, "host": "web-1"})

	var logged bytes.Buffer
	server := httptest.NewServer(New(h.svc, testVersion, slog.New(slog.NewTextHandler(&logged, nil))))
	t.Cleanup(server.Close)
	h.server = server

	const token, ok = `{"token":"ghs_SECRET"}`, http.StatusOK
	cases := []struct {
		name            string
		mint            int
		minted          string
		read            int
		answer          string
		status          int
		says            string
		cutMint, cutGet bool
	}{
		{name: "installation rate limited", mint: 429, status: 502, says: "installation 2: 429 Too Many Requests"},
		{name: "installation failing", mint: 503, status: 502, says: "installation 2: 503 Service Unavailable"},
		{name: "installation unreachable", cutMint: true, status: 500},
		{name: "installation answer unreadable", mint: ok, minted: `{"token":ghs_SECRET}`, status: 500},
		{name: "no token in the answer", mint: ok, minted: `{}`, status: 500},
		{name: "read forbidden", mint: ok, minted: token, read: 403, status: 400, says: "github answered 403 Forbidden"},
		{name: "read rate limited", mint: ok, minted: token, read: 429, status: 502,
			says: "github answered 429 Too Many Requests"},
		{name: "read failing", mint: ok, minted: token, read: 500, status: 502,
			says: "github answered 500 Internal Server Error"},
		{name: "read cut off", mint: ok, minted: token, cutGet: true, status: 500},
		{name: "read unreadable", mint: ok, minted: token, read: ok, answer: `BODY_SECRET`, status: 500},
		{name: "read of the wrong shape", mint: ok, minted: token, read: ok,
			answer: `{"number":99999999999999999999}`, status: 500},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			logged.Reset()
			h.github = func(w http.ResponseWriter, r *http.Request) {
				status, body, cut := c.read, c.answer, c.cutGet
				if r.Method == http.MethodPost {
					status, body, cut = c.mint, c.minted, c.cutMint
				}
				if cut {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
			}
			resp := h.do("POST", apps+"/"+app+"/previews", h.actToken, object{"pull_request": 1})
			status := resp.StatusCode
			got := errorMessage(t, resp)
			if status != c.status {
				t.Errorf("status = %d, error = %q, want %d", status, got, c.status)
			}
			if c.status == http.StatusInternalServerError {
				if got != "internal error" || !strings.Contains(logged.String(), "github app: ") {
					t.Errorf("error = %q, log = %q, want a logged internal error", got, logged.String())
				}
			} else if got != "github app: "+c.says {
				t.Errorf("error = %q, want %q", got, "github app: "+c.says)
			}
			for _, secret := range []string{"SECRET", "99999999999999999999", "Bearer"} {
				if strings.Contains(logged.String()+got, secret) {
					t.Errorf("%q reached the log or the answer: %s %s", secret, logged.String(), got)
				}
			}
		})
	}
}
