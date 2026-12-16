package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// previewDSN is a database holding the shop project with one application on a host that serves a wildcard domain.
func previewDSN(t *testing.T) (dsn, key string, org *store.OrgStore) {
	t.Helper()
	dsn = storetest.DSN(t)
	key = randomKey(t)
	setupAppWithHost(t, dsn, "shop", "storefront", "web-1")
	_, org = openOrgStore(t, dsn, "default")
	host, err := org.HostByName(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if err := org.SetHostWildcard(context.Background(), host.ID, "preview.example.test"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	if err := org.SetHostProxy(context.Background(), host.ID, true, "ops@example.test"); err != nil {
		t.Fatalf("SetHostProxy: %v", err)
	}
	return dsn, key, org
}

func TestAppPreviewCommands(t *testing.T) {
	dsn, key, org := previewDSN(t)
	ctx := context.Background()
	base := []string{"--secrets-key", key, "--database-url", dsn}
	run := func(args ...string) (int, string, string) {
		flags := base
		if args[0] == "list" || args[0] == "remove" {
			flags = []string{"--database-url", dsn}
		}
		return runCLI(t, append(append([]string{"app", "preview"}, args...), flags...)...)
	}

	t.Run("settings with no flag prints the defaults", func(t *testing.T) {
		code, out, errOut := run("settings", "shop", "production", "storefront")
		if code != exitOK || !strings.Contains(out, "enabled false") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	})
	t.Run("usage errors", func(t *testing.T) {
		for name, args := range map[string][]string{
			"enable without a host":      {"settings", "shop", "production", "storefront", "--enable"},
			"enable and disable":         {"settings", "shop", "production", "storefront", "--enable", "--disable", "--host", "web-1"},
			"add with both":              {"add", "shop", "production", "storefront", "--pr", "3", "--branch", "b", "--label", "b"},
			"add with neither":           {"add", "shop", "production", "storefront"},
			"add a branch with no label": {"add", "shop", "production", "storefront", "--branch", "b"},
			"settings with two operands": {"settings", "shop", "production"},
		} {
			if code, _, _ := run(args...); code != exitUsage {
				t.Errorf("%s: exit %d, want %d", name, code, exitUsage)
			}
		}
	})
	t.Run("enable writes the settings and the event names the operator", func(t *testing.T) {
		code, out, errOut := run("settings", "shop", "production", "storefront", "--enable", "--host", "web-1", "--max", "1")
		if code != exitOK || !strings.Contains(out, "enabled true") || !strings.Contains(out, "web-1") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		events, err := org.Events(ctx, store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatal(err)
		}
		var named int
		for _, e := range events {
			if strings.Contains(e.Message, "preview settings of storefront") && e.Actor == operatorActor() {
				named++
			}
		}
		if named != 1 {
			t.Errorf("%d settings events name the operator, want 1: %+v", named, events)
		}
	})
	var id string
	t.Run("add a branch leaves a queued deployment", func(t *testing.T) {
		code, out, errOut := run("add", "shop", "production", "storefront", "--branch", "feature", "--label", "feature")
		if code != exitOK || !strings.Contains(out, "storefront-feature") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		rows, err := org.Previews(ctx, store.PreviewFilter{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("previews = %+v, %v", rows, err)
		}
		id = rows[0].ID
		deployments, err := org.ListDeployments(ctx, rows[0].ApplicationID, 0)
		if err != nil || len(deployments) != 1 || deployments[0].Status != model.DeploymentQueued {
			t.Errorf("deployments = %+v, %v, want one queued", deployments, err)
		}
	})
	t.Run("list prints one line per preview with its status", func(t *testing.T) {
		code, out, errOut := run("list", "shop")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != exitOK || len(lines) != 2 || !strings.Contains(lines[1], "active") || !strings.Contains(lines[1], "branch feature") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
	})
	t.Run("remove leaves the row removing", func(t *testing.T) {
		code, out, errOut := run("remove", id)
		if code != exitOK || !strings.Contains(out, "removing") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		got, err := org.PreviewByID(ctx, id)
		if err != nil || got.Status != model.PreviewRemoving {
			t.Errorf("preview = %+v, %v", got, err)
		}
	})
}

// TestManagementCommandsRefuseAroundAPreview drives the six commands that would change or take away a preview's
// application or what is above it, each answering exactly one sentence and leaving the rows as they were.
func TestManagementCommandsRefuseAroundAPreview(t *testing.T) {
	dsn, key, org := previewDSN(t)
	ctx := context.Background()
	if code, _, errOut := runCLI(t, "app", "preview", "settings", "shop", "production", "storefront",
		"--enable", "--host", "web-1", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("enable: %d %s", code, errOut)
	}
	if code, _, errOut := runCLI(t, "app", "preview", "add", "shop", "production", "storefront",
		"--branch", "feature", "--label", "feature", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("add: %d %s", code, errOut)
	}
	previews, err := org.Previews(ctx, store.PreviewFilter{})
	if err != nil || len(previews) != 1 {
		t.Fatalf("previews = %+v, %v", previews, err)
	}
	pv := previews[0]
	eventsBefore, _ := org.Events(ctx, store.EventFilter{})
	db := []string{"--database-url", dsn}
	cat := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	const isPreview = "a preview is changed through its base application"
	const hasPreviews = "the application still has previews"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"app set on a preview", cat([]string{"app", "set", pv.Name, "--project", "shop", "--env", "preview", "--source-ref", "x"}, db), isPreview},
		{"app settings set on a preview", cat([]string{"app", "settings", "set", pv.Name, "--project", "shop", "--env", "preview",
			"--service", "web", "--port", "8080:80", "--volume", "/data:/data", "--cpus", "8"}, db), isPreview},
		{"app remove of a preview", cat([]string{"app", "remove", pv.Name, "--project", "shop", "--env", "preview"}, db), isPreview},
		{"app remove of a base with a live preview", cat([]string{"app", "remove", "storefront", "--project", "shop", "--env", "production"}, db), hasPreviews},
		{"env remove above a preview", cat([]string{"env", "remove", "preview", "--project", "shop"}, db), hasPreviews},
		{"project remove above a preview", cat([]string{"project", "remove", "shop"}, db), hasPreviews},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(t, tc.args...)
			if code == exitOK || code == exitUsage {
				t.Fatalf("exit %d, stdout %q, stderr %q, want a refusal", code, out, errOut)
			}
			if got := strings.TrimSpace(errOut); got != "machinator: "+tc.want {
				t.Errorf("stderr = %q, want exactly %q", got, "machinator: "+tc.want)
			}
		})
	}
	t.Run("the rows are as they were and nothing was written", func(t *testing.T) {
		app, err := org.ApplicationByID(ctx, pv.ApplicationID)
		if err != nil || app.PreviewOf == "" {
			t.Errorf("the preview's application = %+v, %v", app, err)
		}
		got, err := org.PreviewByID(ctx, pv.ID)
		if err != nil || got.Status != model.PreviewActive {
			t.Errorf("preview = %+v, %v", got, err)
		}
		eventsAfter, _ := org.Events(ctx, store.EventFilter{})
		if len(eventsAfter) != len(eventsBefore) {
			t.Errorf("%d events became %d", len(eventsBefore), len(eventsAfter))
		}
	})
}
