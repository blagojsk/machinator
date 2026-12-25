package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The management commands open the database directly instead of asking a
// running hub, so `machinator host add` works before the hub is started for
// the first time and while it is down.
//
// They are the operator's tool rather than a tenant's, which is why the ones
// that list read across organizations and print which organization each row
// belongs to, while the ones that create take --org and write through that
// organization's own handle.

// runHost routes `machinator host`. -h, --help and help ask for the group's
// own usage and answer it on stdout with exit 0, the way every leaf command's
// -h does; a bare `host` is a mistake in the invocation, so its usage goes to
// stderr with exit 2.
func runHost(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printHostUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printHostUsage(e.stdout)
		return nil
	case "add":
		return runHostAdd(ctx, e, args[1:])
	case "list":
		return runHostList(ctx, e, args[1:])
	case "remove":
		return runHostRemove(ctx, e, args[1:])
	case "rotate":
		return runHostRotate(ctx, e, args[1:])
	case "proxy":
		return runHostProxy(ctx, e, args[1:])
	case "tunnel":
		return runHostTunnel(ctx, e, args[1:])
	case "wildcard":
		return runHostWildcard(ctx, e, args[1:])
	case "ssh-trust":
		return runHostSSHTrust(ctx, e, args[1:])
	case "update":
		return runHostUpdate(ctx, e, args[1:])
	}
	return usagef(func() { printHostUsage(e.stderr) }, "%q is not a host subcommand", args[0])
}

// runToken routes `machinator token`. See runHost for how it answers -h,
// --help, help and a bare `token`.
func runToken(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printTokenUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printTokenUsage(e.stdout)
		return nil
	case "create":
		return runTokenCreate(ctx, e, args[1:])
	case "list":
		return runTokenList(ctx, e, args[1:])
	case "revoke":
		return runTokenRevoke(ctx, e, args[1:])
	case "rotate":
		return runTokenRotate(ctx, e, args[1:])
	}
	return usagef(func() { printTokenUsage(e.stderr) }, "%q is not a token subcommand", args[0])
}

// printHostUsage writes host's own usage: the subcommand summary and the same
// one-line descriptions printUsage lists for add, list and remove. Kept as its
// own function rather than filtered out of printUsage because host's usage
// error path needs it independently of the top-level one.
func printHostUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s host <add|list|remove|rotate|proxy|tunnel|wildcard|ssh-trust|update> ...\n", Program)
	fmt.Fprintf(w, "  %s host add NAME --org ORG      register an agent host and print its token\n", Program)
	fmt.Fprintf(w, "  %s host add NAME --ssh user@host[:port] --key PATH   register an SSH host\n", Program)
	fmt.Fprintf(w, "  %s host add NAME --org ORG --check   say whether it can be added, and add nothing\n", Program)
	fmt.Fprintf(w, "  %s host list\n", Program)
	fmt.Fprintf(w, "  %s host remove HOST             by id or by name\n", Program)
	fmt.Fprintf(w, "  %s host rotate HOST --org ORG   replace an agent host's token and print it\n", Program)
	fmt.Fprintf(w, "  %s host proxy enable|disable HOST ...   the proxy on that host, over a running hub\n", Program)
	fmt.Fprintf(w, "  %s host tunnel attach|detach HOST ...   reach a host with no public address\n", Program)
	fmt.Fprintf(w, "  %s host wildcard HOST <DOMAIN|->        instant addresses' wildcard, over a running hub\n", Program)
	fmt.Fprintf(w, "  %s host ssh-trust HOST          forget the pinned SSH host key\n", Program)
	fmt.Fprintf(w, "  %s host update HOST --version V --hub URL --token T   update its agent\n", Program)
}

