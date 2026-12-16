package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// TestListGitSourcesTool checks that list_git_sources answers [] before any
// source exists and the created record afterwards, for a read-only token --
// listing carries no private material, so it needs no more than read.
func TestListGitSourcesTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	empty := callTool(t, cs, "list_git_sources", nil)
	if empty.IsError {
		t.Fatalf("list_git_sources: IsError, content = %v", empty.Content)
	}
	var none []model.GitSource
	decode(t, empty, &none)
	if len(none) != 0 {
		t.Fatalf("list_git_sources before any = %+v, want none", none)
	}

	created := callTool(t, cs, "create_git_source", map[string]any{"name": "ci", "kind": "deploy_key"})
	if created.IsError {
		t.Fatalf("create_git_source: IsError, content = %v", created.Content)
	}

	listed := callTool(t, cs, "list_git_sources", nil)
	if listed.IsError {
		t.Fatalf("list_git_sources: IsError, content = %v", listed.Content)
	}
	var sources []model.GitSource
	decode(t, listed, &sources)
	if len(sources) != 1 || sources[0].Name != "ci" {
		t.Fatalf("list_git_sources = %+v, want one source named ci", sources)
	}
}

// TestCreateGitSourceTool checks that create_git_source requires the act
// scope, that a deploy_key source comes back with a public line, and that an
// unknown kind is a tool error rather than a protocol failure.
func TestCreateGitSourceTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "create_git_source", map[string]any{"name": "ci", "kind": "deploy_key"})
	if res.IsError {
		t.Fatalf("create_git_source: IsError, content = %v", res.Content)
	}
	var src model.GitSource
	decode(t, res, &src)
	if src.Kind != model.DeployKeySource {
		t.Errorf("kind = %q, want %q", src.Kind, model.DeployKeySource)
	}
	if !strings.HasPrefix(src.PublicKey, "ssh-ed25519 ") {
		t.Errorf("public key = %q, want an ssh-ed25519 line", src.PublicKey)
	}

	t.Run("a read-only token is refused", func(t *testing.T) {
		readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		readCS := connect(t, readOnly)
		forbidden := callTool(t, readCS, "create_git_source", map[string]any{"name": "denied", "kind": "deploy_key"})
		if !forbidden.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, forbidden); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	t.Run("an unknown kind is a tool error", func(t *testing.T) {
		bad := callTool(t, cs, "create_git_source", map[string]any{"name": "bad", "kind": "svn"})
		if !bad.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, bad); !strings.Contains(text, "not a git source kind") {
			t.Errorf("content = %q, want it to contain %q", text, "not a git source kind")
		}
	})
}

// TestCreateApplicationToolGitSourceFields checks that create_application
// accepts source_id, base_dir and watch_paths and returns them on the
// created record, the same three columns the API's application endpoints
// round-trip.
func TestCreateApplicationToolGitSourceFields(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	f.addProject(t, actor, "shop")

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	src := callTool(t, cs, "create_git_source", map[string]any{"name": "ci", "kind": "deploy_key"})
	if src.IsError {
		t.Fatalf("create_git_source: IsError, content = %v", src.Content)
	}
	var source model.GitSource
	decode(t, src, &source)

	res := callTool(t, cs, "create_application", map[string]any{
		"project": "shop", "environment": "production", "name": "web", "kind": "compose",
		"source_ref":  "github.com/x/y",
		"source_id":   source.ID,
		"base_dir":    "services/api",
		"watch_paths": []string{"services/api", "shared"},
	})
	if res.IsError {
		t.Fatalf("create_application: IsError, content = %v", res.Content)
	}
	var app model.Application
	decode(t, res, &app)
	if app.SourceID != source.ID {
		t.Errorf("source_id = %q, want %q", app.SourceID, source.ID)
	}
	if app.BaseDir != "services/api" {
		t.Errorf("base_dir = %q, want %q", app.BaseDir, "services/api")
	}
	if len(app.WatchPaths) != 2 || app.WatchPaths[0] != "services/api" || app.WatchPaths[1] != "shared" {
		t.Errorf("watch_paths = %+v, want [services/api shared]", app.WatchPaths)
	}
}

// TestDeployApplicationToolRef checks that deploy_application's ref
// argument reaches the queued deployment: the same override the API's
// optional deploy body offers.
func TestDeployApplicationToolRef(t *testing.T) {
	f := newFixture(t, func(cfg *hub.Config) { cfg.DeployTimeout = 2 * time.Second })
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	ctx := context.Background()
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project := f.addProject(t, actor, "shop")
	app := f.addApplication(t, actor, project.ID, []string{host.ID})

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	commit := strings.Repeat("a", 40)
	res := callTool(t, cs, "deploy_application", map[string]any{
		"project": "shop", "environment": "production", "application": app.Name, "ref": commit,
	})
	if res.IsError {
		t.Fatalf("deploy_application: IsError, content = %v", res.Content)
	}
	var rows []model.Deployment
	decode(t, res, &rows)
	if len(rows) == 0 {
		t.Fatal("deploy_application queued nothing")
	}
	for _, row := range rows {
		if row.Ref != commit {
			t.Errorf("ref = %q, want %q", row.Ref, commit)
		}
	}
}
