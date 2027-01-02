package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Cloud provisioning: creating a server at Hetzner Cloud or DigitalOcean
// with the agent installed by cloud-init, and deleting it again (the
// cloud-provisioning spec). Like every other command in this package, these
// open the database directly rather than asking a running hub -- and,
// because provisioning also reaches a cloud provider over the network, they
// work the same way whether or not a hub is up to poll the result.

// runCloud routes `machinator cloud`. See runHost for how it answers -h,
// --help, help and a bare `cloud`.
func runCloud(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printCloudUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printCloudUsage(e.stdout)
		return nil
	case "credential":
		return runCloudCredential(ctx, e, args[1:])
	case "server":
		return runCloudServerGroup(ctx, e, args[1:])
	case "options":
		return runCloudOptions(ctx, e, args[1:])
	}
	return usagef(func() { printCloudUsage(e.stderr) }, "%q is not a cloud subcommand", args[0])
}

// runCloudCredential routes `machinator cloud credential`.
func runCloudCredential(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printCloudCredentialUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printCloudCredentialUsage(e.stdout)
		return nil
	case "add":
		return runCloudCredentialAdd(ctx, e, args[1:])
	case "list":
		return runCloudCredentialList(ctx, e, args[1:])
	case "remove":
		return runCloudCredentialRemove(ctx, e, args[1:])
	}
	return usagef(func() { printCloudCredentialUsage(e.stderr) }, "%q is not a cloud credential subcommand", args[0])
}

// runCloudServerGroup routes `machinator cloud server`. Named with a
// "Group" suffix because runCloudServerAdd, runCloudServerList and
// runCloudServerRemove already carry the natural runCloudServer* name.
func runCloudServerGroup(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printCloudServerUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printCloudServerUsage(e.stdout)
		return nil
	case "add":
		return runCloudServerAdd(ctx, e, args[1:])
	case "list":
		return runCloudServerList(ctx, e, args[1:])
	case "remove":
		return runCloudServerRemove(ctx, e, args[1:])
	}
	return usagef(func() { printCloudServerUsage(e.stderr) }, "%q is not a cloud server subcommand", args[0])
}

func printCloudUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s cloud <credential|server|options> ...\n", Program)
	fmt.Fprintf(w, "  %s cloud credential add|list|remove ...   provider accounts, by their token\n", Program)
	fmt.Fprintf(w, "  %s cloud server add|list|remove ...       servers created at a provider\n", Program)
	fmt.Fprintf(w, "  %s cloud options --credential C            regions, sizes and images the provider offers\n", Program)
}

func printCloudCredentialUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s cloud credential <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s cloud credential add --provider hetzner|digitalocean --name N --token T\n", Program)
	fmt.Fprintf(w, "  %s cloud credential list\n", Program)
	fmt.Fprintf(w, "  %s cloud credential remove CREDENTIAL      by id or by name; never shows the token\n", Program)
}

func printCloudServerUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s cloud server <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s cloud server add --credential C --name N --region R --size S --image I\n", Program)
	fmt.Fprintln(w, "                     --public-url URL [--installer-url URL] [--github-token T]")
	fmt.Fprintln(w, "                     [--project P [--env E]]   place the server in a project and an environment")
	fmt.Fprintln(w, "                     add and remove read the provider token, so they need --secrets-key too")
	fmt.Fprintf(w, "  %s cloud server list\n", Program)
	fmt.Fprintf(w, "  %s cloud server remove SERVER              by id or by name; deletes it at the provider too\n", Program)
}

func runCloudCredentialAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud credential add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	provider := fs.String("provider", "", "hetzner or digitalocean; required")
	name := fs.String("name", "", "the credential's name, shown in place of its token everywhere; required")
	token := fs.String("token", "", "the provider account's own API token; required, shown nowhere again")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	cloudProvider := model.CloudProvider(*provider)
	if !cloudProvider.Valid() {
		return usagef(fs.Usage, "--provider is required: use hetzner or digitalocean")
	}
	if *name == "" {
		return usagef(fs.Usage, "--name is required")
	}
	if *token == "" {
		return usagef(fs.Usage, "--token is required")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		created, err := w.org.AddCloudCredential(ctx, cloudProvider, *name, *token)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "cloud credential %s (%s) added to %s (id %s)\n",
			created.Name, created.Provider, w.orgName, created.ID)
		return nil
	})
}

