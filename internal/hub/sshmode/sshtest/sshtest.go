// Package sshtest is an SSH server in one process: a real handshake, real
// channels and real exec requests, answered by running the command through a
// real shell against the fixture under testdata.
//
// It runs the command rather than recognising it. The gather script sshmode
// sends over an exec request is a shell script, and its correctness is most
// of what SSH mode rests on, so a server that matched the command against a
// canned answer would be testing the fake instead. What the fixture
// substitutes is narrow: the two roots the script reads are rewritten onto
// testdata/host, and df, uname, systemctl and journalctl come from
// testdata/bin -- everything else is the shell, cat and ls this machine has.
//
// internal/hub/sshmode and internal/e2e both dial a [Host] rather than each
// keeping a copy of it; sshtest cannot import sshmode itself, since
// sshmode's own tests are package sshmode and an import back here would be a
// cycle in that test binary.
package sshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// DockerSocket is where the fixture's Docker daemon listens on the fixture
// host. A [Host] forwards it rather than opening it, so this is also the
// path sshmode's own dockerSocket constant names -- duplicated here because
// sshtest cannot import that package to share it.
const DockerSocket = "/var/run/docker.sock"

// testdataDir is this package's own testdata directory, resolved from the
// source file's location with runtime.Caller rather than the process's
// working directory. A Host is started from three different packages --
// sshtest's own tests, sshmode's, and internal/e2e's -- each running with a
// different working directory, and testdata travels with the package, not
// with whoever calls New; resolving it any other way would work only for
// whichever caller happens to run from this directory.
var testdataDir = func() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "testdata")
}()

// The fixture paths every Host reads, all rooted under testdataDir.
var (
	fixtureRoot  = filepath.Join(testdataDir, "host")
	binRoot      = filepath.Join(testdataDir, "bin")
	unitsFixture = filepath.Join(testdataDir, "systemctl_units.json")
)

// Host is a fixture SSH server, started by [New]. Every resource it holds is
// released through the t.Cleanup New registered.
type Host struct {
	Addr          string // the address the server is listening on, host:port
	Port          int    // Addr's port, on its own for a host record to take
	HostKeyPub    string // the server's host key, as an authorized_keys line
	ClientKeyPath string // path to the private key a client authenticates with

	hostKey  ssh.Signer
	restarts string // the file testdata/bin/systemctl records a restart in
	verbs    string // the file it records a start, stop, enable or disable in, as "<verb> <unit>"
	docker   *httptest.Server
	posts    *dockerPosts
	tcp      string // where a direct-tcpip channel is carried to, "" to refuse them
	mu       sync.Mutex
	forwards []string // the host:port each direct-tcpip channel asked for
	listener net.Listener
	hangExec bool
	hangDone chan struct{} // closed by t.Cleanup, so a hung exec unblocks once the test is done with it
}

// Options is what a test varies about the host it is talking to.
type Options struct {
	// NoDocker refuses the forwarded socket, which is how a host that is not
	// running Docker answers.
	NoDocker bool
	// HangExec accepts every exec request and then never answers it -- no
	// output, no exit status -- standing in for a remote process wedged in
	// uninterruptible sleep. It only ever ends when the client gives up on
	// its own, which is what a test using it is there to prove.
	HangExec bool
	// TCPTarget is a local address every direct-tcpip channel is carried to, whatever address it asked for; the
	// address it asked for is recorded for [Host.Forwarded]. Empty refuses them, as a host that forbids TCP
	// forwarding does.
	TCPTarget string
	// ComposeProject, when set, labels every fixture container as belonging to that compose project.
	ComposeProject string
	// Inspect names the sshtest testdata file the fake daemon answers every container inspect with, so a test
	// can give the containers a health; empty is docker_inspect.json, which declares no health check.
	Inspect string
}

// dockerPosts is the POST requests the fixture's Docker daemon has answered.
type dockerPosts struct {
	mu    sync.Mutex
	lines []string
}

func (p *dockerPosts) add(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lines = append(p.lines, line)
}

