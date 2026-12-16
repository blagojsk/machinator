package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

const descListReleases = "List the agent releases the hub knows about, newest first, with the one the hub itself " +
	"is running marked current. Use it to find the version update_agent takes."

// listReleases returns every release.
func (t *toolset) listReleases(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Release, error) {
	releases, err := t.svc.Releases(ctx)
	if err != nil {
		return nil, nil, t.toolErr(err, "releases")
	}
	return nil, orEmpty(releases), nil
}

// mountMetricsIn is mount_metrics' argument: get_metrics' own, and which
// mount.
type mountMetricsIn struct {
	metricsIn
	Path string `json:"path" jsonschema:"the mount's path, such as / or /data, as mount_usage lists it"`
}

const descMountMetrics = "Return one mount's disk usage samples since a point in time, averaged into fixed-width " +
	"buckets. Use it to see how fast a filesystem is filling, once mount_usage has pointed at it."

// mountMetrics resolves host and returns one mount's samples since the
// requested window, bucketed to the requested step.
func (t *toolset) mountMetrics(ctx context.Context, _ *mcp.CallToolRequest, in mountMetricsIn) (*mcp.CallToolResult, []model.MountSample, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if in.Path == "" {
		return nil, nil, fmt.Errorf("path is required")
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), time.Now())
	if err != nil {
		return nil, nil, fmt.Errorf("since: %w", err)
	}
	step := in.StepSeconds
	if step <= 0 {
		step = defaultMetricsStep
	}
	samples, tier, err := t.svc.MountMetrics(ctx, t.caller(ctx), host.ID, in.Path, since, time.Duration(step)*time.Second)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("metrics for mount %q on host %q", in.Path, in.Host))
	}
	return tierResult(len(samples), tier), orEmpty(samples), nil
}
