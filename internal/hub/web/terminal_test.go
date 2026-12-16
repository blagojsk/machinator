package web

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// terminalIDPattern finds the session's own id in the page, which is the only
// place it exists: it is in the form's action, and a test drives the input
// route the way the page does rather than being told the id another way.
var terminalIDPattern = regexp.MustCompile(`/ui/terminals/([0-9a-f]+)/input`)

// openTerminalPage posts the form that opens a session and returns the page
// together with the id it names.
func (f *fixture) openTerminalPage(t *testing.T, path string, session *http.Cookie) (string, string) {
	t.Helper()
	rec := f.post(t, path, url.Values{}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s = %d, want %d; body: %s", path, rec.Code, http.StatusOK, rec.Body)
	}
	body := rec.Body.String()
	m := terminalIDPattern.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("POST %s rendered no terminal id; body: %s", path, body)
	}
	return body, m[1]
}

// relayed is the keystrokes a host would have read, taken off the same input
// channel the agent's own request takes them off.
type relayed struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (r *relayed) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

func (r *relayed) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

// readInput stands in for the agent: it attaches to the session's input and
// records whatever the hub writes into it.
func (f *fixture) readInput(t *testing.T, id string) *relayed {
	t.Helper()
	host, err := f.org.HostByName(context.Background(), f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	input, err := f.svc.AttachTerminalInput(host, id)
	if err != nil {
		t.Fatalf("AttachTerminalInput: %v", err)
	}
	out := &relayed{}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go func() {
		defer input.Close()
		input.Relay(ctx, out)
	}()
	return out
}

// waitForInput polls until the host has read want, which is how a test waits on
// the relaying goroutine without a sleep long enough to slow the suite down.
func waitForInput(t *testing.T, got *relayed, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got.String() == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the host read %q, want %q", got.String(), want)
}

// TestTerminalPage covers what opening one from the dashboard renders: the page
// names the host it is a shell on, watches the session's own stream through the
// one connection the layout opens, and carries the form the next line is typed
// into.
func TestTerminalPage(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "on the host", path: "/hosts/web-1/terminal", want: "web-1"},
		{name: "in a container", path: "/hosts/web-1/containers/web/terminal", want: "inside"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			session := f.signIn(t, f.owner)

			body, id := f.openTerminalPage(t, tt.path, session)
			if !strings.Contains(body, tt.want) {
				t.Errorf("the page does not mention %q; body: %s", tt.want, body)
			}
			if !strings.Contains(body, "/ui/stream?stream=") {
				t.Error("the page does not watch its own stream on the layout's connection")
			}
			if !strings.Contains(body, `hx-post="/ui/terminals/`+id+`/close"`) {
				t.Error("the page carries no Close button")
			}
			if strings.Contains(body, "/api/") {
				t.Error("the page reaches into /api/*, which no page may do")
			}
		})
	}
}

// TestTerminalPageRefusals covers the gate on the two routes that open one: a
// shell is the strongest act the dashboard offers, so a viewer is refused it,
// and a host in another organization is not found at all.
func TestTerminalPageRefusals(t *testing.T) {
	f := newFixture(t)

	tests := []struct {
		name    string
		path    string
		account account
		want    int
	}{
		{name: "a viewer", path: "/hosts/web-1/terminal", account: f.member, want: http.StatusForbidden},
		{
			name: "a viewer on a container", path: "/hosts/web-1/containers/web/terminal",
			account: f.member, want: http.StatusForbidden,
		},
		{name: "an operator on the host", path: "/hosts/web-1/terminal", account: f.operator, want: http.StatusForbidden},
		{
			name: "an operator on a container machinator did not deploy", path: "/hosts/web-1/containers/web/terminal",
			account: f.operator, want: http.StatusForbidden,
		},
		{
			name: "another organization's host", path: "/hosts/" + f.otherHostName + "/terminal",
			account: f.operator, want: http.StatusNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := f.signIn(t, tt.account)
			rec := f.post(t, tt.path, url.Values{}, session)
			if rec.Code != tt.want {
				t.Fatalf("POST %s = %d, want %d; body: %s", tt.path, rec.Code, tt.want, rec.Body)
			}
		})
	}
}

// TestTerminalInput covers the way back: a line typed into the page reaches the
// host with the newline that makes it a line, the Ctrl-C button sends the one
// byte that stops whatever is running, and a viewer may send neither.
func TestTerminalInput(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	_, id := f.openTerminalPage(t, "/hosts/web-1/terminal", session)
	host := f.readInput(t, id)

	rec := f.post(t, "/ui/terminals/"+id+"/input", url.Values{"line": {"uptime"}}, session)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST the input = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body)
	}
	waitForInput(t, host, "uptime\n")

	rec = f.post(t, "/ui/terminals/"+id+"/input",
		url.Values{"key": {terminalKeyInterrupt}, "line": {"ignored"}}, session)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST the interrupt = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body)
	}
	waitForInput(t, host, "uptime\n\x03")

	viewer := f.signIn(t, f.member)
	rec = f.post(t, "/ui/terminals/"+id+"/input", url.Values{"line": {"rm -rf /"}}, viewer)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST as a viewer = %d, want %d", rec.Code, http.StatusForbidden)
	}
	waitForInput(t, host, "uptime\n\x03")
}

