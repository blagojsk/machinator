package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// runRule routes `machinator rule`. See runHost for how it answers -h,
// --help, help and a bare `rule`.
func runRule(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printRuleUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRuleUsage(e.stdout)
		return nil
	case "add":
		return runRuleAdd(ctx, e, args[1:])
	case "list":
		return runRuleList(ctx, e, args[1:])
	case "remove":
		return runRuleRemove(ctx, e, args[1:])
	}
	return usagef(func() { printRuleUsage(e.stderr) }, "%q is not a rule subcommand", args[0])
}

// printRuleUsage writes rule's own usage. See printHostUsage.
func printRuleUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s rule <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s rule add --name N --org ORG --metric M --op gt|lt --threshold T [--host H] [--for 0s] [--severity warning]\n", Program)
	fmt.Fprintf(w, "  %s rule list\n", Program)
	fmt.Fprintf(w, "  %s rule remove ID\n", Program)
}

func runRuleAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "rule add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	name := fs.String("name", "", "a name for the rule, unique in the organization")
	host := fs.String("host", "", "limit the rule to this host's id or name; omit to watch every host in the organization")
	metric := fs.String("metric", "", "cpu_percent, memory_percent, disk_max_percent, load1 or an engine metric such as postgresql.connections_used_percent")
	op := fs.String("op", "", "gt or lt")
	threshold := fs.Float64("threshold", 0, "the value the metric is compared against")
	forSeconds := fs.Int("for", 0, "seconds the condition must hold before the rule fires; 0 fires on the first breach")
	severity := fs.String("severity", "warning", "info, warning or critical -- the severity the rule_fired event carries")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *name == "" {
		return usagef(fs.Usage, "--name is required")
	}
	if *metric == "" {
		return usagef(fs.Usage, "--metric is required")
	}
	if *op == "" {
		return usagef(fs.Usage, "--op is required")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		orgStore := st.Org(org.ID)
		rule := model.AlertRule{
			Name: *name, Metric: *metric, Op: *op, Threshold: *threshold,
			ForSeconds: *forSeconds, Severity: model.Severity(*severity), Enabled: true,
		}
		if *host != "" {
			h, err := resolveHost(ctx, orgStore, *host)
			if err != nil {
				return err
			}
			rule.HostID = h.ID
		}
		created, err := orgStore.AddAlertRule(ctx, rule)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "alert rule %s added to %s (id %s)\n", created.Name, org.Name, created.ID)
		return nil
	})
}

func runRuleList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "rule list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		rules, err := st.Across().AlertRulesAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		orgNames, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		hostNames, err := hostNamesAcrossOrganizations(ctx, st)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tORG\tNAME\tHOST\tMETRIC\tOP\tTHRESHOLD\tFOR\tSEVERITY\tENABLED")
		for _, r := range rules {
			host := "*"
			if r.HostID != "" {
				host = hostNames[r.HostID]
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%g\t%ds\t%s\t%s\n",
				r.ID, orgNames[r.OrgID], r.Name, host, r.Metric, r.Op, r.Threshold, r.ForSeconds, r.Severity, yesNo(r.Enabled))
		}
		return w.Flush()
	})
}

func runRuleRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "rule remove", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "rule remove takes exactly one alert rule id")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		// Found across organizations, removed through the one that holds it:
		// the operator names a rule the way `rule list` printed it, and the
		// delete is still scoped to one tenant.
		rule, err := st.Across().AlertRuleAcrossOrganizations(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no alert rule %q", rest[0])
		}
		if err != nil {
			return err
		}
		org := st.Org(rule.OrgID)
		// A rule this deletes out from under an evaluator that is still
		// firing on it needs its open alerts closed here, directly: this
		// command opens the database whether or not the hub is running, so
		// there is no event pipeline for a rule_cleared to resolve them
		// through the way removing a rule over the API or MCP does. No
		// notification goes out either -- consistent with every other
		// command on this page, none of which notify anyone.
		firedHosts, err := org.FiredAlertRuleHosts(ctx, rule.ID)
		if err != nil {
			return err
		}
		if err := org.DeleteAlertRule(ctx, rule.ID); err != nil {
			return err
		}
		for _, hostID := range firedHosts {
			key := model.EventRuleFired + "|" + hostID + "|" + rule.Name
			if _, err := org.ResolveAlert(ctx, key, time.Time{}); err != nil {
				return err
			}
		}
		fmt.Fprintf(e.stdout, "removed %s\n", rule.Name)
		return nil
	})
}

// resolveHost finds a host by id or by name inside org, the same fallback
// hub.Service.ResolveHost applies -- reimplemented here because the
// management commands act on the store directly, never through Service.
func resolveHost(ctx context.Context, org *store.OrgStore, idOrName string) (model.Host, error) {
	h, err := org.HostByID(ctx, idOrName)
	if err == nil {
		return h, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Host{}, err
	}
	h, err = org.HostByName(ctx, idOrName)
	if err != nil {
		return model.Host{}, fmt.Errorf("host %q: %w", idOrName, err)
	}
	return h, nil
}

// hostNamesAcrossOrganizations maps host ids to names, for rule list's HOST
// column.
func hostNamesAcrossOrganizations(ctx context.Context, st *store.Store) (map[string]string, error) {
	hosts, err := st.Across().HostsAcrossOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(hosts))
	for _, h := range hosts {
		names[h.ID] = h.Name
	}
	return names, nil
}