func runCloudCredentialList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud credential list", "[flags]")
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
		creds, err := w.org.ListCloudCredentials(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tPROVIDER\tID\tCREATED")
		for _, c := range creds {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", c.Name, c.Provider, c.ID, c.CreatedAt.Format("2006-01-02"))
		}
		return out.Flush()
	})
}

func runCloudCredentialRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud credential remove", "CREDENTIAL [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "cloud credential remove takes exactly one credential id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		cred, err := w.cloudCredential(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteCloudCredential(ctx, cred.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", cred.Name)
		return nil
	})
}

func runCloudServerAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud server add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	credential := fs.String("credential", "", "the cloud credential's id or name; required")
	name := fs.String("name", "", "the server's name, and the machinator host name it will report as; required")
	region := fs.String("region", "", "the provider's own region or location id, from cloud options; required")
	size := fs.String("size", "", "the provider's own server type or size id, from cloud options; required")
	image := fs.String("image", "", "the provider's own image id, from cloud options; required")
	publicURL := publicURLFlag(fs)
	installerURL := installerURLFlag(fs)
	githubToken := githubTokenFlag(fs)
	project := fs.String("project", "", "the project's id or name to place the server in")
	environment := fs.String("env", "", "the environment's id or name in --project")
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
	if *environment != "" && *project == "" {
		return usagef(fs.Usage, "--env needs --project")
	}
	if *credential == "" || *name == "" || *region == "" || *size == "" || *image == "" {
		return usagef(fs.Usage, "--credential, --name, --region, --size and --image are all required")
	}
	if *publicURL == "" {
		return usagef(fs.Usage, "--public-url is required (or MACHINATOR_HUB_PUBLIC_URL): "+
			"cloud-init has nowhere to tell the new agent to report to")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		projectID, environmentID, err := w.placement(ctx, *project, *environment)
		if err != nil {
			return err
		}
		cred, err := w.cloudCredential(ctx, *credential)
		if err != nil {
			return err
		}
		_, token, err := w.org.CloudCredentialToken(ctx, cred.ID)
		if err != nil {
			return err
		}
		provider, err := e.cloudProviders(cred.Provider, token)
		if err != nil {
			return err
		}
		created, err := w.provisionCloudServer(ctx, provider, cred, *name, *region, *size, *image,
			projectID, environmentID, *publicURL, *installerURL, *githubToken)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "cloud server %s provisioning at %s (id %s, host id %s)\n",
			created.Name, created.Provider, created.ID, created.HostID)
		return nil
	})
}

func runCloudServerList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud server list", "[flags]")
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
		servers, err := w.org.ListCloudServers(ctx)
		if err != nil {
			return err
		}
		projects, err := w.projectNames(ctx)
		if err != nil {
			return err
		}
		environments, err := w.environmentNames(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tPROVIDER\tSTATUS\tIPV4\tREGION\tSIZE\tID\tPLACEMENT")
		for _, s := range servers {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				s.Name, s.Provider, s.Status, orDash(s.IPv4), s.Region, s.Size, s.ID,
				placementOf(s, projects, environments))
		}
		return out.Flush()
	})
}

func runCloudServerRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud server remove", "SERVER [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "cloud server remove takes exactly one server id or name")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		deleted, err := w.deleteCloudServer(ctx, e.cloudProviders, rest[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s and its host\n", deleted.Name)
		return nil
	})
}

func runCloudOptions(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "cloud options", "--credential C [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	credential := fs.String("credential", "", "the cloud credential's id or name; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *credential == "" {
		return usagef(fs.Usage, "--credential is required")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		cred, err := w.cloudCredential(ctx, *credential)
		if err != nil {
			return err
		}
		_, token, err := w.org.CloudCredentialToken(ctx, cred.ID)
		if err != nil {
			return err
		}
		provider, err := e.cloudProviders(cred.Provider, token)
		if err != nil {
			return err
		}
		regions, sizes, images, err := provider.Options(ctx)
		if err != nil {
			return err
		}
		printOptions(e.stdout, "REGIONS", regions)
		printOptions(e.stdout, "SIZES", sizes)
		printOptions(e.stdout, "IMAGES", images)
		return nil
	})
}

// printOptions writes one of cloud options' three lists as a small table.
func printOptions(w io.Writer, heading string, opts []cloud.Option) {
	fmt.Fprintln(w, heading)
	out := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(out, "ID\tNAME")
	for _, o := range opts {
		fmt.Fprintf(out, "%s\t%s\n", o.ID, o.Name)
	}
	_ = out.Flush()
}

