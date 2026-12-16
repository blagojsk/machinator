package cli

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// `app preview`: a preview is an application of its own, created for a pull request or a branch. These commands go
// through Service like the API does, as a principal named for the operator, so the rules and the events are the
// same. The deploy a create queues is carried out by the running hub's dispatcher, as `app deploy`'s is.

func printAppPreviewUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app preview <list|settings|add|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s app preview list [PROJECT]\n", Program)
	fmt.Fprintf(w, "  %s app preview settings PROJECT ENV APP [--enable|--disable] [--host H] [--max N]\n", Program)
	fmt.Fprintln(w, "      [--max-age-days N] [--cpus F] [--memory BYTES]")
	fmt.Fprintf(w, "  %s app preview add PROJECT ENV APP (--pr N | --branch B --label L)\n", Program)
	fmt.Fprintf(w, "  %s app preview remove ID\n", Program)
}

// runAppPreview routes `machinator app preview`.
func runAppPreview(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAppPreviewUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAppPreviewUsage(e.stdout)
		return nil
	case "list":
		return runAppPreviewList(ctx, e, args[1:])
	case "settings":
		return runAppPreviewSettings(ctx, e, args[1:])
	case "add":
		return runAppPreviewAdd(ctx, e, args[1:])
	case "remove":
		return runAppPreviewRemove(ctx, e, args[1:])
	}
	return usagef(func() { printAppPreviewUsage(e.stderr) }, "%q is not an app preview subcommand", args[0])
}

// previewService is the Service over the CLI's store and the principal every preview command acts as: a token named
// for the operator, with both scopes and every project.
func (w *orgWork) previewService() (*hub.Service, model.Principal) {
	svc := hub.New(w.st, hub.Config{QueueOnly: true}, nil)
	return svc, model.Principal{
		OrgID: w.org.OrgID(),
		Token: &model.Token{Name: operatorActor(), Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}
}

func runAppPreviewList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app preview list", "[PROJECT] [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return usagef(fs.Usage, "app preview list takes at most one project")
	}
	filter := hub.PreviewFilter{}
	if len(rest) == 1 {
		filter.Project = rest[0]
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		svc, principal := w.previewService()
		rows, err := svc.Previews(ctx, principal, filter)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			fmt.Fprintln(e.stdout, "no previews")
			return nil
		}
		tw := tabwriter.NewWriter(e.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tFOR\tSTATUS\tCOMMIT\tADDRESS\tERROR")
		for _, pv := range rows {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", pv.ID, pv.Name, previewFor(pv), pv.Status,
				shortCommit(pv.Commit), pv.URL, pv.LastError)
		}
		return tw.Flush()
	})
}

// previewFor says what a preview was made for: a pull request's number, or a branch.
func previewFor(pv model.Preview) string {
	if pv.Kind == model.PreviewPullRequest {
		return fmt.Sprintf("pull request %d", pv.Number)
	}
	return "branch " + pv.Ref
}

func runAppPreviewSettings(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app preview settings", "PROJECT ENV APP [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	enable := fs.Bool("enable", false, "turn previews on; needs --host")
	disable := fs.Bool("disable", false, "turn previews off, which removes every preview")
	host := fs.String("host", "", "the host previews run on, by id or name")
	max := fs.Int("max", -1, "the most previews at once")
	maxAge := fs.Int("max-age-days", -1, "days after its last deploy at which a preview is removed")
	cpus := fs.Float64("cpus", -1, "the CPU limit given to each service of a preview")
	memory := fs.Int64("memory", -1, "the memory limit in bytes given to each service of a preview")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 3 {
		return usagef(fs.Usage, "app preview settings takes a project, an environment and an application")
	}
	if *enable && *disable {
		return usagef(fs.Usage, "--enable and --disable are opposites")
	}
	if *enable && *host == "" {
		return usagef(fs.Usage, "--enable needs --host")
	}
	var in hub.PreviewSettingsUpdate
	set := false
	if *enable || *disable {
		on := *enable
		in.Enabled, set = &on, true
	}
	if *host != "" {
		in.Host, set = host, true
	}
	if *max >= 0 {
		in.MaxCount, set = max, true
	}
	if *maxAge >= 0 {
		in.MaxAgeDays, set = maxAge, true
	}
	if *cpus >= 0 {
		in.CPUs, set = cpus, true
	}
	if *memory >= 0 {
		m := uint64(*memory)
		in.Memory, set = &m, true
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, rest[0], rest[1], rest[2])
		if err != nil {
			return err
		}
		svc, principal := w.previewService()
		var settings model.PreviewSettings
		if set {
			settings, err = svc.SetPreviewSettings(ctx, principal, app.ID, in)
		} else {
			settings, err = svc.PreviewSettings(ctx, principal, app.ID)
		}
		if err != nil {
			return err
		}
		printPreviewSettings(e.stdout, w, app, settings)
		return nil
	})
}

func printPreviewSettings(out io.Writer, w *orgWork, app model.Application, s model.PreviewSettings) {
	hostName := "(none)"
	if s.HostID != "" {
		hostName = s.HostID
		if names, err := w.hostNames(context.Background()); err == nil && names[s.HostID] != "" {
			hostName = names[s.HostID]
		}
	}
	fmt.Fprintf(out, "previews of %s: enabled %t\n", app.Name, s.Enabled)
	fmt.Fprintf(out, "  host %s, at most %d, kept %d days, cpus %g, memory %d\n", hostName, s.MaxCount, s.MaxAgeDays,
		s.CPUs, s.Memory)
	if s.PollError != "" {
		fmt.Fprintf(out, "  last poll failed: %s\n", s.PollError)
	}
}

func runAppPreviewAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app preview add", "PROJECT ENV APP (--pr N | --branch B --label L) [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	pr := fs.Int("pr", 0, "the pull request's number")
	branch := fs.String("branch", "", "a branch to preview instead of a pull request; needs --label")
	label := fs.String("label", "", "the short name the preview's address and application are made from")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 3 {
		return usagef(fs.Usage, "app preview add takes a project, an environment and an application")
	}
	if (*pr == 0) == (*branch == "") {
		return usagef(fs.Usage, "give exactly one of --pr and --branch")
	}
	if *branch != "" && *label == "" {
		return usagef(fs.Usage, "--branch needs --label")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		app, err := w.applicationIn(ctx, rest[0], rest[1], rest[2])
		if err != nil {
			return err
		}
		svc, principal := w.previewService()
		pv, err := svc.CreatePreview(ctx, principal, hub.PreviewRequest{
			ApplicationID: app.ID, PullRequest: *pr, Branch: *branch, Label: *label,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "preview %s %s: %s\n", pv.ID, pv.Name, pv.Status)
		return nil
	})
}

func runAppPreviewRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app preview remove", "ID [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app preview remove takes exactly one preview id")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		svc, principal := w.previewService()
		pv, err := svc.RemovePreview(ctx, principal, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "preview %s %s: %s\n", pv.ID, pv.Name, pv.Status)
		return nil
	})
}
