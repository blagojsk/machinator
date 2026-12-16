package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// The snooze tools: holding notifications, never events. The event is still
// recorded and the alert still opens and resolves; only the notification is
// held until the snooze ends or is removed.

const descListSnoozes = "List the organization's snoozes, active ones first. A snooze holds notifications for the " +
	"whole organization, one host or one subject (a unit, container or check) until a time. Each carries held: the " +
	"open alerts it is holding back right now, with their kind, host_id, subject, severity and opened_at, or [] when " +
	"it holds none. The most specific level decides for an alert, and an unsnooze lets a notification through " +
	"whatever a broader level says."

// listSnoozes returns the organization's snoozes, each with what it holds.
func (t *toolset) listSnoozes(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Snooze, error) {
	snoozes, err := t.svc.ListSnoozes(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "snoozes")
	}
	return nil, snoozes, nil
}

// addSnoozeIn is add_snooze's argument.
type addSnoozeIn struct {
	Level       string `json:"level" jsonschema:"org, host or subject: how much a snooze covers"`
	Host        string `json:"host,omitempty" jsonschema:"the host's id or name, for level host and for level subject except a check"`
	Subject     string `json:"subject,omitempty" jsonschema:"for level subject: the unit, container or check name"`
	Mode        string `json:"mode,omitempty" jsonschema:"snooze (the default) holds; unsnooze is the explicit do-not-snooze that lets notifications through whatever a broader level says"`
	Until       string `json:"until,omitempty" jsonschema:"when the snooze ends, an RFC 3339 time at most 30 days ahead; give this or for"`
	For         string `json:"for,omitempty" jsonschema:"how long the snooze lasts, a Go duration such as 2h, at most 30 days; give this or until"`
	Reason      string `json:"reason,omitempty" jsonschema:"why, for whoever reads the list next"`
	MinSeverity string `json:"min_severity,omitempty" jsonschema:"warning or critical: notifications at or above this still go out"`
}

const descAddSnooze = "Hold notifications for the organization, one host or one subject until a time. Requires " +
	"the act scope and records an action event naming the caller. Events are still recorded and alerts still open " +
	"and resolve: only the notification is held, and an alert still open when the snooze ends notifies then. " +
	"Never holds runbook_pending or subscription_lapsed, which wait on a person."

// addSnooze checks the act scope and stores the snooze.
func (t *toolset) addSnooze(ctx context.Context, _ *mcp.CallToolRequest, in addSnoozeIn) (*mcp.CallToolResult, model.Snooze, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Snooze{}, err
	}
	created, err := t.svc.AddSnooze(ctx, t.caller(ctx), hub.SnoozeRequest(in))
	if err != nil {
		return nil, model.Snooze{}, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
	}
	return nil, created, nil
}

// removeSnoozeIn is remove_snooze's argument.
type removeSnoozeIn struct {
	ID string `json:"id" jsonschema:"the snooze's id, as list_snoozes returns it"`
}

const descRemoveSnooze = "Remove a snooze. Requires the act scope and records an action event naming the caller. " +
	"The alerts it held are decided again: one no other snooze covers notifies at once. Returns the removed snooze, " +
	"its held list being what it held when it was removed."

// removeSnooze checks the act scope and removes the snooze.
func (t *toolset) removeSnooze(ctx context.Context, _ *mcp.CallToolRequest, in removeSnoozeIn) (*mcp.CallToolResult, model.Snooze, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Snooze{}, err
	}
	removed, err := t.svc.RemoveSnooze(ctx, t.caller(ctx), in.ID)
	if err != nil {
		return nil, model.Snooze{}, t.toolErr(err, fmt.Sprintf("snooze %q", in.ID))
	}
	return nil, removed, nil
}
