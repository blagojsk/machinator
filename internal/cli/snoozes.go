package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The snooze commands. `snooze` writes straight to the database like channel
// and route do, and writes the action event a hub would; `remote snooze` goes
// through a running hub's API, which is the one that can also notify at once
// about an alert a change lets through. The database-only commands leave a
// held alert to the hub's own one-minute sweep, which decides every held alert
// again: it finds an alert whose snooze has ended or been removed, and one an
// `--unsnooze` added from here now lets through.

func printSnoozeUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s snooze <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s snooze add --level org|host|subject [--host H] [--subject S] [--unsnooze]\n", Program)
	fmt.Fprintf(w, "      (--for DURATION | --until TIME) [--reason TEXT] [--min-severity S] --org ORG\n")
	fmt.Fprintf(w, "  %s snooze list --org ORG      each snooze, with the alerts it holds\n", Program)
	fmt.Fprintf(w, "  %s snooze remove ID --org ORG\n", Program)
	fmt.Fprintln(w, "A snooze holds notifications, never events; --for and --until are at most 30 days ahead.")
}

// runSnooze routes `machinator snooze`.
func runSnooze(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printSnoozeUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printSnoozeUsage(e.stdout)
		return nil
	case "add":
		return runSnoozeAdd(ctx, e, args[1:])
	case "list":
		return runSnoozeList(ctx, e, args[1:])
	case "remove":
		return runSnoozeRemove(ctx, e, args[1:])
	}
	return usagef(func() { printSnoozeUsage(e.stderr) }, "%q is not a snooze subcommand", args[0])
}

// snoozeFlags are the flags `snooze add` and `remote snooze add` share.
type snoozeFlags struct {
	level, host, subject, until, forDur, reason, minSeverity *string
	unsnooze                                                 *bool
}

func registerSnoozeFlags(fs *flag.FlagSet) snoozeFlags {
	return snoozeFlags{
		level:       fs.String("level", "", "org, host or subject; required"),
		host:        fs.String("host", "", "the host's id or name, for host and for subject except a check"),
		subject:     fs.String("subject", "", "for subject: the unit, container or check name"),
		until:       fs.String("until", "", "when it ends, an RFC 3339 time; give this or --for"),
		forDur:      fs.String("for", "", "how long it lasts, a Go duration such as 2h; give this or --until"),
		reason:      fs.String("reason", "", "why, for whoever reads the list next"),
		minSeverity: fs.String("min-severity", "", "warning or critical: at or above this still notifies"),
		unsnooze: fs.Bool("unsnooze", false,
			"the explicit do-not-snooze: let notifications through whatever a broader level says"),
	}
}

// request is the hub's own SnoozeRequest for these flags.
func (f snoozeFlags) request() hub.SnoozeRequest {
	mode := string(model.SnoozeOn)
	if *f.unsnooze {
		mode = string(model.SnoozeOff)
	}
	return hub.SnoozeRequest{
		Level: *f.level, Host: *f.host, Subject: *f.subject, Mode: mode, Until: *f.until, For: *f.forDur,
		Reason: *f.reason, MinSeverity: *f.minSeverity,
	}
}

func runSnoozeAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "snooze add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	flags := registerSnoozeFlags(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *flags.level == "" {
		return usagef(fs.Usage, "--level is required")
	}
	req := flags.request()
	until, err := req.EndsAt(time.Now())
	if err != nil {
		return usagef(fs.Usage, "%v", err)
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		sn := model.Snooze{
			Level: model.SnoozeLevel(req.Level), Subject: req.Subject, Mode: model.SnoozeMode(req.Mode),
			Until: until, Reason: req.Reason, MinSeverity: model.Severity(req.MinSeverity), CreatedBy: cliActor,
		}
		if req.Host != "" {
			host, err := resolveHostArg(ctx, w.org, req.Host)
			if err != nil {
				return fmt.Errorf("host %q: %w", req.Host, err)
			}
			sn.HostID = host.ID
		}
		created, err := w.org.AddSnooze(ctx, sn)
		if err != nil {
			return err
		}
		if err := w.recordAction(ctx, created.ID, fmt.Sprintf("snooze %s (%s) added by %s until %s",
			created.ID, created.Describe(), cliActor, created.Until.Format(time.RFC3339))); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "snooze %s added to %s, until %s\n", created.ID, w.orgName, created.Until.Format(time.RFC3339))
		return nil
	})
}

