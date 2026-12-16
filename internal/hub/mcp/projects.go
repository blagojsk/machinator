package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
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

// createProjectIn is create_project's argument.
type createProjectIn struct {
	Name        string `json:"name" jsonschema:"the project's name, unique inside the organization"`
	Description string `json:"description,omitempty" jsonschema:"what the project is, for whoever reads the list next"`
}

const descCreateProject = "Create a project, with the production and staging environments every project starts " +
	"with. Requires the act scope and records an action event naming the caller."

// createProject checks the act scope and creates a project.
func (t *toolset) createProject(ctx context.Context, _ *mcp.CallToolRequest, in createProjectIn) (*mcp.CallToolResult, model.Project, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Project{}, err
	}
	project, err := t.svc.AddProject(ctx, t.caller(ctx), in.Name, in.Description)
	if err != nil {
		return nil, model.Project{}, t.toolErr(err, fmt.Sprintf("project %q", in.Name))
	}
	return nil, project, nil
}

// applicationFields is everything an application is made of beyond where it
// lives, shared by create_application and update_application so that the two
// cannot drift.
type applicationFields struct {
	Name       string   `json:"name" jsonschema:"the application's name, unique inside the environment"`
	Kind       string   `json:"kind" jsonschema:"compose, image, static, dockerfile or buildpack"`
	SourceRef  string   `json:"source_ref,omitempty" jsonschema:"what the kind points at: a repository URL, an image reference, or a path"`
	SourceURL  string   `json:"source_url,omitempty" jsonschema:"the git repository a compose, dockerfile, static or buildpack application is deployed from; deploy_application needs it"`
	SourcePath string   `json:"source_path,omitempty" jsonschema:"the compose file inside that repository; default compose.yml"`
	Hosts      []string `json:"hosts,omitempty" jsonschema:"the hosts it runs on, by id or by the name each was added with"`
	SourceID   string   `json:"source_id,omitempty" jsonschema:"the git source the repository is cloned with, by id or name; list_git_sources shows them"`
	BaseDir    string   `json:"base_dir,omitempty" jsonschema:"the directory inside the repository this application lives in; the compose path is relative to it"`
	WatchPaths []string `json:"watch_paths,omitempty" jsonschema:"the repository paths a push has to touch for a webhook to deploy this application"`
	Dockerfile string   `json:"dockerfile,omitempty" jsonschema:"a dockerfile application's Dockerfile, relative to the base directory; default Dockerfile"`
	Context    string   `json:"context,omitempty" jsonschema:"the build context, relative to the base directory; default the base directory"`
	BuildDir   string   `json:"build_dir,omitempty" jsonschema:"a static application's directory to serve, relative to the base directory"`
	Builder    string   `json:"builder,omitempty" jsonschema:"a buildpack application's builder image; default paketobuildpacks/builder-jammy-base"`
	Registry   string   `json:"registry,omitempty" jsonschema:"the registry its images are reached with, by id or name; list_registries shows them"`
	BuildHost  string   `json:"build_host,omitempty" jsonschema:"a dedicated host to build on instead of the hosts that run it; needs a registry to push through"`
}

// applyTo sets onto app everything the fields describe and leaves where the
// application lives, and its id, as they were.
func (f applicationFields) applyTo(app model.Application) model.Application {
	kind := model.ApplicationKind(f.Kind)
	source := model.SourceOf(kind, f.SourceRef)
	if f.SourceURL != "" {
		source["url"] = f.SourceURL
	}
	if f.SourcePath != "" {
		source["path"] = f.SourcePath
	}
	for key, value := range map[string]string{
		"dockerfile": f.Dockerfile,
		"context":    f.Context,
		"build_dir":  f.BuildDir,
		"builder":    f.Builder,
	} {
		if value != "" {
			source[key] = value
		}
	}
	app.Name = f.Name
	app.Kind = kind
	app.Source = source
	app.Hosts = f.Hosts
	app.SourceID = f.SourceID
	app.BaseDir = f.BaseDir
	app.WatchPaths = f.WatchPaths
	app.RegistryID = f.Registry
	app.BuildHostID = f.BuildHost
	return app
}

