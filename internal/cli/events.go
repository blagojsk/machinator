package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// runEvents routes `machinator events`. See runHost for how it answers -h,
// --help, help and a bare `events`.
func runEvents(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printEventsUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printEventsUsage(e.stdout)
		return nil
	case "export":
		return runEventsExport(ctx, e, args[1:])
	}
	return usagef(func() { printEventsUsage(e.stderr) }, "%q is not an events subcommand", args[0])
}

func printEventsUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s events export --org ORG [flags]\n", Program)
	fmt.Fprintf(w, "  %s events export --org ORG --since 30d --format csv|jsonl   the audit trail, to stdout\n", Program)
}

// runEventsExport is the audit trail export: it opens the database directly,
// the way every management command does, and writes the organization's event
// log to stdout in the format asked for. --since follows hub.ParseSince's
// grammar; empty means every event the retention window has not pruned yet.
func runEventsExport(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "events export", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	since := fs.String("since", "", "a duration (30m), a day count (30d), or an RFC 3339 time; empty exports everything")
	format := fs.String("format", "jsonl", "jsonl or csv")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *format != "jsonl" && *format != "csv" {
		return usagef(fs.Usage, "--format must be jsonl or csv")
	}
	sinceTime, err := hub.ParseSince(*since, time.Now())
	if err != nil {
		return usagef(fs.Usage, "--since: %v", err)
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		if *format == "csv" {
			return exportEventsCSV(ctx, e, st.Org(org.ID), sinceTime)
		}
		return exportEventsJSONL(ctx, e, st.Org(org.ID), sinceTime)
	})
}

// eventCSVHeader is the column order eventCSVRow follows -- the CLI's own
// copy of what the API's export endpoint writes, since the two live in
// separate packages and neither one's request or response type is the
// other's to import.
var eventCSVHeader = []string{"id", "at", "host_id", "kind", "subject", "message", "severity", "actor"}

func eventCSVRow(ev model.Event) []string {
	return []string{
		strconv.FormatInt(ev.ID, 10), ev.At.Format(time.RFC3339), ev.HostID,
		ev.Kind, ev.Subject, ev.Message, string(ev.Severity), ev.Actor,
	}
}

func exportEventsCSV(ctx context.Context, e env, org *store.OrgStore, since time.Time) error {
	cw := csv.NewWriter(e.stdout)
	if err := cw.Write(eventCSVHeader); err != nil {
		return err
	}
	if err := org.EventsForExport(ctx, since, store.EventCursor{}, func(ev model.Event) error {
		return cw.Write(eventCSVRow(ev))
	}); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func exportEventsJSONL(ctx context.Context, e env, org *store.OrgStore, since time.Time) error {
	enc := json.NewEncoder(e.stdout)
	return org.EventsForExport(ctx, since, store.EventCursor{}, func(ev model.Event) error {
		return enc.Encode(ev)
	})
}
