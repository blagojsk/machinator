package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestHandlerUnauthorized checks the wall every request meets before the SDK
// ever sees it: no bearer token, no session.
func TestHandlerUnauthorized(t *testing.T) {
	f := newFixture(t)
	f.seed(t)

	httpServer := httptest.NewServer(mcpserver.Handler(f.svc, "v-test", nil))
	defer httpServer.Close()

	resp, err := http.Post(httpServer.URL, "application/json", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["error"] != "unauthorized" {
		t.Errorf(`body["error"] = %q, want "unauthorized"`, body["error"])
	}
}

// bearerTransport adds the one header every authenticated request in this
// file needs, so the test below reads like an MCP client and not like an
// http.Client wearing one.
type bearerTransport struct {
	secret string
}

func (rt bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+rt.secret)
	return http.DefaultTransport.RoundTrip(req)
}

// TestHandlerAuthenticated drives a real MCP client, over real HTTP, through
// a bearer token the fixture's store issued the way [hub.Service.AuthenticateToken]
// expects one: a token no test ever sees except at the moment it is minted.
func TestHandlerAuthenticated(t *testing.T) {
	f := newFixture(t)
	f.seed(t)

	_, secret, err := f.org.CreateToken(context.Background(), "http-agent", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	httpServer := httptest.NewServer(mcpserver.Handler(f.svc, "v-test", nil))
	defer httpServer.Close()

	transport := &mcp.StreamableClientTransport{
		Endpoint:   httpServer.URL,
		HTTPClient: &http.Client{Transport: bearerTransport{secret: secret}},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "http-test-client", Version: "v0.0.0"}, nil)
	cs, err := client.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer cs.Close()

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if want := len(linesOf(staysFile)); len(tools.Tools) != want {
		t.Errorf("len(tools) = %d, want %d", len(tools.Tools), want)
	}

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "status"})
	if err != nil {
		t.Fatalf("CallTool(status): %v", err)
	}
	if res.IsError {
		t.Fatalf("status: IsError, content = %v", res.Content)
	}
}

const challengeURL = "https://hub.example.com/.well-known/oauth-protected-resource/mcp"

// TestHandlerChallenge checks the header a 401 at /mcp carries when the hub knows its public address, and that nothing
// else carries it.
func TestHandlerChallenge(t *testing.T) {
	f := newFixture(t, func(c *hub.Config) { c.Hosted = true })
	f.seed(t)
	_, secret, err := f.org.CreateToken(context.Background(), "lapsing", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if err := f.st.SetOrganizationDisabled(context.Background(), f.orgID, time.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}

	tests := []struct {
		name       string
		options    mcpserver.Options
		header     string
		status     int
		wantHeader string
	}{
		{"no credential, with the option", mcpserver.Options{ResourceMetadataURL: challengeURL}, "",
			http.StatusUnauthorized, `Bearer resource_metadata="` + challengeURL + `"`},
		{"a wrong credential, with the option", mcpserver.Options{ResourceMetadataURL: challengeURL}, "Bearer nope",
			http.StatusUnauthorized, `Bearer resource_metadata="` + challengeURL + `"`},
		{"no credential, without the option", mcpserver.Options{}, "", http.StatusUnauthorized, ""},
		{"a wrong credential, without the option", mcpserver.Options{}, "Bearer nope", http.StatusUnauthorized, ""},
		{"a lapsed organization's 402 has none", mcpserver.Options{ResourceMetadataURL: challengeURL}, "Bearer " + secret,
			http.StatusPaymentRequired, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(mcpserver.HandlerWithOptions(f.svc, "v-test", nil, tt.options))
			defer srv.Close()
			req, err := http.NewRequest(http.MethodPost, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			if got := resp.Header.Get("WWW-Authenticate"); got != tt.wantHeader {
				t.Errorf("WWW-Authenticate = %q, want %q", got, tt.wantHeader)
			}
			var body map[string]string
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if tt.status == http.StatusUnauthorized && body["error"] != "unauthorized" {
				t.Errorf(`body = %v, want {"error": "unauthorized"}`, body)
			}
		})
	}
}

// TestStandingRequestEndsWhenTheHubStops covers the GET an MCP client keeps open for what the server may have to say.
func TestStandingRequestEndsWhenTheHubStops(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	_, secret, err := f.org.CreateToken(context.Background(), "standing", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	inner := mcpserver.Handler(f.svc, "v-test", nil)
	opened, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			inner.ServeHTTP(w, r)
			return
		}
		opened <- struct{}{}
		inner.ServeHTTP(w, r)
		ended <- struct{}{}
	}))
	defer httpServer.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "standing", Version: "v0.0.0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: httpServer.URL, HTTPClient: &http.Client{Transport: bearerTransport{secret: secret}},
	}, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer cs.Close()
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the client opened no standing request")
	}
	select {
	case <-ended:
		t.Fatal("the standing request ended before the hub was told to stop")
	case <-time.After(200 * time.Millisecond):
	}
	f.svc.Stop()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the standing request did not end with the hub")
	}
}