// createApplicationIn is create_application's argument.
type createApplicationIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
	applicationFields
}

const descCreateApplication = "Create an application in one environment, on the hosts it runs on. Requires the " +
	"act scope and records an action event naming the caller. Nothing is deployed by this: it registers what the " +
	"application is and where it belongs."

// createApplication checks the act scope, resolves the project and
// environment, and creates the application.
func (t *toolset) createApplication(ctx context.Context, _ *mcp.CallToolRequest, in createApplicationIn) (*mcp.CallToolResult, model.Application, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Application{}, err
	}
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, model.Application{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.ResolveEnvironment(ctx, t.caller(ctx), project.ID, in.Environment)
	if err != nil {
		return nil, model.Application{}, t.toolErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	app, err := t.svc.AddApplication(ctx, t.caller(ctx),
		in.applyTo(model.Application{ProjectID: project.ID, EnvironmentID: env.ID}))
	if err != nil {
		return nil, model.Application{}, t.toolErr(err, fmt.Sprintf("application %q", in.Name))
	}
	return nil, app, nil
}

// listVariablesIn is list_variables' argument.
type listVariablesIn struct {
	Scope string `json:"scope,omitempty" jsonschema:"limit to one scope: organization, project, environment or application"`
	ID    string `json:"id,omitempty" jsonschema:"the project, environment or application the scope names; omit for the organization scope"`
}

const descListVariables = "List the organization's environment variables, optionally at one scope. A secret's " +
	"value is never returned -- it reads as <secret> -- so use this to see which names are set and where, not to " +
	"read a value back."

// listVariables returns the organization's variables, secrets redacted by
// the store itself. The resolution a deploy injects is resolved_variables,
// which is act and redacts what it answers.
func (t *toolset) listVariables(ctx context.Context, _ *mcp.CallToolRequest, in listVariablesIn) (*mcp.CallToolResult, []model.Variable, error) {
	scope := model.VariableScope(in.Scope)
	if in.Scope != "" && !scope.Valid() {
		return nil, nil, fmt.Errorf("%q is not a scope: use organization, project, environment or application", in.Scope)
	}
	vars, err := t.svc.Variables(ctx, t.caller(ctx), store.VariableFilter{Scope: scope, ScopeID: in.ID})
	if err != nil {
		return nil, nil, t.toolErr(err, "variables")
	}
	return nil, vars, nil
}

// setVariableIn is set_variable's argument.
type setVariableIn struct {
	Scope     string `json:"scope" jsonschema:"organization, project, environment or application"`
	ID        string `json:"id,omitempty" jsonschema:"the project, environment or application the scope names; omit for the organization scope"`
	Name      string `json:"name" jsonschema:"the variable's name, as an environment variable spells one"`
	Value     string `json:"value" jsonschema:"the value; encrypted at rest whether or not secret is set"`
	Secret    bool   `json:"secret,omitempty" jsonschema:"true if the value must never be shown again"`
	BuildTime bool   `json:"build_time,omitempty" jsonschema:"true if it is needed while building and not only while running"`
}

const descSetVariable = "Set an environment variable at one scope, replacing whatever that scope held under the " +
	"name. Requires the act scope and records an action event naming the caller but never the value. Marking it " +
	"secret means no tool, endpoint or page will ever show the value again."

// setVariable checks the act scope and writes one variable.
func (t *toolset) setVariable(ctx context.Context, _ *mcp.CallToolRequest, in setVariableIn) (*mcp.CallToolResult, model.Variable, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Variable{}, err
	}
	stored, err := t.svc.SetVariable(ctx, t.caller(ctx), model.Variable{
		Scope:     model.VariableScope(in.Scope),
		ScopeID:   in.ID,
		Name:      in.Name,
		Value:     in.Value,
		Secret:    in.Secret,
		BuildTime: in.BuildTime,
	})
	if err != nil {
		return nil, model.Variable{}, t.toolErr(err, fmt.Sprintf("variable %q", in.Name))
	}
	return nil, stored, nil
}

// orEmpty is what keeps a tool's structured result from carrying null where
// it promised a list -- the same promise the API keeps with writeList.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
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

