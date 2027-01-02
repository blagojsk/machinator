package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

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
