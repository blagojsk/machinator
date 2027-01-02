package web

import (
	_ "embed"
	"slices"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/oidc/oidctest"
)

// Every route of the dashboard, of a hosted hub with single sign-on and an authorization server: the ones that stay
// when the features that act are gone, and the ones that go with them. A route of stays.txt is never dropped.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func TestEveryPageThatStaysIsServed(t *testing.T) {
	stays, goes := strings.Split(strings.TrimSpace(staysFile), "\n"), strings.Split(strings.TrimSpace(goesFile), "\n")
	iss := oidctest.New(t)
	svc := hub.New(storetest.Open(t), hub.Config{
		Hosted: true, PublicURL: "https://hub.example.com", OAuthResource: "https://hub.example.com/mcp",
		SingleSignOn: &hub.SingleSignOn{Issuer: iss.URL, ClientID: iss.ClientID, ClientSecret: iss.ClientSecret,
			Client: iss.Client()},
	}, nil)
	s, _, err := newServer(svc, "test", nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	for _, page := range stays {
		if !slices.Contains(s.patterns, page) {
			t.Errorf("%s stays and is not served", page)
		}
		if slices.Contains(goes, page) {
			t.Errorf("%s is in both lists", page)
		}
	}
	for _, page := range s.patterns {
		if !slices.Contains(stays, page) && !slices.Contains(goes, page) {
			t.Errorf("%s is served and is in neither list", page)
		}
	}
}
