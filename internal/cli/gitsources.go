package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/api"
	"github.com/blagojsk/machinator/internal/model"
)

// The git source commands. Like project, env and app, they open the database
// directly instead of asking a running hub. Only `source add` needs the
// secrets key: it is the one that seals a configuration, and a listing, a
// public key and a delete never open one -- which is why the other three take
// no key and work on a hub that has none configured yet.

// runSource routes `machinator source`. See runHost for how it answers -h,
// --help, help and a bare `source`.
func runSource(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printSourceUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printSourceUsage(e.stdout)
		return nil
	case "add":
		return runSourceAdd(ctx, e, args[1:])
	case "list":
		return runSourceList(ctx, e, args[1:])
	case "show":
		return runSourceShow(ctx, e, args[1:])
	case "remove":
		return runSourceRemove(ctx, e, args[1:])
	}
	return usagef(func() { printSourceUsage(e.stderr) }, "%q is not a source subcommand", args[0])
}

func printSourceUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s source <add|list|show|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s source add NAME --kind deploy-key|github-app [flags]\n", Program)
	fmt.Fprintln(w, "      deploy-key prints the public key to add to the repository's deploy keys")
	fmt.Fprintln(w, "      github-app needs --app-id --installation-id --private-key --webhook-secret")
	fmt.Fprintf(w, "  %s source list\n", Program)
	fmt.Fprintf(w, "  %s source show NAME\n", Program)
	fmt.Fprintf(w, "  %s source remove NAME                refused while an application clones with it\n", Program)
}

// parseGitSourceKind maps the command line's hyphenated spelling onto the
// model's underscored kind. deploy-key is the default: it asks the operator
// for nothing, unlike a GitHub App.
func parseGitSourceKind(s string) (model.GitSourceKind, error) {
	switch s {
	case "deploy-key", "":
		return model.DeployKeySource, nil
	case "github-app":
		return model.GitHubAppSource, nil
	}
	return "", fmt.Errorf("unknown --kind %q: use deploy-key or github-app", s)
}

func runSourceAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "source add", "NAME --kind deploy-key|github-app [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	kindFlag := fs.String("kind", "deploy-key", "deploy-key or github-app")
	appID := fs.String("app-id", "", "the GitHub App's id; required for --kind github-app")
	installationID := fs.String("installation-id", "", "the installation id; required for --kind github-app")
	privateKeyFile := fs.String("private-key", "", "path to the PEM GitHub issued; required for --kind github-app")
	webhookSecret := fs.String("webhook-secret", "", "the secret push webhooks are signed with; required for the kind")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "source add takes exactly one git source name")
	}
	kind, err := parseGitSourceKind(*kindFlag)
	if err != nil {
		return usagef(fs.Usage, "%v", err)
	}

	var privateKeyPEM string
	if kind == model.GitHubAppSource {
		if !model.ValidGitHubID(*appID) {
			return usagef(fs.Usage, "--app-id must be a GitHub numeric id")
		}
		if !model.ValidGitHubID(*installationID) {
			return usagef(fs.Usage, "--installation-id must be a GitHub numeric id")
		}
		if *webhookSecret == "" {
			return usagef(fs.Usage, "--webhook-secret is required for --kind github-app")
		}
		if *privateKeyFile == "" {
			return usagef(fs.Usage, "--private-key is required for --kind github-app")
		}
		body, err := os.ReadFile(*privateKeyFile)
		if err != nil {
			return err
		}
		privateKeyPEM = string(body)
		if err := hub.ValidGitHubAppPrivateKey(privateKeyPEM); err != nil {
			return usagef(fs.Usage, "--private-key: %v", err)
		}
	}

	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		switch kind {
		case model.DeployKeySource:
			return addDeployKeySource(ctx, e, w, rest[0])
		case model.GitHubAppSource:
			return addGitHubAppSource(ctx, e, w, rest[0], *appID, *installationID, privateKeyPEM, *webhookSecret)
		}
		return fmt.Errorf("%q is not a git source kind", kind) // unreachable: parseGitSourceKind already refused this
	})
}

