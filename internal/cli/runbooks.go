package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The runbook commands. Like every other command in this package they write
// straight to the database rather than through a running hub: `runbook add`
// stores a plan and `runbook run` queues a run exactly as `app deploy` queues
// a deployment, and the hub's own dispatch ticker picks up an approved run
// within a few seconds, whether the approval came through it or through here.
//
// runbook approve and runbook reject are the exception worth naming. Allowing
// a run is a person's act, so the API refuses an API token outright, whatever
// scopes it carries -- there is no scope that grants approval, because a model
// that could approve its own plan would make the gate a formality. The
// dashboard is one of the two doors a person has to decide; this is the
// other. --user records which person, the way every other event's actor does.

func printRunbookUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s runbook <add|list|show|remove|run|runs|approve|reject> ...\n", Program)
	fmt.Fprintf(w, "  %s runbook add --file runbook.json [--org O]     name, description and steps as JSON\n", Program)
	fmt.Fprintf(w, "  %s runbook list [--org O]\n", Program)
	fmt.Fprintf(w, "  %s runbook show RUNBOOK [--org O]                by id or by name\n", Program)
	fmt.Fprintf(w, "  %s runbook remove RUNBOOK [--org O]\n", Program)
	fmt.Fprintf(w, "  %s runbook run RUNBOOK [--org O]                 asks for a run\n", Program)
	fmt.Fprintf(w, "  %s runbook runs [--runbook RUNBOOK] [--limit N] [--org O]\n", Program)
	fmt.Fprintf(w, "  %s runbook approve RUN [--user NAME] [--org O]   a person's act; an API token cannot\n", Program)
	fmt.Fprintf(w, "  %s runbook reject RUN [--user NAME] [--org O]\n", Program)
}

// runRunbook routes `machinator runbook`.
func runRunbook(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printRunbookUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRunbookUsage(e.stdout)
		return nil
	case "add":
		return runRunbookAdd(ctx, e, args[1:])
	case "list":
		return runRunbookList(ctx, e, args[1:])
	case "show":
		return runRunbookShow(ctx, e, args[1:])
	case "remove":
		return runRunbookRemove(ctx, e, args[1:])
	case "run":
		return runRunbookRun(ctx, e, args[1:])
	case "runs":
		return runRunbookRuns(ctx, e, args[1:])
	case "approve":
		return runRunbookApprove(ctx, e, args[1:])
	case "reject":
		return runRunbookReject(ctx, e, args[1:])
	}
	return usagef(func() { printRunbookUsage(e.stderr) }, "%q is not a runbook subcommand", args[0])
}

// runbookFile is the shape `runbook add --file` decodes. Steps is
// []model.RunbookStep, whose own UnmarshalJSON defaults NeedsApproval to true
// for a step that left the key out, so nothing here has to repeat that rule.
type runbookFile struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Steps       []model.RunbookStep `json:"steps"`
}

func runRunbookAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	file := fs.String("file", "", "a JSON file holding the runbook: name, description and steps; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *file == "" {
		return usagef(fs.Usage, "--file is required")
	}
	body, err := os.ReadFile(*file)
	if err != nil {
		return fmt.Errorf("read %s: %w", *file, err)
	}
	var plan runbookFile
	if err := json.Unmarshal(body, &plan); err != nil {
		return fmt.Errorf("read %s: %w", *file, err)
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		runbook, err := w.org.AddRunbook(ctx, model.Runbook{
			Name:        plan.Name,
			Description: plan.Description,
			Steps:       plan.Steps,
			CreatedBy:   cliActor,
		})
		if err != nil {
			return err
		}
		if err := w.recordRunbookAction(ctx, runbook.Name, fmt.Sprintf("runbook %s added by %s: %s",
			runbook.Name, cliActor, describeRunbookSteps(runbook.Steps))); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "runbook %s added (id %s)\n", runbook.Name, runbook.ID)
		return nil
	})
}

func runRunbookList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook list", "[flags]")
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
		runbooks, err := w.org.ListRunbooks(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "ID\tNAME\tSTEPS\tDESCRIPTION")
		for _, r := range runbooks {
			fmt.Fprintf(out, "%s\t%s\t%d\t%s\n", r.ID, r.Name, len(r.Steps), r.Description)
		}
		return out.Flush()
	})
}

