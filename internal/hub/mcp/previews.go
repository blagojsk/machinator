package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// The preview tools: a copy of an application per pull request or branch, on the host its owner chose. Each is thin
// over Service as the API's handlers are. The settings write is an owner's or an admin's; the other two writes take
// the act scope and leave an action event naming the caller.

// listPreviewsIn narrows a list of previews. An application needs its project and environment, and an environment
// its project; Service says so and the tool passes the three through.
type listPreviewsIn struct {
	Project     string `json:"project,omitempty" jsonschema:"only this project's previews, by id or name"`
	Environment string `json:"environment,omitempty" jsonschema:"only this environment's, by id or name; needs project"`
	Application string `json:"application,omitempty" jsonschema:"only this application's, by id or name; needs project and environment"`
}

// setPreviewSettingsIn is set_preview_settings' argument: the application, and the fields to change.
type setPreviewSettingsIn struct {
	applicationIn
	Enabled    *bool    `json:"enabled,omitempty" jsonschema:"turn previews on or off; turning them off removes every preview"`
	Host       *string  `json:"host,omitempty" jsonschema:"the host previews run on, by id or name; it needs a wildcard domain"`
	MaxCount   *int     `json:"max_count,omitempty" jsonschema:"the most previews the application may have at once"`
	MaxAgeDays *int     `json:"max_age_days,omitempty" jsonschema:"days after its last deploy at which a preview is removed"`
	CPUs       *float64 `json:"cpus,omitempty" jsonschema:"the CPU limit given to each service of a preview"`
	Memory     *uint64  `json:"memory,omitempty" jsonschema:"the memory limit in bytes given to each service of a preview"`
}

// createPreviewIn is create_preview's argument: the application, and a pull request or a branch with its label.
type createPreviewIn struct {
	applicationIn
	PullRequest int    `json:"pull_request,omitempty" jsonschema:"the pull request's number; give this or branch"`
	Branch      string `json:"branch,omitempty" jsonschema:"a branch to preview instead of a pull request; needs label"`
	Label       string `json:"label,omitempty" jsonschema:"the short name the preview's address and application are made from"`
}

// removePreviewIn is remove_preview's argument.
type removePreviewIn struct {
	Preview string `json:"preview" jsonschema:"the preview's id, as list_previews returns it"`
}

const descListPreviews = "List previews: the copies of an application made for a pull request or a branch, each " +
	"with its status, the commit it runs, its address and the last error. All three filters are optional; " +
	"application needs project and environment, and environment needs project."

// listPreviews returns the previews the caller reaches.
func (t *toolset) listPreviews(ctx context.Context, _ *mcp.CallToolRequest, in listPreviewsIn) (*mcp.CallToolResult, []model.Preview, error) {
	rows, err := t.svc.Previews(ctx, t.caller(ctx), hub.PreviewFilter{
		Project: in.Project, Environment: in.Environment, Application: in.Application,
	})
	if err != nil {
		return nil, nil, t.requestErr(err, "previews")
	}
	return nil, rows, nil
}

const descGetPreviewSettings = "Read an application's preview settings: whether previews are on, the host they " +
	"run on, how many may exist, how long one lives, the CPU and memory limits each gets, and when GitHub was last " +
	"polled and what it said."

// getPreviewSettings returns an application's preview settings.
func (t *toolset) getPreviewSettings(ctx context.Context, _ *mcp.CallToolRequest, in applicationIn) (*mcp.CallToolResult, model.PreviewSettings, error) {
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, model.PreviewSettings{}, err
	}
	settings, err := t.svc.PreviewSettings(ctx, t.caller(ctx), app.ID)
	if err != nil {
		return nil, model.PreviewSettings{}, t.toolErr(err, fmt.Sprintf("preview settings of %q", app.Name))
	}
	return nil, settings, nil
}

const descSetPreviewSettings = "Change an application's preview settings; a field left out keeps its value. " +
	"Requires the act scope and a token or a user that is an owner or an admin reaching every project, and records " +
	"an action event naming the caller. Turning previews on lets whoever can open a pull request on the " +
	"application's repository run code on the named host. Turning them off removes every preview."

// setPreviewSettings checks the act scope and writes the settings.
func (t *toolset) setPreviewSettings(ctx context.Context, _ *mcp.CallToolRequest, in setPreviewSettingsIn) (*mcp.CallToolResult, model.PreviewSettings, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.PreviewSettings{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.PreviewSettings{}, err
	}
	settings, err := t.svc.SetPreviewSettings(ctx, t.caller(ctx), app.ID, hub.PreviewSettingsUpdate{
		Enabled: in.Enabled, Host: in.Host, MaxCount: in.MaxCount, MaxAgeDays: in.MaxAgeDays, CPUs: in.CPUs,
		Memory: in.Memory,
	})
	if err != nil {
		return nil, model.PreviewSettings{}, t.requestErr(err, fmt.Sprintf("preview settings of %q", app.Name))
	}
	return nil, settings, nil
}

const descCreatePreview = "Create a preview of a pull request, or of a branch with a label, and queue its deploy. " +
	"Requires the act scope and records an action event naming the caller. It returns at once with the preview; " +
	"read how the deploy went with list_deployments on the preview's application."

// createPreview checks the act scope and creates the preview.
func (t *toolset) createPreview(ctx context.Context, _ *mcp.CallToolRequest, in createPreviewIn) (*mcp.CallToolResult, model.Preview, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Preview{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.Preview{}, err
	}
	pv, err := t.svc.CreatePreview(ctx, t.caller(ctx), hub.PreviewRequest{
		ApplicationID: app.ID, PullRequest: in.PullRequest, Branch: in.Branch, Label: in.Label,
	})
	if err != nil {
		return nil, model.Preview{}, t.requestErr(err, fmt.Sprintf("preview of %q", app.Name))
	}
	return nil, pv, nil
}

const descRemovePreview = "Remove a preview: it becomes removing at once and the host is asked to take its " +
	"containers, volumes and files away. Requires the act scope and records an action event naming the caller. " +
	"Removing one that is already removing is not an error."

// removePreview checks the act scope and marks the preview removing.
func (t *toolset) removePreview(ctx context.Context, _ *mcp.CallToolRequest, in removePreviewIn) (*mcp.CallToolResult, model.Preview, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Preview{}, err
	}
	pv, err := t.svc.RemovePreview(ctx, t.caller(ctx), in.Preview)
	if err != nil {
		return nil, model.Preview{}, t.requestErr(err, fmt.Sprintf("preview %q", in.Preview))
	}
	return nil, pv, nil
}
