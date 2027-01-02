package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const descListAlerts = "List the organization's open alerts, oldest first: each a problem the hub reported and has not " +
	"seen end, with its id, kind, host_id, subject, severity, message, opened_at and held_by, the snooze holding its " +
	"notification or \"\". An alert closes by itself when the hub sees the problem end; close_alert closes one whose " +
	"end it cannot see."

// listAlerts returns the organization's open alerts.
func (t *toolset) listAlerts(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.Alert, error) {
	alerts, err := t.svc.ListAlerts(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "alerts")
	}
	return nil, alerts, nil
}

// closeAlertIn is close_alert's argument.
type closeAlertIn struct {
	ID int64 `json:"id" jsonschema:"the alert's id, as list_alerts returns it"`
}

const descCloseAlert = "Close an open alert whose problem is gone but whose end the hub never saw, such as a removed " +
	"container's. Requires the act scope and records an action event naming the caller; whoever was notified of the " +
	"alert is told it is closed. Refused, with what the hub sees, while the problem is still there: fix it, or hold its " +
	"notifications with add_snooze. An alert that is already closed is returned as it is."

// closeAlert checks the act scope and closes the alert.
func (t *toolset) closeAlert(ctx context.Context, _ *mcp.CallToolRequest, in closeAlertIn) (*mcp.CallToolResult, model.Alert, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Alert{}, err
	}
	closed, err := t.svc.CloseAlert(ctx, t.caller(ctx), in.ID)
	if err != nil {
		return nil, model.Alert{}, t.toolErr(err, fmt.Sprintf("alert %d", in.ID))
	}
	return nil, closed, nil
}
