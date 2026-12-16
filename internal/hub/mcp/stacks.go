package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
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
	descStartStack = "Start every container of a compose project on a host and record who asked for it. Requires " +
		"the act scope. Containers are acted on in no dependency order, four at a time; one that needs another " +
		"restarts under its own restart policy until it comes up. A container already running answers ok."
	descStopStack = "Stop every container of a compose project on a host, after a 10 second grace period each, and " +
		"record who asked for it. Requires the act scope. Nothing is removed: no container, volume or network. " +
		"A cleanup schedule's prune removes a stopped stack's containers, and an all prune their volumes, so " +
		"check list_cleanup before leaving one stopped on a host that prunes. A stopped application stack comes " +
		"back at that application's next deploy. The agent refuses the project it runs in. Containers are acted " +
		"on in no dependency order."
	descRestartStack = "Restart every container of a compose project on a host and record who asked for it. " +
		"Requires the act scope. Containers are acted on in no dependency order, four at a time. The agent " +
		"refuses the project it runs in."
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

// stackVerb is containerVerb for the three stack lifecycle tools.
func (t *toolset) stackVerb(ctx context.Context, in stackIn, act func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)) (*mcp.CallToolResult, model.CommandResult, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CommandResult{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	res, err := act(ctx, t.caller(ctx), host, in.Stack)
	if err != nil {
		return nil, model.CommandResult{}, t.toolErr(err, fmt.Sprintf("stack %q on host %q", in.Stack, in.Host))
	}
	return nil, res, nil
}

func (t *toolset) startStack(ctx context.Context, _ *mcp.CallToolRequest, in stackIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.stackVerb(ctx, in, t.svc.StartStack)
}

func (t *toolset) stopStack(ctx context.Context, _ *mcp.CallToolRequest, in stackIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.stackVerb(ctx, in, t.svc.StopStack)
}

func (t *toolset) restartStack(ctx context.Context, _ *mcp.CallToolRequest, in stackIn) (*mcp.CallToolResult, model.CommandResult, error) {
	return t.stackVerb(ctx, in, t.svc.RestartStack)
}
