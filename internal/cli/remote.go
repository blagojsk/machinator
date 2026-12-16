package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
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

// runRemote routes `machinator remote`: every subcommand that drives a
// running hub over HTTP with an API token, generalising the client `cleanup`
// has always used -- --hub/MACHINATOR_HUB_URL and
// --token/MACHINATOR_API_TOKEN -- to the rest of the API's read side and the
// three actions that change a host. See runHost for how -h, --help, help and
// a bare `remote` are answered.
func runRemote(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printRemoteUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRemoteUsage(e.stdout)
		return nil
	case "hosts":
		return runRemoteHosts(ctx, e, args[1:])
	case "host":
		return runRemoteHost(ctx, e, args[1:])
	case "stacks":
		return runRemoteStacks(ctx, e, args[1:])
	case "events":
		return runRemoteEvents(ctx, e, args[1:])
	case "overview":
		return runRemoteOverview(ctx, e, args[1:])
	case "restart":
		return runRemoteRestart(ctx, e, args[1:])
	case "logs":
		return runRemoteLogs(ctx, e, args[1:])
	case "deploy":
		return runRemoteDeploy(ctx, e, args[1:])
	case "deployments":
		return runRemoteDeployments(ctx, e, args[1:])
	case "snooze":
		return runRemoteSnooze(ctx, e, args[1:])
	case "openapi":
		return runRemoteOpenAPI(ctx, e, args[1:])
	}
	return usagef(func() { printRemoteUsage(e.stderr) }, "%q is not a remote command", args[0])
}

// printRemoteUsage writes remote's own usage: the subcommand summary and one
// line each for every subcommand.
func printRemoteUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s remote <command> ... --hub URL --token TOKEN\n", Program)
	fmt.Fprintf(w, "  %s remote hosts\n", Program)
	fmt.Fprintf(w, "  %s remote host NAME\n", Program)
	fmt.Fprintf(w, "  %s remote stacks HOST                       the host's compose stacks and cleanup schedules\n", Program)
	fmt.Fprintf(w, "  %s remote events [--since 24h]\n", Program)
	fmt.Fprintf(w, "  %s remote overview                          the fleet summary\n", Program)
	fmt.Fprintf(w, "  %s remote restart HOST UNIT|CONTAINER [--unit]\n", Program)
	fmt.Fprintf(w, "  %s remote logs HOST UNIT|CONTAINER [--since] [--lines 100] [--match] [--unit]\n", Program)
	fmt.Fprintf(w, "  %s remote deploy APP --project P --env E\n", Program)
	fmt.Fprintf(w, "  %s remote deployments APP --project P --env E [--limit 100]\n", Program)
	fmt.Fprintf(w, "  %s remote snooze list|add|remove ...        hold notifications; see remote snooze -h\n", Program)
	fmt.Fprintf(w, "  %s remote openapi                            print the OpenAPI document\n", Program)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "--hub/MACHINATOR_HUB_URL and --token/MACHINATOR_API_TOKEN name the hub and the API")
	fmt.Fprintln(w, "token every subcommand, openapi included, authenticates with. --json prints the raw")
	fmt.Fprintln(w, "response instead of a table, still failing when the hub reports a failed command.")
	fmt.Fprintln(w, "--timeout overrides how long a subcommand waits for the hub, in seconds, past its")
	fmt.Fprintln(w, "own default of the hub's 30-second command timeout plus a margin.")
	fmt.Fprintln(w, "restart and logs read TARGET as a systemd unit when it ends in a systemd suffix")
	fmt.Fprintln(w, "such as .service, or when --unit is given; otherwise it is a container name or id.")
}

// hubURLFlag registers the flag every remote subcommand shares with the
// agent: which hub to talk to.
func hubURLFlag(fs *flag.FlagSet) *string {
	return fs.String("hub", envOr("MACHINATOR_HUB_URL", ""), "hub base URL, e.g. https://hub.example.com (MACHINATOR_HUB_URL)")
}

// apiTokenFlag registers the bearer token a remote subcommand authenticates
// with -- an API token with the act scope for restart, deploy and rollback;
// read is enough for everything else.
func apiTokenFlag(fs *flag.FlagSet) *string {
	return fs.String("token", envOr("MACHINATOR_API_TOKEN", ""), "API token (MACHINATOR_API_TOKEN)")
}

// jsonFlag registers --json, which every remote subcommand but openapi
// offers as an alternative to its own table: the server's response,
// unsummarized.
func jsonFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("json", false, "print the raw JSON response instead of a table")
}

