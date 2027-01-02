package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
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
	case "add":
		return runProjectAdd(ctx, e, args[1:])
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
	case "add":
		return runEnvAdd(ctx, e, args[1:])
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
	case "add":
		return runAppAdd(ctx, e, args[1:])
	case "list":
		return runAppList(ctx, e, args[1:])
	case "remove":
		return runAppRemove(ctx, e, args[1:])
	case "set":
		return runAppSet(ctx, e, args[1:])
	case "deploy":
		return runAppDeploy(ctx, e, args[1:])
	case "rollback":
		return runAppRollback(ctx, e, args[1:])
	case "deployments":
		return runAppDeployments(ctx, e, args[1:])
	case "hook":
		return runAppHook(ctx, e, args[1:])
	case "domain":
		return runAppDomain(ctx, e, args[1:])
	case "settings":
		return runAppSettings(ctx, e, args[1:])
	case "task":
		return runAppTask(ctx, e, args[1:])
	case "preview":
		return runAppPreview(ctx, e, args[1:])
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
	fmt.Fprintf(w, "Usage: %s project <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s project add NAME --org ORG    create a project with production and staging\n", Program)
	fmt.Fprintf(w, "  %s project list --org ORG\n", Program)
	fmt.Fprintf(w, "  %s project remove PROJECT        by id or by name\n", Program)
}

func printEnvUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s env <add|list|remove> --project PROJECT ...\n", Program)
	fmt.Fprintf(w, "  %s env add NAME --project P      add an environment to a project\n", Program)
	fmt.Fprintf(w, "  %s env list --project P\n", Program)
	fmt.Fprintf(w, "  %s env remove ENV --project P    by id or by name\n", Program)
}

func printAppUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app <add|list|remove|set|deploy|rollback|deployments|hook|domain|settings|task|preview> ...\n", Program)
	fmt.Fprintf(w, "  %s app add NAME --project P --env E --kind %s --source-url U --source-ref R --hosts h1,h2\n",
		Program, appKindChoices)
	fmt.Fprintln(w, "      [--source GITSOURCE] [--base-dir DIR] [--watch PATH1,PATH2]")
	fmt.Fprintln(w, "      [--dockerfile PATH] [--context DIR] [--build-dir DIR] [--builder IMAGE]")
	fmt.Fprintln(w, "      [--registry REGISTRY] [--build-host HOST]")
	fmt.Fprintf(w, "  %s app list [--project P] [--env E] [--host H]\n", Program)
	fmt.Fprintf(w, "  %s app remove APP --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s app set APP --project P --env E [flags]      change only the flags given\n", Program)
	fmt.Fprintf(w, "  %s app deploy APP --project P --env E [--ref REF]\n", Program)
	fmt.Fprintf(w, "  %s app rollback APP --project P --env E [--to DEPLOYMENT]\n", Program)
	fmt.Fprintf(w, "  %s app deployments APP --project P --env E [--limit N]\n", Program)
	fmt.Fprintf(w, "  %s app hook APP --project P --env E    prints the webhook secret once\n", Program)
	fmt.Fprintf(w, "  %s app domain add|list|remove ...   domains, over a running hub\n", Program)
	fmt.Fprintf(w, "  %s app settings <show|set> APP --project P --env E ...\n", Program)
	fmt.Fprintf(w, "  %s app task <add|list|remove|run> ...\n", Program)
	fmt.Fprintf(w, "  %s app preview <list|settings|add|remove> ...   previews of pull requests and branches\n", Program)
}

func printTagUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s tag <add|remove|list> ...\n", Program)
	fmt.Fprintf(w, "  %s tag add TAG --kind project|environment|application|host --target ID\n", Program)
	fmt.Fprintf(w, "  %s tag remove TAG --kind K --target ID\n", Program)
	fmt.Fprintf(w, "  %s tag list [--tag T] [--kind K]\n", Program)
}

func runProjectAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "project add", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	description := fs.String("description", "", "what the project is, shown by project list")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "project add takes exactly one project name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		project, err := w.org.AddProject(ctx, rest[0], *description)
		if err != nil {
			return err
		}
		envs, err := w.org.ListEnvironments(ctx, project.ID)
		if err != nil {
			return err
		}
		names := make([]string, 0, len(envs))
		for _, env := range envs {
			names = append(names, env.Name)
		}
		fmt.Fprintf(e.stdout, "project %s added to %s (id %s)\n", project.Name, w.orgName, project.ID)
		fmt.Fprintf(e.stdout, "environments: %s\n", strings.Join(names, ", "))
		return nil
	})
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
const leftRunning = "what it ran on a host, its DNS records and its tunnels stay as they are"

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

func runEnvAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "env add", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "env add takes exactly one environment name")
	}
	if *projectName == "" {
		return usagef(fs.Usage, "--project is required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		project, err := w.project(ctx, *projectName)
		if err != nil {
			return err
		}
		env, err := w.org.AddEnvironment(ctx, project.ID, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "environment %s added to %s (id %s)\n", env.Name, project.Name, env.ID)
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

func runAppAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app add", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	kind := fs.String("kind", string(model.KindCompose), appKindChoices)
	sourceRef := fs.String("source-ref", "", "what the kind points at: a repository, an image or a path")
	sourceURL := fs.String("source-url", "", "the git repository this application is deployed from")
	sourcePath := fs.String("source-path", "", "the compose file inside that repository; default compose.yml")
	hosts := fs.String("hosts", "", "comma-separated host ids or names the application runs on")
	gitSourceName := fs.String("source", "", "the git source's id or name this application clones with")
	baseDir := fs.String("base-dir", "", "the directory inside the repository this application lives in")
	watch := fs.String("watch", "", "comma-separated repository paths a push must touch to deploy this application")
	build := buildFlags(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app add takes exactly one application name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	appKind := model.ApplicationKind(*kind)
	if !appKind.Valid() {
		return usagef(fs.Usage, "unknown kind %q: use %s", *kind, appKindChoices)
	}
	if err := build.check(fs.Usage); err != nil {
		return err
	}
	if *baseDir != "" && !model.ValidRepositoryPath(*baseDir) {
		return usagef(fs.Usage, "--base-dir %q is not a valid repository path", *baseDir)
	}
	watchPaths, err := parseWatchPaths(*watch)
	if err != nil {
		return usagef(fs.Usage, "--watch: %v", err)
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
		ids, err := w.hostIDs(ctx, *hosts)
		if err != nil {
			return err
		}
		var sourceID string
		if *gitSourceName != "" {
			src, err := w.gitSource(ctx, *gitSourceName)
			if err != nil {
				return err
			}
			sourceID = src.ID
		}
		registryID, buildHostID, err := build.resolve(ctx, w)
		if err != nil {
			return err
		}
		source := applicationSource(appKind, *sourceRef, *sourceURL, *sourcePath)
		build.apply(source)
		app := model.Application{
			ProjectID:     project.ID,
			EnvironmentID: env.ID,
			Name:          rest[0],
			Kind:          appKind,
			Source:        source,
			Hosts:         ids,
			SourceID:      sourceID,
			BaseDir:       *baseDir,
			WatchPaths:    watchPaths,
			RegistryID:    registryID,
			BuildHostID:   buildHostID,
		}
		if err := checkCLIBuildFields(app); err != nil {
			return err
		}
		app, err = w.org.AddApplication(ctx, app)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "application %s added to %s/%s (id %s)\n", app.Name, project.Name, env.Name, app.ID)
		return nil
	})
}

