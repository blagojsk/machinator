package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// createCleanupScheduleIn is create_cleanup_schedule's argument.
type createCleanupScheduleIn struct {
	Host         string   `json:"host" jsonschema:"the host's id or name"`
	Kinds        []string `json:"kinds" jsonschema:"what to prune: any of images, containers, volumes, build-cache"`
	EveryHours   int      `json:"every_hours" jsonschema:"how many hours between runs"`
	WhenDiskOver int      `json:"when_disk_over,omitempty" jsonschema:"also run when the disk is over this percent; omit to run on the interval only"`
	Enabled      *bool    `json:"enabled,omitempty" jsonschema:"whether the schedule runs; default true"`
}

const descCreateCleanupSchedule = "Schedule a Docker cleanup on a host: which kinds to prune, how often, and " +
	"optionally the disk usage that triggers one early. Requires the act scope and records an action event " +
	"naming the caller. Nothing is pruned by this call; run_cleanup does that now."

// createCleanupSchedule checks the act scope, resolves host and stores one
// schedule.
func (t *toolset) createCleanupSchedule(ctx context.Context, _ *mcp.CallToolRequest, in createCleanupScheduleIn) (*mcp.CallToolResult, model.CleanupSchedule, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.CleanupSchedule{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.CleanupSchedule{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	kinds := make([]model.PruneKind, len(in.Kinds))
	for i, k := range in.Kinds {
		kinds[i] = model.PruneKind(k)
	}
	sched := model.CleanupSchedule{Kinds: kinds, EveryHours: in.EveryHours, WhenDiskOver: in.WhenDiskOver, Enabled: true}
	if in.Enabled != nil {
		sched.Enabled = *in.Enabled
	}
	created, err := t.svc.AddCleanupSchedule(ctx, t.caller(ctx), host, sched)
	if err != nil {
		return nil, model.CleanupSchedule{}, t.requestErr(err, fmt.Sprintf("cleanup schedule for host %q", in.Host))
	}
	return nil, created, nil
}

// deleteCleanupScheduleIn is delete_cleanup_schedule's argument.
type deleteCleanupScheduleIn struct {
	Host string `json:"host" jsonschema:"the host's id or name"`
	ID   int64  `json:"id" jsonschema:"the schedule's id, as list_cleanup returns it"`
}

const descDeleteCleanupSchedule = "Delete one of a host's cleanup schedules. Requires the act scope and records " +
	"an action event naming the caller. What it already pruned stays pruned."

// deleteCleanupSchedule checks the act scope and removes one schedule.
func (t *toolset) deleteCleanupSchedule(ctx context.Context, _ *mcp.CallToolRequest, in deleteCleanupScheduleIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if err := t.svc.DeleteCleanupSchedule(ctx, t.caller(ctx), host, in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("cleanup schedule %d", in.ID))
	}
	return nil, struct{}{}, nil
}