// defaultRemoteTimeout is how long a remote subcommand's own HTTP client
// waits for the hub by default: the hub's own 30-second command timeout
// (restart, logs, deploy and the rest all bound a command to it) plus a
// margin, so a command that runs right up against that timeout still
// answers with the hub's own structured {"error": "..."} 504 rather than
// racing it -- the client's clock starts the moment the request is sent,
// before the hub's has even begun waiting on the agent, so equalling the two
// would leave the client giving up first.
const defaultRemoteTimeout = 30*time.Second + 15*time.Second

// timeoutFlag registers --timeout, in seconds: how long a remote
// subcommand's own HTTP client waits for the hub before giving up, for a
// hub whose own command timeout is not the 30-second default.
func timeoutFlag(fs *flag.FlagSet) *int {
	return fs.Int("timeout", int(defaultRemoteTimeout.Seconds()),
		"how long to wait for the hub to answer, in seconds")
}

// remoteClient is the thin HTTP client every remote subcommand shares --
// cleanup's own client, generalised -- one base URL, one bearer token, and
// the one place a non-2xx response becomes the {"error": "..."} message the
// API sends.
type remoteClient struct {
	http  *http.Client
	base  string
	token string
}

// withRemoteClient validates --hub and --token are both set and returns the
// client to talk to that hub with, or the usage error naming whichever one
// was left out. timeout is the caller's --timeout, in seconds; 0 or less
// falls back to defaultRemoteTimeout.
func withRemoteClient(hubURL, token string, timeout int, usage func()) (*remoteClient, error) {
	if hubURL == "" {
		return nil, usagef(usage, "--hub is required (or MACHINATOR_HUB_URL)")
	}
	if token == "" {
		return nil, usagef(usage, "--token is required (or MACHINATOR_API_TOKEN)")
	}
	d := defaultRemoteTimeout
	if timeout > 0 {
		d = time.Duration(timeout) * time.Second
	}
	return &remoteClient{
		http:  &http.Client{Timeout: d},
		base:  strings.TrimRight(hubURL, "/"),
		token: token,
	}, nil
}

// call sends one request and decodes a 2xx JSON body into out, which may be
// nil for a response with none, or a *json.RawMessage to keep the exact
// bytes -- what --json prints. A non-2xx status becomes a plain error
// carrying the body's own {"error": "..."} message when it has one.
func (c *remoteClient) call(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var decoded struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(respBody, &decoded); err == nil && decoded.Error != "" {
			return fmt.Errorf("%s", decoded.Error)
		}
		return fmt.Errorf("%s %s: status %d", method, path, resp.StatusCode)
	}
	if out == nil || len(respBody) == 0 {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

// fetchAndPrintJSON fetches path, writes its body to stdout indented --
// --json's own output, the server's bytes with nothing summarized out of
// them -- and returns those same raw bytes so a caller that also has to
// inspect the response, restart and logs chief among them, does not fetch
// it twice.
func fetchAndPrintJSON(ctx context.Context, e env, client *remoteClient, method, path string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := client.call(ctx, method, path, nil, &raw); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	if _, err := e.stdout.Write(buf.Bytes()); err != nil {
		return nil, err
	}
	return raw, nil
}

// printRawJSON is fetchAndPrintJSON for a caller with nothing further to do
// with the response.
func printRawJSON(ctx context.Context, e env, client *remoteClient, method, path string) error {
	_, err := fetchAndPrintJSON(ctx, e, client, method, path)
	return err
}

func runRemoteHosts(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote hosts", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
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
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, "/api/hosts")
	}
	var hosts []model.Host
	if err := client.call(ctx, http.MethodGet, "/api/hosts", nil, &hosts); err != nil {
		return err
	}
	return printRemoteHostsTable(e, hosts)
}

func printRemoteHostsTable(e env, hosts []model.Host) error {
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tOS\tONLINE\tLAST SEEN")
	now := time.Now()
	for _, h := range hosts {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", h.ID, h.Name, orDash(h.Info.OS), yesNo(h.Online), ago(now, h.LastSeen))
	}
	return w.Flush()
}

func runRemoteHost(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote host", "NAME [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "remote host takes exactly one host id or name")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	path := "/api/hosts/" + url.PathEscape(rest[0])
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, path)
	}
	var host model.Host
	if err := client.call(ctx, http.MethodGet, path, nil, &host); err != nil {
		return err
	}
	return printRemoteHostsTable(e, []model.Host{host})
}

// runRemoteStacks prints a host's compose stacks and then its cleanup schedules, since a prune of a stopped stack's
// containers is what the schedules are read beside the stacks for. --json prints the stacks response alone.
func runRemoteStacks(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote stacks", "HOST [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "remote stacks takes exactly one host id or name")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	base := "/api/hosts/" + url.PathEscape(rest[0])
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, base+"/stacks")
	}
	var stacks []model.Stack
	if err := client.call(ctx, http.MethodGet, base+"/stacks", nil, &stacks); err != nil {
		return err
	}
	var schedules []model.CleanupSchedule
	if err := client.call(ctx, http.MethodGet, base+"/cleanup", nil, &schedules); err != nil {
		return err
	}
	return printRemoteStacks(e, stacks, schedules)
}

