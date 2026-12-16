package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// caddyfileHeader is the one line Caddyfile writes into every file it
// renders, regardless of the route set.
const caddyfileHeader = "# Written by machinator. Every change is a whole file: edit the domains, not this.\n"

func TestCaddyfile(t *testing.T) {
	tests := []struct {
		name  string
		email string
		spec  []model.ProxyRoute
		want  string
	}{
		{
			name: "a public TLS route is a bare site address",
			spec: []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: true}},
			want: caddyfileHeader +
				"\napp.example.com {\n\treverse_proxy web:8080\n}\n",
		},
		{
			name:  "an email produces a global block naming it",
			email: "ops@example.com",
			spec:  []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: true}},
			want: caddyfileHeader +
				"\n{\n\temail \"ops@example.com\"\n}\n" +
				"\napp.example.com {\n\treverse_proxy web:8080\n}\n",
		},
		{
			name: "tls false serves plain http",
			spec: []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: false}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://app.example.com {\n\treverse_proxy web:8080\n}\n",
		},
		{
			name: "a bare name with no dot is never public, however tls reads",
			spec: []model.ProxyRoute{{Domain: "webserver", Service: "web", Port: 80, TLS: true}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://webserver {\n\treverse_proxy web:80\n}\n",
		},
		{
			name: ".local is never public",
			spec: []model.ProxyRoute{{Domain: "printer.local", Service: "web", Port: 80, TLS: true}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://printer.local {\n\treverse_proxy web:80\n}\n",
		},
		{
			name: ".internal is never public",
			spec: []model.ProxyRoute{{Domain: "db.internal", Service: "web", Port: 80, TLS: true}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://db.internal {\n\treverse_proxy web:80\n}\n",
		},
		{
			name: "a relayed route names the socket a reverse tunnel is bound to",
			spec: []model.ProxyRoute{{Domain: "nat.example.com", Upstream: model.RelayUpstream("ab12cd34"), TLS: true}},
			want: caddyfileHeader +
				"\nnat.example.com {\n\treverse_proxy unix//relay/ab12cd34.sock\n}\n",
		},
		{
			name: "a relayed route is served over plain http when its domain is not public",
			spec: []model.ProxyRoute{{Domain: "nat.internal", Upstream: model.RelayUpstream("ab12cd34"), TLS: true}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://nat.internal {\n\treverse_proxy unix//relay/ab12cd34.sock\n}\n",
		},
		{
			name: ".orb.local is never public",
			spec: []model.ProxyRoute{{Domain: "box.orb.local", Service: "web", Port: 80, TLS: true}},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://box.orb.local {\n\treverse_proxy web:80\n}\n",
		},
		{
			name: "nothing served over tls turns auto_https off",
			spec: []model.ProxyRoute{
				{Domain: "a.example.com", Service: "web", Port: 80, TLS: false},
				{Domain: "b.example.com", Service: "api", Port: 81, TLS: false},
			},
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\nhttp://a.example.com {\n\treverse_proxy web:80\n}\n" +
				"\nhttp://b.example.com {\n\treverse_proxy api:81\n}\n",
		},
		{
			name: "a mix of secure and plain routes never turns auto_https off",
			spec: []model.ProxyRoute{
				{Domain: "a.example.com", Service: "web", Port: 80, TLS: true},
				{Domain: "b.example.com", Service: "api", Port: 81, TLS: false},
			},
			want: caddyfileHeader +
				"\na.example.com {\n\treverse_proxy web:80\n}\n" +
				"\nhttp://b.example.com {\n\treverse_proxy api:81\n}\n",
		},
		{
			name: "a redirect renders a 308 with the scheme of its target's own route",
			spec: []model.ProxyRoute{
				{Domain: "example.com", Service: "web", Port: 8080, TLS: true},
				{Domain: "www.example.com", RedirectTo: "example.com", TLS: true},
			},
			want: caddyfileHeader +
				"\nexample.com {\n\treverse_proxy web:8080\n}\n" +
				"\nwww.example.com {\n\tredir https://example.com{uri} 308\n}\n",
		},
		{
			// The target is not in this host's own route set -- it is
			// served elsewhere -- so the scheme comes from RedirectTLS, the
			// hub's own answer, rather than from guessing at the name.
			name: "a redirect to a target on another host uses RedirectTLS, not a guess from the name",
			spec: []model.ProxyRoute{
				{Domain: "www.example.com", RedirectTo: "example.com", RedirectTLS: false, TLS: true},
			},
			want: caddyfileHeader +
				"\nwww.example.com {\n\tredir http://example.com{uri} 308\n}\n",
		},
		{
			name: "a redirect to a public target on another host still redirects over https",
			spec: []model.ProxyRoute{
				{Domain: "www.example.com", RedirectTo: "example.com", RedirectTLS: true, TLS: true},
			},
			want: caddyfileHeader +
				"\nwww.example.com {\n\tredir https://example.com{uri} 308\n}\n",
		},
		{
			name: "an empty route set renders the placeholder",
			spec: nil,
			want: caddyfileHeader +
				"\n{\n\tauto_https off\n}\n" +
				"\n:80 {\n\trespond \"machinator: no route for this host\" 404\n}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Caddyfile(model.ProxySpec{Email: tt.email, Routes: tt.spec})
			if err != nil {
				t.Fatalf("Caddyfile() error = %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("Caddyfile() =\n%q\nwant\n%q", string(got), tt.want)
			}
		})
	}
}

// TestCaddyfileSortsRoutesByDomain checks that the route set is sorted before
// it is rendered, so the file -- and therefore its hash -- does not depend on
// the order the hub happened to read the routes in.
func TestCaddyfileSortsRoutesByDomain(t *testing.T) {
	alpha := model.ProxyRoute{Domain: "alpha.example.com", Service: "web", Port: 80, TLS: true}
	zebra := model.ProxyRoute{Domain: "zebra.example.com", Service: "api", Port: 81, TLS: true}

	forward, err := Caddyfile(model.ProxySpec{Routes: []model.ProxyRoute{alpha, zebra}})
	if err != nil {
		t.Fatalf("Caddyfile() error = %v", err)
	}
	backward, err := Caddyfile(model.ProxySpec{Routes: []model.ProxyRoute{zebra, alpha}})
	if err != nil {
		t.Fatalf("Caddyfile() error = %v", err)
	}
	if string(forward) != string(backward) {
		t.Errorf("Caddyfile() depends on input order:\nforward:  %q\nbackward: %q", forward, backward)
	}
	if i, j := strings.Index(string(forward), "alpha.example.com"), strings.Index(string(forward), "zebra.example.com"); i < 0 || j < 0 || i > j {
		t.Errorf("Caddyfile() = %q, want alpha.example.com before zebra.example.com", forward)
	}
}

// TestConfigureRejectsInvalidSpecBeforeRunningAnything checks that every way
// a route set could not have been written by the hub is refused before the
// Caddyfile is written or a single Runner call is made.
func TestConfigureRejectsInvalidSpecBeforeRunningAnything(t *testing.T) {
	tests := []struct {
		name       string
		routes     []model.ProxyRoute
		wantErrSub string
	}{
		{
			name:       "invalid domain",
			routes:     []model.ProxyRoute{{Domain: "UPPER.example.com", Service: "web", Port: 80}},
			wantErrSub: "is not a hostname",
		},
		{
			name: "a domain duplicated in one route set",
			routes: []model.ProxyRoute{
				{Domain: "dup.example.com", Service: "web", Port: 80},
				{Domain: "dup.example.com", Service: "api", Port: 81},
			},
			wantErrSub: "appears twice",
		},
		{
			name:       "invalid service name",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Service: "Not Valid", Port: 80}},
			wantErrSub: "is not a compose service",
		},
		{
			name:       "an upstream no hub composes",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Upstream: "http://10.0.0.1:8080"}},
			wantErrSub: "is not a relayed address",
		},
		{
			name:       "an upstream naming a socket outside the relay's own directory",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Upstream: "unix//etc/passwd"}},
			wantErrSub: "is not a relayed address",
		},
		{
			name:       "port zero",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Service: "web", Port: 0}},
			wantErrSub: "is not a port",
		},
		{
			name:       "port out of range",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Service: "web", Port: 70000}},
			wantErrSub: "is not a port",
		},
		{
			name:       "invalid compose project",
			routes:     []model.ProxyRoute{{Domain: "a.example.com", Service: "web", Port: 80, Project: "Not Valid"}},
			wantErrSub: "is not usable",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			c := New(fake, root)

			_, err := c.Configure(context.Background(), model.ProxySpec{Enabled: true, Routes: tt.routes})
			if err == nil {
				t.Fatal("Configure() error = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tt.wantErrSub) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErrSub)
			}
			if len(fake.calls) != 0 {
				t.Fatalf("calls = %d, want 0: an invalid spec must never run anything", len(fake.calls))
			}
			if _, err := os.Stat(c.CaddyfilePath()); !os.IsNotExist(err) {
				t.Errorf("Caddyfile exists at %s, want it never written", c.CaddyfilePath())
			}
		})
	}
}