func runRunbookShow(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook show", "RUNBOOK [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "runbook show takes exactly one runbook id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		runbook, err := w.runbook(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "%s: %s\n", runbook.Name, orDash(runbook.Description))
		for i, step := range runbook.Steps {
			approval := "needs approval"
			if !step.NeedsApproval {
				approval = "runs without approval"
			}
			fmt.Fprintf(e.stdout, "%d. %s (%s)\n", i+1, step.Describe(), approval)
		}
		return nil
	})
}

func runRunbookRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook remove", "RUNBOOK [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "runbook remove takes exactly one runbook id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		runbook, err := w.runbook(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteRunbook(ctx, runbook.ID); err != nil {
			return err
		}
		if err := w.recordRunbookAction(ctx, runbook.Name,
			fmt.Sprintf("runbook %s removed by %s", runbook.Name, cliActor)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", runbook.Name)
		return nil
	})
}

// runRunbookRun asks for one run of a runbook, exactly as hub.Service.StartRunbook
// does: a plan with any step that needs approval waits, and everything else is
// approved by the same call that asked for it. There is no hub in this process
// to emit the event StartRunbook would, so this writes it itself, straight
// through the store, in the same shape.
func runRunbookRun(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook run", "RUNBOOK [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "runbook run takes exactly one runbook id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		runbook, err := w.runbook(ctx, rest[0])
		if err != nil {
			return err
		}
		approvedBy := cliActor
		if runbook.NeedsApproval() {
			approvedBy = ""
		}
		run, err := w.org.AddRunbookRun(ctx, runbook.ID, cliActor, approvedBy)
		if err != nil {
			return err
		}
		steps := describeRunbookSteps(runbook.Steps)
		if approvedBy == "" {
			_, err := w.org.AddEvent(ctx, model.Event{
				Kind:    model.EventRunbookPending,
				Subject: runbook.Name,
				Message: fmt.Sprintf("run %s of runbook %s requested by %s needs approval: %s",
					run.ID, runbook.Name, cliActor, steps),
				Severity: model.Warning,
				Actor:    cliActor,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(e.stdout, "run %s of %s is waiting for approval: `%s runbook approve %s`\n",
				run.ID, runbook.Name, Program, run.ID)
			return nil
		}
		_, err = w.org.AddEvent(ctx, model.Event{
			Kind:    model.EventAction,
			Subject: runbook.Name,
			Message: fmt.Sprintf("run %s of runbook %s started by %s: no step needs approval",
				run.ID, runbook.Name, cliActor),
			Severity: model.Info,
			Actor:    cliActor,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "run %s of %s queued; a running hub starts it within a few seconds\n", run.ID, runbook.Name)
		return nil
	})
}

func runRunbookRuns(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "runbook runs", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	runbookName := fs.String("runbook", "", "limit to this runbook, by id or by name")
	limit := fs.Int("limit", 100, "how many to show, newest first")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		var runbookID string
		if *runbookName != "" {
			runbook, err := w.runbook(ctx, *runbookName)
			if err != nil {
				return err
			}
			runbookID = runbook.ID
		}
		runs, err := w.org.ListRunbookRuns(ctx, runbookID, *limit)
		if err != nil {
			return err
		}
		runbooks, err := w.org.ListRunbooks(ctx)
		if err != nil {
			return err
		}
		names := make(map[string]string, len(runbooks))
		for _, r := range runbooks {
			names[r.ID] = r.Name
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "ID\tRUNBOOK\tSTATUS\tSTEP\tREQUESTED\tAPPROVED\tCREATED")
		for _, run := range runs {
			fmt.Fprintf(out, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
				run.ID, names[run.RunbookID], run.Status, run.CurrentStep,
				orDash(run.RequestedBy), orDash(run.ApprovedBy), run.CreatedAt.Format(time.RFC3339))
		}
		return out.Flush()
	})
}

func runRunbookApprove(ctx context.Context, e env, args []string) error {
	return runRunbookApproval(ctx, e, args, true)
}

func runRunbookReject(ctx context.Context, e env, args []string) error {
	return runRunbookApproval(ctx, e, args, false)
}

