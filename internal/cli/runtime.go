package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/model"
)

// `app settings` and `app task`. The first three of each write straight to
// the database, like every other command on an application: they change what
// the hub holds and a deploy is what carries them to a host.
//
// `app task run` is the exception, and it is cleanup run's exception for the
// same reason: running something now needs the live agent on the other end
// of a hub's broker, and there is no row for the command line to write
// instead. It therefore takes --hub and --token, an API token with the act
// scope, and goes through exactly the endpoint the API and MCP go through.

// stringList collects a flag given more than once. A port, a volume, a label
// and one element of an argv each get their own occurrence rather than being
// split out of one string: a label's value may contain a comma and an
// argument may contain a space, and a separator that a value can hold is a
// parser waiting to be wrong.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ", ") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

func printAppSettingsUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app settings <show|set> APP --project P --env E ...\n", Program)
	fmt.Fprintf(w, "  %s app settings show APP --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s app settings set APP --project P --env E --service web --memory 512m --restart always\n", Program)
	fmt.Fprintf(w, "  %s app settings set APP --project P --env E --file settings.json    replaces every service\n", Program)
}

func printAppTaskUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app task <add|list|remove|run> ...\n", Program)
	fmt.Fprintf(w, "  %s app task add NAME --project P --env E --service web --schedule \"every 15m\" -- ARGV...\n", Program)
	fmt.Fprintf(w, "  %s app task list APP --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s app task remove TASK --app A --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s app task run TASK --app A --project P --env E --hub URL --token T\n", Program)
}

// runAppSettings routes `machinator app settings`.
func runAppSettings(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAppSettingsUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAppSettingsUsage(e.stdout)
		return nil
	case "show":
		return runAppSettingsShow(ctx, e, args[1:])
	case "set":
		return runAppSettingsSet(ctx, e, args[1:])
	}
	return usagef(func() { printAppSettingsUsage(e.stderr) }, "%q is not an app settings subcommand", args[0])
}

// runAppTask routes `machinator app task`.
func runAppTask(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAppTaskUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAppTaskUsage(e.stdout)
		return nil
	case "add":
		return runAppTaskAdd(ctx, e, args[1:])
	case "list":
		return runAppTaskList(ctx, e, args[1:])
	case "remove":
		return runAppTaskRemove(ctx, e, args[1:])
	case "run":
		return runAppTaskRun(ctx, e, args[1:])
	}
	return usagef(func() { printAppTaskUsage(e.stderr) }, "%q is not an app task subcommand", args[0])
}

func runAppSettingsShow(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app settings show", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app settings show takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		printSettings(e.stdout, app.Settings)
		return nil
	})
}

func runAppSettingsSet(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app settings set", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	file := fs.String("file", "", "a JSON file holding the whole settings object; replaces every service")
	service := fs.String("service", "", "the compose service the flags below apply to")
	clear := fs.Bool("clear", false, "remove that service's settings entirely")
	restart := fs.String("restart", "", "always, unless-stopped, on-failure or no")
	cpus := fs.Float64("cpus", 0, "a fraction of a core, e.g. 0.5")
	memory := fs.String("memory", "", "a hard memory limit, e.g. 512m or 2g")
	var ports, volumes, labels, healthTest stringList
	fs.Var(&ports, "port", "published port as host:container[/proto]; repeat for more")
	fs.Var(&volumes, "volume", "volume as name-or-path:/container/path[:ro]; repeat for more")
	fs.Var(&labels, "label", "label as key=value; repeat for more")
	fs.Var(&healthTest, "health-test", "one element of the health check's argv; repeat for each")
	healthInterval := fs.Int("health-interval", 0, "seconds between health checks")
	healthTimeout := fs.Int("health-timeout", 0, "seconds one health check may take")
	healthRetries := fs.Int("health-retries", 0, "failures before the container is unhealthy")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app settings set takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	if *file == "" && *service == "" {
		return usagef(fs.Usage, "--service is required unless --file gives the whole object")
	}

	var fromFile model.RuntimeSettings
	if *file != "" {
		body, err := os.ReadFile(*file)
		if err != nil {
			return fmt.Errorf("read %s: %w", *file, err)
		}
		if err := json.Unmarshal(body, &fromFile); err != nil {
			return fmt.Errorf("read %s: %w", *file, err)
		}
	}
	limit, err := parseBytes(*memory)
	if err != nil {
		return usagef(fs.Usage, "--memory: %v", err)
	}
	labelMap, err := parseLabels(labels)
	if err != nil {
		return usagef(fs.Usage, "--label: %v", err)
	}

	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		settings := app.Settings
		if *file != "" {
			settings = fromFile
		}
		if *service != "" {
			if settings.Services == nil {
				settings.Services = map[string]model.ServiceSettings{}
			}
			if *clear {
				delete(settings.Services, *service)
			} else {
				settings.Services[*service] = model.ServiceSettings{
					Restart:     model.RestartPolicy(*restart),
					CPUs:        *cpus,
					Memory:      limit,
					Ports:       ports,
					Volumes:     volumes,
					Labels:      labelMap,
					Healthcheck: healthcheckOf(healthTest, *healthInterval, *healthTimeout, *healthRetries),
					// Extra survives only through --file: it is the escape
					// hatch for compose keys this build does not model, and a
					// flag for it would be a second way to write arbitrary
					// YAML from a command line.
					Extra: settings.Services[*service].Extra,
				}
			}
		}
		updated, err := w.org.SetApplicationSettings(ctx, app.ID, settings)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "settings of %s updated\n", app.Name)
		printSettings(e.stdout, updated.Settings)
		return nil
	})
}

