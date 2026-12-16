package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// statusPageFields is what a status page is made of, shared by create and
// update so the two cannot drift.
type statusPageFields struct {
	Slug        string  `json:"slug" jsonschema:"the page's address under /status/, lower-case letters, digits and dashes"`
	Title       string  `json:"title" jsonschema:"the page's heading"`
	Description string  `json:"description,omitempty" jsonschema:"a line under the heading"`
	Checks      []int64 `json:"checks,omitempty" jsonschema:"the checks the page shows, by id, in the order it shows them"`
	Enabled     *bool   `json:"enabled,omitempty" jsonschema:"whether the page is served; default true"`
}

// page is the model.StatusPage the fields describe, the way the route builds
// it: enabled unless said otherwise, and an empty list of checks and never nil.
func (f statusPageFields) page() model.StatusPage {
	p := model.StatusPage{Slug: f.Slug, Title: f.Title, Description: f.Description, Enabled: true, Checks: f.Checks}
	if f.Enabled != nil {
		p.Enabled = *f.Enabled
	}
	if p.Checks == nil {
		p.Checks = []int64{}
	}
	return p
}

// createStatusPageIn is create_status_page's argument.
type createStatusPageIn struct {
	statusPageFields
}

const descCreateStatusPage = "Create a public status page: a title and the checks it shows, served at " +
	"/status/<slug> with no token. Requires the act scope and records an action event naming the caller."

// createStatusPage checks the act scope and stores one page.
func (t *toolset) createStatusPage(ctx context.Context, _ *mcp.CallToolRequest, in createStatusPageIn) (*mcp.CallToolResult, model.StatusPage, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.StatusPage{}, err
	}
	created, err := t.svc.AddStatusPage(ctx, t.caller(ctx), in.page())
	if err != nil {
		return nil, model.StatusPage{}, t.requestErr(err, fmt.Sprintf("status page %q", in.Slug))
	}
	return nil, created, nil
}

// updateStatusPageIn is update_status_page's argument.
type updateStatusPageIn struct {
	ID int64 `json:"id" jsonschema:"the page's id, as list_status_pages returns it"`
	statusPageFields
}

const descUpdateStatusPage = "Replace a status page whole: what is not given is gone, so a check left out of " +
	"checks no longer shows. Requires the act scope and records an action event naming the caller."

// updateStatusPage checks the act scope and replaces one page.
func (t *toolset) updateStatusPage(ctx context.Context, _ *mcp.CallToolRequest, in updateStatusPageIn) (*mcp.CallToolResult, model.StatusPage, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.StatusPage{}, err
	}
	updated, err := t.svc.UpdateStatusPage(ctx, t.caller(ctx), in.ID, in.page())
	if err != nil {
		return nil, model.StatusPage{}, t.requestErr(err, fmt.Sprintf("status page %d", in.ID))
	}
	return nil, updated, nil
}

const descDeleteStatusPage = "Delete a status page. Requires the act scope and records an action event naming " +
	"the caller. The checks it showed are left as they are."

// deleteStatusPage checks the act scope and removes one page.
func (t *toolset) deleteStatusPage(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteStatusPage(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("status page %d", in.ID))
	}
	return nil, struct{}{}, nil
}