// printTokenUsage is printHostUsage for token.
func printTokenUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s token <create|list|revoke|rotate> ...\n", Program)
	fmt.Fprintf(w, "  %s token create --name N --org ORG [--expires 30d]   create an API token and print it\n", Program)
	fmt.Fprintf(w, "  %s token list\n", Program)
	fmt.Fprintf(w, "  %s token revoke ID\n", Program)
	fmt.Fprintf(w, "  %s token rotate ID                       new secret, same name and scopes; old one revoked\n", Program)
}

func runHostAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host add", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	target := fs.String("ssh", "", "reach this host over SSH instead of with an agent: user@host[:port]")
	keyPath := fs.String("key", "", "private key the hub authenticates with, read from the hub's filesystem at connect time")
	check := fs.Bool("check", false, "say whether an agent host can be added, and add nothing")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host add takes exactly one host name")
	}
	if *target == "" && *keyPath != "" {
		return usagef(fs.Usage, "--key is for an SSH host; --ssh is missing")
	}
	if *check {
		if *target != "" {
			return usagef(fs.Usage, "--check is for an agent host; it cannot be given with --ssh")
		}
		return checkAgentHost(ctx, e, *dsn, *orgName, rest[0], fs.Usage)
	}
	if *target == "" {
		return addAgentHost(ctx, e, *dsn, *orgName, rest[0], fs.Usage)
	}
	return addSSHHost(ctx, e, *dsn, *orgName, rest[0], *target, *keyPath, fs.Usage)
}

// addAgentHost registers a host that will run the agent and connect out to
// the hub.
func addAgentHost(ctx context.Context, e env, dsn, orgName, name string, usage func()) error {
	return withStore(ctx, dsn, usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, orgName, usage)
		if err != nil {
			return err
		}
		host, secret, err := st.Org(org.ID).AddHost(ctx, name)
		if err != nil {
			return err
		}
		// The secret is printed here and nowhere again: the database keeps only
		// its SHA-256, so a host that loses it gets a new one.
		fmt.Fprintf(e.stdout, "host %s added to %s (id %s)\n", host.Name, org.Name, host.ID)
		fmt.Fprintf(e.stdout, "token: %s\n", secret)
		return nil
	})
}

// checkAgentHost says whether addAgentHost would succeed. It issues no token, so a script can ask before the step
// that shows one.
func checkAgentHost(ctx context.Context, e env, dsn, orgName, name string, usage func()) error {
	return withStore(ctx, dsn, usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, orgName, usage)
		if err != nil {
			return err
		}
		name, err := st.Org(org.ID).CheckHost(ctx, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "host %s can be added to %s\n", name, org.Name)
		return nil
	})
}

// runHostRotate gives an agent host a new token and ends the old one; the host, its history and alerts stay.
func runHostRotate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host rotate", "HOST [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host rotate takes exactly one host id or name")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		host, err := st.Org(org.ID).HostByID(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			host, err = st.Org(org.ID).HostByName(ctx, rest[0])
		}
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("host %q not found", rest[0])
		}
		if err != nil {
			return err
		}
		if host.Mode == model.ModeSSH {
			return fmt.Errorf("host %q is reached over SSH and has no token", rest[0])
		}
		secret, err := hub.New(st, hub.Config{}, nil).RotateHostToken(ctx, host, operatorActor())
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "host %s rotated in %s (id %s)\n", host.Name, org.Name, host.ID)
		fmt.Fprintf(e.stdout, "token: %s\n", secret)
		return nil
	})
}