// cloudCredential resolves a credential by id or by name, the shape every
// other resolver in this package takes.
func (w *orgWork) cloudCredential(ctx context.Context, idOrName string) (model.CloudCredential, error) {
	cred, err := w.org.CloudCredentialByID(ctx, idOrName)
	if err == nil {
		return cred, nil
	}
	cred, err = w.org.CloudCredentialByName(ctx, idOrName)
	if err != nil {
		return model.CloudCredential{}, fmt.Errorf("no cloud credential %q in %s", idOrName, w.orgName)
	}
	return cred, nil
}

// cloudServer resolves a server by id or by name.
func (w *orgWork) cloudServer(ctx context.Context, idOrName string) (model.CloudServer, error) {
	srv, err := w.org.CloudServerByID(ctx, idOrName)
	if err == nil {
		return srv, nil
	}
	srv, err = w.org.CloudServerByName(ctx, idOrName)
	if err != nil {
		return model.CloudServer{}, fmt.Errorf("no cloud server %q in %s", idOrName, w.orgName)
	}
	return srv, nil
}

// placement resolves --project and --env to ids before anything is created. An environment is looked up inside the
// project, so another project's id is refused as an environment that is not in it.
func (w *orgWork) placement(ctx context.Context, project, environment string) (string, string, error) {
	if project == "" {
		return "", "", nil
	}
	p, err := w.project(ctx, project)
	if err != nil {
		return "", "", err
	}
	if environment == "" {
		return p.ID, "", nil
	}
	env, err := w.environment(ctx, p.ID, environment)
	if err != nil {
		return "", "", err
	}
	if env.ProjectID != p.ID {
		return "", "", fmt.Errorf("no environment %q in project %q", environment, p.Name)
	}
	return p.ID, env.ID, nil
}

// placementOf is "<project>/<environment>", the project alone, or "-".
func placementOf(s model.CloudServer, projects, environments map[string]string) string {
	project := projects[s.ProjectID]
	if s.ProjectID == "" || project == "" {
		return "-"
	}
	if env := environments[s.EnvironmentID]; env != "" {
		return project + "/" + env
	}
	return project
}

// provisionCloudServer is Service.ProvisionServer's flow, run directly
// against the store the way every command in this package reaches the
// database: create the host first, so its token exists to hand to
// cloud-init; ask the provider; store the row as "creating"; and, on a
// failure after that, undo what was created rather than leaving a host with
// nothing at the provider behind it, or a billed server nothing records.
func (w *orgWork) provisionCloudServer(ctx context.Context, provider cloud.Provider, cred model.CloudCredential,
	name, region, size, image, projectID, environmentID, publicURL, installerURL, githubToken string,
) (model.CloudServer, error) {
	host, hostToken, err := w.org.AddHost(ctx, name)
	if err != nil {
		return model.CloudServer{}, err
	}
	userData := cloud.CloudInit(installerURL, publicURL, hostToken, githubToken)

	created, err := provider.CreateServer(ctx, cloud.CreateRequest{
		Name: name, Region: region, Size: size, Image: image, UserData: userData,
	})
	if err != nil {
		if rmErr := w.org.RemoveHost(ctx, host.ID); rmErr != nil {
			return model.CloudServer{}, fmt.Errorf("%w (and could not remove host %s: %v)", err, host.Name, rmErr)
		}
		return model.CloudServer{}, err
	}

	stored, err := w.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: cred.Provider, Name: name,
		Region: region, Size: size, Image: image, HostID: host.ID,
		ProjectID: projectID, EnvironmentID: environmentID,
	})
	if err != nil {
		if delErr := provider.DeleteServer(ctx, created.ID); delErr != nil {
			err = fmt.Errorf("%w (and could not delete server %s at the provider: %v)", err, created.ID, delErr)
		}
		if rmErr := w.org.RemoveHost(ctx, host.ID); rmErr != nil {
			err = fmt.Errorf("%w (and could not remove host %s: %v)", err, host.Name, rmErr)
		}
		return model.CloudServer{}, err
	}
	if err := w.org.SetCloudServerProviderID(ctx, stored.ID, created.ID); err != nil {
		return model.CloudServer{}, err
	}
	stored.ProviderID = created.ID
	return stored, nil
}

