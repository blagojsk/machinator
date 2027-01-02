package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// channel and route, like host and token, open the database directly rather
// than asking a running hub: they manage the hub's own configuration, not a
// fleet it is watching, and work the same whether or not the hub is up. Like
// host and token, the ones that create take --org and write through that
// organization's own handle; the ones that list read across organizations
// and print which organization each row belongs to.

// runChannel routes `machinator channel`. See runHost for how it answers -h,
// --help, help and a bare `channel`.
func runChannel(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printChannelUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printChannelUsage(e.stdout)
		return nil
	case "add":
		return runChannelAdd(ctx, e, args[1:])
	case "list":
		return runChannelList(ctx, e, args[1:])
	case "remove":
		return runChannelRemove(ctx, e, args[1:])
	}
	return usagef(func() { printChannelUsage(e.stderr) }, "%q is not a channel subcommand", args[0])
}

// runRoute routes `machinator route`.
func runRoute(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printRouteUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRouteUsage(e.stdout)
		return nil
	case "add":
		return runRouteAdd(ctx, e, args[1:])
	case "list":
		return runRouteList(ctx, e, args[1:])
	case "remove":
		return runRouteRemove(ctx, e, args[1:])
	}
	return usagef(func() { printRouteUsage(e.stderr) }, "%q is not a route subcommand", args[0])
}

func printChannelUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s channel <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s channel add --name N --kind K --config JSON --org ORG   create a channel\n", Program)
	fmt.Fprintf(w, "  %s channel list\n", Program)
	fmt.Fprintf(w, "  %s channel remove ID\n", Program)
}

func printRouteUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s route <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s route add --channel NAME [--kind K] [--host H] --min-severity S --org ORG\n", Program)
	fmt.Fprintf(w, "  %s route list\n", Program)
	fmt.Fprintf(w, "  %s route remove ID\n", Program)
}

func runChannelAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "channel add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	name := fs.String("name", "", "the channel's name, unique within its organization")
	kind := fs.String("kind", "", "webhook, slack, discord, telegram or email")
	config := fs.String("config", "{}", `the kind's config fields as a JSON object, e.g. '{"url":"https://..."}'`)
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
	if *kind == "" {
		return usagef(fs.Usage, "--kind is required")
	}
	cfg := map[string]string{}
	if err := json.Unmarshal([]byte(*config), &cfg); err != nil {
		return usagef(fs.Usage, "--config: %v", err)
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		created, err := st.Org(org.ID).AddChannel(ctx, model.Channel{
			Name:    *name,
			Kind:    model.ChannelKind(*kind),
			Config:  cfg,
			Enabled: true,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "channel %s added to %s (id %d)\n", created.Name, org.Name, created.ID)
		return nil
	})
}

func runChannelList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "channel list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		channels, err := st.Across().ChannelsAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tORG\tNAME\tKIND\tENABLED\tCONFIG")
		for _, c := range channels {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n",
				c.ID, names[c.OrgID], c.Name, c.Kind, yesNo(c.Enabled), configJSON(c.Config))
		}
		return w.Flush()
	})
}

func runChannelRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "channel remove", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "channel remove takes exactly one channel id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a channel id", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		// Found across organizations, removed through the one that holds it:
		// the operator names a channel the way `channel list` printed it, and
		// the delete is still scoped to one tenant.
		ch, err := st.Across().ChannelAcrossOrganizations(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no channel %d", id)
		}
		if err != nil {
			return err
		}
		if err := st.Org(ch.OrgID).DeleteChannel(ctx, id); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed channel %d\n", id)
		return nil
	})
}

func runRouteAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "route add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	channel := fs.String("channel", "", "the channel's name or id to route to")
	kind := fs.String("kind", "", "limit to this event kind, e.g. unit_failed; omit for every kind")
	host := fs.String("host", "", "limit to this host's id or name; omit for every host")
	minSeverity := fs.String("min-severity", "", "info, warning or critical: the floor an event must clear")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *channel == "" {
		return usagef(fs.Usage, "--channel is required")
	}
	sev := model.Severity(*minSeverity)
	switch sev {
	case model.Info, model.Warning, model.Critical:
	default:
		return usagef(fs.Usage, "--min-severity must be info, warning or critical")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		ch, err := resolveChannelArg(ctx, st.Org(org.ID), *channel)
		if err != nil {
			return fmt.Errorf("channel %q: %w", *channel, err)
		}
		hostID := ""
		if *host != "" {
			h, err := resolveHostArg(ctx, st.Org(org.ID), *host)
			if err != nil {
				return fmt.Errorf("host %q: %w", *host, err)
			}
			hostID = h.ID
		}
		created, err := st.Org(org.ID).AddRoute(ctx, model.Route{ChannelID: ch.ID, Kind: *kind, HostID: hostID, MinSeverity: sev})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "route %d added, to channel %s in %s\n", created.ID, ch.Name, org.Name)
		return nil
	})
}

func runRouteList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "route list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		routes, err := st.Across().RoutesAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		channels, err := st.Across().ChannelsAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		channelNames := make(map[int64]string, len(channels))
		for _, c := range channels {
			channelNames[c.ID] = c.Name
		}
		hosts, err := st.Across().HostsAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		hostNames := make(map[string]string, len(hosts))
		for _, h := range hosts {
			hostNames[h.ID] = h.Name
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tORG\tCHANNEL\tKIND\tHOST\tMIN SEVERITY")
		for _, r := range routes {
			channel := channelNames[r.ChannelID]
			if channel == "" {
				channel = strconv.FormatInt(r.ChannelID, 10)
			}
			host := hostNames[r.HostID]
			if host == "" {
				host = every(r.HostID)
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", r.ID, names[r.OrgID], channel, every(r.Kind), host, r.MinSeverity)
		}
		return w.Flush()
	})
}

func runRouteRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "route remove", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "route remove takes exactly one route id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a route id", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		r, err := st.Across().RouteAcrossOrganizations(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no route %d", id)
		}
		if err != nil {
			return err
		}
		if err := st.Org(r.OrgID).DeleteRoute(ctx, id); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed route %d\n", id)
		return nil
	})
}

// resolveChannelArg finds a channel by id or, failing that, by name -- the
// same rule hub.Service.ResolveChannel applies, spelled again here because
// the CLI's management commands read the store directly and never through
// Service.
func resolveChannelArg(ctx context.Context, org *store.OrgStore, idOrName string) (model.Channel, error) {
	if id, err := strconv.ParseInt(idOrName, 10, 64); err == nil {
		return org.ChannelByID(ctx, id)
	}
	return org.ChannelByName(ctx, idOrName)
}

// resolveHostArg finds a host by id or, failing that, by name -- the id
// order matters here for the same reason it does in runHostRemove.
func resolveHostArg(ctx context.Context, org *store.OrgStore, idOrName string) (model.Host, error) {
	h, err := org.HostByID(ctx, idOrName)
	if errors.Is(err, store.ErrNotFound) {
		h, err = org.HostByName(ctx, idOrName)
	}
	return h, err
}

// configJSON renders a channel's config as compact JSON for `channel list`.
// An encoding failure cannot happen for a map[string]string, but the zero
// value is a safe fallback all the same.
func configJSON(cfg map[string]string) string {
	b, err := json.Marshal(cfg)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// every renders an empty route filter as "*", the meaning ChannelsForEvent
// gives an empty kind or host_id: matches everything, not nothing.
func every(s string) string {
	if s == "" {
		return "*"
	}
	return s
}