func printRemoteStacks(e env, stacks []model.Stack, schedules []model.CleanupSchedule) error {
	if len(stacks) == 0 {
		fmt.Fprintln(e.stdout, "no stacks")
	} else {
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "PROJECT\tOWNER\tSTATE\tSERVICES")
		for _, s := range stacks {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Project, s.Owner, s.State, orDash(strings.Join(s.Services, ",")))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(e.stdout)
	if len(schedules) == 0 {
		fmt.Fprintln(e.stdout, "no cleanup schedules")
		return nil
	}
	fmt.Fprintln(e.stdout, "cleanup schedules (a prune removes a stopped stack's containers):")
	for _, c := range schedules {
		kinds := make([]string, len(c.Kinds))
		for i, k := range c.Kinds {
			kinds[i] = string(k)
		}
		line := fmt.Sprintf("  %s every %dh", strings.Join(kinds, ","), c.EveryHours)
		if c.WhenDiskOver > 0 {
			line += fmt.Sprintf(" or when the disk is over %d%%", c.WhenDiskOver)
		}
		if !c.Enabled {
			line += " (disabled)"
		}
		fmt.Fprintln(e.stdout, line)
	}
	return nil
}

func runRemoteEvents(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote events", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	since := fs.String("since", "", "a duration (30m), a day count (7d) or an RFC 3339 time; default 24h")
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
	path := "/api/events"
	if *since != "" {
		path += "?since=" + url.QueryEscape(*since)
	}
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, path)
	}
	var events []model.Event
	if err := client.call(ctx, http.MethodGet, path, nil, &events); err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "AT\tHOST\tKIND\tSUBJECT\tSEVERITY\tACTOR\tMESSAGE")
	for _, ev := range events {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			ev.At.Format(time.RFC3339), orDash(ev.HostID), ev.Kind, orDash(ev.Subject),
			ev.Severity, orDash(ev.Actor), ev.Message)
	}
	return w.Flush()
}

func runRemoteOverview(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote overview", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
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
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, "/api/status")
	}
	var st model.Status
	if err := client.call(ctx, http.MethodGet, "/api/status", nil, &st); err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "hosts\t%d\n", st.Hosts)
	fmt.Fprintf(w, "hosts online\t%d\n", st.HostsOnline)
	fmt.Fprintf(w, "units failed\t%d\n", st.UnitsFailed)
	fmt.Fprintf(w, "containers exited\t%d\n", st.ContainersExited)
	fmt.Fprintf(w, "checks down\t%d\n", st.ChecksDown)
	fmt.Fprintf(w, "open alerts\t%d\n", st.OpenAlerts)
	return w.Flush()
}

// systemdSuffixes are the unit-type suffixes systemd itself recognises. A
// target ending in one of these, or given with --unit, is read as a unit;
// anything else is a container name or id.
var systemdSuffixes = []string{
	".service", ".socket", ".timer", ".mount", ".path",
	".device", ".swap", ".target", ".slice", ".scope",
}

// looksLikeUnit reports whether target should be reached through the units
// endpoints rather than the containers ones.
func looksLikeUnit(target string, forceUnit bool) bool {
	if forceUnit {
		return true
	}
	for _, suf := range systemdSuffixes {
		if strings.HasSuffix(target, suf) {
			return true
		}
	}
	return false
}

// unitFlag registers --unit, restart and logs' own override for a target
// with no systemd-style suffix that is still a unit and not a container.
func unitFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("unit", false, "treat TARGET as a systemd unit even without a suffix such as .service")
}

// targetPath builds the {host}/{units|containers}/{target} segment restart
// and logs both address, host and target already escaped for a URL.
func targetPath(host, target string, forceUnit bool) string {
	kind := "containers"
	if looksLikeUnit(target, forceUnit) {
		kind = "units"
	}
	return "/api/hosts/" + url.PathEscape(host) + "/" + kind + "/" + url.PathEscape(target)
}

func runRemoteRestart(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote restart", "HOST TARGET [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	forceUnit := unitFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usagef(fs.Usage, "remote restart takes exactly a host and a unit or container")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	path := targetPath(rest[0], rest[1], *forceUnit) + "/restart"
	if *asJSON {
		raw, err := fetchAndPrintJSON(ctx, e, client, http.MethodPost, path)
		if err != nil {
			return err
		}
		return commandResultError("restart", raw)
	}
	var result model.CommandResult
	if err := client.call(ctx, http.MethodPost, path, nil, &result); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, result.Output)
	if !result.OK {
		return fmt.Errorf("restart failed: %s", result.Error)
	}
	return nil
}