// healthcheckOf builds the health check the flags describe, or nil when no
// test was given: an interval with nothing to run is not a check.
func healthcheckOf(test []string, interval, timeout, retries int) *model.Healthcheck {
	if len(test) == 0 {
		return nil
	}
	return &model.Healthcheck{
		Test:            test,
		IntervalSeconds: interval,
		TimeoutSeconds:  timeout,
		Retries:         retries,
	}
}

// printSettings writes the settings the way `app list` writes an
// application: one line per service, with the fields that are set.
func printSettings(w io.Writer, s model.RuntimeSettings) {
	if s.Empty() {
		fmt.Fprintln(w, "no runtime settings")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tRESTART\tCPUS\tMEMORY\tPORTS\tVOLUMES\tLABELS\tHEALTHCHECK")
	for _, name := range s.ServiceNames() {
		svc := s.Services[name]
		health := "-"
		if svc.Healthcheck != nil {
			health = strings.Join(svc.Healthcheck.Test, " ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			name, orDash(string(svc.Restart)), orDash(formatCPUs(svc.CPUs)), orDash(formatBytes(svc.Memory)),
			orDash(strings.Join(svc.Ports, " ")), orDash(strings.Join(svc.Volumes, " ")),
			orDash(strings.Join(labelPairs(svc.Labels), " ")), health)
	}
	_ = tw.Flush()
}

// labelPairs renders a service's labels as "key=value", sorted, so a listing
// shows what a label says and not only how many there are.
func labelPairs(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+labels[k])
	}
	return pairs
}

// formatCPUs and formatBytes print an unset limit as the empty string, which
// orDash turns into the dash every other listing uses.
func formatCPUs(cpus float64) string {
	if cpus <= 0 {
		return ""
	}
	return strconv.FormatFloat(cpus, 'f', -1, 64)
}

func formatBytes(b uint64) string {
	if b == 0 {
		return ""
	}
	return strconv.FormatUint(b, 10)
}

// parseBytes reads a memory limit: plain bytes, or a number with a k, m or g
// suffix. An empty string is no limit at all.
func parseBytes(s string) (uint64, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, nil
	}
	multiplier := uint64(1)
	switch {
	case strings.HasSuffix(s, "k"):
		multiplier, s = 1<<10, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		multiplier, s = 1<<20, strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "g"):
		multiplier, s = 1<<30, strings.TrimSuffix(s, "g")
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a size: use bytes, or a number with k, m or g", s)
	}
	return n * multiplier, nil
}

// parseLabels turns the repeated --label key=value into the map the settings
// hold.
func parseLabels(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("%q is not key=value", pair)
		}
		out[key] = value
	}
	return out, nil
}

func runAppTaskAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app task add", "NAME [flags] -- ARGV...")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	appName := fs.String("app", "", "the application's id or name; required")
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	service := fs.String("service", "", "the compose service to run inside; default the application's only one")
	schedule := fs.String("schedule", "", `"every 15m", "every 2h" or "daily at 03:30" (UTC); required`)
	disabled := fs.Bool("disabled", false, "store the task without scheduling it")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) < 2 {
		return usagef(fs.Usage, "app task add takes a task name and, after --, the command to run")
	}
	if *appName == "" || *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--app, --project and --env are required")
	}
	if *schedule == "" {
		return usagef(fs.Usage, "--schedule is required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, *appName)
		if err != nil {
			return err
		}
		task, err := w.org.AddApplicationTask(ctx, model.ApplicationTask{
			ApplicationID: app.ID,
			Name:          rest[0],
			Service:       *service,
			Argv:          rest[1:],
			Schedule:      *schedule,
			Enabled:       !*disabled,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "task %s added to %s (id %s)\n", task.Name, app.Name, task.ID)
		return nil
	})
}

func runAppTaskList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app task list", "APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app task list takes exactly one application id or name")
	}
	if *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, rest[0])
		if err != nil {
			return err
		}
		tasks, err := w.org.ListApplicationTasks(ctx, app.ID)
		if err != nil {
			return err
		}
		if len(tasks) == 0 {
			fmt.Fprintf(e.stdout, "no tasks on %s\n", app.Name)
			return nil
		}
		tw := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSERVICE\tSCHEDULE\tENABLED\tLAST\tCOMMAND")
		for _, t := range tasks {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\t%s\t%s\n",
				t.ID, t.Name, orDash(t.Service), t.Schedule, t.Enabled,
				orDash(string(t.LastStatus)), strings.Join(t.Argv, " "))
		}
		return tw.Flush()
	})
}

func runAppTaskRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app task remove", "TASK [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	appName := fs.String("app", "", "the application's id or name; required")
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app task remove takes exactly one task id or name")
	}
	if *appName == "" || *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--app, --project and --env are required")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, *projectName, *envName, *appName)
		if err != nil {
			return err
		}
		task, err := w.task(ctx, app, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteApplicationTask(ctx, task.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "task %s removed from %s\n", task.Name, app.Name)
		return nil
	})
}

// task resolves one of an application's tasks by id or by name, the way every
// other path in machinator accepts either.
func (w *orgWork) task(ctx context.Context, app model.Application, idOrName string) (model.ApplicationTask, error) {
	task, err := w.org.ApplicationTaskByID(ctx, idOrName)
	if err == nil && task.ApplicationID == app.ID {
		return task, nil
	}
	tasks, err := w.org.ListApplicationTasks(ctx, app.ID)
	if err != nil {
		return model.ApplicationTask{}, err
	}
	for _, candidate := range tasks {
		if candidate.Name == idOrName {
			return candidate, nil
		}
	}
	return model.ApplicationTask{}, fmt.Errorf("no task %q on %s", idOrName, app.Name)
}

// runAppTaskRun asks a running hub to run one task now. It is the one
// command in this file that does not open the database: the command channel
// belongs to the hub, and a task that runs is a command on that channel.
func runAppTaskRun(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app task run", "TASK [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	appName := fs.String("app", "", "the application's id or name; required")
	projectName := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app task run takes exactly one task id or name")
	}
	if *appName == "" || *projectName == "" || *envName == "" {
		return usagef(fs.Usage, "--app, --project and --env are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	base := applicationPath(*projectName, *envName, *appName)
	var tasks []model.ApplicationTask
	if err := client.call(ctx, http.MethodGet, base+"/tasks", nil, &tasks); err != nil {
		return err
	}
	var task model.ApplicationTask
	for _, candidate := range tasks {
		if candidate.ID == rest[0] || candidate.Name == rest[0] {
			task = candidate
			break
		}
	}
	if task.ID == "" {
		return fmt.Errorf("no task %q on %s", rest[0], *appName)
	}
	var res model.CommandResult
	if err := client.call(ctx, http.MethodPost, base+"/tasks/"+url.PathEscape(task.ID)+"/run", nil, &res); err != nil {
		return err
	}
	if res.Output != "" {
		fmt.Fprintln(e.stdout, strings.TrimRight(res.Output, "\n"))
	}
	if !res.OK {
		return fmt.Errorf("task %s failed: %s", task.Name, res.Error)
	}
	return nil
}
