package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

const (
	descListEngines = "List the engine targets of a host, or of every host when no host is named: each target " +
		"with its newest sample, and never a connection URL. An engine is a program on a host that reports on " +
		"itself, PostgreSQL or nginx. Use this to see what is collected before reading a series with " +
		"engine_metrics."
	descEngineMetrics = "Return one engine target's samples since a point in time, averaged into fixed-width " +
		"buckets. A sample with present false means the engine did not answer, and is a gap rather than a zero. " +
		"The tier the series was read from is stated in the result's text."
	descSetEngine = "Create or replace an engine target on a host and record who asked for it. Requires the act " +
		"scope. A postgresql target names exactly one of database, a managed PostgreSQL database on that host " +
		"which needs no URL, and url, a connection URL for a PostgreSQL server that needs only the pg_monitor " +
		"role and is never shown again. An nginx target names no database; with no url, " +
		"http://127.0.0.1/nginx_status is probed and may simply be refused. Setting a name that exists with the " +
		"same kind replaces how it is reached and keeps its series; a different kind is refused."
	descRemoveEngine = "Remove an engine target and its series from a host and record who asked for it. Requires " +
		"the act scope."
)

// listEnginesIn is list_engines' argument: a host, or none for every host's.
type listEnginesIn struct {
	Host string `json:"host,omitempty" jsonschema:"the host's id or name; omit it to list every host's targets"`
}

// engineIn names one engine target on one host.
type engineIn struct {
	Host   string `json:"host" jsonschema:"the host's id or name"`
	Engine string `json:"engine" jsonschema:"the engine target's name"`
}

// engineMetricsIn is engine_metrics' argument: get_metrics' own, and which target.
type engineMetricsIn struct {
	metricsIn
	Engine string `json:"engine" jsonschema:"the engine target's name"`
}

// setEngineIn is set_engine's argument.
type setEngineIn struct {
	Host     string `json:"host" jsonschema:"the host's id or name"`
	Kind     string `json:"kind" jsonschema:"postgresql or nginx"`
	Name     string `json:"name" jsonschema:"the target's name, unique on the host; setting an existing name replaces it"`
	Database string `json:"database,omitempty" jsonschema:"a managed PostgreSQL database on the host, by id or name; postgresql only, and instead of url"`
	URL      string `json:"url,omitempty" jsonschema:"a postgres:// URL naming a user, a password and a host, for postgresql instead of database; an http or https stub_status URL for nginx, optional"`
}

// listEngines returns one host's targets, or every host's.
func (t *toolset) listEngines(ctx context.Context, _ *mcp.CallToolRequest, in listEnginesIn) (*mcp.CallToolResult, []model.EngineTarget, error) {
	hostID := ""
	if in.Host != "" {
		host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
		}
		hostID = host.ID
	}
	targets, err := t.svc.Engines(ctx, t.caller(ctx), hostID)
	if err != nil {
		return nil, nil, t.toolErr(err, "engines")
	}
	return nil, orEmpty(targets), nil
}

// engineMetrics returns one target's samples, with the tier in the text content as get_metrics does.
func (t *toolset) engineMetrics(ctx context.Context, _ *mcp.CallToolRequest, in engineMetricsIn) (*mcp.CallToolResult, []model.EngineSample, error) {
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	since, err := hub.ParseSince(orDefault(in.Since, defaultMetricsSince), t.svc.Now())
	if err != nil {
		return nil, nil, t.toolErr(err, "since")
	}
	step := in.StepSeconds
	if step <= 0 {
		step = defaultMetricsStep
	}
	samples, tier, err := t.svc.EngineMetrics(ctx, t.caller(ctx), host, in.Engine, since, time.Duration(step)*time.Second)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("engine %q on host %q", in.Engine, in.Host))
	}
	return tierResult(len(samples), tier), orEmpty(samples), nil
}

// setEngine is an upsert by name.
func (t *toolset) setEngine(ctx context.Context, _ *mcp.CallToolRequest, in setEngineIn) (*mcp.CallToolResult, model.EngineTarget, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.EngineTarget{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, model.EngineTarget{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	target, _, err := t.svc.SetEngine(ctx, t.caller(ctx), host, hub.EngineInput{
		Kind: model.EngineKind(in.Kind), Name: in.Name, Database: in.Database, URL: in.URL,
	})
	if err != nil {
		return nil, model.EngineTarget{}, t.requestErr(err, fmt.Sprintf("host %q", in.Host))
	}
	return nil, target, nil
}

// removeEngine deletes one target.
func (t *toolset) removeEngine(ctx context.Context, _ *mcp.CallToolRequest, in engineIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	if err := t.svc.RemoveEngine(ctx, t.caller(ctx), host, in.Engine); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("engine %q on host %q", in.Engine, in.Host))
	}
	return nil, struct{}{}, nil
}
