package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const descListProjects = "List the organization's projects with their environments. Use this to find the " +
	"project and environment names the application tools take, and to see how the fleet's work is grouped " +
	"before drilling into one application."

// projectDetail is list_projects' element: the project and the environments
// under it, so a client that wants to name an environment next does not have
// to call again for each project.
type projectDetail struct {
	Project      model.Project       `json:"project"`
	Environments []model.Environment `json:"environments"`
	Tags         []string            `json:"tags"`
}

// listProjects returns every project with its environments and tags.
func (t *toolset) listProjects(ctx context.Context, _ *mcp.CallToolRequest, _ noIn) (*mcp.CallToolResult, []projectDetail, error) {
	projects, err := t.svc.ListProjects(ctx, t.caller(ctx))
	if err != nil {
		return nil, nil, t.toolErr(err, "projects")
	}
	// One read of every environment and every project tag, grouped here: a
	// call per project would be one round trip per row for a page that shows
	// them all at once.
	envs, err := t.svc.ListEnvironments(ctx, t.caller(ctx), "")
	if err != nil {
		return nil, nil, t.toolErr(err, "environments")
	}
	byProject := make(map[string][]model.Environment, len(projects))
	for _, env := range envs {
		byProject[env.ProjectID] = append(byProject[env.ProjectID], env)
	}
	tags, err := t.svc.Tags(ctx, t.caller(ctx), store.TagFilter{Kind: model.TagProject})
	if err != nil {
		return nil, nil, t.toolErr(err, "tags")
	}
	tagged := make(map[string][]string, len(tags))
	for _, tag := range tags {
		tagged[tag.TargetID] = append(tagged[tag.TargetID], tag.Tag)
	}
	out := make([]projectDetail, 0, len(projects))
	for _, p := range projects {
		detail := projectDetail{
			Project:      p,
			Environments: orEmpty(byProject[p.ID]),
			Tags:         orEmpty(tagged[p.ID]),
		}
		out = append(out, detail)
	}
	return nil, out, nil
}

// listApplicationsIn is list_applications' argument: every field narrows the
// list and all of them may be left out.
type listApplicationsIn struct {
	Project     string `json:"project,omitempty" jsonschema:"limit to this project, by id or name"`
	Environment string `json:"environment,omitempty" jsonschema:"limit to this environment; give project as well, since an environment's name is unique only inside its project"`
	Host        string `json:"host,omitempty" jsonschema:"limit to applications that run on this host, by id or name"`
}

const descListApplications = "List the organization's applications, optionally narrowed to one project, one " +
	"environment or one host. Use host= to answer \"what runs here?\" for a machine an event or an alert has " +
	"pointed at, which the container list alone cannot say."

// listApplications returns the applications matching whatever was named.
func (t *toolset) listApplications(ctx context.Context, _ *mcp.CallToolRequest, in listApplicationsIn) (*mcp.CallToolResult, []model.Application, error) {
	var filter store.ApplicationFilter
	if in.Project != "" {
		project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
		}
		filter.ProjectID = project.ID
	}
	if in.Environment != "" {
		env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), filter.ProjectID, in.Environment)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
		}
		filter.EnvironmentID = env.ID
	}
	if in.Host != "" {
		host, err := t.svc.ResolveHost(ctx, t.caller(ctx), in.Host)
		if err != nil {
			return nil, nil, t.toolErr(err, fmt.Sprintf("host %q", in.Host))
		}
		filter.HostID = host.ID
	}
	apps, err := t.svc.ListApplications(ctx, t.caller(ctx), filter)
	if err != nil {
		return nil, nil, t.toolErr(err, "applications")
	}
	return nil, apps, nil
}

// orEmpty is what keeps a tool's structured result from carrying null where
// it promised a list -- the same promise the API keeps with writeList.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// applicationIn is the three names every application tool takes: an
// application is unique inside its environment, and an environment inside
// its project.
type applicationIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
	Application string `json:"application" jsonschema:"the application, by id or name"`
}

