package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeRunner stands in for docker. It records every invocation and answers the
// ones a test names, which is how this package is driven with no Docker at
// all -- the same seam internal/proxy's own tests use.
type fakeRunner struct {
	mu      sync.Mutex
	calls   []fakeCall
	matches []fakeMatch
}

type fakeCall struct {
	name string
	args []string
}

type fakeMatch struct {
	substr string
	output string
	err    error
}

func newFakeRunner() *fakeRunner { return &fakeRunner{} }

// respond makes every call whose command line contains substr answer with
// output and err.
func (f *fakeRunner) respond(substr, output string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.matches = append(f.matches, fakeMatch{substr: substr, output: output, err: err})
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCall{name: name, args: append([]string(nil), args...)})
	joined := strings.Join(append([]string{name}, args...), " ")
	for _, m := range f.matches {
		if strings.Contains(joined, m.substr) {
			return []byte(m.output), m.err
		}
	}
	return nil, nil
}

// lines is every invocation as the line an operator would have typed.
func (f *fakeRunner) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, strings.Join(append([]string{c.name}, c.args...), " "))
	}
	return out
}

// ran reports whether any invocation's command line contains substr.
func (f *fakeRunner) ran(substr string) bool {
	for _, line := range f.lines() {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

// newTestConfigurer is a Configurer with every path under a temporary
// directory and every seam pointed somewhere a test controls: no Docker, no
// /home, no /var/lib and no network but the loopback relay a test starts.
func newTestConfigurer(t *testing.T, run Runner) *Configurer {
	t.Helper()
	c := New(run, t.TempDir(), nil)
	c.relayHome = t.TempDir()
	c.relaySocketDir = filepath.Join(t.TempDir(), "relay")
	t.Cleanup(c.stopRelay)
	return c
}

// newClientKey is a keypair in the two encodings a spec and an authorized_keys
// line carry, standing in for the pair the hub generates when a relay is
// attached.
func newClientKey(t *testing.T) (private, publicLine string) {
	t.Helper()
	public, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a relay key: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(secret, "machinator relay test")
	if err != nil {
		t.Fatalf("marshal the relay key: %v", err)
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatalf("marshal the public half: %v", err)
	}
	return string(pem.EncodeToMemory(block)), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic)))
}

func TestConfigureCloudflare(t *testing.T) {
	ctx := context.Background()
	run := newFakeRunner()
	c := newTestConfigurer(t, run)

	spec := model.TunnelSpec{
		Provider:  model.CloudflareTunnel,
		Enabled:   true,
		Token:     "a-very-secret-connector-token",
		Hostnames: []string{"shop.example.com", "www.example.com"},
	}
	res, err := c.Configure(ctx, spec)
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}

	var started string
	for _, line := range run.lines() {
		if strings.HasPrefix(line, "docker run -d") {
			started = line
		}
	}
	if started == "" {
		t.Fatalf("nothing was started; ran %v", run.lines())
	}
	for _, want := range []string{
		"--name " + ContainerName,
		"--restart unless-stopped",
		"--network " + Network,
		CloudflaredImage,
		"tunnel run",
	} {
		if !strings.Contains(started, want) {
			t.Errorf("the connector was started as %q, want it to carry %q", started, want)
		}
	}
	if !run.ran("network connect " + Network + " " + ProxyContainer) {
		t.Errorf("the proxy was not joined to %s; ran %v", Network, run.lines())
	}
	if !run.ran("rm -f " + ContainerName) {
		t.Errorf("an existing connector was not replaced; ran %v", run.lines())
	}
	if strings.Contains(started, spec.Token) || strings.Contains(started, "--token") {
		t.Errorf("the connector was started with the token on its command line: %q", started)
	}
	if strings.Contains(res.Log, spec.Token) {
		t.Errorf("the log carries the connector token:\n%s", res.Log)
	}
	for _, hostname := range spec.Hostnames {
		if !strings.Contains(res.Log, hostname) {
			t.Errorf("the log does not say it serves %s:\n%s", hostname, res.Log)
		}
	}
}