func TestConfigureCreatesContainerOnFirstRun(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRunner()
	fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
		"Error: No such container: "+ContainerName, errors.New("exit status 1"))

	c := New(fake, root)
	spec := model.ProxySpec{
		Enabled: true,
		Routes:  []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: true}},
	}

	result, err := c.Configure(context.Background(), spec)
	if err != nil {
		t.Fatalf("Configure() error = %v", err)
	}

	wantBody := caddyfileHeader + "\napp.example.com {\n\treverse_proxy web:8080\n}\n"
	gotBody, err := os.ReadFile(c.CaddyfilePath())
	if err != nil {
		t.Fatalf("read Caddyfile: %v", err)
	}
	if string(gotBody) != wantBody {
		t.Errorf("Caddyfile = %q, want %q", gotBody, wantBody)
	}

	sum := sha256.Sum256([]byte(wantBody))
	if want := hex.EncodeToString(sum[:]); result.Hash != want {
		t.Errorf("Hash = %q, want the sha256 of exactly the bytes written, %q", result.Hash, want)
	}

	wantCalls := []wantCall{
		{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
		{"docker", []string{"run", "-d",
			"--name", ContainerName,
			"--restart", "unless-stopped",
			"-p", "80:80",
			"-p", "443:443",
			"-v", DataVolume + ":/data",
			"-v", c.CaddyfilePath() + ":" + ConfigPath + ":ro",
			"-v", model.RelaySocketDir + ":" + model.RelaySocketMount,
			Image}},
	}
	assertCalls(t, fake.calls, wantCalls)
}

