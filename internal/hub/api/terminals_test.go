package api

import (
	"context"
	"net/http"
	"testing"
)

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

// TestAgentTerminalInputRefusals covers the door: the endpoint takes a host
// token and nothing else, and a terminal that is not this host's own is the
// same 404 a terminal that never existed gets.
func TestAgentTerminalInputRefusals(t *testing.T) {
	h := newTestHub(t)

	tests := []struct {
		name   string
		id     string
		bearer string
		want   int
	}{
		{name: "no credential", id: "nosuchterminal", want: http.StatusUnauthorized},
		{name: "an API token", id: "nosuchterminal", bearer: h.readToken, want: http.StatusUnauthorized},
		{name: "an act token", id: "nosuchterminal", bearer: h.actToken, want: http.StatusUnauthorized},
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