// deleteCloudServer is Service.DeleteServer's flow, run directly against
// the store: ask the provider to delete it -- a 404 there is treated as
// already gone, the same as the ticker's own retry does -- remove the
// host it reported as, and mark the row deleted.
func (w *orgWork) deleteCloudServer(ctx context.Context, providers cloudProviderBuilder,
	idOrName string) (model.CloudServer, error) {
	srv, err := w.cloudServer(ctx, idOrName)
	if err != nil {
		return model.CloudServer{}, err
	}
	if err := w.org.SetCloudServerStatus(ctx, srv.ID, model.CloudServerDeleting, srv.IPv4); err != nil {
		return model.CloudServer{}, err
	}
	if err := w.deleteCloudServerAtProvider(ctx, providers, srv); err != nil {
		return model.CloudServer{}, err
	}
	if srv.HostID != "" {
		if err := w.org.RemoveHost(ctx, srv.HostID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return model.CloudServer{}, err
		}
	}
	if err := w.org.MarkCloudServerDeleted(ctx, srv.ID); err != nil {
		return model.CloudServer{}, err
	}
	srv.Status = model.CloudServerDeleted
	return srv, nil
}

// deleteCloudServerAtProvider asks srv's own provider to delete it. A
// server whose credential is gone, or that never got as far as the
// provider answering create, has nothing left to ask.
func (w *orgWork) deleteCloudServerAtProvider(ctx context.Context, providers cloudProviderBuilder,
	srv model.CloudServer) error {
	if srv.CredentialID == "" || srv.ProviderID == "" {
		return nil
	}
	cred, err := w.org.CloudCredentialByID(ctx, srv.CredentialID)
	if err != nil {
		return err
	}
	_, token, err := w.org.CloudCredentialToken(ctx, cred.ID)
	if err != nil {
		return err
	}
	provider, err := providers(cred.Provider, token)
	if err != nil {
		return err
	}
	if err := provider.DeleteServer(ctx, srv.ProviderID); err != nil {
		var cerr *cloud.Error
		if errors.As(err, &cerr) && cerr.Status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}

// cloudProviderBuilder is what env.cloudProviders is.
type cloudProviderBuilder = func(model.CloudProvider, string) (cloud.Provider, error)

// cloudProviderFor builds the real client for one provider account -- the
// same two constructors hub.Service's own default builds, over
// net/http.DefaultClient: these commands run once and exit, so there is no
// shared client to reuse the way a long-lived hub keeps one.
func cloudProviderFor(provider model.CloudProvider, token string) (cloud.Provider, error) {
	switch provider {
	case model.Hetzner:
		return cloud.NewHetzner(cloud.HetznerBaseURL, token, nil), nil
	case model.DigitalOcean:
		return cloud.NewDigitalOcean(cloud.DigitalOceanBaseURL, token, nil), nil
	}
	return nil, fmt.Errorf("%q is not a cloud provider", provider)
}

// publicURLFlag registers the hub's own externally reachable address: baked
// into cloud-init so a provisioned server's agent reports here, and read by
// the hosted mode's checkout to build the payment provider's webhook
// callback. One flag for both, so the two can never drift apart.
func publicURLFlag(fs *flag.FlagSet) *string {
	return fs.String("public-url", envOr("MACHINATOR_HUB_PUBLIC_URL", ""),
		"the hub's own URL, e.g. https://hub.example.com -- baked into a provisioned server's cloud-init and used to build checkout's webhook callback (MACHINATOR_HUB_PUBLIC_URL)")
}

// installerURLFlag registers where cloud-init fetches deploy/install.sh
// from.
func installerURLFlag(fs *flag.FlagSet) *string {
	return fs.String("installer-url", envOr("MACHINATOR_HUB_INSTALLER_URL", hub.DefaultInstallerURL),
		"where cloud-init fetches deploy/install.sh from (MACHINATOR_HUB_INSTALLER_URL)")
}

// githubTokenFlag registers the token the installer takes for a private
// repository, the same one `install.sh agent --github-token` reads.
func githubTokenFlag(fs *flag.FlagSet) *string {
	return fs.String("github-token", envOr("MACHINATOR_GITHUB_TOKEN", ""),
		"GitHub token for the releases API and for a provisioned server's installer, for a private repository or a higher rate limit (MACHINATOR_GITHUB_TOKEN)")
}
