package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Defaults for a check whose creator left a field out. They are the API's own
// (internal/hub/api/checks.go), because a tool and its route are one contract
// described twice.
const (
	defaultCheckInterval = 60
	defaultCheckTimeout  = 10
)

// createCheckIn is create_check's argument. Enabled is a pointer because its
// default is true and a caller who asks for false must be told apart from one
// who left it out.
type createCheckIn struct {
	Name            string `json:"name" jsonschema:"the check's name, unique inside the organization"`
	URL             string `json:"url" jsonschema:"the http or https address to request"`
	IntervalSeconds int    `json:"interval_seconds,omitempty" jsonschema:"seconds between requests; default 60"`
	TimeoutSeconds  int    `json:"timeout_seconds,omitempty" jsonschema:"seconds before a request counts as failed; default 10"`
	ExpectStatus    int    `json:"expect_status,omitempty" jsonschema:"the status code that counts as up; omit for any 2xx or 3xx"`
	Enabled         *bool  `json:"enabled,omitempty" jsonschema:"whether the check runs; default true"`
	Application     string `json:"application,omitempty" jsonschema:"the id of the application the check counts against"`
}

const descCreateCheck = "Create an uptime check: the hub requests the url on an interval and records whether it " +
	"answered as expected. Requires the act scope and records an action event naming the caller. Read its " +
	"results with check_results."

// createCheck checks the act scope and stores one check.
func (t *toolset) createCheck(ctx context.Context, _ *mcp.CallToolRequest, in createCheckIn) (*mcp.CallToolResult, model.Check, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Check{}, err
	}
	c := model.Check{
		Name:            in.Name,
		URL:             in.URL,
		IntervalSeconds: orDefaultInt(in.IntervalSeconds, defaultCheckInterval),
		TimeoutSeconds:  orDefaultInt(in.TimeoutSeconds, defaultCheckTimeout),
		ExpectStatus:    in.ExpectStatus,
		Enabled:         true,
		ApplicationID:   in.Application,
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	created, err := t.svc.AddCheck(ctx, t.caller(ctx), c)
	if err != nil {
		what := fmt.Sprintf("check %q", in.Name)
		if errors.Is(err, store.ErrNotFound) {
			what = fmt.Sprintf("application %q", in.Application)
		}
		return nil, model.Check{}, t.toolErr(err, what)
	}
	return nil, created, nil
}

// idIn is the argument of a tool that names one row by the integer id its list
// returns.
type idIn struct {
	ID int64 `json:"id" jsonschema:"the id the matching list tool returns"`
}

const descDeleteCheck = "Delete a check and its recorded results. Requires the act scope and records an action " +
	"event naming the caller."

// deleteCheck checks the act scope and removes one check.
func (t *toolset) deleteCheck(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteCheck(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("check %d", in.ID))
	}
	return nil, struct{}{}, nil
}

// orDefaultInt returns n, or def when n is zero.
func orDefaultInt(n, def int) int {
	if n == 0 {
		return def
	}
	return n
}