// New starts the server and returns once it is listening. Every resource it
// holds is released by t.Cleanup.
func New(t *testing.T, opts Options) *Host {
	t.Helper()
	h := &Host{
		restarts: filepath.Join(t.TempDir(), "restarts"),
		verbs:    filepath.Join(t.TempDir(), "verbs"),
		hangExec: opts.HangExec,
		tcp:      opts.TCPTarget,
		hangDone: make(chan struct{}),
	}
	t.Cleanup(func() { close(h.hangDone) })
	if !opts.NoDocker {
		h.posts = &dockerPosts{}
		h.docker = httptest.NewServer(dockerFake(t, opts.ComposeProject, opts.Inspect, h.posts))
		t.Cleanup(h.docker.Close)
	}

	hostPub, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}
	if h.hostKey, err = ssh.NewSignerFromKey(hostPriv); err != nil {
		t.Fatalf("host signer: %v", err)
	}
	sshHostPub, err := ssh.NewPublicKey(hostPub)
	if err != nil {
		t.Fatalf("host public key: %v", err)
	}
	h.HostKeyPub = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshHostPub)))

	clientPub := h.writeClientKey(t)

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unknown public key")
		},
	}
	cfg.AddHostKey(h.hostKey)

	if h.listener, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatalf("listen: %v", err)
	}
	h.Addr = h.listener.Addr().String()
	if tcpAddr, ok := h.listener.Addr().(*net.TCPAddr); ok {
		h.Port = tcpAddr.Port
	}
	t.Cleanup(func() { h.listener.Close() })

	var wg sync.WaitGroup
	go func() {
		for {
			conn, err := h.listener.Accept()
			if err != nil {
				wg.Wait()
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.serve(conn, cfg)
			}()
		}
	}()
	return h
}

// Restarted is every unit testdata/bin/systemctl was asked to restart.
func (h *Host) Restarted(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(h.restarts)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read restarts: %v", err)
	}
	return strings.Fields(string(data))
}

// UnitVerbs is every "<verb> <unit>" testdata/bin/systemctl was asked to start, stop, enable or disable.
func (h *Host) UnitVerbs(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(h.verbs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read verbs: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// DockerPosts is every POST the fixture's Docker daemon answered, as "<id> <action>" -- "abc123def456 stop".
func (h *Host) DockerPosts() []string {
	if h.posts == nil {
		return nil
	}
	h.posts.mu.Lock()
	defer h.posts.mu.Unlock()
	return append([]string(nil), h.posts.lines...)
}

// writeClientKey generates the key pair the client authenticates with and
// leaves the private half in a file, which is where a host record points at
// it.
func (h *Host) writeClientKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("client key: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatalf("marshal client key: %v", err)
	}
	h.ClientKeyPath = filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(h.ClientKeyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write client key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("client public key: %v", err)
	}
	return sshPub
}

func (h *Host) serve(conn net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		conn.Close()
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			go h.session(nc)
		case "direct-streamlocal@openssh.com":
			go h.streamLocal(nc)
		case "direct-tcpip":
			go h.directTCP(nc)
		default:
			nc.Reject(ssh.UnknownChannelType, nc.ChannelType())
		}
	}
}

// session answers one exec request by running the command, and nothing else:
// this host has no shell to log in to.
func (h *Host) session(nc ssh.NewChannel) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	for req := range reqs {
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
			req.Reply(false, nil)
			return
		}
		req.Reply(true, nil)
		if h.hangExec {
			// Accept the request and then produce nothing: no stdout, no
			// stderr, no exit-status, ever. Returning here would close ch
			// through the deferred Close above, which is itself a kind of
			// answer -- the client's Wait would see the channel close and
			// give up on its own, when the whole point is a process that
			// does not respond to anything short of the client closing the
			// connection out from under it. hangDone only unblocks this
			// once the test itself is done, not before.
			<-h.hangDone
			return
		}
		status := h.run(payload.Command, ch, ch.Stderr())
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		return
	}
}