func TestConfigureReloadsAnExistingContainer(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRunner()
	c := New(fake, root)
	fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
		Image+"|true|"+c.CaddyfilePath()+" "+model.RelaySocketDir+" ", nil)

	spec := model.ProxySpec{
		Enabled: true,
		Routes:  []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: true}},
	}
	if _, err := c.Configure(context.Background(), spec); err != nil {
		t.Fatalf("Configure() error = %v", err)
	}

	wantCalls := []wantCall{
		{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
		{"docker", []string{"exec", ContainerName, "caddy", "reload", "--config", ConfigPath, "--adapter", "caddyfile"}},
	}
	assertCalls(t, fake.calls, wantCalls)
}

// TestConfigureReplacesContainerFromWrongImageOrMount checks that a container
// this agent did not just start -- wrong image, or missing the bind mount --
// is torn down and recreated rather than reused, since neither can be
// changed by a reload.
func TestConfigureReplacesContainerFromWrongImageOrMount(t *testing.T) {
	tests := []struct {
		name       string
		inspectOut func(caddyfilePath string) string
	}{
		{
			name:       "created from a different image",
			inspectOut: func(p string) string { return "nginx:latest|true|" + p + " " },
		},
		{
			name:       "missing the Caddyfile mount",
			inspectOut: func(p string) string { return Image + "|true|/etc/other/path " },
		},
		{
			// A container an older agent created, before the proxy mounted the
			// directory a relayed socket is bound in: it cannot reach one, and
			// a mount cannot be added to a container that already exists.
			name:       "missing the relay socket mount",
			inspectOut: func(p string) string { return Image + "|true|" + p + " " },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fake := newFakeRunner()
			c := New(fake, root)
			fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
				tt.inspectOut(c.CaddyfilePath()), nil)

			spec := model.ProxySpec{
				Enabled: true,
				Routes:  []model.ProxyRoute{{Domain: "app.example.com", Service: "web", Port: 8080, TLS: true}},
			}
			if _, err := c.Configure(context.Background(), spec); err != nil {
				t.Fatalf("Configure() error = %v", err)
			}

			wantCalls := []wantCall{
				{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
				{"docker", []string{"rm", "-f", ContainerName}},
				{"docker", []string{"run", "-d",
					"--name", ContainerName,
					"--restart", "unless-stopped",
					"-p", "80:80",
					"-p", "443:443",
					"-v", DataVolume + ":/data",
					"-v", c.CaddyfilePath() + ":" + ConfigPath + ":ro",
					"-v", model.RelaySocketDir + ":" + model.RelaySocketMount,
					Image}},
			}
			assertCalls(t, fake.calls, wantCalls)
		})
	}
}

