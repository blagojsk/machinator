package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// The db and storage commands. Like cleanup, a managed database is reached
// over a running hub with --hub and --token rather than the database
// directly: a backup needs a live agent on the other end of the broker, so
// there is no direct-to-database shortcut for it either.

// runDB routes `machinator db`.
func runDB(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printDBUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printDBUsage(e.stdout)
		return nil
	case "add":
		return runDBAdd(ctx, e, args[1:])
	case "list":
		return runDBList(ctx, e, args[1:])
	case "show":
		return runDBShow(ctx, e, args[1:])
	case "remove":
		return runDBRemove(ctx, e, args[1:])
	case "destroy":
		return runDBDestroy(ctx, e, args[1:])
	case "backup":
		return runDBBackup(ctx, e, args[1:])
	case "backups":
		return runDBBackups(ctx, e, args[1:])
	case "verify":
		return runDBVerify(ctx, e, args[1:])
	case "restore":
		return runDBRestore(ctx, e, args[1:])
	case "schedule":
		return runDBSchedule(ctx, e, args[1:])
	}
	return usagef(func() { printDBUsage(e.stderr) }, "%q is not a db subcommand", args[0])
}

// printDBUsage writes db's own usage: the subcommand summary and one line
// each for add, list, show, remove, backup, backups, verify, restore and
// schedule.
func printDBUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s db <add|list|show|remove|destroy|backup|backups|verify|restore|schedule> ...\n", Program)
	fmt.Fprintf(w, "  %s db add NAME --project P --env E --host H --engine postgresql|mysql|mariadb|redis\n", Program)
	fmt.Fprintf(w, "      [--version V] [--public-port N]\n")
	fmt.Fprintf(w, "  %s db list --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s db show NAME --project P --env E [--reveal]\n", Program)
	fmt.Fprintf(w, "  %s db remove NAME --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s db destroy NAME --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s db backup NAME --project P --env E [--target T]\n", Program)
	fmt.Fprintf(w, "  %s db backups NAME --project P --env E [--limit N]\n", Program)
	fmt.Fprintf(w, "  %s db verify BACKUP_ID\n", Program)
	fmt.Fprintf(w, "  %s db restore BACKUP_ID\n", Program)
	fmt.Fprintf(w, "  %s db schedule NAME --project P --env E [--every 24h --keep N --target T | --remove]\n", Program)
}

// runStorage routes `machinator storage`.
func runStorage(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printStorageUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printStorageUsage(e.stdout)
		return nil
	case "add":
		return runStorageAdd(ctx, e, args[1:])
	case "list":
		return runStorageList(ctx, e, args[1:])
	case "remove":
		return runStorageRemove(ctx, e, args[1:])
	}
	return usagef(func() { printStorageUsage(e.stderr) }, "%q is not a storage subcommand", args[0])
}

// printStorageUsage writes storage's own usage: the subcommand summary and
// one line each for add, list and remove.
func printStorageUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s storage <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s storage add NAME --endpoint URL --bucket B --access-key-id K\n", Program)
	fmt.Fprintf(w, "      [--secret-access-key S] [--region R] [--path-style]\n")
	fmt.Fprintf(w, "  %s storage list\n", Program)
	fmt.Fprintf(w, "  %s storage remove ID\n", Program)
}

// dbResponse is a single database the way db add and db show decode it: the
// record, and the connection url when the hub included one.
type dbResponse struct {
	model.Database
	ConnectionURL string `json:"connection_url"`
}

// databasesPath is a project and environment's own database collection.
func databasesPath(project, env string) string {
	return "/api/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(env) + "/databases"
}

// databasePath is one database inside a project and environment.
func databasePath(project, env, name string) string {
	return databasesPath(project, env) + "/" + url.PathEscape(name)
}

func runDBAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db add", "NAME --project P --env E --host H --engine E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	host := fs.String("host", "", "the host to run it on, by id or name; required")
	engine := fs.String("engine", "", "postgresql, mysql, mariadb or redis; required")
	version := fs.String("version", "", "the image tag to run; omit for the engine's own default")
	publicPort := fs.Int("public-port", 0, "the port to publish on the host; omit to leave it unpublished")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db add takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	if *host == "" {
		return usagef(fs.Usage, "--host is required")
	}
	if *engine == "" {
		return usagef(fs.Usage, "--engine is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	body := map[string]any{
		"name": rest[0], "engine": *engine, "version": *version, "host": *host, "public_port": *publicPort,
	}
	var created dbResponse
	if err := client.call(ctx, http.MethodPost, databasesPath(*project, *envName), body, &created); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "database %s added\n", created.ID)
	fmt.Fprintf(e.stdout, "connection url: %s\n", created.ConnectionURL)
	fmt.Fprintln(e.stdout, "this is the only time it is shown")
	return nil
}

func runDBList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db list", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var databases []model.Database
	if err := client.call(ctx, http.MethodGet, databasesPath(*project, *envName), nil, &databases); err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tENGINE\tVERSION\tSTATUS\tHOST\tPORT\tID")
	for _, d := range databases {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			d.Name, d.Engine, d.Version, d.Status, d.HostID, portText(d.PublicPort), d.ID)
	}
	return w.Flush()
}

func runDBShow(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db show", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	reveal := fs.Bool("reveal", false, "also fetch the connection url; requires the act scope")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db show takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	path := databasePath(*project, *envName, rest[0])
	if *reveal {
		path += "?reveal=true"
	}
	var out dbResponse
	if err := client.call(ctx, http.MethodGet, path, nil, &out); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "id: %s\n", out.ID)
	fmt.Fprintf(e.stdout, "name: %s\n", out.Name)
	fmt.Fprintf(e.stdout, "engine: %s\n", out.Engine)
	fmt.Fprintf(e.stdout, "version: %s\n", out.Version)
	fmt.Fprintf(e.stdout, "host: %s\n", out.HostID)
	fmt.Fprintf(e.stdout, "public_port: %s\n", portText(out.PublicPort))
	fmt.Fprintf(e.stdout, "status: %s\n", out.Status)
	fmt.Fprintf(e.stdout, "created_at: %s\n", out.CreatedAt.Format(time.RFC3339))
	if out.ConnectionURL != "" {
		fmt.Fprintf(e.stdout, "connection_url: %s\n", out.ConnectionURL)
		fmt.Fprintln(e.stdout, "this is the only time it is shown")
	}
	return nil
}

func runDBRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db remove", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db remove takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	// Read it first, for the id the container and the volume are named
	// after: after the delete there is nothing left to ask, and what is
	// still running on the host is exactly what an operator needs told.
	var db dbResponse
	if err := client.call(ctx, http.MethodGet, databasePath(*project, *envName, rest[0]), nil, &db); err != nil {
		return err
	}
	if err := client.call(ctx, http.MethodDelete, databasePath(*project, *envName, rest[0]), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed %s: the hub's record, its schedule and its backup history\n", rest[0])
	fmt.Fprintf(e.stdout, "to remove the container and its volume as well, use `%s db destroy` before removing the record\n",
		Program)
	fmt.Fprintln(e.stdout, "the container, its volume and the objects in the bucket are untouched. On the host:")
	fmt.Fprintf(e.stdout, "  docker rm -f %s && docker volume rm %s\n",
		model.DatabaseContainer(db.ID), model.DatabaseVolume(db.ID))
	if composeProject := dbComposeProject(ctx, client, *project, *envName, db.ID); composeProject != "" {
		fmt.Fprintf(e.stdout, "its compose project is %s; stop_stack stops it without removing anything\n", composeProject)
	}
	return nil
}

// runDBDestroy asks the hub to remove a database's container and volume from its host and then its record.
func runDBDestroy(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db destroy", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db destroy takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	var db dbResponse
	if err := client.call(ctx, http.MethodPost, databasePath(*project, *envName, rest[0])+"/destroy", nil, &db); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removal of %s queued: the host is asked to remove its container and its volume, and the\n", rest[0])
	fmt.Fprintf(e.stdout, "record goes when it has; `%s db list` and the event log say how it went\n", Program)
	fmt.Fprintf(e.stdout, "its backups stay in the bucket under machinator/<organization>/%s/\n", db.ID)
	return nil
}

