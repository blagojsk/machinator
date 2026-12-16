package cli

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/blagojsk/machinator/internal/model"
)

// The registry commands. Like project, env, app and source they open the
// database directly instead of asking a running hub. Only `registry add`
// needs the secrets key: it is the one that seals a password, and a listing
// and a delete never open one.
//
// There is deliberately no `registry show`. A git source has one, because a
// deploy key's public half is what an operator pastes into a repository and
// is not a secret; a registry has nothing of the kind -- the server and the
// username are already in the listing, and the password is shown to nobody
// after it is set.

// runRegistry routes `machinator registry`. See runHost for how it answers
// -h, --help, help and a bare `registry`.
func runRegistry(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printRegistryUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRegistryUsage(e.stdout)
		return nil
	case "add":
		return runRegistryAdd(ctx, e, args[1:])
	case "list":
		return runRegistryList(ctx, e, args[1:])
	case "remove":
		return runRegistryRemove(ctx, e, args[1:])
	}
	return usagef(func() { printRegistryUsage(e.stderr) }, "%q is not a registry subcommand", args[0])
}

func printRegistryUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s registry <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s registry add NAME --server S --username U --password P\n", Program)
	fmt.Fprintln(w, "      the password is sealed at rest and is never printed again")
	fmt.Fprintf(w, "  %s registry list\n", Program)
	fmt.Fprintf(w, "  %s registry remove NAME              refused while an application reaches an image with it\n", Program)
}

func runRegistryAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "registry add", "NAME --server S --username U --password P")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	server := fs.String("server", "", "the registry host, such as registry.example.com or ghcr.io; required")
	username := fs.String("username", "", "the username to log in with; required")
	password := fs.String("password", "", "the password or access token; required")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "registry add takes exactly one registry name")
	}
	cred := model.RegistryCredential{Server: *server, Username: *username, Password: *password}
	if !model.ValidRegistryServer(cred.Server) {
		return usagef(fs.Usage, "--server must be a registry host such as registry.example.com, with no scheme")
	}
	if !model.ValidRegistryUsername(cred.Username) {
		return usagef(fs.Usage, "--username must be a registry username")
	}
	if !cred.Valid() {
		return usagef(fs.Usage, "--password is required and may not contain a newline")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		reg, err := w.org.AddRegistry(ctx, rest[0], cred)
		if err != nil {
			return err
		}
		message := fmt.Sprintf("registry %s added by %s", reg.Name, cliActor)
		if err := w.sourceEvent(ctx, reg.Name, message); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "registry %s added (id %s)\n", reg.Name, reg.ID)
		fmt.Fprintf(e.stdout, "images a build host pushes go to %s\n",
			model.BuildImageRepository(reg.Server, reg.Username, "<application id>"))
		return nil
	})
}

func runRegistryList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "registry list", "[flags]")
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
		registries, err := w.org.ListRegistries(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tSERVER\tUSERNAME\tID")
		for _, r := range registries {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", r.Name, r.Server, r.Username, r.ID)
		}
		return out.Flush()
	})
}

func runRegistryRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "registry remove", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "registry remove takes exactly one registry id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		reg, err := w.registry(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteRegistry(ctx, reg.ID); err != nil {
			return err
		}
		if err := w.sourceEvent(ctx, reg.Name, fmt.Sprintf("registry %s removed by %s", reg.Name, cliActor)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", reg.Name)
		return nil
	})
}
