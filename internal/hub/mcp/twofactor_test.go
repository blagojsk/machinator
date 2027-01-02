package mcpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestMCPIgnoresTheTwoFactorRequirement: an API token reaches the MCP endpoint
// with the hub-wide requirement on and no second factor enrolled anywhere.
func TestMCPIgnoresTheTwoFactorRequirement(t *testing.T) {
	for _, require := range []bool{false, true} {
		name := "requirement off"
		if require {
			name = "requirement on"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(c *hub.Config) { c.RequireTwoFactor = require })
			f.seed(t)
			_, secret, err := f.org.CreateToken(context.Background(), "agent", []model.Scope{model.ScopeRead}, time.Time{}, "")
			if err != nil {
				t.Fatalf("CreateToken: %v", err)
			}
			server := httptest.NewServer(mcpserver.Handler(f.svc, "v-test", nil))
			defer server.Close()

			client := mcp.NewClient(&mcp.Implementation{Name: "tf-test", Version: "v0.0.0"}, nil)
			cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
				Endpoint: server.URL, HTTPClient: &http.Client{Transport: bearerTransport{secret: secret}},
			}, nil)
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			defer cs.Close()
			if res := callTool(t, cs, "status", nil); res.IsError {
				t.Errorf("status: IsError, content = %v", res.Content)
			}
		})
	}
}