// dbComposeProject is the compose project a managed database runs under, built from the project's and the
// environment's names as the hub holds them, whichever of id or name the flags gave. It is empty when either read
// fails or nothing matches: a wrong name would be worse than none.
func dbComposeProject(ctx context.Context, client *remoteClient, project, envName, databaseID string) string {
	var p model.Project
	if err := client.call(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(project), nil, &p); err != nil {
		return ""
	}
	var envs []model.Environment
	if err := client.call(ctx, http.MethodGet, "/api/projects/"+url.PathEscape(project)+"/environments", nil,
		&envs); err != nil {
		return ""
	}
	for _, env := range envs {
		if env.ID == envName || env.Name == envName {
			name, err := model.ComposeProject(p.Name, env.Name, "db", databaseID)
			if err != nil {
				return ""
			}
			return name
		}
	}
	return ""
}

func runDBBackup(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db backup", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	target := fs.String("target", "", "the storage target to write to, by id or name; omit to use the schedule's own")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db backup takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var body any
	if *target != "" {
		body = map[string]any{"target": *target}
	}
	var created model.Backup
	path := databasePath(*project, *envName, rest[0]) + "/backup"
	if err := client.call(ctx, http.MethodPost, path, body, &created); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "backup %s started for %s\n", created.ID, rest[0])
	fmt.Fprintf(e.stdout, "the hub is taking it now; `%s db backups` shows how it went\n", Program)
	return nil
}

func runDBBackups(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db backups", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	limit := fs.Int("limit", 20, "how many to show, newest first")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db backups takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var backups []model.Backup
	path := databasePath(*project, *envName, rest[0]) + "/backups?limit=" + strconv.Itoa(*limit)
	if err := client.call(ctx, http.MethodGet, path, nil, &backups); err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATUS\tSIZE\tKEY\tSTARTED\tFINISHED")
	for _, b := range backups {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n",
			b.ID, b.Status, b.SizeBytes, b.Key, formatTime(b.StartedAt), formatTime(b.FinishedAt))
	}
	return w.Flush()
}

func runDBVerify(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db verify", "BACKUP_ID [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db verify takes exactly one backup id")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var row model.Backup
	path := "/api/backups/" + url.PathEscape(rest[0]) + "/verify"
	if err := client.call(ctx, http.MethodPost, path, nil, &row); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "verifying backup %s: restoring it into a scratch container of its own engine and version\n",
		rest[0])
	fmt.Fprintf(e.stdout, "`%s db backups` shows `verified` when it answered\n", Program)
	return nil
}

func runDBRestore(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db restore", "BACKUP_ID [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db restore takes exactly one backup id")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var row model.Backup
	path := "/api/backups/" + url.PathEscape(rest[0]) + "/restore"
	if err := client.call(ctx, http.MethodPost, path, nil, &row); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "restoring backup %s: verified into a scratch container first, then restored\n", rest[0])
	fmt.Fprintf(e.stdout, "`%s events` shows the outcome\n", Program)
	return nil
}

