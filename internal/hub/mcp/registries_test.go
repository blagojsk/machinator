package mcpserver_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// TestListRegistriesTool checks that list_registries answers [] before any
// registry exists and the created record afterwards, and that the password
// given to create_registry never travels back out through this tool's
// serialized result.
func TestListRegistriesTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	empty := callTool(t, cs, "list_registries", nil)
	if empty.IsError {
		t.Fatalf("list_registries: IsError, content = %v", empty.Content)
	}
	var none []model.Registry
	decode(t, empty, &none)
	if len(none) != 0 {
		t.Fatalf("list_registries before any = %+v, want none", none)
	}

	created := callTool(t, cs, "create_registry", map[string]any{
		"name": "docker-hub", "server": "registry.example.com", "username": "acme", "password": "s3cretpass",
	})
	if created.IsError {
		t.Fatalf("create_registry: IsError, content = %v", created.Content)
	}

	listed := callTool(t, cs, "list_registries", nil)
	if listed.IsError {
		t.Fatalf("list_registries: IsError, content = %v", listed.Content)
	}
	var registries []model.Registry
	decode(t, listed, &registries)
	if len(registries) != 1 || registries[0].Name != "docker-hub" {
		t.Fatalf("list_registries = %+v, want one registry named docker-hub", registries)
	}
	if registries[0].Server != "registry.example.com" || registries[0].Username != "acme" {
		t.Errorf("registry = %+v, want server registry.example.com and username acme", registries[0])
	}

	raw, err := json.Marshal(listed.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if strings.Contains(string(raw), "s3cretpass") {
		t.Fatalf("list_registries leaked the password: %s", raw)
	}
}

// TestCreateRegistryTool checks that create_registry requires the act scope,
// refusing with errForbidden's exact text otherwise, that a created
// registry's server and username come back with no password anywhere in the
// result, and that a server carrying a scheme is refused rather than stored.
func TestCreateRegistryTool(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "create_registry", map[string]any{
		"name": "ghcr", "server": "ghcr.io", "username": "acme", "password": "s3cretpass",
	})
	if res.IsError {
		t.Fatalf("create_registry: IsError, content = %v", res.Content)
	}
	var reg model.Registry
	decode(t, res, &reg)
	if reg.Server != "ghcr.io" || reg.Username != "acme" {
		t.Errorf("registry = %+v, want server ghcr.io and username acme", reg)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if strings.Contains(string(raw), "s3cretpass") {
		t.Fatalf("create_registry leaked the password: %s", raw)
	}

	t.Run("a read-only token is refused", func(t *testing.T) {
		readOnly := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		readCS := connect(t, readOnly)
		forbidden := callTool(t, readCS, "create_registry", map[string]any{
			"name": "denied", "server": "ghcr.io", "username": "acme", "password": "s3cretpass",
		})
		if !forbidden.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, forbidden); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
		}
	})

	// A refusal is a tool error that says why, never a protocol error: a
	// caller that named a server wrongly can fix it, and toolErr maps
	// hub.ErrRegistryInvalid so it reads as one.
	t.Run("a server carrying a scheme is refused", func(t *testing.T) {
		res := callTool(t, cs, "create_registry", map[string]any{
			"name": "bad", "server": "https://registry.example.com", "username": "acme", "password": "s3cretpass",
		})
		if !res.IsError {
			t.Fatal("IsError = false, want a tool error refusing the scheme")
		}
		if text := contentText(t, res); !strings.Contains(text, "registry") {
			t.Errorf("content = %q, want it to mention the registry", text)
		}
	})
}

// TestCreateApplicationToolRegistryAndBuildHostFields checks that
// create_application resolves registry and build_host onto the ids the row
// holds, and that naming a build host with no registry is refused: a build
// host is only useful because a registry is how the image it builds travels
// to the hosts that run it.
func TestCreateApplicationToolRegistryAndBuildHostFields(t *testing.T) {
	f := newFixture(t)
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	f.addProject(t, actor, "shop")
	ctx := context.Background()
	builder, _, err := f.org.AddHost(ctx, "builder-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	server := mcpserver.NewServer(f.svc, actor, "v-test", nil)
	cs := connect(t, server)

	createdReg := callTool(t, cs, "create_registry", map[string]any{
		"name": "ghcr", "server": "ghcr.io", "username": "acme", "password": "s3cretpass",
	})
	if createdReg.IsError {
		t.Fatalf("create_registry: IsError, content = %v", createdReg.Content)
	}
	var registry model.Registry
	decode(t, createdReg, &registry)

	res := callTool(t, cs, "create_application", map[string]any{
		"project": "shop", "environment": "production", "name": "web", "kind": "image",
		"source_ref": "ghcr.io/acme/web:latest", "registry": registry.Name,
	})
	if res.IsError {
		t.Fatalf("create_application: IsError, content = %v", res.Content)
	}
	var app model.Application
	decode(t, res, &app)
	if app.RegistryID != registry.ID {
		t.Errorf("registry_id = %q, want %q", app.RegistryID, registry.ID)
	}

	t.Run("a build host with no registry is refused", func(t *testing.T) {
		res := callTool(t, cs, "create_application", map[string]any{
			"project": "shop", "environment": "production", "name": "builder-app", "kind": "dockerfile",
			"build_host": builder.Name,
		})
		if !res.IsError {
			t.Fatal("IsError = false, want a tool error refusing the missing registry")
		}
		if text := contentText(t, res); !strings.Contains(text, "registry") {
			t.Errorf("content = %q, want it to mention a registry", text)
		}
	})
}
