package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The commands that create the things tenancy is built out of: the
// organizations everything else belongs to, the people who sign in to the
// dashboard, and the platform operator who is outside every organization.

// runOrg routes `machinator org`.
func runOrg(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printOrgUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printOrgUsage(e.stdout)
		return nil
	case "add":
		return runOrgAdd(ctx, e, args[1:])
	case "list":
		return runOrgList(ctx, e, args[1:])
	case "plan":
		return runOrgPlan(ctx, e, args[1:])
	case "enable":
		return runOrgEnable(ctx, e, args[1:])
	}
	return usagef(func() { printOrgUsage(e.stderr) }, "%q is not an org subcommand", args[0])
}

// runUser routes `machinator user`.
func runUser(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printUserUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUserUsage(e.stdout)
		return nil
	case "add":
		return runUserAdd(ctx, e, args[1:])
	case "reset-two-factor":
		return runUserResetTwoFactor(ctx, e, args[1:])
	case "invite":
		return runUserInvite(ctx, e, args[1:])
	}
	return usagef(func() { printUserUsage(e.stderr) }, "%q is not a user subcommand", args[0])
}

// runAdmin routes `machinator admin`.
func runAdmin(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAdminUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAdminUsage(e.stdout)
		return nil
	case "add":
		return runAdminAdd(ctx, e, args[1:])
	}
	return usagef(func() { printAdminUsage(e.stderr) }, "%q is not an admin subcommand", args[0])
}

func printOrgUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s org <add|list|plan|enable> ...\n", Program)
	fmt.Fprintf(w, "  %s org add NAME                 create an organization\n", Program)
	fmt.Fprintf(w, "  %s org list\n", Program)
	fmt.Fprintf(w, "  %s org plan ORG PLAN            move an organization onto a plan\n", Program)
	fmt.Fprintf(w, "  %s org enable ORG               undo a lapsed subscription's disabling\n", Program)
}

func printUserUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s user <add|invite|reset-two-factor> [flags]\n", Program)
	fmt.Fprintf(w, "  %s user add --org ORG --email E --name N --role owner|admin|operator|viewer\n", Program)
	fmt.Fprintf(w, "  %s user invite --email E --role owner|admin|operator|viewer [--org ORG] [--public-url URL]\n", Program)
	fmt.Fprintf(w, "                                       print a seven-day link, once, for the person to set a password\n")
	fmt.Fprintf(w, "  %s user reset-two-factor --email E   clear a person's second factor and end their sessions;\n", Program)
	fmt.Fprintf(w, "                                       run on the hub's own host, where the database is reachable\n")
}

func printAdminUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s admin add --email E [flags]\n", Program)
	fmt.Fprintf(w, "  %s admin add --email E --name N   create the platform operator\n", Program)
}

func runOrgAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "org add", "NAME [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "org add takes exactly one organization name")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := st.AddOrganization(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "organization %s added (id %s)\n", org.Name, org.ID)
		return nil
	})
}

func runOrgList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "org list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		orgs, err := st.ListOrganizations(ctx)
		if err != nil {
			return err
		}
		counts, err := st.Across().HostCountsAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		now := time.Now()
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tHOSTS\tCREATED")
		for _, org := range orgs {
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", org.Name, org.ID, counts[org.ID], ago(now, org.CreatedAt))
		}
		return w.Flush()
	})
}

func runUserAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "user add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	email := fs.String("email", "", "the address they sign in with")
	name := fs.String("name", "", "what to call them on the dashboard")
	role := fs.String("role", string(model.RoleViewer), "owner, admin, operator or viewer")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *email == "" {
		return usagef(fs.Usage, "--email is required")
	}
	if !model.Role(*role).Valid() {
		return usagef(fs.Usage, "unknown role %q: use owner, admin, operator or viewer", *role)
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		// An email the hub already knows is a person joining a second
		// organization, not a mistake: they keep the password they have, and
		// there is none to print.
		user, err := st.UserByEmail(ctx, *email)
		switch {
		case errors.Is(err, store.ErrNotFound):
			created, password, err := st.CreateUser(ctx, store.NewUser{Email: *email, Name: *name})
			if err != nil {
				return err
			}
			user = created
			defer fmt.Fprintf(e.stdout, "password: %s\n", password)
		case err != nil:
			return err
		}
		if _, err := st.AddMembership(ctx, org.ID, user.ID, model.Role(*role)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "%s joined %s as %s\n", user.Email, org.Name, *role)
		return nil
	})
}

// runUserResetTwoFactor is the platform operator's way to let a locked-out
// person back in: it clears their second factor, ends their sessions and
// records an action event naming who ran it. It opens the database directly,
// so it runs only where the hub's database is reachable, and has no remote form.
func runUserResetTwoFactor(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "user reset-two-factor", "--email E [flags]")
	dsn := databaseFlag(fs)
	email := fs.String("email", "", "the address they sign in with")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *email == "" {
		return usagef(fs.Usage, "--email is required")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		svc := hub.New(st, hub.Config{}, nil)
		reset, err := svc.ResetTwoFactorByEmail(ctx, *email, operatorActor())
		switch {
		case errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("no user with email %s", *email)
		case err != nil:
			return err
		case !reset:
			fmt.Fprintf(e.stdout, "%s has no second factor\n", *email)
			return nil
		}
		fmt.Fprintf(e.stdout, "second factor reset for %s\n", *email)
		return nil
	})
}

func runAdminAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "admin add", "[flags]")
	dsn := databaseFlag(fs)
	email := fs.String("email", "", "the address they sign in with")
	name := fs.String("name", "", "what to call them on the dashboard")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *email == "" {
		return usagef(fs.Usage, "--email is required")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		// No membership: the platform operator is outside every organization,
		// and the one page they get says so by listing all of them.
		user, password, err := st.CreateUser(ctx, store.NewUser{Email: *email, Name: *name, IsAdmin: true})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "admin %s added\n", user.Email)
		fmt.Fprintf(e.stdout, "password: %s\n", password)
		return nil
	})
}

// runUserInvite creates an invitation and prints its link once, with when it expires.
func runUserInvite(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "user invite", "--email E --role R [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	publicURL := publicURLFlag(fs)
	smtpURL := fs.String("smtp-url", envOr("MACHINATOR_SMTP_URL", ""),
		"smtp://user:pass@host:port?from=addr (or smtps://) to email the link (MACHINATOR_SMTP_URL)")
	email := fs.String("email", "", "the address to invite")
	role := fs.String("role", "", "owner, admin, operator or viewer")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *email == "" || *role == "" {
		return usagef(fs.Usage, "--email and --role are required")
	}
	var mailer hub.Mailer
	if *smtpURL != "" {
		m, err := alert.NewMailer(*smtpURL)
		if err != nil {
			return usagef(fs.Usage, "--smtp-url: %v", err)
		}
		mailer = m
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		svc := hub.New(st, hub.Config{Mailer: mailer, PublicURL: *publicURL}, nil)
		inv, secret, delivery, err := svc.CreateInvitationAs(ctx, org.ID, operatorActor(), *email, model.Role(*role))
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "invited %s to %s as %s; the link works until %s\n", inv.Email, org.Name, inv.Role,
			inv.ExpiresAt.UTC().Format(time.RFC3339))
		if delivery.Sent {
			fmt.Fprintf(e.stdout, "sent to %s\n", inv.Email)
		} else {
			fmt.Fprintf(e.stdout, "not sent: %s\n", delivery.Reason)
		}
		fmt.Fprintf(e.stdout, "link: %s\n", hub.InvitationLink(*publicURL, secret))
		return nil
	})
}
