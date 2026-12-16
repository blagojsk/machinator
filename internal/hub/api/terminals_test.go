package api

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// openTerminal opens one session through Service, as the dashboard does: there
// is no route for a person here, and Service refuses a token, so a test of the
// agent's own endpoint has to open it the way the only other door does.
func (h *testHub) openTerminal(t *testing.T) hub.Terminal {
	t.Helper()
	host, err := h.org.HostByID(context.Background(), h.host.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	person := model.Principal{
		OrgID: h.orgID,
		User:  &model.User{ID: "u1", Email: "operator@example.test"},
		Role:  model.RoleOperator,
		Reach: model.ReachAll(),
	}
	term, err := h.svc.OpenTerminal(context.Background(), person, host, "")
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	return term
}

// openInput starts GET /api/agent/terminals/{id}/input and returns the
// response together with the func that abandons it. Not testHub.do: this
// response does not end until the session does, so it has to be read while it
// is open rather than after it.
func (h *testHub) openInput(t *testing.T, id, bearer string) (*http.Response, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		h.server.URL+"/api/agent/terminals/"+id+"/input", nil)
	if err != nil {
		cancel()
		t.Fatalf("NewRequest: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET the terminal's input: %v", err)
	}
	return resp, func() {
		resp.Body.Close() //nolint:errcheck // the test is done with it
		cancel()
	}
}

// TestAgentTerminalInputCarriesKeystrokes drives the agent's half of a web
// terminal over real HTTP: the host opens the request, what a person types
// arrives on it as it is typed, and the hub ending the session ends the body —
// which is what closes the shell's own standard input on the host.
func TestAgentTerminalInputCarriesKeystrokes(t *testing.T) {
	h := newTestHub(t)
	h.report(t) // the host must be online before a terminal is opened
	term := h.openTerminal(t)

	resp, done := h.openInput(t, term.ID, h.hostSecret)
	defer done()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	person := model.Principal{
		OrgID: h.orgID,
		User:  &model.User{ID: "u1", Email: "operator@example.test"},
		Role:  model.RoleOperator,
		Reach: model.ReachAll(),
	}
	if err := h.svc.SendTerminalInput(context.Background(), person, term.ID, "uptime\n"); err != nil {
		t.Fatalf("SendTerminalInput: %v", err)
	}

	typed := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, err := resp.Body.Read(buf)
		if err != nil && n == 0 {
			typed <- ""
			return
		}
		typed <- string(buf[:n])
	}()
	select {
	case got := <-typed:
		if got != "uptime\n" {
			t.Fatalf("the host read %q, want %q", got, "uptime\n")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nothing reached the host; the keystrokes were buffered rather than flushed")
	}

	// A second request for the same session is refused rather than left to
	// race the first for keystrokes.
	second, secondDone := h.openInput(t, term.ID, h.hostSecret)
	defer secondDone()
	if second.StatusCode != http.StatusConflict {
		t.Errorf("a second request: status = %d, want %d", second.StatusCode, http.StatusConflict)
	}

	if err := h.svc.CloseTerminal(context.Background(), person, term.ID); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(resp.Body)
		ended <- err
	}()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("reading to the end of the input: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the input request outlived the session it belonged to")
	}
}

// TestAgentTerminalInputRefusals covers the door: the endpoint takes a host
// token and nothing else, and a terminal that is not this host's own is the
// same 404 a terminal that never existed gets.
func TestAgentTerminalInputRefusals(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	term := h.openTerminal(t)

	tests := []struct {
		name   string
		id     string
		bearer string
		want   int
	}{
		{name: "no credential", id: term.ID, want: http.StatusUnauthorized},
		{name: "an API token", id: term.ID, bearer: h.readToken, want: http.StatusUnauthorized},
		{name: "an act token", id: term.ID, bearer: h.actToken, want: http.StatusUnauthorized},
		{name: "a terminal that does not exist", id: "nosuchterminal", bearer: h.hostSecret, want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, done := h.openInput(t, tt.id, tt.bearer)
			defer done()
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}
