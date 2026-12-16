package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// runCleanup routes `machinator cleanup`. Unlike host, token, org and user,
// which open the database directly, a cleanup schedule is reached the way
// the API and MCP reach it: over HTTP, with an API token, against a hub
// that is actually running. Running one now needs a live agent on the other
// end of the broker, so there is no direct-to-database shortcut for it the
// way there is for adding a host, and add, list and remove go through the
// same door for the same reason a check has no CLI of its own at all: this
// is tenant data, not the operator's bootstrapping.
func runCleanup(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printCleanupUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printCleanupUsage(e.stdout)
		return nil
	case "add":
		return runCleanupAdd(ctx, e, args[1:])
	case "list":
		return runCleanupList(ctx, e, args[1:])
	case "remove":
		return runCleanupRemove(ctx, e, args[1:])
	case "run":
		return runCleanupRun(ctx, e, args[1:])
	}
	return usagef(func() { printCleanupUsage(e.stderr) }, "%q is not a cleanup subcommand", args[0])
}

// printCleanupUsage writes cleanup's own usage: the subcommand summary and
// one line each for add, list, remove and run.
func printCleanupUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s cleanup <add|list|remove|run> ...\n", Program)
	fmt.Fprintf(w, "  %s cleanup add --host H --kinds images,volumes --every 24h [--when-disk-over 85]\n", Program)
	fmt.Fprintf(w, "  %s cleanup list [--host H]\n", Program)
	fmt.Fprintf(w, "  %s cleanup remove ID [--host H]\n", Program)
	fmt.Fprintf(w, "  %s cleanup run --host H --kinds images,volumes\n", Program)
}

func runCleanupAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cleanup add", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	host := fs.String("host", "", "the host to schedule cleanup on, by id or name")
	kinds := fs.String("kinds", "", "comma-separated: images, containers, volumes, build-cache, or all")
	every := fs.Duration("every", 0, "how often to run, e.g. 24h -- a whole number of hours, at least 1h")
	whenDiskOver := fs.Int("when-disk-over", 0, "run as soon as the root filesystem crosses this percent; 0 disables it")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *host == "" {
		return usagef(fs.Usage, "--host is required")
	}
	if *kinds == "" {
		return usagef(fs.Usage, "--kinds is required")
	}
	if *every <= 0 || *every%time.Hour != 0 {
		return usagef(fs.Usage, "--every must be a whole number of hours, at least 1h (e.g. 24h)")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	body := map[string]any{"kinds": splitKinds(*kinds), "every_hours": int(*every / time.Hour)}
	if *whenDiskOver > 0 {
		body["when_disk_over"] = *whenDiskOver
	}
	var created model.CleanupSchedule
	path := "/api/hosts/" + url.PathEscape(*host) + "/cleanup"
	if err := client.call(ctx, http.MethodPost, path, body, &created); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "cleanup schedule %d added for %s: %s every %dh", created.ID, *host, joinKinds(created.Kinds), created.EveryHours)
	if created.WhenDiskOver > 0 {
		fmt.Fprintf(e.stdout, ", or as soon as disk is over %d%%", created.WhenDiskOver)
	}
	fmt.Fprintln(e.stdout)
	return nil
}

func runCleanupList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cleanup list", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	host := fs.String("host", "", "limit to this host; omit to list every host's schedules")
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

	hosts, err := cleanupHosts(ctx, client, *host)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tHOST\tKINDS\tEVERY\tWHEN DISK OVER\tENABLED\tLAST RUN")
	now := time.Now()
	for _, h := range hosts {
		var schedules []model.CleanupSchedule
		path := "/api/hosts/" + url.PathEscape(h) + "/cleanup"
		if err := client.call(ctx, http.MethodGet, path, nil, &schedules); err != nil {
			return err
		}
		for _, s := range schedules {
			fmt.Fprintf(w, "%d\t%s\t%s\t%dh\t%s\t%s\t%s\n",
				s.ID, h, joinKinds(s.Kinds), s.EveryHours, diskOverText(s.WhenDiskOver), yesNo(s.Enabled), ago(now, s.LastRun))
		}
	}
	return w.Flush()
}

func runCleanupRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cleanup remove", "ID [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	host := fs.String("host", "", "the schedule's host, by id or name; omit to search every host for it")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "cleanup remove takes exactly one schedule id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a schedule id", rest[0])
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	hostName := *host
	if hostName == "" {
		hostName, err = findCleanupScheduleHost(ctx, client, id)
		if err != nil {
			return err
		}
	}
	path := "/api/hosts/" + url.PathEscape(hostName) + "/cleanup/" + strconv.FormatInt(id, 10)
	if err := client.call(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed %d\n", id)
	return nil
}

func runCleanupRun(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cleanup run", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	host := fs.String("host", "", "the host to run cleanup on, by id or name")
	kinds := fs.String("kinds", "", "comma-separated: images, containers, volumes, build-cache, or all")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *host == "" {
		return usagef(fs.Usage, "--host is required")
	}
	if *kinds == "" {
		return usagef(fs.Usage, "--kinds is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var result model.CommandResult
	path := "/api/hosts/" + url.PathEscape(*host) + "/cleanup/run"
	if err := client.call(ctx, http.MethodPost, path, map[string]any{"kinds": splitKinds(*kinds)}, &result); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, result.Output)
	if !result.OK {
		return fmt.Errorf("cleanup failed: %s", result.Error)
	}
	return nil
}

// cleanupHosts is the hosts a list or a remove without --host searches: the
// one host named, or every host the token can see.
func cleanupHosts(ctx context.Context, client *remoteClient, host string) ([]string, error) {
	if host != "" {
		return []string{host}, nil
	}
	var hosts []model.Host
	if err := client.call(ctx, http.MethodGet, "/api/hosts", nil, &hosts); err != nil {
		return nil, err
	}
	names := make([]string, len(hosts))
	for i, h := range hosts {
		names[i] = h.Name
	}
	return names, nil
}

// findCleanupScheduleHost fans out over every host's own schedules to find
// which one holds id: DELETE is scoped by host, the way the API is, and a
// bare schedule id does not say which one on its own.
func findCleanupScheduleHost(ctx context.Context, client *remoteClient, id int64) (string, error) {
	hosts, err := cleanupHosts(ctx, client, "")
	if err != nil {
		return "", err
	}
	for _, h := range hosts {
		var schedules []model.CleanupSchedule
		path := "/api/hosts/" + url.PathEscape(h) + "/cleanup"
		if err := client.call(ctx, http.MethodGet, path, nil, &schedules); err != nil {
			return "", err
		}
		for _, s := range schedules {
			if s.ID == id {
				return h, nil
			}
		}
	}
	return "", fmt.Errorf("no cleanup schedule %d", id)
}

// splitKinds turns "images,volumes" into ["images", "volumes"], trimming
// space around each: a flag typed by hand tolerates "images, volumes" the
// same as the tight form.
func splitKinds(s string) []string {
	fields := strings.Split(s, ",")
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = strings.TrimSpace(f)
	}
	return out
}

// joinKinds renders a schedule's kinds for a table cell, e.g. "images,volumes".
func joinKinds(kinds []model.PruneKind) string {
	words := make([]string, len(kinds))
	for i, k := range kinds {
		words[i] = string(k)
	}
	return strings.Join(words, ",")
}

// diskOverText is a schedule's when_disk_over for a table cell: "-" for 0,
// the disabled sentinel, or the percent otherwise.
func diskOverText(percent int) string {
	if percent == 0 {
		return "-"
	}
	return strconv.Itoa(percent) + "%"
}
