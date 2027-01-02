package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// onlineHost adds a host and reports it once, which is what every command to
// it requires.
func (f *fixture) onlineHost(t *testing.T, name string) model.Host {
	t.Helper()
	host, _, err := f.org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	report := model.Report{Host: model.HostInfo{Hostname: name}, Sample: model.Sample{At: time.Now()}}
	if _, err := f.svc.Ingest(context.Background(), host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return host
}

func TestToolDescriptionsSayWhatAProgressTokenDoes(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	byName := map[string]string{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool.Description
	}
	for _, name := range []string{"deploy_application", "rollback_application", "create_database", "backup_database",
		"restore_backup", "provision_server", "start_runbook"} {
		d := byName[name]
		if !strings.Contains(d, "progress token") || !strings.Contains(d, "10 minutes") {
			t.Errorf("%s: description does not say what a progress token does: %q", name, d)
		}
	}
	for _, name := range []string{"verify_backup", "get_deployment"} {
		if strings.Contains(byName[name], "progress token") {
			t.Errorf("%s mentions a progress token", name)
		}
	}
	// The outcome is still read afterwards.
	for name, phrase := range map[string]string{
		"deploy_application": "get_deployment", "backup_database": "list_backups", "start_runbook": "get_runbook_run",
	} {
		if !strings.Contains(byName[name], phrase) {
			t.Errorf("%s no longer says to read %s afterwards", name, phrase)
		}
	}
}