// TestConfigureConnectsNetworks checks that the proxy is joined to every
// distinct compose network the route set reaches into, that a network it is
// already on is left alone, and that a network which does not exist yet is a
// note in the log rather than a failure.
func TestConfigureConnectsNetworks(t *testing.T) {
	root := t.TempDir()
	fake := newFakeRunner()
	c := New(fake, root)
	fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
		Image+"|true|"+c.CaddyfilePath()+" "+model.RelaySocketDir+" ", nil)

	const networkFormat = `{{range .Containers}}{{.Name}} {{end}}`
	fake.respond(dockerKey("network", "inspect", "--format", networkFormat, "proja_default"),
		ContainerName+" other ", nil)
	fake.respond(dockerKey("network", "inspect", "--format", networkFormat, "projb_default"),
		"other ", nil)
	fake.respond(dockerKey("network", "inspect", "--format", networkFormat, "projc_default"),
		"", errors.New("exit status 1"))

	spec := model.ProxySpec{
		Enabled: true,
		Routes: []model.ProxyRoute{
			{Domain: "a.example.com", Service: "web", Port: 80, TLS: true, Project: "proja"},
			{Domain: "b.example.com", Service: "web", Port: 81, TLS: true, Project: "proja"},
			{Domain: "c.example.com", Service: "web", Port: 82, TLS: true, Project: "projb"},
			{Domain: "d.example.com", Service: "web", Port: 83, TLS: true, Project: "projc"},
		},
	}
	result, err := c.Configure(context.Background(), spec)
	if err != nil {
		t.Fatalf("Configure() error = %v, want nil: a missing network is a note, not a failure", err)
	}

	wantCalls := []wantCall{
		{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
		{"docker", []string{"network", "inspect", "--format", networkFormat, "proja_default"}},
		{"docker", []string{"network", "inspect", "--format", networkFormat, "projb_default"}},
		{"docker", []string{"network", "connect", "projb_default", ContainerName}},
		{"docker", []string{"network", "inspect", "--format", networkFormat, "projc_default"}},
		{"docker", []string{"exec", ContainerName, "caddy", "reload", "--config", ConfigPath, "--adapter", "caddyfile"}},
	}
	assertCalls(t, fake.calls, wantCalls)

	if !strings.Contains(result.Log, "projc_default does not exist yet") {
		t.Errorf("Log = %q, want it to carry a note about the missing network", result.Log)
	}
}

