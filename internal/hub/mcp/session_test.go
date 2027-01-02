package mcpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The verifier and challenge of RFC 7636, Appendix B.
const (
	rfcVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	rfcChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	grantIssuer  = "https://hub.example.test"
	grantCB      = "https://app.example/cb"
)

// grantFor makes a member of f's organization with role and returns the secrets of an OAuth grant they consented to
// with read and act, and the member's id.
func (f *fixture) grantFor(t *testing.T, email string, role model.Role) (hub.OAuthTokens, string) {
	t.Helper()
	ctx := context.Background()
	client, err := f.svc.RegisterOAuthClient(ctx, "Assistant", []string{grantCB})
	if err != nil {
		t.Fatalf("RegisterOAuthClient: %v", err)
	}
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: email})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, role); err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	session, err := f.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	viewer, err := f.svc.Viewer(ctx, session, f.orgID)
	if err != nil {
		t.Fatalf("Viewer: %v", err)
	}
	code, _, err := f.svc.AuthorizeOAuth(ctx, viewer, hub.OAuthRequest{
		ClientID: client.ID, RedirectURI: grantCB, ResponseType: "code", CodeChallenge: rfcChallenge,
		CodeChallengeMethod: "S256", State: "s", Scope: "read act", Resource: grantIssuer + "/mcp",
	})
	if err != nil {
		t.Fatalf("AuthorizeOAuth: %v", err)
	}
	tokens, err := f.svc.ExchangeOAuthCode(ctx, hub.OAuthTokenRequest{
		Code: code, CodeVerifier: rfcVerifier, ClientID: client.ID, RedirectURI: grantCB, Resource: grantIssuer + "/mcp",
	})
	if err != nil {
		t.Fatalf("ExchangeOAuthCode: %v", err)
	}
	return tokens, user.ID
}

func newGrantFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, func(c *hub.Config) {
		c.PublicURL = grantIssuer + "/"
		c.OAuthResource = grantIssuer + "/mcp"
	})
	f.seed(t)
	return f
}

// TestSessionFollowsTheMember checks that a session that is already open acts as the person is now, not as they were
// when it opened.
func TestSessionFollowsTheMember(t *testing.T) {
	f := newGrantFixture(t)
	tokens, userID := f.grantFor(t, "op@example.test", model.RoleOperator)

	srv := httptest.NewServer(mcpserver.Handler(f.svc, "v-test", nil))
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "v0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerTransport{secret: tokens.AccessToken}},
	}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cs.Close()

	create := func(name string) *mcp.CallToolResult {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "create_check", Arguments: map[string]any{"name": name, "url": "https://example.test/" + name},
		})
		if err != nil {
			t.Fatalf("CallTool(create_check): %v", err)
		}
		return res
	}
	steps := []struct {
		name    string
		demote  bool
		wantErr string
	}{
		{"an operator may act", false, ""},
		{"the same session, once the member is a viewer, may not", true, "forbidden: token lacks act scope"},
	}
	for i, tt := range steps {
		t.Run(tt.name, func(t *testing.T) {
			if tt.demote {
				if _, err := f.st.AddMembership(context.Background(), f.orgID, userID, model.RoleViewer); err != nil {
					t.Fatalf("AddMembership: %v", err)
				}
			}
			res := create("check-" + string(rune('a'+i)))
			if tt.wantErr == "" {
				if res.IsError {
					t.Fatalf("refused: %s", textOf(res))
				}
				return
			}
			if !res.IsError || !strings.Contains(textOf(res), tt.wantErr) {
				t.Fatalf("IsError = %v, content = %q; want a refusal containing %q", res.IsError, textOf(res), tt.wantErr)
			}
		})
	}
}

func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// TestSessionBelongsToItsToken checks that a session is served only to the token that opened it.
func TestSessionBelongsToItsToken(t *testing.T) {
	f := newGrantFixture(t)
	opener, _ := f.grantFor(t, "a@example.test", model.RoleOperator)
	other, _ := f.grantFor(t, "b@example.test", model.RoleOperator)
	_, orgToken, err := f.org.CreateToken(context.Background(), "second", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	srv := httptest.NewServer(mcpserver.Handler(f.svc, "v-test", nil))
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "v0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerTransport{secret: opener.AccessToken}},
	}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cs.Close()

	call := func(secret string) int {
		body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"status","arguments":{}}}`
		req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Mcp-Session-Id", cs.ID())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	tests := []struct {
		name   string
		secret string
		served bool
	}{
		{"the token that opened it", opener.AccessToken, true},
		{"another member's grant", other.AccessToken, false},
		{"another token of the organization", orgToken, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status := call(tt.secret)
			if served := status == http.StatusOK; served != tt.served {
				t.Errorf("status = %d, served = %v, want served = %v", status, served, tt.served)
			}
		})
	}
}