// run executes one command against the fixture. The rewriting is the whole
// of the substitution: /proc and /etc become the fixture's own, and the four
// programs a report needs come from testdata/bin ahead of anything real.
func (h *Host) run(command string, stdout, stderr io.Writer) uint32 {
	command = strings.ReplaceAll(command, "/proc", fixtureRoot+"/proc")
	command = strings.ReplaceAll(command, "/etc/", fixtureRoot+"/etc/")

	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = append(os.Environ(),
		"PATH="+binRoot+string(os.PathListSeparator)+os.Getenv("PATH"),
		"MACHINATOR_DF="+filepath.Join(fixtureRoot, "df"),
		"MACHINATOR_UNITS="+unitsFixture,
		"MACHINATOR_RESTARTS="+h.restarts,
		"MACHINATOR_VERBS="+h.verbs,
	)
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return uint32(exit.ExitCode()) //nolint:gosec // an exit code is 0..255
		}
		fmt.Fprintln(stderr, err)
		return 127
	}
	return 0
}

// streamLocal forwards the Docker socket the way OpenSSH does, so the hub's
// Docker collector reaches the fixture daemon without a port being opened
// anywhere.
func (h *Host) streamLocal(nc ssh.NewChannel) {
	var msg struct {
		SocketPath string
		Reserved   string
		Reserved2  uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &msg); err != nil {
		nc.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	if h.docker == nil || msg.SocketPath != DockerSocket {
		nc.Reject(ssh.ConnectionFailed, "no such socket")
		return
	}
	target, err := net.Dial("tcp", strings.TrimPrefix(h.docker.URL, "http://"))
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		io.Copy(target, ch)
		target.Close()
	}()
	io.Copy(ch, target)
	ch.Close()
}

// Forwarded is the host:port of every direct-tcpip channel the host was asked to open, in order.
func (h *Host) Forwarded() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.forwards...)
}

// directTCP carries a direct-tcpip channel to the configured target, as sshd does for a client that asks to reach
// a port through the host.
func (h *Host) directTCP(nc ssh.NewChannel) {
	var msg struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &msg); err != nil {
		nc.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	h.mu.Lock()
	h.forwards = append(h.forwards, net.JoinHostPort(msg.Host, fmt.Sprint(msg.Port)))
	h.mu.Unlock()
	if h.tcp == "" {
		nc.Reject(ssh.Prohibited, "tcp forwarding is not allowed")
		return
	}
	target, err := net.Dial("tcp", h.tcp)
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		io.Copy(target, ch)
		target.Close()
	}()
	io.Copy(ch, target)
	ch.Close()
}

// dockerFake answers the four endpoints a report and a container command
// need, from the same fixtures internal/collect uses.
func dockerFake(t *testing.T, composeProject, inspectFile string, posts *dockerPosts) http.Handler {
	t.Helper()
	fixture := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(testdataDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return data
	}
	containers := fixture("docker_containers.json")
	if composeProject != "" {
		var raw []map[string]any
		if err := json.Unmarshal(containers, &raw); err != nil {
			t.Fatalf("parse containers fixture: %v", err)
		}
		for _, c := range raw {
			c["Labels"] = map[string]string{"com.docker.compose.project": composeProject}
		}
		var err error
		if containers, err = json.Marshal(raw); err != nil {
			t.Fatalf("encode containers fixture: %v", err)
		}
	}
	stats := fixture("docker_stats.json")
	if inspectFile == "" {
		inspectFile = "docker_inspect.json"
	}
	inspect := fixture(inspectFile)

	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, _ *http.Request) { w.Write(containers) })
	mux.HandleFunc("/containers/{id}/stats", func(w http.ResponseWriter, _ *http.Request) { w.Write(stats) })
	mux.HandleFunc("/containers/{id}/json", func(w http.ResponseWriter, _ *http.Request) { w.Write(inspect) })
	for _, action := range []string{"start", "stop", "restart"} {
		mux.HandleFunc("POST /containers/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			posts.add(r.PathValue("id") + " " + action)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/containers/{id}/logs", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("hello from the container\n"))
	})
	return mux
}

// ContainerNames is the fixture's container names, so a test can name one
// without repeating the fixture.
func ContainerNames(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(testdataDir, "docker_containers.json"))
	if err != nil {
		t.Fatalf("read containers fixture: %v", err)
	}
	var raw []struct {
		Names []string `json:"Names"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse containers fixture: %v", err)
	}
	names := make([]string, 0, len(raw))
	for _, c := range raw {
		names = append(names, strings.TrimPrefix(c.Names[0], "/"))
	}
	return names
}
