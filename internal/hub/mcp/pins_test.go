package mcpserver_test

import (
	_ "embed"
	"os"
	"slices"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// Every tool: the ones that stay when the features that act are gone, and the ones that go with them. A tool of
// stays.txt is never dropped.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func TestEveryToolThatStaysIsListed(t *testing.T) {
	stays, goes := strings.Split(strings.TrimSpace(staysFile), "\n"), strings.Split(strings.TrimSpace(goesFile), "\n")
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	listed := registeredTools(t, connect(t, server))
	for _, tool := range stays {
		if !slices.Contains(listed, tool) {
			t.Errorf("%s stays and is not listed", tool)
		}
		if slices.Contains(goes, tool) {
			t.Errorf("%s is in both lists", tool)
		}
	}
	for _, tool := range listed {
		if !slices.Contains(stays, tool) && !slices.Contains(goes, tool) {
			t.Errorf("%s is listed and is in neither list", tool)
		}
	}
	t.Run("a tool stays with its route", func(t *testing.T) {
		raw, err := os.ReadFile("../api/testdata/stays.txt")
		if err != nil {
			t.Fatal(err)
		}
		routes := strings.Split(strings.TrimSpace(string(raw)), "\n")
		for route, tool := range mirrored {
			if slices.Contains(routes, route) != slices.Contains(stays, tool) {
				t.Errorf("%s and its tool %s are not both in stays.txt", route, tool)
			}
		}
	})
}