// resolveApplication turns the three names every application tool takes into
// the application, through exactly the resolvers the API's own path does.
func (t *toolset) resolveApplication(ctx context.Context, in applicationIn) (model.Application, error) {
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return model.Application{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), project.ID, in.Environment)
	if err != nil {
		return model.Application{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	app, err := t.svc.ResolveApplication(ctx, t.caller(ctx), env.ID, in.Application)
	if err != nil {
		return model.Application{}, t.toolErr(err, fmt.Sprintf("application %q", in.Application))
	}
	return app, nil
}

// projectIn names one project.
type projectIn struct {
	Project string `json:"project" jsonschema:"the project, by id or name"`
}

// environmentIn names one environment: an environment's name is unique only
// inside its project.
type environmentIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
}

// resolveEnvironment turns the two names every environment tool takes into the
// environment, through the resolvers the API's own path does.
func (t *toolset) resolveEnvironment(ctx context.Context, in environmentIn) (model.Environment, error) {
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return model.Environment{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), project.ID, in.Environment)
	if err != nil {
		return model.Environment{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	return env, nil
}

const descGetProject = "Return one project's own record: its name and description. list_projects is where its " +
	"environments and tags are."

// getProject resolves one project.
func (t *toolset) getProject(ctx context.Context, _ *mcp.CallToolRequest, in projectIn) (*mcp.CallToolResult, model.Project, error) {
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, model.Project{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, project, nil
}

const descDeleteProject = "Delete a project together with its environments, applications and tags. " +
	"Requires the act scope and records an action event naming the caller. The hub's records go; what runs on " +
	"hosts is not touched."

// deleteProject checks the act scope and removes one project.
func (t *toolset) deleteProject(ctx context.Context, _ *mcp.CallToolRequest, in projectIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	if err := t.svc.DeleteProject(ctx, t.caller(ctx), project.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, struct{}{}, nil
}

const descListEnvironments = "List one project's environments."

// listEnvironments returns a project's environments.
func (t *toolset) listEnvironments(ctx context.Context, _ *mcp.CallToolRequest, in projectIn) (*mcp.CallToolResult, []model.Environment, error) {
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	envs, err := t.svc.ListEnvironments(ctx, t.caller(ctx), project.ID)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("environments of project %q", in.Project))
	}
	return nil, orEmpty(envs), nil
}

const descGetEnvironment = "Return one environment's own record."

// getEnvironment resolves one environment.
func (t *toolset) getEnvironment(ctx context.Context, _ *mcp.CallToolRequest, in environmentIn) (*mcp.CallToolResult, model.Environment, error) {
	env, err := t.resolveEnvironment(ctx, in)
	if err != nil {
		return nil, model.Environment{}, err
	}
	return nil, env, nil
}

const descDeleteEnvironment = "Delete an environment with the applications in it. Requires the act scope and " +
	"records an action event naming the caller. The hub's records go; what runs on hosts is not touched."

// deleteEnvironment checks the act scope and removes one environment.
func (t *toolset) deleteEnvironment(ctx context.Context, _ *mcp.CallToolRequest, in environmentIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	env, err := t.resolveEnvironment(ctx, in)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteEnvironment(ctx, t.caller(ctx), env.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	return nil, struct{}{}, nil
}

const descGetApplication = "Return one application's own record: its kind, source, hosts and where it lives."

// getApplication resolves one application.
func (t *toolset) getApplication(ctx context.Context, _ *mcp.CallToolRequest, in applicationIn) (*mcp.CallToolResult, model.Application, error) {
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, model.Application{}, err
	}
	return nil, app, nil
}

const descDeleteApplication = "Delete an application's record. Requires the act scope and records an action " +
	"event naming the caller. The hub forgets it; what runs on its hosts is not touched."

// deleteApplication checks the act scope and removes one application.
func (t *toolset) deleteApplication(ctx context.Context, _ *mcp.CallToolRequest, in applicationIn) (*mcp.CallToolResult, struct{}, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, struct{}{}, err
	}
	app, err := t.resolveApplication(ctx, in)
	if err != nil {
		return nil, struct{}{}, err
	}
	if err := t.svc.DeleteApplication(ctx, t.caller(ctx), app.ID); err != nil {
		return nil, struct{}{}, t.toolErr(err, fmt.Sprintf("application %q", in.Application))
	}
	return nil, struct{}{}, nil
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