func TestConfigureCloudflareEchoedTokenIsRedacted(t *testing.T) {
	ctx := context.Background()
	run := newFakeRunner()
	// A connector that prints back what it was given, which is why the output
	// is swept as well as the command line.
	run.respond("run -d", "started with --token hunter2\n", nil)
	c := newTestConfigurer(t, run)

	res, err := c.Configure(ctx, model.TunnelSpec{Provider: model.CloudflareTunnel, Enabled: true, Token: "hunter2"})
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if strings.Contains(res.Log, "hunter2") {
		t.Errorf("the log carries a token the tool echoed:\n%s", res.Log)
	}
}

func TestConfigureRefusals(t *testing.T) {
	ctx := context.Background()
	private, _ := newClientKey(t)
	good := model.TunnelSpec{
		Provider:     model.RelayTunnel,
		Enabled:      true,
		RelayAddress: "relay.example.com",
		RelayUser:    model.RelayUser,
		RelaySSHPort: 22,
		RelaySocket:  model.RelaySocketPath("ab12cd34"),
		PrivateKey:   private,
	}
	change := func(f func(*model.TunnelSpec)) model.TunnelSpec {
		spec := good
		f(&spec)
		return spec
	}

	tests := []struct {
		name string
		spec model.TunnelSpec
		want string
	}{
		{
			name: "a provider this agent does not know",
			spec: model.TunnelSpec{Provider: "wireguard", Enabled: true},
			want: "not a tunnel provider",
		},
		{
			name: "a cloudflare tunnel with no connector token",
			spec: model.TunnelSpec{Provider: model.CloudflareTunnel, Enabled: true},
			want: "no connector token",
		},
		{
			name: "a relay tunnel with no key",
			spec: change(func(s *model.TunnelSpec) { s.PrivateKey = "" }),
			want: "no relay key",
		},
		{
			name: "a user no installer creates",
			spec: change(func(s *model.TunnelSpec) { s.RelayUser = "root" }),
			want: "is not " + model.RelayUser,
		},
		{
			name: "an address that is neither a name nor an address",
			spec: change(func(s *model.TunnelSpec) { s.RelayAddress = "not a host!" }),
			want: "neither a hostname nor an address",
		},
		{
			name: "an ssh port out of range",
			spec: change(func(s *model.TunnelSpec) { s.RelaySSHPort = 70000 }),
			want: "is not a port",
		},
		{
			name: "a socket path no hub names",
			spec: change(func(s *model.TunnelSpec) { s.RelaySocket = "/tmp/anything.sock" }),
			want: "is not one this hub names",
		},
		{
			name: "a key that is not a key",
			spec: change(func(s *model.TunnelSpec) { s.PrivateKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nnope\n" }),
			want: "not a private key",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestConfigurer(t, newFakeRunner())
			_, err := c.Configure(ctx, tc.spec)
			if err == nil {
				t.Fatalf("Configure(%+v) = nil, want an error", tc.spec)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to say %q", err, tc.want)
			}
			if c.runningRelay() != nil {
				t.Error("a refused spec left a tunnel running")
			}
		})
	}
}

func TestConfigureDisabledTakesTheContainerDown(t *testing.T) {
	ctx := context.Background()
	run := newFakeRunner()
	c := newTestConfigurer(t, run)

	res, err := c.Configure(ctx, model.TunnelSpec{Enabled: false})
	if err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if !run.ran("rm -f " + ContainerName) {
		t.Errorf("the container was not removed; ran %v", run.lines())
	}
	// The log a result carries is what an operator reads afterwards, so it has
	// to carry the removal that just happened.
	if !strings.Contains(res.Log, "rm -f "+ContainerName) {
		t.Errorf("the log does not carry the removal:\n%s", res.Log)
	}
	if strings.Contains(res.Log, "relay tunnel is closed") {
		t.Errorf("nothing was relaying, so nothing should have been closed:\n%s", res.Log)
	}
}

func TestConfigureDisabledOnAHostWithNoContainer(t *testing.T) {
	ctx := context.Background()
	run := newFakeRunner()
	// Absence, exactly as `docker container inspect` reports it.
	run.respond("container inspect", "Error: No such container: "+ContainerName, errors.New("exit status 1"))
	c := newTestConfigurer(t, run)

	if _, err := c.Configure(ctx, model.TunnelSpec{Enabled: false}); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if run.ran("rm -f") {
		t.Errorf("a container that is not there was removed anyway; ran %v", run.lines())
	}
}

func TestConfigureRelayWritesAuthorizedKeys(t *testing.T) {
	ctx := context.Background()
	run := newFakeRunner()
	c := newTestConfigurer(t, run)
	_, first := newClientKey(t)
	_, second := newClientKey(t)

	res, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: []string{second, first, second, "  "}})
	if err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}
	path := filepath.Join(c.relayHome, ".ssh", "authorized_keys")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	lines := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "#") {
		t.Fatalf("authorized_keys is\n%s\nwant a comment and one line per key", body)
	}
	// Sorted and deduplicated, so the same key set is always the same file,
	// and every line carries the options that turn everything but forwarding
	// off.
	keys := []string{first, second}
	slices.Sort(keys)
	for i, key := range keys {
		want := model.RelayKeyOptions + " " + key
		if lines[i+1] != want {
			t.Errorf("line %d is\n%q\nwant\n%q", i+1, lines[i+1], want)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	// A file an earlier run left wider is narrowed: sshd refuses one anybody
	// but its owner can write, and refuses it silently.
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	if _, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: []string{first}}); err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}
	if info, err = os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v (err %v), want it narrowed back to 0600", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(c.relaySocketDir); err != nil {
		t.Errorf("the socket directory was not created: %v", err)
	}
	if !run.ran("chown " + model.RelayUser + ":" + model.RelayUser + " " + c.relaySocketDir) {
		t.Errorf("the socket directory was not given to %s; ran %v", model.RelayUser, run.lines())
	}
	if !run.ran("chown -R " + model.RelayUser + ":" + model.RelayUser) {
		t.Errorf("authorized_keys was not given to %s; ran %v", model.RelayUser, run.lines())
	}
	if !strings.Contains(res.Log, "2 key(s)") {
		t.Errorf("the log does not say how many keys it wrote:\n%s", res.Log)
	}
}

