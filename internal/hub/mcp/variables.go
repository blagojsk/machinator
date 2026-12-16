package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// deleteVariableIn is delete_variable's argument.
type deleteVariableIn struct {
	ID string `json:"id" jsonschema:"the variable's id, as list_variables returns it"`
}

const descDeleteVariable = "Delete one environment variable by id. Requires the act scope and records an action " +
	"event naming the caller but never the value."

// deleteVariable checks the act scope and removes one variable.
func (t *toolset) deleteVariable(ctx context.Context, _ *mcp.CallToolRequest, in deleteVariableIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteVariable(ctx, t.caller(ctx), in.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("variable %q", in.ID))
	}
	return nil, struct{}{}, nil
}

// importVariablesIn is import_variables' argument.
type importVariablesIn struct {
	Scope     string `json:"scope" jsonschema:"organization, project, environment or application"`
	ID        string `json:"id,omitempty" jsonschema:"the project, environment or application the scope names; omit for the organization scope"`
	Content   string `json:"content" jsonschema:"the .env file itself: one NAME=value per line"`
	Secret    bool   `json:"secret,omitempty" jsonschema:"true if every value must never be shown again"`
	BuildTime bool   `json:"build_time,omitempty" jsonschema:"true if they are needed while building and not only while running"`
}

const descImportVariables = "Set every variable a .env file names, at one scope, replacing what the scope held " +
	"under those names. Requires the act scope and records one action event naming the caller but never a " +
	"value. A secret's value reads as <secret> in the answer, as it does everywhere."

// importVariables checks the act scope and writes every variable the content
// names.
func (t *toolset) importVariables(ctx context.Context, _ *mcp.CallToolRequest, in importVariablesIn) (*mcp.CallToolResult, []model.Variable, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, nil, err
	}
	scope := model.VariableScope(in.Scope)
	if !scope.Valid() {
		return nil, nil, fmt.Errorf("%q is not a scope: use organization, project, environment or application", in.Scope)
	}
	imported, err := t.svc.ImportVariables(ctx, t.caller(ctx), scope, in.ID, in.Content, in.Secret, in.BuildTime)
	if err != nil {
		return nil, nil, t.requestErr(err, fmt.Sprintf("variables at %s scope", in.Scope))
	}
	return nil, orEmpty(imported), nil
}

const descResolvedVariables = "Return the variables an application's next deploy will be given: the organization, " +
	"project, environment and application scopes merged, with every secret's value shown as <secret>. Requires " +
	"the act scope because the route does -- it reads values in clear before they are redacted -- and writes no " +
	"event, as the route writes none."

// resolvedVariables checks the act scope and answers what a deploy would
// inject, redacted exactly as the route redacts it.
func (t *toolset) resolvedVariables(ctx context.Context, _ *mcp.CallToolRequest, in applicationIn) (*mcp.CallToolResult, []model.ResolvedVariable, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, nil, err
	}
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := t.svc.ResolvedVariables(ctx, t.caller(ctx), app.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("variables of %q", in.Application))
	}
	return nil, orEmpty(hub.Redact(resolved)), nil
}

// listTagsIn is list_tags' argument: every field narrows the list.
type listTagsIn struct {
	Tag    string `json:"tag,omitempty" jsonschema:"only this tag"`
	Kind   string `json:"kind,omitempty" jsonschema:"only tags on this kind: project, environment, application or host"`
	Target string `json:"target,omitempty" jsonschema:"only tags on this target, by the id its own list returns"`
}

const descListTags = "List tags: the cross-cutting labels on projects, environments, applications and hosts, " +
	"optionally narrowed to one tag, one kind or one target."

// listTags returns the tags matching whatever was named.
func (t *toolset) listTags(ctx context.Context, _ *mcp.CallToolRequest, in listTagsIn) (*mcp.CallToolResult, []model.Tag, error) {
	tags, err := t.svc.Tags(ctx, t.caller(ctx), store.TagFilter{
		Kind: model.TagKind(in.Kind), TargetID: in.Target, Tag: in.Tag,
	})
	if err != nil {
		return nil, nil, t.toolErr(err, "tags")
	}
	return nil, orEmpty(tags), nil
}

// tagIn is the argument of set_tag and remove_tag: which thing, and which tag.
type tagIn struct {
	Kind string `json:"kind" jsonschema:"what the tag is on: project, environment, application or host"`
	ID   string `json:"id" jsonschema:"the thing's id; a host may be given by name"`
	Tag  string `json:"tag" jsonschema:"the tag"`
}

// tagKind reports the tag kind in names, or the refusal the route gives for
// one that is not.
func tagKind(kind string) (model.TagKind, error) {
	k := model.TagKind(kind)
	if !k.Valid() {
		return "", fmt.Errorf("kind: use project, environment, application or host")
	}
	return k, nil
}

const descSetTag = "Put a tag on a project, environment, application or host. Requires the act scope and " +
	"records an action event naming the caller. Setting a tag already there answers the same and changes " +
	"nothing."

// setTag checks the act scope and attaches one tag.
func (t *toolset) setTag(ctx context.Context, _ *mcp.CallToolRequest, in tagIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	kind, err := tagKind(in.Kind)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.SetTag(ctx, t.caller(ctx), kind, in.ID, in.Tag); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("%s %q", in.Kind, in.ID))
	}
	return nil, struct{}{}, nil
}

const descRemoveTag = "Take a tag off a project, environment, application or host. Requires the act scope and " +
	"records an action event naming the caller. A tag that is not there is not found."

// removeTag checks the act scope and detaches one tag.
func (t *toolset) removeTag(ctx context.Context, _ *mcp.CallToolRequest, in tagIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	kind, err := tagKind(in.Kind)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.UnsetTag(ctx, t.caller(ctx), kind, in.ID, in.Tag); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("tag %q on %s %q", in.Tag, in.Kind, in.ID))
	}
	return nil, struct{}{}, nil
}