// commandResultError decodes raw as a model.CommandResult and, when it
// answered ok: false, returns the same "<verb> failed: ..." error the table
// path already does -- --json must fail the process the hub told it to fail
// for, not merely print the JSON that says so and exit 0.
func commandResultError(verb string, raw json.RawMessage) error {
	var result model.CommandResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("decode result: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("%s failed: %s", verb, result.Error)
	}
	return nil
}

func runRemoteLogs(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote logs", "HOST TARGET [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	forceUnit := unitFlag(fs)
	lines := fs.Int("lines", 100, "how many lines to keep, newest first")
	since := fs.String("since", "", "a duration, a day count or an RFC 3339 time; default no lower bound")
	match := fs.String("match", "", "a case-insensitive substring every returned line must contain")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usagef(fs.Usage, "remote logs takes exactly a host and a unit or container")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	q := url.Values{"lines": {strconv.Itoa(*lines)}}
	if *since != "" {
		q.Set("since", *since)
	}
	if *match != "" {
		q.Set("match", *match)
	}
	path := targetPath(rest[0], rest[1], *forceUnit) + "/logs?" + q.Encode()
	if *asJSON {
		raw, err := fetchAndPrintJSON(ctx, e, client, http.MethodGet, path)
		if err != nil {
			return err
		}
		return commandResultError("logs", raw)
	}
	var result model.CommandResult
	if err := client.call(ctx, http.MethodGet, path, nil, &result); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, result.Output)
	if !result.OK {
		return fmt.Errorf("logs failed: %s", result.Error)
	}
	return nil
}

// applicationPath builds the .../applications/{app} segment every deploy
// endpoint hangs a further path off, host, project and environment names
// each escaped for a URL.
func applicationPath(project, env, app string) string {
	return "/api/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(env) +
		"/applications/" + url.PathEscape(app)
}

// remoteHostNames maps every host id the token can see to its name -- the
// remote side of what app deploy's own w.hostNames reads from the database
// directly, since a deployment row carries a host id and a table is read by
// name.
func remoteHostNames(ctx context.Context, client *remoteClient) (map[string]string, error) {
	var hosts []model.Host
	if err := client.call(ctx, http.MethodGet, "/api/hosts", nil, &hosts); err != nil {
		return nil, err
	}
	names := make(map[string]string, len(hosts))
	for _, h := range hosts {
		names[h.ID] = h.Name
	}
	return names, nil
}

// printRemoteDeployments is printDeployments for a deployment fetched over
// the wire rather than read from the database: the same columns, host names
// resolved with one extra request instead of the CLI's own store handle.
func printRemoteDeployments(ctx context.Context, e env, client *remoteClient, rows []model.Deployment) error {
	names, err := remoteHostNames(ctx, client)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NUMBER\tHOST\tKIND\tSTATUS\tCOMMIT\tWHEN\tID")
	for _, d := range rows {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", d.Number, orDash(names[d.HostID]), d.Kind, d.Status,
			shortCommit(d.Commit), deployWhen(d), d.ID)
	}
	return w.Flush()
}

func runRemoteDeploy(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote deploy", "APP --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "remote deploy takes exactly one application id or name")
	}
	if *project == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	path := applicationPath(*project, *envName, rest[0]) + "/deploy"
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodPost, path)
	}
	var rows []model.Deployment
	if err := client.call(ctx, http.MethodPost, path, nil, &rows); err != nil {
		return err
	}
	return printRemoteDeployments(ctx, e, client, rows)
}

func runRemoteDeployments(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote deployments", "APP --project P --env E [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	asJSON := jsonFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name; required")
	limit := fs.Int("limit", 100, "how many to show, newest first")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "remote deployments takes exactly one application id or name")
	}
	if *project == "" || *envName == "" {
		return usagef(fs.Usage, "--project and --env are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	path := applicationPath(*project, *envName, rest[0]) + "/deployments?limit=" + strconv.Itoa(*limit)
	if *asJSON {
		return printRawJSON(ctx, e, client, http.MethodGet, path)
	}
	var rows []model.Deployment
	if err := client.call(ctx, http.MethodGet, path, nil, &rows); err != nil {
		return err
	}
	return printRemoteDeployments(ctx, e, client, rows)
}

// runRemoteOpenAPI prints the OpenAPI document. It takes --hub and --token
// like every other subcommand: the document is mounted behind the read
// door, the same as any other non-agent /api/* route, so a generated client
// needs a token to fetch it just as it would to reach anything the document
// itself describes.
func runRemoteOpenAPI(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote openapi", "[flags]")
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
	return printRawJSON(ctx, e, client, http.MethodGet, "/api/openapi.json")
}