// addSSHHost registers a host the hub connects out to. It shows no secret
// because there is none: the host presents nothing, and the hub's own key
// stays in the file it was pointed at. The remote host's public key is
// pinned by the poller on first contact, not here — this command records a
// host, it does not connect to one.
func addSSHHost(ctx context.Context, e env, dsn, orgName, name, target, keyPath string, usage func()) error {
	user, address, port, err := parseSSHTarget(target)
	if err != nil {
		return usagef(usage, "--ssh %q: %v", target, err)
	}
	if keyPath == "" {
		return usagef(usage, "--key is required for an SSH host")
	}
	// Made absolute here rather than at connect time: the hub reads this path
	// from wherever systemd started it, which is not where this command ran.
	keyPath, err = filepath.Abs(keyPath)
	if err != nil {
		return fmt.Errorf("--key %q: %w", keyPath, err)
	}
	if _, err := os.Stat(keyPath); err != nil {
		return fmt.Errorf("--key: %w", err)
	}
	return withStore(ctx, dsn, usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, orgName, usage)
		if err != nil {
			return err
		}
		host, err := st.Org(org.ID).AddSSHHost(ctx, name, user, address, port, keyPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "host %s added to %s (id %s), reached over SSH as %s@%s:%d\n",
			host.Name, org.Name, host.ID, host.SSHUser, host.SSHAddress, host.SSHPort)
		fmt.Fprintln(e.stdout, "its host key is pinned on the hub's first connection")
		return nil
	})
}

// parseSSHTarget splits user@host[:port] at the last "@", not the first: a
// user name may contain one -- an email address, or the machine@container
// form a local virtual-machine manager uses -- while a host name may not.
// An IPv6 address is written the way every other tool writes one, in
// brackets, which is also the only way a colon in the address can be told
// from the one before a port.
func parseSSHTarget(target string) (user, address string, port int, err error) {
	at := strings.LastIndex(target, "@")
	if at <= 0 || at == len(target)-1 {
		return "", "", 0, errors.New("expected user@host[:port]")
	}
	user, rest := target[:at], target[at+1:]
	if host, portText, err := net.SplitHostPort(rest); err == nil {
		n, err := strconv.Atoi(portText)
		if err != nil || n <= 0 || n > 65535 {
			return "", "", 0, fmt.Errorf("%q is not a port", portText)
		}
		return user, host, n, nil
	}
	return user, strings.Trim(rest, "[]"), sshDefaultPort, nil
}

// sshDefaultPort is what a target with no port of its own is reached on. It
// is the same 22 the column defaults to, spelled here so the record the CLI
// writes and the record a migration backfills are the same record.
const sshDefaultPort = 22

// runHostSSHTrust forgets an SSH host's pinned key, so the next connection
// accepts what the host presents and pins that instead. It is the one way
// out of a refused connection, and it is deliberately a person's decision:
// the hub cannot tell a reinstalled host from an impostor.
func runHostSSHTrust(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host ssh-trust", "HOST [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host ssh-trust takes exactly one host id or name")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		host, err := st.Across().HostAcrossOrganizations(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no host %q", rest[0])
		}
		if err != nil {
			return err
		}
		if host.Mode != model.ModeSSH {
			return fmt.Errorf("host %s is an agent host and has no SSH host key", host.Name)
		}
		if err := st.Org(host.OrgID).SetHostKey(ctx, host.ID, ""); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "forgot %s's SSH host key; the next connection pins what it presents\n", host.Name)
		return nil
	})
}

func runHostList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		hosts, err := st.Across().HostsAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		now := time.Now()
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tORG\tID\tMODE\tONLINE\tLAST SEEN")
		for _, h := range hosts {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
				h.Name, names[h.OrgID], h.ID, h.Mode, yesNo(h.Online), ago(now, h.LastSeen))
		}
		return w.Flush()
	})
}

func runHostRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host remove", "HOST [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host remove takes exactly one host id or name")
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		// Found across organizations, removed through the one that holds it:
		// the operator names a host the way `host list` printed it, and the
		// delete is still scoped to one tenant.
		host, err := st.Across().HostAcrossOrganizations(ctx, rest[0])
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no host %q", rest[0])
		}
		if err != nil {
			return err
		}
		if err := st.Org(host.OrgID).RemoveHost(ctx, host.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", host.Name)
		return nil
	})
}

