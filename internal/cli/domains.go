package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/model"
)

// The proxy commands: an application's domains, and the proxy on a host that
// serves them. Like cleanup, these reach a running hub over --hub and
// --token instead of opening the database: setting a domain or turning a
// proxy on sends the host a command through the hub's in-memory broker, and
// there is no direct-to-database shortcut for that.

// runAppDomain routes `machinator app domain`. See runHost for how it
// answers -h, --help, help and a bare `domain`.
func runAppDomain(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printAppDomainUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAppDomainUsage(e.stdout)
		return nil
	case "add":
		return runAppDomainAdd(ctx, e, args[1:])
	case "list":
		return runAppDomainList(ctx, e, args[1:])
	case "remove":
		return runAppDomainRemove(ctx, e, args[1:])
	}
	return usagef(func() { printAppDomainUsage(e.stderr) }, "%q is not a domain subcommand", args[0])
}

// printAppDomainUsage writes domain's own usage: the subcommand summary and
// one line each for add, list and remove.
func printAppDomainUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s app domain <add|list|remove> --project P --env E --app A ...\n", Program)
	fmt.Fprintf(w, "  %s app domain add DOMAIN --project P --env E --app A --host H\n", Program)
	fmt.Fprintf(w, "      [--service S] [--port N] [--primary] [--redirect-to D] [--no-tls]\n")
	fmt.Fprintf(w, "  %s app domain list --project P --env E --app A\n", Program)
	fmt.Fprintf(w, "  %s app domain remove DOMAIN --project P --env E --app A    DOMAIN by id or by name\n", Program)
}

// runHostProxy routes `machinator host proxy`. See runHost for how it
// answers -h, --help, help and a bare `proxy`.
func runHostProxy(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printHostProxyUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printHostProxyUsage(e.stdout)
		return nil
	case "enable":
		return runHostProxyEnable(ctx, e, args[1:])
	case "disable":
		return runHostProxyDisable(ctx, e, args[1:])
	}
	return usagef(func() { printHostProxyUsage(e.stderr) }, "%q is not a proxy subcommand", args[0])
}

// printHostProxyUsage writes proxy's own usage: the subcommand summary and
// one line each for enable and disable.
func printHostProxyUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s host proxy <enable|disable> HOST ...\n", Program)
	fmt.Fprintf(w, "  %s host proxy enable HOST [--email you@example.com]\n", Program)
	fmt.Fprintf(w, "  %s host proxy disable HOST\n", Program)
}

func runAppDomainAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app domain add", "DOMAIN [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	app := fs.String("app", "", "the application's id or name; required")
	host := fs.String("host", "", "the host to serve the domain on, by id or name; required")
	service := fs.String("service", "", "the compose service the domain is proxied to; default the application's name")
	port := fs.Int("port", 0, "the port that service listens on")
	primary := fs.Bool("primary", false, "mark this the application's primary domain")
	redirectTo := fs.String("redirect-to", "", "another of the application's domains this one redirects to, by id or name")
	noTLS := fs.Bool("no-tls", false, "serve without a certificate; without this flag the hub's default (on) applies")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app domain add takes exactly one domain")
	}
	if *project == "" || *envName == "" || *app == "" || *host == "" {
		return usagef(fs.Usage, "--project, --env, --app and --host are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	body := map[string]any{
		"domain":      rest[0],
		"host":        *host,
		"service":     *service,
		"port":        *port,
		"primary":     *primary,
		"redirect_to": *redirectTo,
	}
	if *noTLS {
		body["tls"] = false
	}
	var created model.Domain
	path := domainsPath(*project, *envName, *app) + "/domains"
	if err := client.call(ctx, http.MethodPost, path, body, &created); err != nil {
		return err
	}
	if created.RedirectTo != "" {
		fmt.Fprintf(e.stdout, "domain %s added on %s, redirecting to %s\n", created.Domain, *host, *redirectTo)
		return nil
	}
	fmt.Fprintf(e.stdout, "domain %s added on %s, proxying to %s:%d\n",
		created.Domain, *host, created.Service, created.Port)
	return nil
}

func runAppDomainList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app domain list", "[flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	app := fs.String("app", "", "the application's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *project == "" || *envName == "" || *app == "" {
		return usagef(fs.Usage, "--project, --env and --app are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	var domains []model.Domain
	path := domainsPath(*project, *envName, *app) + "/domains"
	if err := client.call(ctx, http.MethodGet, path, nil, &domains); err != nil {
		return err
	}
	hosts, err := hostNamesOverHub(ctx, client)
	if err != nil {
		return err
	}
	byID := make(map[string]string, len(domains))
	for _, d := range domains {
		byID[d.ID] = d.Domain
	}
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "DOMAIN\tHOST\tSERVICE\tPORT\tSERVED\tREDIRECT TO\tPRIMARY")
	for _, d := range domains {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.Domain, orDash(hosts[d.HostID]), orDash(d.Service),
			portCell(d.Port), servedCell(d), redirectCell(d, byID), yesNo(d.Primary))
	}
	return w.Flush()
}

func runAppDomainRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "app domain remove", "DOMAIN [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	project := fs.String("project", "", "the project's id or name; required")
	envName := fs.String("env", "", "the environment's id or name inside that project; required")
	app := fs.String("app", "", "the application's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "app domain remove takes exactly one domain, by id or by name")
	}
	if *project == "" || *envName == "" || *app == "" {
		return usagef(fs.Usage, "--project, --env and --app are required")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}

	path := domainsPath(*project, *envName, *app) + "/domains/" + url.PathEscape(rest[0])
	if err := client.call(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed %s\n", rest[0])
	return nil
}

func runHostProxyEnable(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host proxy enable", "HOST [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	email := fs.String("email", "", "the address a certificate authority is given for the account")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host proxy enable takes exactly one host id or name")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	return setHostProxy(ctx, e, client, rest[0], map[string]any{"enabled": true, "email": *email})
}

func runHostProxyDisable(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host proxy disable", "HOST [flags]")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "host proxy disable takes exactly one host id or name")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	return setHostProxy(ctx, e, client, rest[0], map[string]any{"enabled": false})
}

// wildcardBody is both what `host wildcard` sends and what it decodes the
// hub's answer into: the one field GET and POST /api/hosts/{host}/wildcard
// share.
type wildcardBody struct {
	Domain string `json:"domain"`
}

// runHostWildcard implements `machinator host wildcard HOST <DOMAIN|->`: the
// wildcard domain a host answers instant addresses under, set to DOMAIN or
// cleared by "-", over a running hub exactly as `host proxy` is.
func runHostWildcard(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "host wildcard", "HOST <DOMAIN|->")
	hubURL := hubURLFlag(fs)
	token := apiTokenFlag(fs)
	timeout := timeoutFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 2 {
		return usagef(fs.Usage, "host wildcard takes exactly a host and a domain, or - to clear it")
	}
	client, err := withRemoteClient(*hubURL, *token, *timeout, fs.Usage)
	if err != nil {
		return err
	}
	domain := rest[1]
	if domain == "-" {
		domain = ""
	}
	var got wildcardBody
	path := "/api/hosts/" + url.PathEscape(rest[0]) + "/wildcard"
	if err := client.call(ctx, http.MethodPost, path, wildcardBody{Domain: domain}, &got); err != nil {
		return err
	}
	if got.Domain == "" {
		fmt.Fprintf(e.stdout, "wildcard domain on %s cleared\n", rest[0])
		return nil
	}
	fmt.Fprintf(e.stdout, "wildcard domain on %s set to %s\n", rest[0], got.Domain)
	return nil
}

// setHostProxy is enable and disable: the same request and the same printed
// state, differing only in the body. It answers with the state as it now
// reads, not with an outcome -- the host is being sent its route set as this
// returns, and how that went arrives as a proxy_configured or proxy_failed
// event rather than in this command's exit code.
func setHostProxy(ctx context.Context, e env, client *remoteClient, host string, body map[string]any) error {
	var state model.ProxyState
	path := "/api/hosts/" + url.PathEscape(host) + "/proxy"
	if err := client.call(ctx, http.MethodPost, path, body, &state); err != nil {
		return err
	}
	onOff := "off"
	if state.Enabled {
		onOff = "on"
	}
	fmt.Fprintf(e.stdout, "proxy on %s is %s, email %s, %d route(s)\n",
		host, onOff, orDash(state.Email), len(state.Routes))
	fmt.Fprintln(e.stdout, "the host is being configured now; how it went arrives as a")
	fmt.Fprintln(e.stdout, "proxy_configured or proxy_failed event")
	return nil
}

// domainsPath is the path an application's domains hang off, without the
// trailing "/domains" or "/domains/{id}" a caller appends: every domain
// endpoint shares it, and every segment is a caller-supplied name or id
// escaped the way a unit or container name never needs to be, because it
// goes into a URL and never a shell.
func domainsPath(project, env, app string) string {
	return "/api/projects/" + url.PathEscape(project) +
		"/environments/" + url.PathEscape(env) +
		"/applications/" + url.PathEscape(app)
}

// hostNamesOverHub maps host ids to names for every host the token can see,
// the way cleanupHosts reads a hub's hosts for cleanup list -- but keyed by
// id, since a domain row carries a host id and a table cell wants the name.
func hostNamesOverHub(ctx context.Context, client *remoteClient) (map[string]string, error) {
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

// servedCell is what the host actually serves the domain over, not only what
// the row asks for: a name no certificate authority could answer a challenge
// for is served plain however its tls flag reads, and a listing that said
// "https" for one would be describing a row rather than a site.
func servedCell(d model.Domain) string {
	if model.ServeTLS(d.Domain, d.TLS) {
		return "https"
	}
	return "http"
}

// portCell is a domain's port for a table cell: "-" for 0, which is what a
// redirect domain carries, and the number otherwise.
func portCell(port int) string {
	if port == 0 {
		return "-"
	}
	return strconv.Itoa(port)
}

// redirectCell is a domain's redirect target for a table cell: "-" for a
// proxied domain, and the target's own domain name for a redirect, resolved
// from the same listing rather than a second request.
func redirectCell(d model.Domain, byID map[string]string) string {
	if d.RedirectTo == "" {
		return "-"
	}
	if name, ok := byID[d.RedirectTo]; ok {
		return name
	}
	return d.RedirectTo
}