// TestTerminalClose covers the Close button: the session ends, and the page's
// next line has nowhere to go.
func TestTerminalClose(t *testing.T) {
	f := newFixture(t)
	session := f.signIn(t, f.owner)
	_, id := f.openTerminalPage(t, "/hosts/web-1/terminal", session)

	rec := f.post(t, "/ui/terminals/"+id+"/close", url.Values{}, session)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST the close = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body)
	}
	rec = f.post(t, "/ui/terminals/"+id+"/input", url.Values{"line": {"still there?"}}, session)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST the input after closing = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// TestHostPageTerminalButtons covers where a session is opened from: the host's
// own header and every container on it, for a role that may act and for nobody
// else.
func TestHostPageTerminalButtons(t *testing.T) {
	f := newFixture(t)

	tests := []struct {
		name    string
		account account
		want    bool
	}{
		{name: "an operator, who reaches no every-project container", account: f.operator, want: false},
		{name: "an owner", account: f.owner, want: true},
		{name: "a viewer", account: f.member, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := f.signIn(t, tt.account)
			rec := f.get(t, "/hosts/"+f.hostName, session)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET the host page = %d, want %d", rec.Code, http.StatusOK)
			}
			body := rec.Body.String()
			host := strings.Contains(body, `action="/hosts/`+f.hostName+`/terminal"`)
			container := strings.Contains(body, `/containers/web/terminal"`)
			if host != tt.want || container != tt.want {
				t.Errorf("host button = %v, container button = %v, want both %v", host, container, tt.want)
			}
		})
	}
}

// TestStreamFramesStayOnTheirOwnConnection covers what the organization's feed
// carries to whom. Every chunk is published to the whole organization, and a
// page without a stream of its own -- every other page anybody has open -- must
// be sent none of them: without this filter a viewer, who may not open a
// terminal at all, would receive every byte of somebody else's.
func TestStreamFramesStayOnTheirOwnConnection(t *testing.T) {
	tests := []struct {
		name     string
		streamID string
		update   hub.Update
		want     bool
	}{
		{
			name: "this connection's own stream", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s1", Data: "a prompt"}}, want: true,
		},
		{
			name: "somebody else's stream", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", Data: "a prompt"}}, want: false,
		},
		{
			name:   "a connection watching nothing",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", Data: "a prompt"}}, want: false,
		},
		{
			name: "somebody else's end frame", streamID: "s1",
			update: hub.Update{Stream: &hub.StreamChunk{ID: "s2", End: true, Reason: "idle"}}, want: false,
		},
		{
			name: "an event, which every connection gets", streamID: "s1",
			update: hub.Update{Event: &model.Event{Kind: model.EventTerminalOpened}}, want: true,
		},
		{
			name: "a sample notice, the same", streamID: "s1",
			update: hub.Update{Sample: &hub.SampleNotice{HostName: "web-1"}}, want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			if !writeUpdate(&out, tt.streamID, tt.update) {
				t.Fatal("writeUpdate reported the connection was gone")
			}
			if got := out.Len() > 0; got != tt.want {
				t.Errorf("wrote %q, want written = %v", out.String(), tt.want)
			}
		})
	}
}

// TestTerminalOnAnSSHHost covers the one host that cannot carry one: the hub
// refuses it where the page would have been, rather than opening a session
// nothing is ever going to answer.
func TestTerminalOnAnSSHHost(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sshHost, err := f.org.AddSSHHost(ctx, "ssh-1", "deploy", "10.0.0.9", 22, "/k")
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	if err := f.org.SetHostOnline(ctx, sshHost.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	session := f.signIn(t, f.owner)
	rec := f.post(t, "/hosts/ssh-1/terminal", url.Values{}, session)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST the terminal = %d, want %d; body: %s", rec.Code, http.StatusServiceUnavailable, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "agent") {
		t.Errorf("body = %q, want it to say a terminal needs an agent", rec.Body)
	}
}

// TestTerminalRefusesAnOfflineHost covers the promise every other command
// makes: a host that is not reporting is answered at once.
func TestTerminalRefusesAnOfflineHost(t *testing.T) {
	f := newFixture(t)
	host, err := f.org.HostByName(context.Background(), f.hostName)
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if err := f.org.SetHostOnline(context.Background(), host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	session := f.signIn(t, f.owner)
	rec := f.post(t, "/hosts/"+f.hostName+"/terminal", url.Values{}, session)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST the terminal = %d, want %d; body: %s", rec.Code, http.StatusServiceUnavailable, rec.Body)
	}
}
