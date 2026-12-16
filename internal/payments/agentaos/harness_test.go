package agentaos

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The credentials every test uses. Nothing here reaches api.agentaos.ai: a payments API has no
// consequence-free test path, and a suite that needs credentials is a suite that quietly stops
// running.
const (
	testAPIKey = "sk_test_abc123"
	testJWT    = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln"
)

// stub is one canned answer: what to send back, with what headers, after what delay.
type stub struct {
	status  int
	body    string
	headers map[string]string
	delay   time.Duration
}

// recorded is one request the stub gateway was asked, kept so a test can assert the wire.
type recorded struct {
	method string
	uri    string
	header http.Header
	body   string
}

// gateway is a local stub of the AgentaOS gateway.
//
// Routes are matched on the full request URI first and on the path alone second, which is the
// difference between pinning the query string a call must send and letting a test answer every page
// of a list with the same body.
type gateway struct {
	server *httptest.Server
	mu     sync.Mutex
	byURI  map[string]stub
	byPath map[string]stub
	seen   []recorded
}

func newGateway(t *testing.T) *gateway {
	t.Helper()
	g := &gateway{byURI: map[string]stub{}, byPath: map[string]stub{}}
	g.server = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.server.Close)
	return g
}

func (g *gateway) serve(w http.ResponseWriter, r *http.Request) {
	body := make([]byte, 0)
	if r.Body != nil {
		buffer := make([]byte, 64<<10)
		for {
			n, err := r.Body.Read(buffer)
			body = append(body, buffer[:n]...)
			if err != nil {
				break
			}
		}
	}
	// The request-target off the wire, not a re-rendering of the parsed URL: a test that pins percent
	// encoding has to see what was actually sent.
	uri := r.RequestURI

	g.mu.Lock()
	g.seen = append(g.seen, recorded{method: r.Method, uri: uri, header: r.Header.Clone(), body: string(body)})
	answer, found := g.byURI[uri]
	if !found {
		answer, found = g.byPath[r.URL.Path]
	}
	g.mu.Unlock()

	if !found {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if answer.delay > 0 {
		time.Sleep(answer.delay)
	}
	for name, value := range answer.headers {
		w.Header().Set(name, value)
	}
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(answer.status)
	_, _ = w.Write([]byte(answer.body))
}

// stubJSON answers this exact request URI, query string included, with status and body.
func (g *gateway) stubJSON(uri string, status int, body string) {
	g.stubWith(uri, stub{status: status, body: body})
}

// stubOK is [gateway.stubJSON] for the 200 that most calls expect.
func (g *gateway) stubOK(uri, body string) {
	g.stubWith(uri, stub{status: http.StatusOK, body: body})
}

func (g *gateway) stubWith(uri string, answer stub) {
	if answer.status == 0 {
		answer.status = http.StatusOK
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.byURI[uri] = answer
}

// stubPath answers every request to this path whatever its query string — for a test that pages until
// it gives up, where pinning each offset would be pinning the thing under test.
func (g *gateway) stubPath(path string, status int, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.byPath[path] = stub{status: status, body: body}
}

func (g *gateway) requests() []recorded {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]recorded(nil), g.seen...)
}

// only is the one request this test caused, and a failure when it caused any other number.
func (g *gateway) only(t *testing.T) recorded {
	t.Helper()
	requests := g.requests()
	if len(requests) != 1 {
		t.Fatalf("want exactly one request, got %d", len(requests))
	}
	return requests[0]
}

func (g *gateway) config(t *testing.T) Config {
	t.Helper()
	config, err := NewConfigAt(g.server.URL, testAPIKey)
	if err != nil {
		t.Fatalf("NewConfigAt: %v", err)
	}
	return config
}

func (g *gateway) client(t *testing.T) *Client {
	t.Helper()
	return clientFor(t, g.config(t))
}

func clientFor(t *testing.T, config Config) *Client {
	t.Helper()
	client, err := NewClient(config)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

// assertCommonHeaders is the rule every request obeys: it carries the credential, it asks for JSON,
// and it never carries an authorization header when the credential is a dashboard key.
func assertCommonHeaders(t *testing.T, request recorded) {
	t.Helper()
	if got := request.header.Get("x-api-key"); got != testAPIKey {
		t.Errorf("x-api-key = %q, want %q", got, testAPIKey)
	}
	if got := request.header.Get("accept"); got != jsonContentType {
		t.Errorf("accept = %q, want %q", got, jsonContentType)
	}
	if got := request.header.Get("authorization"); got != "" {
		t.Errorf("authorization = %q, want it absent", got)
	}
}

// fixture loads one payload from testdata, which holds the Java module's own test fixtures verbatim.
func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("reading fixture %s: %v", name, err)
	}
	return string(body)
}