func TestConfigureRelayWholeFileEveryTime(t *testing.T) {
	ctx := context.Background()
	c := newTestConfigurer(t, newFakeRunner())
	_, gone := newClientKey(t)
	_, stays := newClientKey(t)

	if _, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: []string{gone, stays}}); err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}
	if _, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: []string{stays}}); err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(c.relayHome, ".ssh", "authorized_keys"))
	if err != nil {
		t.Fatalf("read authorized_keys: %v", err)
	}
	if strings.Contains(string(body), gone) {
		t.Errorf("a key the hub no longer knows about is still in the file:\n%s", body)
	}
	if !strings.Contains(string(body), stays) {
		t.Errorf("the key that should still be there is gone:\n%s", body)
	}
}

func TestConfigureRelayRefusals(t *testing.T) {
	ctx := context.Background()
	_, key := newClientKey(t)

	tests := []struct {
		name string
		keys []string
		want string
	}{
		{
			name: "a key spanning more than one line",
			keys: []string{key + "\nssh-ed25519 AAAA another"},
			want: "more than one line",
		},
		{
			name: "something that is not a public key line",
			keys: []string{"command=\"rm -rf /\" nonsense"},
			want: "not an OpenSSH public key line",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestConfigurer(t, newFakeRunner())
			if _, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: tc.keys}); err == nil ||
				!strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to say %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(c.relayHome, ".ssh", "authorized_keys")); err == nil {
				t.Error("a refused key set was written anyway")
			}
		})
	}
}

func TestConfigureRelayAnEmptyKeySetIsAFileWithNoKeys(t *testing.T) {
	ctx := context.Background()
	c := newTestConfigurer(t, newFakeRunner())
	if _, err := c.ConfigureRelay(ctx, model.RelaySpec{PublicKeys: nil}); err != nil {
		t.Fatalf("ConfigureRelay: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(c.relayHome, ".ssh", "authorized_keys"))
	if err != nil {
		t.Fatalf("read authorized_keys: %v", err)
	}
	if strings.Contains(string(body), "ssh-") {
		t.Errorf("a relay nothing forwards to accepts a key:\n%s", body)
	}
}