func TestConfigureDisabledRemovesTheContainer(t *testing.T) {
	t.Run("a container exists", func(t *testing.T) {
		root := t.TempDir()
		fake := newFakeRunner()
		c := New(fake, root)
		fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
			Image+"|true|"+c.CaddyfilePath()+" "+model.RelaySocketDir+" ", nil)

		result, err := c.Configure(context.Background(), model.ProxySpec{Enabled: false})
		if err != nil {
			t.Fatalf("Configure() error = %v", err)
		}

		wantCalls := []wantCall{
			{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
			{"docker", []string{"rm", "-f", ContainerName}},
		}
		assertCalls(t, fake.calls, wantCalls)
		if result.Hash != "" {
			t.Errorf("Hash = %q, want empty: turning the proxy off writes no Caddyfile", result.Hash)
		}
		if _, err := os.Stat(c.CaddyfilePath()); !os.IsNotExist(err) {
			t.Errorf("Caddyfile exists at %s, want it never written", c.CaddyfilePath())
		}
	})

	t.Run("no container to remove", func(t *testing.T) {
		root := t.TempDir()
		fake := newFakeRunner()
		c := New(fake, root)
		fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
			"Error: No such container: "+ContainerName, errors.New("exit status 1"))

		if _, err := c.Configure(context.Background(), model.ProxySpec{Enabled: false}); err != nil {
			t.Fatalf("Configure() error = %v", err)
		}

		wantCalls := []wantCall{
			{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
		}
		assertCalls(t, fake.calls, wantCalls)
	})

	// A daemon that cannot be reached at all is not the same answer as "no
	// such container": treating it as absence would report success while the
	// existing proxy, if any, is left running.
	t.Run("the daemon cannot be reached", func(t *testing.T) {
		root := t.TempDir()
		fake := newFakeRunner()
		c := New(fake, root)
		fake.respond(dockerKey("container", "inspect", "--format", inspectFormat, ContainerName),
			"Cannot connect to the Docker daemon", errors.New("exit status 1"))

		_, err := c.Configure(context.Background(), model.ProxySpec{Enabled: false})
		if err == nil {
			t.Fatal("Configure() error = nil, want the inspect failure")
		}

		wantCalls := []wantCall{
			{"docker", []string{"container", "inspect", "--format", inspectFormat, ContainerName}},
		}
		assertCalls(t, fake.calls, wantCalls)
	})
}

// fakeCall is one invocation the fakeRunner recorded, in the order it ran.
type fakeCall struct {
	name string
	args []string
}

// fakeMatch is one canned response, tried in registration order against the
// joined argv of a call.
type fakeMatch struct {
	substr string
	output string
	err    error
}

// fakeRunner is a Runner driven by canned responses matched on a substring of
// the joined "name args..." line, in the shape internal/deploy's own test
// fake uses; a call matching none of them gets empty output and no error, so
// a test only has to program the calls it cares about.
type fakeRunner struct {
	calls   []fakeCall
	matches []fakeMatch
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{}
}

func (f *fakeRunner) respond(substr, output string, err error) {
	f.matches = append(f.matches, fakeMatch{substr: substr, output: output, err: err})
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, fakeCall{name: name, args: append([]string(nil), args...)})

	joined := strings.Join(append([]string{name}, args...), " ")
	for _, m := range f.matches {
		if strings.Contains(joined, m.substr) {
			return []byte(m.output), m.err
		}
	}
	return nil, nil
}

// dockerKey builds the same "docker args..." line fakeRunner.Run joins a call
// into, so a test can register a response without retyping the join.
func dockerKey(args ...string) string { return strings.Join(append([]string{"docker"}, args...), " ") }

type wantCall struct {
	name string
	args []string
}

func equalArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func assertCalls(t *testing.T, got []fakeCall, want []wantCall) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("calls = %d, want %d\ngot:  %+v\nwant: %+v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].name != want[i].name || !equalArgs(got[i].args, want[i].args) {
			t.Fatalf("call[%d] = %s %v, want %s %v", i, got[i].name, got[i].args, want[i].name, want[i].args)
		}
	}
}