// updateProjectIn is update_project's argument.
type updateProjectIn struct {
	Project     string `json:"project" jsonschema:"the project to change, by id or name"`
	Name        string `json:"name" jsonschema:"the project's name from now on, unique inside the organization"`
	Description string `json:"description,omitempty" jsonschema:"what the project is; omitted, it is cleared"`
}

const descUpdateProject = "Rename a project and replace its description. Requires the act scope and records an " +
	"action event naming the caller."

// updateProject checks the act scope and rewrites one project.
func (t *toolset) updateProject(ctx context.Context, _ *mcp.CallToolRequest, in updateProjectIn) (*mcp.CallToolResult, model.Project, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Project{}, err
	}
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, model.Project{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	updated, err := t.svc.UpdateProject(ctx, t.caller(ctx), project.ID, in.Name, in.Description)
	if err != nil {
		return nil, model.Project{}, t.requestErr(err, fmt.Sprintf("project %q", in.Project))
	}
	return nil, updated, nil
}

const descDeleteProject = "Delete a project together with its environments, applications, tags and variables. " +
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

// createEnvironmentIn is create_environment's argument.
type createEnvironmentIn struct {
	Project string `json:"project" jsonschema:"the project, by id or name"`
	Name    string `json:"name" jsonschema:"the environment's name, unique inside the project"`
}

const descCreateEnvironment = "Add an environment to a project. Requires the act scope and records an action " +
	"event naming the caller."

// createEnvironment checks the act scope and adds one environment.
func (t *toolset) createEnvironment(ctx context.Context, _ *mcp.CallToolRequest, in createEnvironmentIn) (*mcp.CallToolResult, model.Environment, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Environment{}, err
	}
	project, err := t.svc.ResolveProject(ctx, t.caller(ctx), in.Project)
	if err != nil {
		return nil, model.Environment{}, t.toolErr(err, fmt.Sprintf("project %q", in.Project))
	}
	env, err := t.svc.AddEnvironment(ctx, t.caller(ctx), project.ID, in.Name)
	if err != nil {
		return nil, model.Environment{}, t.requestErr(err, fmt.Sprintf("environment %q", in.Name))
	}
	return nil, env, nil
}

// updateEnvironmentIn is update_environment's argument.
type updateEnvironmentIn struct {
	environmentIn
	Name string `json:"name" jsonschema:"the environment's name from now on, unique inside the project"`
}

const descUpdateEnvironment = "Rename an environment. Requires the act scope and records an action event naming " +
	"the caller."

// updateEnvironment checks the act scope and renames one environment.
func (t *toolset) updateEnvironment(ctx context.Context, _ *mcp.CallToolRequest, in updateEnvironmentIn) (*mcp.CallToolResult, model.Environment, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Environment{}, err
	}
	env, err := t.resolveEnvironment(ctx, in.environmentIn)
	if err != nil {
		return nil, model.Environment{}, err
	}
	updated, err := t.svc.UpdateEnvironment(ctx, t.caller(ctx), env.ID, in.Name)
	if err != nil {
		return nil, model.Environment{}, t.requestErr(err, fmt.Sprintf("environment %q", in.Environment))
	}
	return nil, updated, nil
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

// updateApplicationIn is update_application's argument: which application, and
// then create_application's own fields.
type updateApplicationIn struct {
	applicationIn
	applicationFields
}

const descUpdateApplication = "Replace an application whole with the fields given, which are create_application's " +
	"own: what is not given is cleared, so read the application with get_application first. Requires the act " +
	"scope and records an action event naming the caller. Nothing is deployed by this."

// updateApplication checks the act scope and rewrites one application.
func (t *toolset) updateApplication(ctx context.Context, _ *mcp.CallToolRequest, in updateApplicationIn) (*mcp.CallToolResult, model.Application, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, model.Application{}, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, model.Application{}, err
	}
	updated, err := t.svc.UpdateApplication(ctx, t.caller(ctx), in.applyTo(app))
	if err != nil {
		return nil, model.Application{}, t.requestErr(err, fmt.Sprintf("application %q", in.Application))
	}
	return nil, updated, nil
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
