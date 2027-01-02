package cli

import (
	"context"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/hub/api"
	"github.com/blagojsk/machinator/internal/model"
)

// The deploy commands. Like every other command in this package they write
// straight to the database rather than through a running hub -- which is
// exactly what a queued deployment row is for: the hub's dispatcher picks up
// what nothing handed it, so `mach app deploy` works from the machine that
// holds the database whether or not it is the machine serving the API.

// cliActor is who a deploy queued from the command line records as its
// actor. The management CLI is the operator's own tool and presents no
// token; naming it is more honest than naming a token that was not used.
const cliActor = "cli"

func runAppDeploy(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app deploy", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	ref := fs.String("ref", "", "a branch, a tag or a commit to deploy instead of the application's own source ref")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app deploy takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	if *ref != "" && !model.ValidRef(*ref) {
		return usagef(fs.Usage, "--ref %q is not a valid git ref", *ref)
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		rows, err := w.queueDeployment(ctx, app, model.Deployment{Kind: model.DeployKind, Ref: *ref, Actor: cliActor})
		if err != nil {
			return err
		}
		return printDeployments(ctx, e, w, rows, "queued")
	})
}

func runAppRollback(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app rollback", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	to := fs.String("to", "", "the deployment id to put back; omit for the previous succeeded one")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app rollback takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		target, err := w.rollbackTarget(ctx, app, *to)
		if err != nil {
			return err
		}
		rows, err := w.queueDeployment(ctx, app, model.Deployment{
			Kind:       model.RollbackKind,
			RollbackOf: target.ID,
			Commit:     target.Commit,
			ImageSet:   target.ImageSet,
			Actor:      cliActor,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "rolling %s back to deployment %d\n", app.Name, target.Number)
		return printDeployments(ctx, e, w, rows, "queued")
	})
}

func runAppDeployments(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app deployments", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	limit := fs.Int("limit", 20, "how many to show, newest first")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app deployments takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		rows, err := w.org.ListDeployments(ctx, app.ID, *limit)
		if err != nil {
			return err
		}
		return printDeployments(ctx, e, w, rows, "")
	})
}

func runAppHook(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app hook", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app hook takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		secret, err := w.org.SetHookSecret(ctx, app.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "deploy hook for %s: POST %s%s\n", app.Name, api.HookPath, app.ID)
		fmt.Fprintf(e.stdout, "secret: %s\n", secret)
		fmt.Fprintln(e.stdout, "sign the request body with it: X-Hub-Signature-256: sha256=<hex hmac-sha256>")
		fmt.Fprintln(e.stdout, "this is the only time it is shown")
		return nil
	})
}

// applicationIn resolves the project, the environment and the application in
// one go: three names, each unique only inside the one above it.
func (w *orgWork) applicationIn(ctx context.Context, projectName, envName, appName string) (model.Application, error) {
	project, err := w.project(ctx, projectName)
	if err != nil {
		return model.Application{}, err
	}
	env, err := w.environment(ctx, project.ID, envName)
	if err != nil {
		return model.Application{}, err
	}
	return w.application(ctx, env.ID, appName)
}

// queueDeployment writes the rows and the action event that names who asked.
// It is hub.Service.queueDeployments without the dispatch: the hub that owns
// the command channel is a different process, and its own ticker is what
// picks these up.
func (w *orgWork) queueDeployment(ctx context.Context, app model.Application, template model.Deployment) ([]model.Deployment, error) {
	if len(app.Hosts) == 0 {
		return nil, fmt.Errorf("%s runs on no hosts: give it some with `%s app add --hosts`", app.Name, Program)
	}
	template.ApplicationID = app.ID
	rows, err := w.org.AddDeployments(ctx, template, app.Hosts)
	if err != nil {
		return nil, err
	}
	_, err = w.org.AddEvent(ctx, model.Event{
		Kind:     model.EventAction,
		Subject:  app.Name,
		Message:  fmt.Sprintf("%s of %s to %d host(s) requested by %s", template.Kind, app.Name, len(rows), cliActor),
		Severity: model.Info,
		Actor:    cliActor,
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// rollbackTarget finds the deployment a rollback puts back: the one named,
// or the application's previous succeeded one. The rule itself is
// model.PreviousSucceededDeployment, shared with hub.Service, which the CLI
// cannot call into -- only the sentences it refuses with are its own.
func (w *orgWork) rollbackTarget(ctx context.Context, app model.Application, to string) (model.Deployment, error) {
	if to != "" {
		target, err := w.org.DeploymentByID(ctx, to)
		if err != nil {
			return model.Deployment{}, fmt.Errorf("no deployment %q in %s", to, w.orgName)
		}
		if target.ApplicationID != app.ID || target.Status != model.DeploymentSucceeded {
			return model.Deployment{}, fmt.Errorf("deployment %q is not a succeeded deployment of %s", to, app.Name)
		}
		return target, nil
	}
	history, err := w.org.ListDeployments(ctx, app.ID, 0)
	if err != nil {
		return model.Deployment{}, err
	}
	target, ok := model.PreviousSucceededDeployment(history)
	if !ok {
		return model.Deployment{}, fmt.Errorf("%s has no earlier succeeded deployment to roll back to", app.Name)
	}
	return target, nil
}

// printDeployments is the table every deploy command ends with. note, when
// it is set, is the line under it -- what a caller who just queued something
// needs to know next.
func printDeployments(ctx context.Context, e env, w *orgWork, rows []model.Deployment, note string) error {
	hosts, err := w.hostNames(ctx)
	if err != nil {
		return err
	}
	out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(out, "NUMBER\tHOST\tKIND\tSTATUS\tCOMMIT\tWHEN\tID")
	for _, d := range rows {
		fmt.Fprintf(out, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", d.Number, orDash(hosts[d.HostID]), d.Kind, d.Status,
			shortCommit(d.Commit), deployWhen(d), d.ID)
	}
	if err := out.Flush(); err != nil {
		return err
	}
	if note != "" {
		fmt.Fprintf(e.stdout, "\n%s; the hub picks it up within a few seconds. `%s app deployments` shows how it went.\n",
			note, Program)
	}
	return nil
}

// shortCommit is the seven characters a person reads a commit by.
func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return orDash(commit)
}

// deployWhen is when a deployment last moved: it finished, or it started, or
// it is still waiting for a host.
func deployWhen(d model.Deployment) string {
	switch {
	case !d.FinishedAt.IsZero():
		return d.FinishedAt.Format(time.RFC3339)
	case !d.StartedAt.IsZero():
		return d.StartedAt.Format(time.RFC3339)
	}
	return "-"
}
