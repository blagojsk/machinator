package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The hierarchy commands. Unlike `host list` and `token list`, these are
// scoped to one organization rather than read across the hub: a project only
// means anything inside one, and every command below either names it with
// --org or is told there is exactly one to mean.

// runProject routes `machinator project`. See runHost for how it answers -h,
// --help, help and a bare `project`.
func runProject(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printProjectUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printProjectUsage(e.stdout)
		return nil
	case "list":
		return runProjectList(ctx, e, args[1:])
	case "remove":
		return runProjectRemove(ctx, e, args[1:])
	}
	return usagef(func() { printProjectUsage(e.stderr) }, "%q is not a project subcommand", args[0])
}

// runEnv routes `machinator env`.
func runEnv(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printEnvUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printEnvUsage(e.stdout)
		return nil
	case "list":
		return runEnvList(ctx, e, args[1:])
	case "remove":
		return runEnvRemove(ctx, e, args[1:])
	}
	return usagef(func() { printEnvUsage(e.stderr) }, "%q is not an env subcommand", args[0])
}

// runApp routes `machinator app`.
func runApp(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAppUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAppUsage(e.stdout)
		return nil
	case "list":
		return runAppList(ctx, e, args[1:])
	case "remove":
		return runAppRemove(ctx, e, args[1:])
	}
	return usagef(func() { printAppUsage(e.stderr) }, "%q is not an app subcommand", args[0])
}

// runTag routes `machinator tag`.
func runTag(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printTagUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printTagUsage(e.stdout)
		return nil
	case "add":
		return runTagAdd(ctx, e, args[1:])
	case "remove":
		return runTagRemove(ctx, e, args[1:])
	case "list":
		return runTagList(ctx, e, args[1:])
	}
	return usagef(func() { printTagUsage(e.stderr) }, "%q is not a tag subcommand", args[0])
}

func printProjectUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s project <list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s project list --org ORG\n", Program)
	fmt.Fprintf(w, "  %s project remove PROJECT        by id or by name\n", Program)
}

func printEnvUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s env <list|remove> --project PROJECT ...\n", Program)
	fmt.Fprintf(w, "  %s env list --project P\n", Program)
	fmt.Fprintf(w, "  %s env remove ENV --project P    by id or by name\n", Program)
}

func printAppUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app <list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s app list [--project P] [--env E] [--host H]\n", Program)
	fmt.Fprintf(w, "  %s app remove APP --project P --env E\n", Program)
}

func printTagUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s tag <add|remove|list> ...\n", Program)
	fmt.Fprintf(w, "  %s tag add TAG --kind project|environment|application|host --target ID\n", Program)
	fmt.Fprintf(w, "  %s tag remove TAG --kind K --target ID\n", Program)
	fmt.Fprintf(w, "  %s tag list [--tag T] [--kind K]\n", Program)
}

func runProjectList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "project list", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		projects, err := w.org.ListProjects(ctx)
		if err != nil {
			return err
		}
		envs, err := w.org.ListEnvironments(ctx, "")
		if err != nil {
			return err
		}
		counts := make(map[string]int, len(projects))
		for _, env := range envs {
			counts[env.ProjectID]++
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tID\tENVIRONMENTS\tDESCRIPTION")
		for _, p := range projects {
			fmt.Fprintf(out, "%s\t%s\t%d\t%s\n", p.Name, p.ID, counts[p.ID], p.Description)
		}
		return out.Flush()
	})
}

// leftRunning says what a removal does not touch.
const leftRunning = "its containers, DNS records and tunnels stay as they are"

func runProjectRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "project remove", "PROJECT [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "project remove takes exactly one project id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		project, err := w.project(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteProject(ctx, project.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s and everything under it from the hub; %s\n", project.Name, leftRunning)
		return nil
	})
}

func runEnvList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "env list", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; omit for every project's")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		var projectID string
		if *projectName != "" {
			project, err := w.project(ctx, *projectName)
			if err != nil {
				return err
			}
			projectID = project.ID
		}
		envs, err := w.org.ListEnvironments(ctx, projectID)
		if err != nil {
			return err
		}
		names, err := w.projectNames(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tPROJECT\tID")
		for _, env := range envs {
			fmt.Fprintf(out, "%s\t%s\t%s\n", env.Name, names[env.ProjectID], env.ID)
		}
		return out.Flush()
	})
}

func runEnvRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "env remove", "ENV [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "env remove takes exactly one environment id or name")
	}
	if *projectName == "" {
		return usagef(fs.Usage, "--project is required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		project, err := w.project(ctx, *projectName)
		if err != nil {
			return err
		}
		env, err := w.environment(ctx, project.ID, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteEnvironment(ctx, env.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s and its applications from the hub; %s\n", env.Name, leftRunning)
		return nil
	})
}

func runAppList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app list", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "limit to this project, by id or name")
	envName := fs.String("env", "", "limit to this environment; give --project as well")
	hostName := fs.String("host", "", "limit to applications that run on this host")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		var filter store.ApplicationFilter
		if *projectName != "" {
			project, err := w.project(ctx, *projectName)
			if err != nil {
				return err
			}
			filter.ProjectID = project.ID
		}
		if *envName != "" {
			env, err := w.environment(ctx, filter.ProjectID, *envName)
			if err != nil {
				return err
			}
			filter.EnvironmentID = env.ID
		}
		if *hostName != "" {
			host, err := w.host(ctx, *hostName)
			if err != nil {
				return err
			}
			filter.HostID = host.ID
		}
		apps, err := w.org.ListApplications(ctx, filter)
		if err != nil {
			return err
		}
		projects, err := w.projectNames(ctx)
		if err != nil {
			return err
		}
		envs, err := w.environmentNames(ctx)
		if err != nil {
			return err
		}
		hostNames, err := w.hostNames(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tPROJECT\tENV\tKIND\tID\tHOSTS")
		for _, a := range apps {
			named := make([]string, 0, len(a.Hosts))
			for _, id := range a.Hosts {
				if name, ok := hostNames[id]; ok {
					named = append(named, name)
				}
			}
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, projects[a.ProjectID], envs[a.EnvironmentID],
				a.Kind, a.ID, orDash(strings.Join(named, ",")))
		}
		return out.Flush()
	})
}

func runAppRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app remove", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app remove takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		project, err := w.project(ctx, *projectName)
		if err != nil {
			return err
		}
		env, err := w.environment(ctx, project.ID, *envName)
		if err != nil {
			return err
		}
		app, err := w.application(ctx, env.ID, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteApplication(ctx, app.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s from the hub; %s\n", app.Name, leftRunning)
		return nil
	})
}

func runTagAdd(ctx context.Context, e env, args []string) error {
	return runTagWrite(ctx, e, args, "add")
}

func runTagRemove(ctx context.Context, e env, args []string) error {
	return runTagWrite(ctx, e, args, "remove")
}

// runTagWrite is `tag add` and `tag remove`: the same flags, the same
// resolution, and one call that differs.
func runTagWrite(ctx context.Context, e env, args []string, verb string) error {
	fs := newFlagSet(e.stderr, "tag "+verb, "TAG [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	kind := fs.String("kind", "", "project, environment, application or host; required")
	target := fs.String("target", "", "the id of what the tag is on; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "tag %s takes exactly one tag", verb)
	}
	tagKind := model.TagKind(*kind)
	if !tagKind.Valid() {
		return usagef(fs.Usage, "--kind is required: project, environment, application or host")
	}
	if *target == "" {
		return usagef(fs.Usage, "--target is required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		if err := w.checkTagTarget(ctx, tagKind, *target); err != nil {
			return err
		}
		if verb == "add" {
			if err := w.org.SetTag(ctx, tagKind, *target, rest[0]); err != nil {
				return err
			}
			fmt.Fprintf(e.stdout, "tagged %s %s with %s\n", tagKind, *target, rest[0])
			return nil
		}
		if err := w.org.UnsetTag(ctx, tagKind, *target, rest[0]); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "untagged %s %s\n", tagKind, *target)
		return nil
	})
}

func runTagList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "tag list", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	tag := fs.String("tag", "", "limit to this tag")
	kind := fs.String("kind", "", "limit to this kind")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		tags, err := w.org.Tags(ctx, store.TagFilter{Kind: model.TagKind(*kind), Tag: *tag})
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "TAG\tKIND\tTARGET")
		for _, t := range tags {
			fmt.Fprintf(out, "%s\t%s\t%s\n", t.Tag, t.Kind, t.TargetID)
		}
		return out.Flush()
	})
}

