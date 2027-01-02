package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/billing"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The hosted mode's management commands. They are the operator's, like every
// other command in this package: they open the database directly, they read
// across organizations, and they work whether or not a hub is running.
//
// They exist in both modes, because a plan row and an organization's plan are
// rows either way; what the hosted switch decides is whether anything
// enforces them.

// runPlan routes `machinator plan`. See runHost for how it answers -h, --help,
// help and a bare `plan`.
func runPlan(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printPlanUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printPlanUsage(e.stdout)
		return nil
	case "list":
		return runPlanList(ctx, e, args[1:])
	case "set":
		return runPlanSet(ctx, e, args[1:])
	}
	return usagef(func() { printPlanUsage(e.stderr) }, "%q is not a plan subcommand", args[0])
}

func printPlanUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s plan <list|set> ...\n", Program)
	fmt.Fprintf(w, "  %s plan list\n", Program)
	fmt.Fprintf(w, "  %s plan set ID [--name N] [--host-limit 10] [--price 900] [--currency EUR]\n", Program)
	fmt.Fprintf(w, "                 [--provider-ref LINK] [--active] [--sort 1]\n")
}

func runPlanList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "plan list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		plans, err := st.ListPlans(ctx)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNAME\tHOSTS\tPRICE\tPROVIDER REF\tACTIVE\tORDER")
		for _, p := range plans {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n", p.ID, p.Name, hostLimit(p),
				price(p), providerRef(p), yesNo(p.Active), p.SortOrder)
		}
		return w.Flush()
	})
}

// runPlanSet creates or corrects one plan. Only the flags that were actually
// given are changed: a price correction should not silently reset the host
// limit to a flag's own default, and `--active=false` has to be tellable from
// "--active was not mentioned".
func runPlanSet(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "plan set", "ID [flags]")
	dsn := databaseFlag(fs)
	name := fs.String("name", "", "what the billing page calls it")
	hostLimitFlag := fs.Int("host-limit", 0, "hosts the plan allows; 0 means unlimited")
	priceFlag := fs.Int("price", 0, "price per month in minor units (900 is EUR 9.00)")
	currency := fs.String("currency", "EUR", "ISO 4217 code; EUR and USD are the ones a price can be scaled in")
	providerRefFlag := fs.String("provider-ref", "", "the provider's payment link for this plan")
	active := fs.Bool("active", true, "whether the plan is on sale")
	sort := fs.Int("sort", 0, "where it appears in the list")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "plan set takes exactly one plan id")
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		plan, err := st.PlanByID(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			plan = model.Plan{ID: rest[0], Name: rest[0], Currency: "EUR", Active: true}
		} else if err != nil {
			return err
		}
		if given["name"] {
			plan.Name = *name
		}
		if given["host-limit"] {
			plan.HostLimit = *hostLimitFlag
		}
		if given["price"] {
			plan.PriceMinor = *priceFlag
		}
		if given["currency"] {
			plan.Currency = *currency
		}
		if given["provider-ref"] {
			plan.ProviderPlanRef = *providerRefFlag
		}
		if given["active"] {
			plan.Active = *active
		}
		if given["sort"] {
			plan.SortOrder = *sort
		}
		saved, err := st.SetPlan(ctx, plan)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "plan %s: %s hosts, %s, provider ref %s, active %s\n",
			saved.ID, hostLimit(saved), price(saved), providerRef(saved), yesNo(saved.Active))
		return nil
	})
}

// runOrgPlan is the operator's override: `machinator org plan ORG PLAN` moves
// an organization onto a plan without a payment. It writes an action event
// naming who ran it, because it changes what an organization may do.
func runOrgPlan(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "org plan", "ORG PLAN [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usagef(fs.Usage, "org plan takes an organization and a plan")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := st.OrganizationByName(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no organization %q", rest[0])
		}
		if err != nil {
			return err
		}
		svc := hub.New(st, hub.Config{}, nil)
		if err := svc.SetOrganizationPlan(ctx, org.ID, rest[1], operatorActor()); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no plan %q", rest[1])
			}
			return err
		}
		fmt.Fprintf(e.stdout, "%s is now on plan %s\n", org.Name, rest[1])
		return nil
	})
}

// runOrgEnable clears an organization's disabled_at: the door a lapsed
// subscription closed, opened again by hand. Paying reopens it on its own;
// this is for the operator who has decided otherwise.
func runOrgEnable(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "org enable", "ORG [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "org enable takes exactly one organization name")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := st.OrganizationByName(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no organization %q", rest[0])
		}
		if err != nil {
			return err
		}
		svc := hub.New(st, hub.Config{}, nil)
		if err := svc.EnableOrganization(ctx, org.ID, operatorActor()); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "%s is enabled\n", org.Name)
		return nil
	})
}

// operatorActor is what an action event taken at a prompt names as its actor.
// There is no authenticated identity here -- the management commands open the
// database directly -- so it is the program and the account it was run under,
// which is what an audit trail can actually check against a shell history.
func operatorActor() string {
	if user := os.Getenv("USER"); user != "" {
		return Program + " (" + user + ")"
	}
	return Program
}

// hostLimit renders a plan's limit, 0 being the unlimited it means.
func hostLimit(p model.Plan) string {
	if p.Unlimited() {
		return "unlimited"
	}
	return fmt.Sprintf("%d", p.HostLimit)
}

// price renders a plan's price through the payment SPI's own money type,
// which is where a currency's minor-unit exponent is known. One the adapter
// states no exponent for prints its minor units, so an operator sees that it
// needs correcting rather than a number wrong by a factor of a hundred.
func price(p model.Plan) string {
	if p.PriceMinor == 0 {
		return "free"
	}
	money, err := billing.PlanMoney(p.PriceMinor, p.Currency)
	if err != nil {
		return fmt.Sprintf("%d %s (minor units)", p.PriceMinor, strings.ToUpper(p.Currency))
	}
	return money.String()
}

// providerRef renders the payment link a plan is sold through, or a dash for
// one nobody has created yet.
func providerRef(p model.Plan) string {
	if p.ProviderPlanRef == "" {
		return "-"
	}
	return p.ProviderPlanRef
}
