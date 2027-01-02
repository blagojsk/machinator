package web

import (
	_ "embed"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

// staysFile is every route of the dashboard of a hosted hub with single sign-on and an authorization server.
//
//go:embed testdata/stays.txt
var staysFile string

// allPages configures a hub to serve every route of staysFile.
func allPages(t *testing.T) func(*hub.Config) {
	t.Helper()
	iss := oidctest.New(t)
	return func(c *hub.Config) {
		c.Hosted, c.PublicURL, c.OAuthResource = true, testIssuer, testIssuer+"/mcp"
		c.SingleSignOn = &hub.SingleSignOn{Issuer: iss.URL, ClientID: iss.ClientID, ClientSecret: iss.ClientSecret,
			Client: iss.Client()}
	}
}

// pagesThatStay is the lines of staysFile.
func pagesThatStay() []string { return strings.Split(strings.TrimSpace(staysFile), "\n") }

func TestTheDashboardServesExactlyThesePages(t *testing.T) {
	want := pagesThatStay()
	var cfg hub.Config
	allPages(t)(&cfg)
	s, _, err := newServer(hub.New(storetest.Open(t), cfg, nil), "test", nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	for _, page := range want {
		if !slices.Contains(s.patterns, page) {
			t.Errorf("%s is not served", page)
		}
	}
	for _, page := range s.patterns {
		if !slices.Contains(want, page) {
			t.Errorf("%s is served and is not in testdata/stays.txt", page)
		}
	}
	if len(s.patterns) != len(want) {
		t.Errorf("%d patterns are registered, want %d", len(s.patterns), len(want))
	}
}
