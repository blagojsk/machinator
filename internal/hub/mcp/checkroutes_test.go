package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestCheckChannelAndRouteTools drives the tools that manage checks, channels
// and alert routes: each answers what its route answers, a row of another
// organization is not found, and each has the refusal its route has.
func TestCheckChannelAndRouteTools(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	_, otherCheck := f.seedOther(t)
	neighbour := f.otherOrgPrincipal(t)
	otherChannel, err := f.svc.AddChannel(context.Background(), neighbour, model.Channel{
		Name: "theirs", Kind: model.ChannelEmail, Config: map[string]string{"to": "them@example.com"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel (other org): %v", err)
	}
	otherRoute, err := f.svc.AddRoute(context.Background(), neighbour, model.Route{
		ChannelID: otherChannel.ID, MinSeverity: model.Warning,
	})
	if err != nil {
		t.Fatalf("AddRoute (other org): %v", err)
	}
	cs := f.actorServer(t)

	const hookURL = "https://hooks.example.com/services/T000/B000/s3cr3t-hook-token"
	var checkID, channelID, routeID any

	f.runToolCases(t, cs, "actor", []toolCase{
		{
			name: "create_check answers the check with the route's defaults", tool: "create_check", events: 1,
			args: map[string]any{"name": "api", "url": "https://api.example.com/health"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Check
				decode(t, res, &got)
				if got.Name != "api" || got.IntervalSeconds != 60 || got.TimeoutSeconds != 10 || !got.Enabled {
					t.Errorf("check = %+v, want the route's defaults of 60s, 10s and enabled", got)
				}
				checkID = idOf(t, res)
				f.rowIn(t, res, "/api/checks")
			},
		},
		{
			name: "create_check honours enabled false", tool: "create_check", events: 1,
			args: map[string]any{"name": "paused", "url": "https://x.example.com", "enabled": false,
				"interval_seconds": 30, "timeout_seconds": 5, "expect_status": 204},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Check
				decode(t, res, &got)
				if got.Enabled || got.IntervalSeconds != 30 || got.ExpectStatus != 204 {
					t.Errorf("check = %+v, want it disabled, 30s and expecting 204", got)
				}
			},
		},
		{
			name: "create_check refuses what the route answers 400 to", tool: "create_check",
			args:    map[string]any{"name": "api", "url": "https://api.example.com/health"},
			wantErr: "api",
		},
		{
			name: "create_check refuses an interval below the floor", tool: "create_check",
			args:    map[string]any{"name": "fast", "url": "https://x.example.com", "interval_seconds": 1},
			wantErr: "interval",
		},
		{
			name: "delete_check of another organization's check", tool: "delete_check",
			args:    map[string]any{"id": otherCheck.ID},
			wantErr: "not found: check",
		},
		{
			name: "delete_check", tool: "delete_check", events: 1,
			argsFn: func() map[string]any { return map[string]any{"id": checkID} },
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if strings.Contains(string(f.routeBody(t, "/api/checks")), `"name":"api"`) {
					t.Error("the check is still listed")
				}
			},
		},
		{
			name: "create_channel answers redacted and never the webhook url", tool: "create_channel", events: 1,
			args: map[string]any{"name": "ops", "kind": "webhook", "config": map[string]any{"url": hookURL}},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				absentFrom(t, res, hookURL, "s3cr3t-hook-token")
				var got model.Channel
				decode(t, res, &got)
				if got.Name != "ops" || got.Kind != model.ChannelWebhook || !got.Enabled || got.Config["url"] == "" {
					t.Errorf("channel = %+v, want the redacted webhook channel", got)
				}
				channelID = idOf(t, res)
				f.rowIn(t, res, "/api/channels")
			},
		},
		{
			name: "create_channel refuses a kind it does not know", tool: "create_channel",
			args:    map[string]any{"name": "pigeon", "kind": "carrier-pigeon"},
			wantErr: "unknown channel kind",
		},
		{
			name: "create_channel refuses a config missing what its kind needs", tool: "create_channel",
			args:    map[string]any{"name": "mail", "kind": "email"},
			wantErr: `requires config field "to"`,
		},
		{
			name: "create_route", tool: "create_route", events: 1,
			argsFn: func() map[string]any {
				return map[string]any{"channel_id": channelID, "min_severity": "warning", "kind": "unit_failed"}
			},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Route
				decode(t, res, &got)
				if got.Kind != "unit_failed" || got.MinSeverity != model.Warning {
					t.Errorf("route = %+v", got)
				}
				routeID = idOf(t, res)
				f.rowIn(t, res, "/api/routes")
			},
		},
		{
			name: "create_route to another organization's channel", tool: "create_route",
			args:    map[string]any{"channel_id": otherChannel.ID, "min_severity": "warning"},
			wantErr: "not found",
		},
		{
			name: "create_route refuses a severity it does not know", tool: "create_route",
			argsFn: func() map[string]any {
				return map[string]any{"channel_id": channelID, "min_severity": "apocalyptic"}
			},
			wantErr: "severity",
		},
		{
			name: "list_routes answers what the route lists", tool: "list_routes",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				if n := listLen(t, res); n != 1 {
					t.Errorf("routes = %d, want only this organization's", n)
				}
				absentFrom(t, res, hookURL)
				f.sameAsRoute(t, res, "/api/routes")
			},
		},
		{
			name: "delete_route of another organization's route", tool: "delete_route",
			args:    map[string]any{"id": otherRoute.ID},
			wantErr: "not found: route",
		},
		{
			name: "delete_route", tool: "delete_route", events: 1,
			argsFn: func() map[string]any { return map[string]any{"id": routeID} },
		},
		{
			name: "delete_channel of another organization's channel", tool: "delete_channel",
			args:    map[string]any{"id": otherChannel.ID},
			wantErr: "not found: channel",
		},
		{
			name: "create_route again, so the channel has one to take with it", tool: "create_route", events: 1,
			argsFn: func() map[string]any { return map[string]any{"channel_id": channelID, "min_severity": "info"} },
		},
		{
			name: "delete_channel takes its routes with it", tool: "delete_channel", events: 1,
			argsFn: func() map[string]any { return map[string]any{"id": channelID} },
			check: func(t *testing.T, res *mcp.CallToolResult) {
				routes, err := f.svc.ListRoutes(context.Background(), f.principal("actor", model.ScopeRead))
				if err != nil {
					t.Fatalf("ListRoutes: %v", err)
				}
				if len(routes) != 0 {
					t.Errorf("routes = %+v, want none once their channel is gone", routes)
				}
			},
		},
	})

	t.Run("the neighbour's rows are untouched", func(t *testing.T) {
		routes, err := f.svc.ListRoutes(context.Background(), neighbour)
		if err != nil || len(routes) != 1 {
			t.Errorf("neighbour routes = %+v, %v, want its one", routes, err)
		}
	})
}
