package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/model"
)

// The deploy tools. Each is thin over Service exactly as the API's handlers
// are, so a model can do what an operator can and nothing an operator could
// not: the two that change a host take the act scope and leave an action
// event, and neither of them waits for the deploy to finish -- they answer
// with the queued rows, and get_deployment is how the outcome is read.

// applicationIn is the three names every deploy tool starts with: an
// application is unique inside its environment, and an environment inside
// its project.
type applicationIn struct {
	Project     string `json:"project" jsonschema:"the project, by id or name"`
	Environment string `json:"environment" jsonschema:"the environment inside that project, by id or name"`
	Application string `json:"application" jsonschema:"the application, by id or name"`
}

// rollbackIn adds which deployment to go back to.
type rollbackIn struct {
	applicationIn
	To string `json:"to,omitempty" jsonschema:"the deployment id to put back; omit for the application's previous succeeded one"`
}

// listDeploymentsIn adds how many of an application's deployments to return.
type listDeploymentsIn struct {
	applicationIn
	Limit int `json:"limit,omitempty" jsonschema:"how many to return, newest first; default 100"`
}

// getDeploymentIn is get_deployment's argument.
type getDeploymentIn struct {
	Deployment string `json:"deployment" jsonschema:"the deployment's id, as deploy_application and list_deployments return it"`
}

// deployApplicationIn adds the one thing a deploy may override: which commit
// or branch to bring up, instead of whatever the application points at.
type deployApplicationIn struct {
	applicationIn
	Ref string `json:"ref,omitempty" jsonschema:"a branch, a tag or a commit to deploy instead of the application's own source ref"`
}

const descDeployApplication = "Deploy an application to every host it runs on: the hub sends each host the " +
	"application's repository, compose file and resolved variables, and the host pulls and brings it up. " +
	"Requires the act scope and records an action event naming the caller. It returns immediately with one " +
	"queued deployment per host -- a deploy takes minutes -- so read the outcome with get_deployment. " +
	"Give ref to deploy one particular commit, branch or tag rather than the application's own." + progressSentence

// deployApplication checks the act scope and queues a deploy.
func (t *toolset) deployApplication(ctx context.Context, req *mcp.CallToolRequest, in deployApplicationIn) (*mcp.CallToolResult, []model.Deployment, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, nil, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, nil, err
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	rows, err := t.svc.Deploy(ctx, t.caller(ctx), app, in.Ref, "")
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("deploy of %q", app.Name))
	}
	return nil, t.followDeployments(ctx, progress, rows), nil
}

const descRollbackApplication = "Put an application back on an earlier deployment's images: every service is " +
	"pinned to the digest that deployment recorded, over the compose file of the commit it ran. Requires the act " +
	"scope and records an action event naming the caller. Omit `to` for the previous succeeded deployment, which " +
	"is what undoing the deploy that is running means." + progressSentence

// rollbackApplication checks the act scope and queues a rollback.
func (t *toolset) rollbackApplication(ctx context.Context, req *mcp.CallToolRequest, in rollbackIn) (*mcp.CallToolResult, []model.Deployment, error) {
	if err := t.requireAct(ctx); err != nil {
		return nil, nil, err
	}
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, nil, err
	}
	progress := t.startProgress(ctx, req)
	defer progress.close()
	rows, err := t.svc.Rollback(ctx, t.caller(ctx), app, in.To, "")
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("rollback of %q", app.Name))
	}
	return nil, t.followDeployments(ctx, progress, rows), nil
}

const descListDeployments = "List an application's deployments, newest first: the number, the host, the commit, " +
	"the image set and how each one ended. The build log is not in this list -- call get_deployment for one."

// listDeployments returns an application's deployment history.
func (t *toolset) listDeployments(ctx context.Context, _ *mcp.CallToolRequest, in listDeploymentsIn) (*mcp.CallToolResult, []model.Deployment, error) {
	app, err := t.resolveApplication(ctx, in.applicationIn)
	if err != nil {
		return nil, nil, err
	}
	rows, err := t.svc.Deployments(ctx, t.caller(ctx), app.ID, in.Limit)
	if err != nil {
		return nil, nil, t.toolErr(err, fmt.Sprintf("deployments of %q", app.Name))
	}
	return nil, rows, nil
}

const descGetDeployment = "Read one deployment with its whole build log: every command the host ran and what it " +
	"printed, in order. This is what to call when a deploy failed -- the log says which step did."

// getDeployment returns one deployment with its log.
func (t *toolset) getDeployment(ctx context.Context, _ *mcp.CallToolRequest, in getDeploymentIn) (*mcp.CallToolResult, model.Deployment, error) {
	d, err := t.svc.Deployment(ctx, t.caller(ctx), in.Deployment)
	if err != nil {
		return nil, model.Deployment{}, t.toolErr(err, fmt.Sprintf("deployment %q", in.Deployment))
	}
	return nil, d, nil
}

// resolveApplication turns the three names every deploy tool takes into the
// application, through exactly the resolvers the API's own path does.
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