func runSnoozeList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "snooze list", "[flags]")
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
		snoozes, err := w.org.ListSnoozes(ctx)
		if err != nil {
			return err
		}
		held, err := w.org.HeldAlerts(ctx)
		if err != nil {
			return err
		}
		store.AttachHeld(snoozes, held)
		hosts, err := w.org.ListHosts(ctx)
		if err != nil {
			return err
		}
		names := make(map[string]string, len(hosts))
		for _, h := range hosts {
			names[h.ID] = h.Name
		}
		return printSnoozes(e.stdout, snoozes, names)
	})
}

func runSnoozeRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "snooze remove", "ID [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "snooze remove takes exactly one snooze id")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		removed, err := w.org.RemoveSnooze(ctx, rest[0])
		if err != nil {
			return fmt.Errorf("snooze %q: %w", rest[0], err)
		}
		if err := w.recordAction(ctx, removed.ID, fmt.Sprintf("snooze %s (%s) removed by %s",
			removed.ID, removed.Describe(), cliActor)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed snooze %s; the hub decides the alerts it held again within a minute\n", removed.ID)
		return nil
	})
}

// printSnoozes writes one row per snooze and, under each, one line per alert
// it holds. names maps a host id to its name; an id with no name prints as
// itself.
func printSnoozes(w io.Writer, snoozes []model.Snooze, names map[string]string) error {
	name := func(id string) string {
		if id == "" {
			return "-"
		}
		if n, ok := names[id]; ok {
			return n
		}
		return id
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tACTIVE\tLEVEL\tHOST\tSUBJECT\tMODE\tUNTIL\tMIN SEVERITY\tBY\tREASON")
	for _, s := range snoozes {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, yesNo(s.Active), s.Level, name(s.HostID),
			orDash(s.Subject), s.Mode, s.Until.Format(time.RFC3339), orDash(string(s.MinSeverity)),
			orDash(s.CreatedBy), orDash(s.Reason))
		for _, h := range s.Held {
			fmt.Fprintf(tw, "\t  holds\t%s\t%s\t%s\t%s\t%s\t\t\t\n", h.Kind, name(h.HostID), orDash(h.Subject),
				h.Severity, "since "+h.OpenedAt.Format(time.RFC3339))
		}
	}
	return tw.Flush()
}

// runRemoteSnooze routes `machinator remote snooze`.
func runRemoteSnooze(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printSnoozeUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printSnoozeUsage(e.stdout)
		return nil
	case "list":
		return runRemoteSnoozeList(ctx, e, args[1:])
	case "add":
		return runRemoteSnoozeAdd(ctx, e, args[1:])
	case "remove":
		return runRemoteSnoozeRemove(ctx, e, args[1:])
	}
	return usagef(func() { printSnoozeUsage(e.stderr) }, "%q is not a remote snooze subcommand", args[0])
}

func runRemoteSnoozeList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote snooze list", "[flags]")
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
		return printRawJSON(ctx, e, client, http.MethodGet, "/api/snoozes")
	}
	var snoozes []model.Snooze
	if err := client.call(ctx, http.MethodGet, "/api/snoozes", nil, &snoozes); err != nil {
		return err
	}
	names, err := remoteHostNames(ctx, client)
	if err != nil {
		return err
	}
	return printSnoozes(e.stdout, snoozes, names)
}

func runRemoteSnoozeAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote snooze add", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	flags := registerSnoozeFlags(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *flags.level == "" {
		return usagef(fs.Usage, "--level is required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	req := flags.request()
	body := map[string]string{
		"level": req.Level, "host": req.Host, "subject": req.Subject, "mode": req.Mode, "until": req.Until,
		"for": req.For, "reason": req.Reason, "min_severity": req.MinSeverity,
	}
	for k, v := range body {
		if v == "" {
			delete(body, k)
		}
	}
	var created model.Snooze
	if err := client.call(ctx, http.MethodPost, "/api/snoozes", body, &created); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "snooze %s added, until %s\n", created.ID, created.Until.Format(time.RFC3339))
	return nil
}

func runRemoteSnoozeRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "remote snooze remove", "ID [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "remote snooze remove takes exactly one snooze id")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	if err := client.call(ctx, http.MethodDelete, "/api/snoozes/"+url.PathEscape(rest[0]), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed snooze %s; the alerts it held are decided again\n", rest[0])
	return nil
}

// cliActor names the command line in the events its own writes record.
const cliActor = "cli"

// recordAction writes the action event a write from here owes the audit trail. hub.Service writes its own; this
// process has no hub in it, so the command writes the same row itself rather than leaving a change with nothing in
// the log naming who made it.
func (w *orgWork) recordAction(ctx context.Context, subject, message string) error {
	_, err := w.org.AddEvent(ctx, model.Event{
		Kind:     model.EventAction,
		Subject:  subject,
		Message:  message,
		Severity: model.Info,
		Actor:    cliActor,
	})
	return err
}
