package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// stackIn is the argument of the tools that name one compose project on one host.
type stackIn struct {
	Host  string `json:"host" jsonschema:"the host's id or name"`
	Stack string `json:"stack" jsonschema:"the compose project name"`
}

const (
	descListStacks = "List the compose projects on a host, each with its owner (application, database or " +
		"discovered), its state (running, partial or stopped), its services and its containers. Use this to see " +
		"whether an application is whole, rather than reading its containers one by one."
	descGetStack = "Return one compose project on a host: its owner, its state, its services and its containers. " +
		"Use this once list_stacks or a stack_degraded event has named the project."
)

// listStacks resolves host and returns its stacks.
func (t *toolset) listStacks(ctx context.Context, _ *mcp.CallToolRequest, in hostIn) (*mcp.CallToolResult, []model.Stack, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	stacks, err := t.svc.Stacks(ctx, t.caller(ctx), host.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("stacks for host %q", in.Host))
	}
	return nil, stacks, nil
}

// getStack resolves host and returns one stack of it.
func (t *toolset) getStack(ctx context.Context, _ *mcp.CallToolRequest, in stackIn) (*mcp.CallToolResult, model.Stack, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.Stack{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	stack, err := t.svc.Stack(ctx, t.caller(ctx), host.ID, in.Stack)
	if err != nil {
		return nil, model.Stack{}, t.toolErr(err, fmt.Sprintf("stack %q on host %q", in.Stack, in.Host))
	}
	return nil, stack, nil
}