// runRunbookApproval is `runbook approve` and `runbook reject`: the same
// flags and the same resolution, differing only in which store method decides
// the run's fate and what the printed line says next.
func runRunbookApproval(ctx context.Context, e env, args []string, approve bool) error {
	verb, past := "reject", "rejected"
	if approve {
		verb, past = "approve", "approved"
	}
	fs := newFlagSet(e.stderr, "runbook "+verb, "RUN [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	userName := fs.String("user", "", "the person allowing or refusing the run; default the account running this command")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if approve {
		if err := refuseAct(); err != nil {
			return err
		}
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "runbook %s takes exactly one run id", verb)
	}
	who := *userName
	if who == "" {
		who = currentUser()
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		var run model.RunbookRun
		var err error
		if approve {
			run, err = w.org.ApproveRunbookRun(ctx, rest[0], who)
		} else {
			run, err = w.org.RejectRunbookRun(ctx, rest[0], who)
		}
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("run %q is not waiting for approval", rest[0])
		}
		if err != nil {
			return err
		}
		runbook, err := w.org.RunbookByID(ctx, run.RunbookID)
		if err != nil {
			return err
		}
		_, err = w.org.AddEvent(ctx, model.Event{
			Kind:     model.EventAction,
			Subject:  runbook.Name,
			Message:  fmt.Sprintf("run %s of runbook %s %s by %s through the command line", run.ID, runbook.Name, past, who),
			Severity: model.Info,
			Actor:    who,
		})
		if err != nil {
			return err
		}
		// The event that resolves the pending run's alert, exactly as
		// hub.Service writes it: a decision made here still has to stop the
		// channels that were told somebody had to make one.
		_, err = w.org.AddEvent(ctx, model.Event{
			Kind:     model.EventRunbookDecided,
			Subject:  runbook.Name,
			Message:  fmt.Sprintf("run %s of runbook %s %s by %s", run.ID, runbook.Name, past, who),
			Severity: model.Info,
			Actor:    who,
		})
		if err != nil {
			return err
		}
		if approve {
			fmt.Fprintf(e.stdout, "run %s of %s approved by %s; the hub that owns the command channel starts it within a few seconds\n",
				run.ID, runbook.Name, who)
			return nil
		}
		fmt.Fprintf(e.stdout, "run %s of %s rejected by %s; nothing will run\n", run.ID, runbook.Name, who)
		return nil
	})
}

// recordRunbookAction writes the action event a write from here owes the
// audit trail. hub.Service writes its own; this process has no hub in it, so
// the command writes the same row itself rather than leaving a change to the
// hierarchy with nothing in the log naming who made it.
func (w *orgWork) recordRunbookAction(ctx context.Context, subject, message string) error {
	_, err := w.org.AddEvent(ctx, model.Event{
		Kind:     model.EventAction,
		Subject:  subject,
		Message:  message,
		Severity: model.Info,
		Actor:    cliActor,
	})
	return err
}

// currentUser is who ran `runbook approve` or `runbook reject` when --user is
// not given: the person actually at the keyboard, as close as the process can
// tell without a token to name instead.
func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "cli"
}

// runbook resolves a runbook by id or by name, the way every other path in
// machinator accepts either.
func (w *orgWork) runbook(ctx context.Context, idOrName string) (model.Runbook, error) {
	runbook, err := w.org.RunbookByID(ctx, idOrName)
	if err == nil {
		return runbook, nil
	}
	runbook, err = w.org.RunbookByName(ctx, idOrName)
	if err != nil {
		return model.Runbook{}, fmt.Errorf("no runbook %q in %s", idOrName, w.orgName)
	}
	return runbook, nil
}

// describeRunbookSteps renders a plan's steps for one event message, the same
// way hub.Service does for runbook_pending and the action a run without
// approval leaves. It is duplicated rather than imported: the management CLI
// never depends on internal/hub, which is the package with a running hub's
// dispatch loop in it.
func describeRunbookSteps(steps []model.RunbookStep) string {
	parts := make([]string, 0, len(steps))
	for _, step := range steps {
		parts = append(parts, step.Describe())
	}
	return strings.Join(parts, "; ")
}