// orgWork is one organization's handle together with the name to print it
// by. Every command in this file takes one instead of a bare store, because each of them has to say which
// organization it acted in.
type orgWork struct {
	st      *store.Store
	org     *store.OrgStore
	orgName string
}

// withOrg opens the database, works out which organization to act in, and
// runs one command inside it. It is [withStore] plus the resolution `--org`
// needs, which every command below shares.
func withOrg(ctx context.Context, dsn, orgName string, usage func(), fn func(context.Context, *orgWork) error) error {
	return withStore(ctx, dsn, usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, orgName, usage)
		if err != nil {
			return err
		}
		return fn(ctx, &orgWork{st: st, org: st.Org(org.ID), orgName: org.Name})
	})
}

// project resolves a project by id or by name, the way every other path in
// machinator accepts either.
func (w *orgWork) project(ctx context.Context, idOrName string) (model.Project, error) {
	project, err := w.org.ProjectByID(ctx, idOrName)
	if err == nil {
		return project, nil
	}
	project, err = w.org.ProjectByName(ctx, idOrName)
	if err != nil {
		return model.Project{}, fmt.Errorf("no project %q", idOrName)
	}
	return project, nil
}

// environment resolves an environment by id, or by name inside one project.
func (w *orgWork) environment(ctx context.Context, projectID, idOrName string) (model.Environment, error) {
	env, err := w.org.EnvironmentByID(ctx, idOrName)
	if err == nil {
		return env, nil
	}
	if projectID == "" {
		return model.Environment{}, fmt.Errorf("no environment %q: name it with --project, or give its id", idOrName)
	}
	env, err = w.org.EnvironmentByName(ctx, projectID, idOrName)
	if err != nil {
		return model.Environment{}, fmt.Errorf("no environment %q in this project", idOrName)
	}
	return env, nil
}

// application resolves an application by id, or by name inside one
// environment.
func (w *orgWork) application(ctx context.Context, environmentID, idOrName string) (model.Application, error) {
	app, err := w.org.ApplicationByID(ctx, idOrName)
	if err == nil {
		return app, nil
	}
	app, err = w.org.ApplicationByName(ctx, environmentID, idOrName)
	if err != nil {
		return model.Application{}, fmt.Errorf("no application %q in this environment", idOrName)
	}
	return app, nil
}

// host resolves a host by id or by name, inside this organization.
func (w *orgWork) host(ctx context.Context, idOrName string) (model.Host, error) {
	host, err := w.org.HostByID(ctx, idOrName)
	if err == nil {
		return host, nil
	}
	host, err = w.org.HostByName(ctx, idOrName)
	if err != nil {
		return model.Host{}, fmt.Errorf("no host %q in %s", idOrName, w.orgName)
	}
	return host, nil
}

// checkTagTarget refuses a tag on something that is not there. A tag carries
// no foreign key, so this is what stands between a typo and a label on
// nothing.
func (w *orgWork) checkTagTarget(ctx context.Context, kind model.TagKind, targetID string) error {
	var err error
	switch kind {
	case model.TagProject:
		_, err = w.org.ProjectByID(ctx, targetID)
	case model.TagEnvironment:
		_, err = w.org.EnvironmentByID(ctx, targetID)
	case model.TagApplication:
		_, err = w.org.ApplicationByID(ctx, targetID)
	case model.TagHost:
		_, err = w.org.HostByID(ctx, targetID)
	}
	if err != nil {
		return fmt.Errorf("no %s %q in %s", kind, targetID, w.orgName)
	}
	return nil
}

// projectNames maps project ids to names, for the tables that print one.
func (w *orgWork) projectNames(ctx context.Context) (map[string]string, error) {
	projects, err := w.org.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	return names, nil
}

// environmentNames is projectNames for environments.
func (w *orgWork) environmentNames(ctx context.Context) (map[string]string, error) {
	envs, err := w.org.ListEnvironments(ctx, "")
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(envs))
	for _, env := range envs {
		names[env.ID] = env.Name
	}
	return names, nil
}

// hostNames is projectNames for hosts.
func (w *orgWork) hostNames(ctx context.Context) (map[string]string, error) {
	hosts, err := w.org.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(hosts))
	for _, h := range hosts {
		names[h.ID] = h.Name
	}
	return names, nil
}

// orDash renders an empty cell the way the other tables do.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
