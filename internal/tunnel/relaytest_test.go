package tunnel

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A relay, in a test: an SSH server on the loopback address that speaks the
// one exchange this package needs -- a streamlocal-forward request, and
// connections handed back down it as forwarded-streamlocal channels. It is
// the real protocol over a real connection to 127.0.0.1 and nothing else:
// there is no sshd here, no relay host, and nothing leaves the machine.

// relayServer is that server.
type relayServer struct {
	t       *testing.T
	address string
	port    int
	hostKey ssh.Signer

	mu sync.Mutex
	// forwards is every socket path a client asked this relay to listen on,
	// in the order the requests arrived.
	forwards []string
	// authorized, when set, is the one public key line this relay accepts.
	authorized string
	// deny makes every forward request refused, which is what an sshd that
	// does not allow stream-local forwarding does.
	deny bool
	// conns is every connection that got as far as a forward request.
	conns []ssh.Conn
}

// startRelayServer starts one, listening on 127.0.0.1 on a port the kernel
// chose, and stops it when the test ends.
func startRelayServer(t *testing.T) *relayServer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate the relay host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("sign with the relay host key: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split %q: %v", listener.Addr(), err)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("port %q: %v", port, err)
	}
	s := &relayServer{t: t, address: host, port: number, hostKey: signer}
	go s.accept(listener)
	t.Cleanup(func() { listener.Close() })
	return s
}

// hostKeyLine is this relay's host key as the hub would have pinned it.
func (s *relayServer) hostKeyLine() string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.hostKey.PublicKey())))
}

// accept serves every connection until the listener is closed.
func (s *relayServer) accept(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

// serve completes one handshake and answers the global requests this package
// sends. Every channel a client tries to open is refused: a relay opens
// channels, it does not accept them.
func (s *relayServer) serve(conn net.Conn) {
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			offered := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
			if s.authorized != "" && offered != s.authorized {
				return nil, io.EOF // any error is a refusal; this one reads as one
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(s.hostKey)
	negotiated, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		conn.Close()
		return
	}
	go func() {
		for newChannel := range chans {
			newChannel.Reject(ssh.Prohibited, "a relay accepts no channels")
		}
	}()
	for req := range reqs {
		switch req.Type {
		case "streamlocal-forward@openssh.com":
			var m struct{ SocketPath string }
			if err := ssh.Unmarshal(req.Payload, &m); err != nil {
				req.Reply(false, nil)
				continue
			}
			s.mu.Lock()
			deny := s.deny
			if !deny {
				s.forwards = append(s.forwards, m.SocketPath)
				s.conns = append(s.conns, negotiated)
			}
			s.mu.Unlock()
			req.Reply(!deny, nil)
		case "cancel-streamlocal-forward@openssh.com":
			req.Reply(true, nil)
		default:
			if req.WantReply {
				req.Reply(false, nil)
			}
		}
	}
	negotiated.Close()
}

// requested is every socket path this relay was asked to listen on.
func (s *relayServer) requested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.forwards...)
}

// waitForForwards blocks until at least want forward requests have arrived,
// which is how a test waits for a tunnel that is opened on a goroutine of its
// own -- a reconnection, or a Restore.
func (s *relayServer) waitForForwards(want int) {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if len(s.requested()) >= want {
			return
		}
		if !time.Now().Before(deadline) {
			s.t.Fatalf("timed out waiting for %d forward request(s); have %d", want, len(s.requested()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// drop closes the last connection this relay accepted, which is a relay
// restarting as far as the other end can tell.
func (s *relayServer) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conns) == 0 {
		s.t.Fatal("no connection to drop")
	}
	s.conns[len(s.conns)-1].Close()
}

// get sends one HTTP request down the newest tunnel, the way this relay's own
// proxy would, and returns the response.
func (s *relayServer) get(path string) *http.Response {
	s.t.Helper()
	response, err := s.request(path)
	if err != nil {
		s.t.Fatalf("read the response: %v", err)
	}
	return response
}

// request is get for the one test that expects no response at all: a host
// whose own proxy is not up closes the connection instead of answering it.
// That close can beat the local write, so the write itself, not just the
// read, is a way this reports no answer -- both come back as an error here
// rather than a fatal, leaving get to fail the test that wants a response.
func (s *relayServer) request(path string) (*http.Response, error) {
	s.t.Helper()
	s.mu.Lock()
	if len(s.conns) == 0 {
		s.mu.Unlock()
		s.t.Fatal("nothing has asked this relay to listen yet")
	}
	conn, socket := s.conns[len(s.conns)-1], s.forwards[len(s.forwards)-1]
	s.mu.Unlock()

	payload := ssh.Marshal(struct {
		SocketPath string
		Reserved   string
	}{socket, ""})
	channel, requests, err := conn.OpenChannel("forwarded-streamlocal@openssh.com", payload)
	if err != nil {
		s.t.Fatalf("open a forwarded channel: %v", err)
	}
	go ssh.DiscardRequests(requests)
	defer channel.Close()

	request := "GET " + path + " HTTP/1.1\r\nHost: relayed.example.com\r\nConnection: close\r\n\r\n"
	if _, err := channel.Write([]byte(request)); err != nil {
		return nil, fmt.Errorf("write the request: %w", err)
	}
	return http.ReadResponse(bufio.NewReader(channel), nil)
}

// startUpstream stands in for this host's own proxy: what a relayed
// connection is handed to once it arrives.
func startUpstream(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body+" "+r.Host+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv
}