func runTokenCreate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "token create", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	name := fs.String("name", "", "what the token is for, shown by token list")
	scopes := fs.String("scopes", "read", "comma-separated: read, act")
	expires := fs.String("expires", "", "when the token stops working: a duration (720h) or a day count (30d); empty means never")
	project := fs.String("project", "", "restrict the token to one project, by name; empty means every project")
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
	parsed, err := parseScopes(*scopes, fs.Usage)
	if err != nil {
		return err
	}
	expiresAt, err := parseExpiry(*expires, time.Now())
	if err != nil {
		return usagef(fs.Usage, "--expires: %v", err)
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		projectID := ""
		if *project != "" {
			p, err := st.Org(org.ID).ProjectByName(ctx, *project)
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no project %q in %s", *project, org.Name)
			}
			if err != nil {
				return err
			}
			projectID = p.ID
		}
		svc := hub.New(st, hub.Config{}, nil)
		token, secret, err := svc.CreateTokenAs(ctx, org.ID, operatorActor(), *name, parsed, expiresAt, projectID)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "token %s created in %s (id %d)\n", token.Name, org.Name, token.ID)
		if projectID != "" {
			fmt.Fprintf(e.stdout, "restricted to project %s\n", *project)
		}
		fmt.Fprintf(e.stdout, "token: %s\n", secret)
		return nil
	})
}

func runTokenList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "token list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		tokens, err := st.Across().TokensAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		now := time.Now()
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tORG\tNAME\tPROJECT\tSCOPES\tCLIENT\tCONSENTED BY\tCREATED\tLAST USED\tEXPIRES\tREVOKED")
		for _, t := range tokens {
			project := t.ProjectID
			if project == "" {
				project = "all"
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, names[t.OrgID], t.Name, project,
				joinScopes(t.Scopes), orDash(t.ClientName), orDash(t.ConsentedBy), ago(now, t.CreatedAt), ago(now, t.LastUsed), until(now, t.ExpiresAt), ago(now, t.RevokedAt))
		}
		return w.Flush()
	})
}

func runTokenRevoke(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "token revoke", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "token revoke takes exactly one token id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a token id", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		svc := hub.New(st, hub.Config{}, nil)
		err = svc.RevokeTokenAs(ctx, id, operatorActor())
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no token %d", id)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "revoked %d\n", id)
		return nil
	})
}

// runTokenRotate replaces a token's secret in place: same name, same scopes,
// same organization, the old row marked revoked once the new one exists. The
// old id keeps working as the name `token revoke` and `token rotate` take;
// the new secret gets a new id, the way a fresh CreateToken row always does.
func runTokenRotate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "token rotate", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "token rotate takes exactly one token id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a token id", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		svc := hub.New(st, hub.Config{}, nil)
		token, secret, err := svc.RotateTokenAs(ctx, id, operatorActor())
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no token %d", id)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "token %s rotated (new id %d, old id %d revoked)\n", token.Name, token.ID, id)
		fmt.Fprintf(e.stdout, "token: %s\n", secret)
		return nil
	})
}

// databaseFlag registers the flag every management command shares, so the flag,
// its variable and its help text are written once.
func databaseFlag(fs *flag.FlagSet) *string {
	return fs.String("database-url", envOr("MACHINATOR_DATABASE_URL", ""), "PostgreSQL URL (MACHINATOR_DATABASE_URL)")
}

// orgFlag registers the organization every command that creates something
// takes.
func orgFlag(fs *flag.FlagSet) *string {
	return fs.String("org", "", "organization name; required once there is more than one")
}

// organization turns --org into the organization to act in. A hub with one
// organization -- every hub upgraded from v0.1, which has only `default` --
// does not need to be told which, and one with several always does: guessing
// there would put a host in the wrong tenant.
func organization(ctx context.Context, st *store.Store, name string, usage func()) (model.Organization, error) {
	if name != "" {
		org, err := st.OrganizationByName(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			return model.Organization{}, fmt.Errorf("no organization %q", name)
		}
		return org, err
	}
	orgs, err := st.ListOrganizations(ctx)
	if err != nil {
		return model.Organization{}, err
	}
	if len(orgs) == 1 {
		return orgs[0], nil
	}
	return model.Organization{}, usagef(usage, "--org is required: the hub has %d organizations", len(orgs))
}