// runAppSet changes only the flags an operator actually gave: UpdateApplication
// replaces an application whole, so this reads the current row first and
// applies each given flag onto it. fs.Visit is what tells a flag that was set
// to its zero value (--watch "" to clear the watch paths) apart from one left
// out entirely.
func runAppSet(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app set", "APP --project P --env E [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	name := fs.String("name", "", "rename the application")
	kind := fs.String("kind", "", appKindChoices)
	sourceRef := fs.String("source-ref", "", "what the kind points at: a repository, an image or a path")
	sourceURL := fs.String("source-url", "", "the git repository this application is deployed from")
	sourcePath := fs.String("source-path", "", "the compose file inside that repository")
	hosts := fs.String("hosts", "", "comma-separated host ids or names the application runs on")
	gitSourceName := fs.String("source", "", "the git source's id or name; an empty value clears it")
	baseDir := fs.String("base-dir", "", "the directory inside the repository this application lives in")
	watch := fs.String("watch", "", "comma-separated repository paths; an empty value clears them")
	build := buildFlags(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app set takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	given := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	if given["kind"] && !model.ApplicationKind(*kind).Valid() {
		return usagef(fs.Usage, "unknown kind %q: use %s", *kind, appKindChoices)
	}
	if err := build.check(fs.Usage); err != nil {
		return err
	}
	if given["base-dir"] && *baseDir != "" && !model.ValidRepositoryPath(*baseDir) {
		return usagef(fs.Usage, "--base-dir %q is not a valid repository path", *baseDir)
	}
	var watchPaths []string
	if given["watch"] {
		watchPaths, err = parseWatchPaths(*watch)
		if err != nil {
			return usagef(fs.Usage, "--watch: %v", err)
		}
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
		if given["name"] {
			app.Name = *name
		}
		if given["kind"] {
			app.Kind = model.ApplicationKind(*kind)
		}
		if given["source-ref"] || given["source-url"] || given["source-path"] || build.givenSource(given) {
			source := app.Source
			if source == nil {
				source = model.Source{}
			}
			if given["source-ref"] {
				source["ref"] = *sourceRef
			}
			if given["source-url"] {
				source["url"] = *sourceURL
			}
			if given["source-path"] {
				source["path"] = *sourcePath
			}
			build.applyGiven(source, given)
			app.Source = source
		}
		if given["hosts"] {
			ids, err := w.hostIDs(ctx, *hosts)
			if err != nil {
				return err
			}
			app.Hosts = ids
		}
		if given["source"] {
			if *gitSourceName == "" {
				app.SourceID = ""
			} else {
				src, err := w.gitSource(ctx, *gitSourceName)
				if err != nil {
					return err
				}
				app.SourceID = src.ID
			}
		}
		if given["base-dir"] {
			app.BaseDir = *baseDir
		}
		if given["watch"] {
			app.WatchPaths = watchPaths
		}
		if given["registry"] || given["build-host"] {
			registryID, buildHostID, err := build.resolve(ctx, w)
			if err != nil {
				return err
			}
			if given["registry"] {
				app.RegistryID = registryID
			}
			if given["build-host"] {
				app.BuildHostID = buildHostID
			}
		}
		if err := checkCLIBuildFields(app); err != nil {
			return err
		}
		updated, err := w.org.UpdateApplication(ctx, app)
		if err != nil {
			return err
		}
		if _, err := w.org.AddEvent(ctx, model.Event{
			Kind:     model.EventAction,
			Subject:  updated.Name,
			Message:  fmt.Sprintf("application %s updated in %s/%s by %s", updated.Name, project.Name, env.Name, cliActor),
			Severity: model.Info,
			Actor:    cliActor,
		}); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "application %s updated in %s/%s\n", updated.Name, project.Name, env.Name)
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
// by. Every command in this file and in variables.go takes one instead of a
// bare store, because each of them has to say which organization it acted in.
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

// gitSource resolves a git source by id, or by name inside this
// organization, the way project, environment and application do.
func (w *orgWork) gitSource(ctx context.Context, idOrName string) (model.GitSource, error) {
	src, err := w.org.GitSourceByID(ctx, idOrName)
	if err == nil {
		return src, nil
	}
	src, err = w.org.GitSourceByName(ctx, idOrName)
	if err != nil {
		return model.GitSource{}, fmt.Errorf("no git source %q", idOrName)
	}
	return src, nil
}

// registry resolves a registry by id, or by name inside this organization,
// the way the git source above does.
func (w *orgWork) registry(ctx context.Context, idOrName string) (model.Registry, error) {
	reg, err := w.org.RegistryByID(ctx, idOrName)
	if err == nil {
		return reg, nil
	}
	reg, err = w.org.RegistryByName(ctx, idOrName)
	if err != nil {
		return model.Registry{}, fmt.Errorf("no registry %q", idOrName)
	}
	return reg, nil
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

// hostIDs turns a comma-separated list of ids or names into ids. A host that
// is not this organization's stops the command rather than being stored as a
// string nothing points at.
func (w *orgWork) hostIDs(ctx context.Context, list string) ([]string, error) {
	ids := make([]string, 0)
	for _, field := range strings.Split(list, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		host, err := w.host(ctx, field)
		if err != nil {
			return nil, err
		}
		ids = append(ids, host.ID)
	}
	return ids, nil
}

// parseWatchPaths splits a comma-separated list of repository paths and
// refuses any model.ValidRepositoryPath rejects. An empty field is skipped,
// the way hostIDs skips one in a host list.
func parseWatchPaths(list string) ([]string, error) {
	paths := make([]string, 0)
	for _, field := range strings.Split(list, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if !model.ValidRepositoryPath(field) {
			return nil, fmt.Errorf("%q is not a valid repository path", field)
		}
		paths = append(paths, field)
	}
	return paths, nil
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

// applicationSource is the source object `app add` writes: what the kind
// points at, plus the two keys a deploy reads when it is given them. A flag
// left out leaves its key out, so the object stays exactly what was said.
func applicationSource(kind model.ApplicationKind, ref, url, path string) model.Source {
	source := model.SourceOf(kind, ref)
	if url != "" {
		source["url"] = url
	}
	if path != "" {
		source["path"] = path
	}
	return source
}

// orDash renders an empty cell the way the other tables do.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// appKindChoices is the one spelling of the kinds every app usage line and
// every refusal reads from, so a kind added to the model cannot be offered by
// one message and refused by another.
var appKindChoices = func() string {
	names := make([]string, 0, len(model.ApplicationKinds))
	for _, kind := range model.ApplicationKinds {
		names = append(names, string(kind))
	}
	return strings.Join(names, "|")
}()

// buildSet is the flags a built application takes, registered once for
// `app add` and `app set` so the two cannot drift. The four source fields go
// into the source object; the two ids name rows.
type buildSet struct {
	dockerfile *string
	context    *string
	buildDir   *string
	builder    *string
	registry   *string
	buildHost  *string
}

// buildFlags registers the build flags on fs.
func buildFlags(fs *flag.FlagSet) *buildSet {
	return &buildSet{
		dockerfile: fs.String("dockerfile", "",
			"a dockerfile application's Dockerfile, relative to the base directory; default Dockerfile"),
		context: fs.String("context", "",
			"the build context, relative to the base directory; default the base directory"),
		buildDir: fs.String("build-dir", "",
			"a static application's directory to serve, relative to the base directory"),
		builder: fs.String("builder", "",
			"a buildpack application's builder image; default "+model.DefaultBuilder),
		registry: fs.String("registry", "",
			"the registry's id or name this application's images are reached with; an empty value clears it"),
		buildHost: fs.String("build-host", "",
			"a host to build on instead of the hosts that run it; an empty value clears it"),
	}
}

// check refuses the values a deploy would refuse later, before anything is
// written.
func (b *buildSet) check(usage func()) error {
	for _, path := range []struct{ flag, value string }{
		{"--dockerfile", *b.dockerfile},
		{"--context", *b.context},
		{"--build-dir", *b.buildDir},
	} {
		if path.value != "" && !model.ValidRepositoryPath(path.value) {
			return usagef(usage, "%s %q is not a valid repository path", path.flag, path.value)
		}
	}
	if *b.builder != "" && !model.ValidImageReference(*b.builder) {
		return usagef(usage, "--builder %q is not an image reference", *b.builder)
	}
	return nil
}

// apply writes whatever was given into a source object being built from
// scratch, which is what `app add` assembles.
func (b *buildSet) apply(source model.Source) {
	for key, value := range map[string]string{
		"dockerfile": *b.dockerfile,
		"context":    *b.context,
		"build_dir":  *b.buildDir,
		"builder":    *b.builder,
	} {
		if value != "" {
			source[key] = value
		}
	}
}

// givenSource reports whether any of the four source flags was actually
// given, which is what decides whether `app set` touches the source at all.
func (b *buildSet) givenSource(given map[string]bool) bool {
	return given["dockerfile"] || given["context"] || given["build-dir"] || given["builder"]
}

// applyGiven writes only the source flags that were given onto an existing
// source object, so `app set --dockerfile x` leaves the rest of it alone and
// `--dockerfile ""` puts the default back.
func (b *buildSet) applyGiven(source model.Source, given map[string]bool) {
	for flagName, pair := range map[string]struct {
		key   string
		value *string
	}{
		"dockerfile": {"dockerfile", b.dockerfile},
		"context":    {"context", b.context},
		"build-dir":  {"build_dir", b.buildDir},
		"builder":    {"builder", b.builder},
	} {
		if !given[flagName] {
			continue
		}
		if *pair.value == "" {
			delete(source, pair.key)
			continue
		}
		source[pair.key] = *pair.value
	}
}

// resolve turns the registry and build host names into the ids a row holds.
// An empty flag resolves to an empty id, which is what clears one.
func (b *buildSet) resolve(ctx context.Context, w *orgWork) (registryID, buildHostID string, err error) {
	if *b.registry != "" {
		reg, err := w.registry(ctx, *b.registry)
		if err != nil {
			return "", "", err
		}
		registryID = reg.ID
	}
	if *b.buildHost != "" {
		host, err := w.host(ctx, *b.buildHost)
		if err != nil {
			return "", "", err
		}
		buildHostID = host.ID
	}
	return registryID, buildHostID, nil
}

// checkCLIBuildFields is hub.Service's own refusal, applied on the path that
// does not go through it: `app add` and `app set` write to the database
// directly, so the two arrangements a build could not come out of have to be
// refused here as well as there.
func checkCLIBuildFields(a model.Application) error {
	if a.BuildHostID != "" && a.RegistryID == "" {
		return fmt.Errorf("%s builds on another host and has nowhere to push the image: set --registry", a.Name)
	}
	for _, host := range a.Hosts {
		if host == a.BuildHostID {
			return fmt.Errorf("%s builds on a host it also runs on: --build-host has to be a host of its own", a.Name)
		}
	}
	return nil
}
