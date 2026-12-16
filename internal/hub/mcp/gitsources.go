package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

const descListGitSources = "List the credentials the hub holds for git repositories: a deploy key it generated, " +
	"or a GitHub App installation it mints tokens against. A deploy key's public line is in the result -- that " +
	"is what goes into the repository's deploy keys -- and no private material ever is. Use it to find the " +
	"source name create_application takes."

// listGitSources returns the organization's git sources. There is deliberately
// no tool over the sealed configuration: a private key and a webhook secret
// are what a deploy and a signature check read, and no tool reaches either.
func (t *toolset) listGitSources(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []model.GitSource, error) {
	sources, err := t.svc.ListGitSources(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "git sources")
	}
	return nil, sources, nil
}

// createGitSourceIn is create_git_source's argument. Which fields are read is
// decided by kind: a deploy key needs a name and nothing else, because the
// hub generates the key itself.
type createGitSourceIn struct {
	Name           string `json:"name" jsonschema:"the source's name, unique inside the organization"`
	Kind           string `json:"kind" jsonschema:"deploy_key or github_app"`
	AppID          string `json:"app_id,omitempty" jsonschema:"a github_app's numeric app id"`
	InstallationID string `json:"installation_id,omitempty" jsonschema:"a github_app's numeric installation id"`
	PrivateKey     string `json:"private_key,omitempty" jsonschema:"a github_app's RSA private key, PEM as GitHub issued it"`
	WebhookSecret  string `json:"webhook_secret,omitempty" jsonschema:"a github_app's push webhook secret"`
}

const descCreateGitSource = "Create a credential the hub clones private repositories with. kind=deploy_key " +
	"generates an ed25519 keypair and answers with the public line to add to the repository's deploy keys; " +
	"kind=github_app stores an existing GitHub App installation. Requires the act scope and records an action " +
	"event naming the caller. The private half is never returned, by this or by anything else."

// createGitSource checks the act scope and creates one git source.
func (t *toolset) createGitSource(ctx context.Context, _ *mcp.CallToolRequest, in createGitSourceIn) (*mcp.CallToolResult, model.GitSource, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.GitSource{}, err
	}
	var (
		src model.GitSource
		err error
	)
	switch model.GitSourceKind(in.Kind) {
	case model.DeployKeySource:
		src, err = t.svc.CreateDeployKeySource(ctx, t.caller(ctx), in.Name)
	case model.GitHubAppSource:
		src, err = t.svc.CreateGitHubAppSource(ctx, t.caller(ctx), in.Name,
			in.AppID, in.InstallationID, in.PrivateKey, in.WebhookSecret)
	default:
		return nil, model.GitSource{}, fmt.Errorf("%q is not a git source kind: use deploy_key or github_app", in.Kind)
	}
	if err != nil {
		return nil, model.GitSource{}, t.toolErr(err, fmt.Sprintf("git source %q", in.Name))
	}
	return nil, src, nil
}

// sourceIn names one git source.
type sourceIn struct {
	Source string `json:"source" jsonschema:"the git source's id or name, as list_git_sources returns it"`
}

const descGetGitSource = "Return one git source: its kind, and for a deploy key the public line to add to the " +
	"repository's deploy keys. No private material is ever in it."

// getGitSource resolves one git source.
func (t *toolset) getGitSource(ctx context.Context, _ *mcp.CallToolRequest, in sourceIn) (*mcp.CallToolResult, model.GitSource, error) {
	src, err := t.svc.ResolveGitSource(ctx, t.caller(ctx), in.Source)
	if err != nil {
		return nil, model.GitSource{}, t.toolErr(err, fmt.Sprintf("git source %q", in.Source))
	}
	return nil, src, nil
}

const descDeleteGitSource = "Delete a git source. Requires the act scope and records an action event naming the " +
	"caller. It is refused while an application still clones with it."

// deleteGitSource checks the act scope and removes one git source.
func (t *toolset) deleteGitSource(ctx context.Context, _ *mcp.CallToolRequest, in sourceIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	src, err := t.svc.ResolveGitSource(ctx, t.caller(ctx), in.Source)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("git source %q", in.Source))
	}
	if err := t.svc.DeleteGitSource(ctx, t.caller(ctx), src.ID); err != nil {
		return nil, struct{}{}, t.requestErr(err, fmt.Sprintf("git source %q", in.Source))
	}
	return nil, struct{}{}, nil
}