// organizationNames maps organization ids to names, for the tables that print
// a row per organization.
func organizationNames(ctx context.Context, st *store.Store) (map[string]string, error) {
	orgs, err := st.ListOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(orgs))
	for _, org := range orgs {
		names[org.ID] = org.Name
	}
	return names, nil
}

// withStore opens the database, runs one management command against it and
// closes it again. Ten seconds is the whole budget: these commands are typed at
// a prompt, so a database that is not answering should say so rather than hang.
func withStore(ctx context.Context, dsn string, usage func(), fn func(context.Context, *store.Store) error) error {
	return withStoreFor(ctx, dsn, 10*time.Second, usage, fn)
}

// withStoreFor is withStore for a command that may take longer than ten seconds, such as a rotation.
func withStoreFor(ctx context.Context, dsn string, limit time.Duration, usage func(),
	fn func(context.Context, *store.Store) error) error {
	if dsn == "" {
		return usagef(usage, "--database-url is required (or MACHINATOR_DATABASE_URL)")
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer st.Close()
	// The mode is a property of the installation and not of one invocation,
	// so `host add` refuses past a plan's limit exactly where the hub would.
	// The hub records what it started as, which is what makes that true for a
	// command typed without the variable in its environment -- a prompt in
	// another shell, a cron entry, an operator on a support call. The variable
	// still turns the mode on, for a database no hub has started against yet.
	hosted, err := st.HubHosted(ctx)
	if err != nil {
		return err
	}
	st.EnforcePlanLimits = hosted || hostedFromEnv()
	return fn(ctx, st)
}

// parseScopes turns "read,act" into scopes. An unknown word is a mistake in the
// invocation, and naming the two that exist is more use than repeating the one
// that does not.
func parseScopes(list string, usage func()) ([]model.Scope, error) {
	var scopes []model.Scope
	for _, field := range strings.Split(list, ",") {
		switch model.Scope(strings.TrimSpace(field)) {
		case model.ScopeRead:
			scopes = append(scopes, model.ScopeRead)
		case model.ScopeAct:
			scopes = append(scopes, model.ScopeAct)
		default:
			return nil, usagef(usage, "unknown scope %q: use read, act or read,act", strings.TrimSpace(field))
		}
	}
	if len(scopes) == 0 {
		return nil, usagef(usage, "--scopes cannot be empty")
	}
	return scopes, nil
}

func joinScopes(scopes []model.Scope) string {
	words := make([]string, len(scopes))
	for i, s := range scopes {
		words[i] = string(s)
	}
	return strings.Join(words, ",")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// ago renders an instant the way a table is read: how long ago it was, or
// "never" for a time that has not happened — a host that has never reported, a
// token that has never been presented.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// until is ago pointed the other way: how long until a future instant, or
// "never" for the zero time, which is what a token created without --expires
// carries. A time that has already passed reads "expired" rather than a
// negative count -- last_used sees the past in this table, expires_at only
// ever should not.
func until(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "expired"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	default:
		return fmt.Sprintf("in %dd", int(d.Hours()/24))
	}
}

// parseExpiry turns --expires's value into an absolute instant: a Go
// duration ("720h"), a day count ("30d"), or "" for never. It is
// hub.ParseSince with the sign reversed -- an expiry looks forward from now,
// where a since looks back from it -- and without since's RFC 3339 branch,
// which a token's lifetime has no use for.
func parseExpiry(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.ParseFloat(days, 64); err == nil {
			return now.Add(time.Duration(n * float64(24*time.Hour))), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			d = -d
		}
		return now.Add(d), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a duration or a day count", s)
}