// addDeployKeySource generates an ed25519 keypair and stores it. Only the
// public half is ever printed back -- the one line an operator pastes into
// the repository's deploy keys.
func addDeployKeySource(ctx context.Context, e env, w *orgWork, name string) error {
	private, public, err := hub.NewDeployKey("machinator " + name)
	if err != nil {
		return err
	}
	src, err := w.org.AddGitSource(ctx, model.DeployKeySource, name,
		model.GitSourceConfig{PrivateKey: private}, public)
	if err != nil {
		return err
	}
	message := fmt.Sprintf("deploy key source %s added by %s", src.Name, cliActor)
	if err := w.sourceEvent(ctx, src.Name, message); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "git source %s added (id %s)\n", src.Name, src.ID)
	fmt.Fprintf(e.stdout, "public key: %s\n", src.PublicKey)
	fmt.Fprintln(e.stdout, "add it to the repository's deploy keys")
	return nil
}

// addGitHubAppSource stores a GitHub App installation. Neither the private
// key nor the webhook secret is ever printed back; what an operator needs
// next is the path GitHub's push webhook posts to.
func addGitHubAppSource(ctx context.Context, e env, w *orgWork,
	name, appID, installationID, privateKeyPEM, webhookSecret string) error {
	src, err := w.org.AddGitSource(ctx, model.GitHubAppSource, name, model.GitSourceConfig{
		AppID:          appID,
		InstallationID: installationID,
		AppPrivateKey:  privateKeyPEM,
		WebhookSecret:  webhookSecret,
	}, "")
	if err != nil {
		return err
	}
	message := fmt.Sprintf("github app source %s added by %s", src.Name, cliActor)
	if err := w.sourceEvent(ctx, src.Name, message); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "git source %s added (id %s)\n", src.Name, src.ID)
	fmt.Fprintf(e.stdout, "webhook: POST %s%s\n", api.GitHubHookPath, src.ID)
	return nil
}

func runSourceList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "source list", "[flags]")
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
		sources, err := w.org.ListGitSources(ctx)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tKIND\tID\tPUBLIC KEY")
		for _, s := range sources {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", s.Name, s.Kind, s.ID, orDash(s.PublicKey))
		}
		return out.Flush()
	})
}

func runSourceShow(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "source show", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "source show takes exactly one git source id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		src, err := w.gitSource(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.sourceEvent(ctx, src.Name, fmt.Sprintf("public key of %s shown by %s", src.Name, cliActor)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "name: %s\n", src.Name)
		fmt.Fprintf(e.stdout, "kind: %s\n", src.Kind)
		fmt.Fprintf(e.stdout, "id: %s\n", src.ID)
		fmt.Fprintf(e.stdout, "created: %s\n", src.CreatedAt.Format(time.RFC3339))
		if src.Kind == model.DeployKeySource {
			fmt.Fprintf(e.stdout, "public key: %s\n", src.PublicKey)
		}
		return nil
	})
}

func runSourceRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "source remove", "NAME [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "source remove takes exactly one git source id or name")
	}
	return withOrg(ctx, *dsn, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		src, err := w.gitSource(ctx, rest[0])
		if err != nil {
			return err
		}
		if err := w.org.DeleteGitSource(ctx, src.ID); err != nil {
			return err
		}
		if err := w.sourceEvent(ctx, src.Name, fmt.Sprintf("git source %s removed by %s", src.Name, cliActor)); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", src.Name)
		return nil
	})
}

// sourceEvent writes the action event every git source write leaves, naming
// cli as the actor.
func (w *orgWork) sourceEvent(ctx context.Context, subject, message string) error {
	_, err := w.org.AddEvent(ctx, model.Event{
		Kind: model.EventAction, Subject: subject, Message: message, Severity: model.Info, Actor: cliActor,
	})
	return err
}