func runDBSchedule(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "db schedule", "NAME --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	every := fs.Duration("every", 0, "how often to back up, e.g. 24h -- a whole number of hours, at least 1h")
	atMinute := fs.Int("at-minute", 0, "the minute of the hour a backup should land on")
	keep := fs.Int("keep", 0, "how many succeeded backups to keep")
	target := fs.String("target", "", "the storage target to write to, by id or name")
	remove := fs.Bool("remove", false, "remove the schedule")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "db schedule takes exactly one database name")
	}
	if *project == "" {
		return usagef(fs.Usage, "--project is required")
	}
	if *envName == "" {
		return usagef(fs.Usage, "--env is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	path := databasePath(*project, *envName, rest[0]) + "/schedule"
	switch {
	case *remove:
		if err := client.call(ctx, http.MethodDelete, path, nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "backup schedule for %s removed\n", rest[0])
		return nil
	case *every != 0 || *keep != 0 || *target != "":
		if *every <= 0 || *every%time.Hour != 0 {
			return usagef(fs.Usage, "--every must be a whole number of hours, at least 1h (e.g. 24h)")
		}
		if *keep <= 0 {
			return usagef(fs.Usage, "--keep is required")
		}
		if *target == "" {
			return usagef(fs.Usage, "--target is required")
		}
		body := map[string]any{
			"every_hours": int(*every / time.Hour), "at_minute": *atMinute, "keep": *keep, "target": *target,
		}
		var stored model.BackupSchedule
		if err := client.call(ctx, http.MethodPost, path, body, &stored); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "backup schedule for %s: every %dh, keep %d, target %s\n",
			rest[0], stored.EveryHours, stored.Keep, stored.TargetID)
		return nil
	}
	var sched model.BackupSchedule
	if err := client.call(ctx, http.MethodGet, path, nil, &sched); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "every: %dh\n", sched.EveryHours)
	fmt.Fprintf(e.stdout, "at_minute: %d\n", sched.AtMinute)
	fmt.Fprintf(e.stdout, "keep: %d\n", sched.Keep)
	fmt.Fprintf(e.stdout, "target: %s\n", sched.TargetID)
	fmt.Fprintf(e.stdout, "last_run: %s\n", formatTime(sched.LastRun))
	return nil
}

func runStorageAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "storage add", "NAME --endpoint URL --bucket B --access-key-id K [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	endpoint := fs.String("endpoint", "", "the S3-compatible endpoint, e.g. https://s3.eu-central-1.amazonaws.com; "+
		"required")
	bucket := fs.String("bucket", "", "the bucket backups are written to; required")
	accessKeyID := fs.String("access-key-id", "", "required")
	secretAccessKey := fs.String("secret-access-key", envOr("MACHINATOR_STORAGE_SECRET_KEY", ""),
		"the secret access key (MACHINATOR_STORAGE_SECRET_KEY)")
	region := fs.String("region", "", "the target's region, when the endpoint needs one")
	pathStyle := fs.Bool("path-style", false, "address the bucket as a path under the endpoint, not a subdomain of it")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "storage add takes exactly one target name")
	}
	if *endpoint == "" {
		return usagef(fs.Usage, "--endpoint is required")
	}
	if *bucket == "" {
		return usagef(fs.Usage, "--bucket is required")
	}
	if *accessKeyID == "" {
		return usagef(fs.Usage, "--access-key-id is required")
	}
	if *secretAccessKey == "" {
		return usagef(fs.Usage, "--secret-access-key is required (or MACHINATOR_STORAGE_SECRET_KEY)")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	body := map[string]any{
		"name": rest[0], "endpoint": *endpoint, "bucket": *bucket, "access_key_id": *accessKeyID,
		"secret_access_key": *secretAccessKey, "region": *region, "path_style": *pathStyle,
	}
	var created model.StorageTarget
	if err := client.call(ctx, http.MethodPost, "/api/storage-targets", body, &created); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "storage target %s added (id %s)\n", created.Name, created.ID)
	return nil
}

func runStorageList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "storage list", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var targets []model.StorageTarget
	if err := client.call(ctx, http.MethodGet, "/api/storage-targets", nil, &targets); err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tENDPOINT\tBUCKET\tREGION\tPATH-STYLE")
	for _, t := range targets {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, t.Endpoint, t.Bucket, orDash(t.Region), yesNo(t.PathStyle))
	}
	return w.Flush()
}

func runStorageRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "storage remove", "ID [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "storage remove takes exactly one target id")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	path := "/api/storage-targets/" + url.PathEscape(rest[0])
	if err := client.call(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed %s\n", rest[0])
	return nil
}

// portText is a database's public port for a table cell or a show field:
// "-" for 0, the unpublished sentinel, or the port otherwise.
func portText(port int) string {
	if port == 0 {
		return "-"
	}
	return strconv.Itoa(port)
}

// formatTime is a timestamp for a table cell or a show field: "-" for the
// zero time, which a backup still running carries as its FinishedAt.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format(time.RFC3339)
}
