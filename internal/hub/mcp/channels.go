package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// createChannelIn is create_channel's argument. A channel's config holds the
// secret its transport needs, a webhook address or a bot token, and goes in
// but never comes out.
type createChannelIn struct {
	Name    string            `json:"name" jsonschema:"the channel's name, unique inside the organization"`
	Kind    string            `json:"kind" jsonschema:"webhook, slack, discord, telegram or email"`
	Config  map[string]string `json:"config,omitempty" jsonschema:"what the kind needs, such as {\"url\": \"https://...\"} for a webhook"`
	Enabled *bool             `json:"enabled,omitempty" jsonschema:"whether notifications are delivered; default true"`
}

const descCreateChannel = "Create a notification channel. Requires the act scope and records an action event " +
	"naming the caller. The secrets in its config are stored and never shown again: the channel is answered " +
	"redacted, here and in list_channels. Nothing reaches it until create_route points events at it."

// createChannel checks the act scope and stores one channel, answering it
// redacted.
func (t *toolset) createChannel(ctx context.Context, _ *mcp.CallToolRequest, in createChannelIn) (*mcp.CallToolResult, model.Channel, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Channel{}, err
	}
	c := model.Channel{Name: in.Name, Kind: model.ChannelKind(in.Kind), Config: in.Config, Enabled: true}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	created, err := t.svc.AddChannel(ctx, t.caller(ctx), c)
	if err != nil {
		return nil, model.Channel{}, t.requestErr(err, fmt.Sprintf("channel %q", in.Name))
	}
	return nil, created.Redacted(), nil
}

const descDeleteChannel = "Delete a notification channel; every alert route that sends to it goes with it. " +
	"Requires the act scope and records an action event naming the caller."

// deleteChannel checks the act scope and removes one channel.
func (t *toolset) deleteChannel(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteChannel(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("channel %d", in.ID))
	}
	return nil, struct{}{}, nil
}

const descListRoutes = "List the alert routes: which channel receives which events, by kind, host and minimum " +
	"severity. A route names its channel by id and never carries the channel's own secrets."

// listRoutes returns every alert route.
func (t *toolset) listRoutes(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Route, error) {
	routes, err := t.svc.ListRoutes(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "routes")
	}
	return nil, orEmpty(routes), nil
}

// createRouteIn is create_route's argument.
type createRouteIn struct {
	ChannelID   int64  `json:"channel_id" jsonschema:"the channel to notify, by the id list_channels returns"`
	MinSeverity string `json:"min_severity" jsonschema:"the lowest severity that is sent: info, warning or critical"`
	Kind        string `json:"kind,omitempty" jsonschema:"only this event kind, such as unit_failed; omit for every kind"`
	HostID      string `json:"host_id,omitempty" jsonschema:"only this host's events, by id; omit for every host"`
}

const descCreateRoute = "Send events to a channel: every event of the kind, from the host, at or above the " +
	"severity. Requires the act scope and records an action event naming the caller."

// createRoute checks the act scope and stores one alert route.
func (t *toolset) createRoute(ctx context.Context, _ *mcp.CallToolRequest, in createRouteIn) (*mcp.CallToolResult, model.Route, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Route{}, err
	}
	created, err := t.svc.AddRoute(ctx, t.caller(ctx), model.Route{
		ChannelID: in.ChannelID, Kind: in.Kind, HostID: in.HostID, MinSeverity: model.Severity(in.MinSeverity),
	})
	if err != nil {
		return nil, model.Route{}, t.requestErr(err, fmt.Sprintf("route to channel %d", in.ChannelID))
	}
	return nil, created, nil
}

const descDeleteRoute = "Delete one alert route. Requires the act scope and records an action event naming the " +
	"caller. The channel it sent to is left as it is."

// deleteRoute checks the act scope and removes one alert route.
func (t *toolset) deleteRoute(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteRoute(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("route %d", in.ID))
	}
	return nil, struct{}{}, nil
}
