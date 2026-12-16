package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

const descListRegistries = "List the image registries the hub holds a credential for: what a private image is " +
	"pulled with, and what a build host pushes to. The server and the username are in the result and the " +
	"password never is -- there is no field for one on the record and no tool that reads one back. Use it to " +
	"find the registry name create_application takes."

// listRegistries returns the organization's registries. There is deliberately
// no tool over a registry's password: it is what one `docker login` on a host
// reads, and nothing above the deploy sees it.
func (t *toolset) listRegistries(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Registry, error) {
	registries, err := t.svc.ListRegistries(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "registries")
	}
	return nil, registries, nil
}

// createRegistryIn is create_registry's argument. All four are required: a
// credential missing a half is a login that fails on a host minutes later.
type createRegistryIn struct {
	Name     string `json:"name" jsonschema:"the registry's name, unique inside the organization"`
	Server   string `json:"server" jsonschema:"the registry host, such as registry.example.com or ghcr.io; no scheme and no path"`
	Username string `json:"username" jsonschema:"the username to log in with, which also namespaces the images a build host pushes"`
	Password string `json:"password" jsonschema:"the password or access token; sealed at rest and never returned by anything"`
}

const descCreateRegistry = "Store a credential for an image registry, so a kind=image application can name a " +
	"private image and a build host has somewhere to push what it built. Requires the act scope and records an " +
	"action event naming the caller. The password is sealed at rest and is shown again nowhere -- replace the " +
	"registry rather than trying to read one back."

// createRegistry checks the act scope and stores one registry credential.
func (t *toolset) createRegistry(ctx context.Context, _ *mcp.CallToolRequest, in createRegistryIn) (*mcp.CallToolResult, model.Registry, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Registry{}, err
	}
	reg, err := t.svc.CreateRegistry(ctx, t.caller(ctx), in.Name, in.Server, in.Username, in.Password)
	if err != nil {
		return nil, model.Registry{}, t.toolErr(err, fmt.Sprintf("registry %q", in.Name))
	}
	return nil, reg, nil
}

// deleteRegistryIn is delete_registry's argument.
type deleteRegistryIn struct {
	Registry string `json:"registry" jsonschema:"the registry's id or name, as list_registries returns it"`
}

const descDeleteRegistry = "Delete a registry credential. Requires the act scope and records an action event " +
	"naming the caller. It is refused while an application still reaches an image with it."

// deleteRegistry checks the act scope and removes one registry.
func (t *toolset) deleteRegistry(ctx context.Context, _ *mcp.CallToolRequest, in deleteRegistryIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	reg, err := t.svc.ResolveRegistry(ctx, t.caller(ctx), in.Registry)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("registry %q", in.Registry))
	}
	if err := t.svc.DeleteRegistry(ctx, t.caller(ctx), reg.ID); err != nil {
		return nil, struct{}{}, t.requestErr(err, fmt.Sprintf("registry %q", in.Registry))
	}
	return nil, struct{}{}, nil
}
