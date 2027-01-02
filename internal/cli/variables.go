package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// runSecrets routes `machinator secrets`. See runHost for how it answers -h, --help, help and a bare `secrets`.
func runSecrets(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printSecretsUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printSecretsUsage(e.stdout)
		return nil
	case "rotate":
		return runSecretsRotate(ctx, e, args[1:])
	case "status":
		return runSecretsStatus(ctx, e, args[1:])
	case "retire":
		return runSecretsRetire(ctx, e, args[1:])
	}
	return usagef(func() { printSecretsUsage(e.stderr) }, "%q is not a secrets subcommand", args[0])
}

func printSecretsUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s secrets <rotate|status|retire> ...\n", Program)
	fmt.Fprintf(w, "  %s secrets rotate                   a hub that keeps its data keys in the database: start,\n", Program)
	fmt.Fprintf(w, "                                      continue or finish the data key's rotation\n")
	fmt.Fprintf(w, "  %s secrets rotate --new-key K       a hub in direct mode: re-encrypt every sealed value under K\n", Program)
	fmt.Fprintf(w, "  %s secrets status                   the mode, the key's source and every row of secrets_keys\n", Program)
	fmt.Fprintf(w, "  %s secrets retire [--discard]       count what the key still seals, or discard it for good\n", Program)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "In direct mode put the new key in MACHINATOR_SECRETS_KEY (or the key file) before the hub starts")
	fmt.Fprintln(w, "again, or it will not open the values. In wrapped mode the key file is not touched; replace it")
	fmt.Fprintln(w, "with the hub's --secrets-key-next-file.")
}

func runSecretsRotate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "secrets rotate", "[flags]")
	dsn := databaseFlag(fs)
	key := secretsKeyFlag(fs)
	newKey := fs.String("new-key", "", "direct mode: the key to re-encrypt under, base64 of 32 bytes")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	keys, err := key.resolve()
	if err != nil {
		return err
	}
	// Rotation crosses organizations and may take long, so it has a limit of its own.
	return withStoreFor(ctx, *dsn, rotateLimit, fs.Usage, func(ctx context.Context, st *store.Store) error {
		wrapped, err := st.Wrapped(ctx)
		if err != nil {
			return err
		}
		switch {
		case wrapped && *newKey != "":
			return usagef(fs.Usage, "this hub keeps its data keys in the database; run secrets rotate without "+
				"--new-key, or replace the key file")
		case wrapped:
			if keys.env != "" {
				return usagef(fs.Usage, "remove MACHINATOR_SECRETS_KEY from the environment before rotating")
			}
			return runWrappedRotate(ctx, e, st, keys)
		case *newKey == "":
			return usagef(fs.Usage, "--new-key is required")
		}
		if err := useKeys(st, keys, fs.Usage); err != nil {
			return err
		}
		rotation, err := st.RotateSecretsKey(ctx, *newKey)
		if err != nil {
			return err
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		printRotation(e.stdout, names, rotation)
		fmt.Fprintf(e.stdout, "deleted %d recovery codes; each person makes new ones at /settings/security\n",
			rotation.RecoveryCodes)
		fmt.Fprintln(e.stdout, "set MACHINATOR_SECRETS_KEY to the new key before the hub starts again")
		return nil
	})
}

// runSecretsRetire counts what the secrets key seals, and with --discard empties it, so that the hub starts without
// one.
func runSecretsRetire(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "secrets retire", "[--discard]")
	dsn := databaseFlag(fs)
	discard := fs.Bool("discard", false, "discard every value the key seals, and the data keys; only a backup brings "+
		"them back. Stop the hub first")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStoreFor(ctx, *dsn, rotateLimit, fs.Usage, func(ctx context.Context, st *store.Store) error {
		var use store.KeyUse
		if *discard {
			use, err = st.RetireSecretsKey(ctx, operatorActor())
		} else {
			use, err = st.KeyUse(ctx)
		}
		if err != nil {
			return err
		}
		printKeyUse(e.stdout, use)
		switch {
		case *discard && use.Empty():
			fmt.Fprintln(e.stdout, "there was nothing to discard")
		case *discard:
			fmt.Fprintln(e.stdout, "all of it is discarded")
		default:
			fmt.Fprintln(e.stdout, "nothing was changed; --discard discards all of it")
		}
		fmt.Fprintf(e.stdout, "before the hub starts without a key, take these out of its settings: %s\n",
			strings.Join(keySettings, ", "))
		return nil
	})
}

// keySettings is what makes a hub read a key, or refuse to start without one.
var keySettings = []string{
	"MACHINATOR_SECRETS_KEY", "MACHINATOR_SECRETS_KEY_FILE", "MACHINATOR_SECRETS_KEY_NEXT_FILE",
	"MACHINATOR_HUB_SECRETS_ROTATE_EVERY", "MACHINATOR_HUB_REQUIRE_TWO_FACTOR",
}

// printKeyUse prints one line for each kind of thing the key seals.
func printKeyUse(w io.Writer, use store.KeyUse) {
	for _, c := range use.Values {
		fmt.Fprintf(w, "%d %s\n", c.Count, c.Kind)
	}
	fmt.Fprintf(w, "%d unconfirmed second factors\n%d recovery codes\n%d data keys\n", use.Unconfirmed,
		use.RecoveryCodes, use.DataKeys)
	if len(use.SecondFactors) > 0 {
		fmt.Fprintf(w, "second factors that are on, and have to be switched off first: %s\n",
			strings.Join(use.SecondFactors, ", "))
	}
}

// rotateLimit is how long `secrets rotate` may run: a pass re-encrypts every sealed row of the hub.
const rotateLimit = 30 * time.Minute

// runWrappedRotate advances the data key's rotation from this command, naming the command as who started it.
func runWrappedRotate(ctx context.Context, e env, st *store.Store, keys secretsKeys) error {
	if keys.file == nil {
		return store.ErrNoKeyFile
	}
	if err := st.UseKeyFiles(ctx, keys.file); err != nil {
		return err
	}
	record := func(ctx context.Context, orgID string, generation int, startedBy string) error {
		_, err := st.Org(orgID).AddEvent(ctx, model.Event{
			Kind: model.EventAction, Subject: "secrets key", Severity: model.Info, Actor: startedBy,
			Message: fmt.Sprintf("secrets re-encrypted under data key generation %d", generation),
		})
		return err
	}
	adv, err := st.AdvanceRotation(ctx, store.StartedByCLI, record)
	if errors.Is(err, store.ErrRotationRunning) {
		return err
	}
	names, nameErr := organizationNames(ctx, st)
	if nameErr != nil {
		return nameErr
	}
	switch {
	case adv.Started:
		fmt.Fprintf(e.stdout, "started data key generation %d\n", adv.Generation)
	default:
		fmt.Fprintf(e.stdout, "data key generation %d\n", adv.Generation)
	}
	printRotation(e.stdout, names, adv.Pass)
	if adv.Retired {
		fmt.Fprintln(e.stdout, "the previous key is retired")
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, "the previous key is retired 24 hours after the last row moved")
	return nil
}

// printRotation prints one pass as a table with a row per organization and the two summary lines.
func printRotation(w io.Writer, names map[string]string, rotation store.Rotation) {
	kinds := rotationKinds()
	total, skipped := make([]int, len(kinds)), make([]int, len(kinds))
	out := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	header := []string{"ORG"}
	for _, k := range kinds {
		header = append(header, k.column)
	}
	fmt.Fprintln(out, strings.Join(header, "\t"))
	for _, c := range rotation.Organizations {
		row := []string{names[c.OrgID]}
		for i, k := range kinds {
			done, skip := k.counts(c)
			row = append(row, rotated(done, skip))
			total[i] += done
			skipped[i] += skip
		}
		fmt.Fprintln(out, strings.Join(row, "\t"))
	}
	_ = out.Flush()
	fmt.Fprintf(w, "re-encrypted %s and %d second factors\n", rotationSummary(kinds, total), rotation.Users)
	fmt.Fprintf(w, "skipped %s and %d second factors, already under the new key\n",
		rotationSummary(kinds, skipped), rotation.SkippedUsers)
}

// runSecretsStatus prints the hub's secrets mode, where its key comes from and every row of secrets_keys.
func runSecretsStatus(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "secrets status", "[flags]")
	dsn := databaseFlag(fs)
	key := secretsKeyFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		wrapped, err := st.Wrapped(ctx)
		if err != nil {
			return err
		}
		mode := "direct"
		if wrapped {
			mode = "wrapped"
		}
		source := "none"
		switch {
		case *key.file != "":
			source = "file"
		case *key.env != "":
			source = "environment"
		}
		fmt.Fprintf(e.stdout, "mode: %s\nkey source: %s\n", mode, source)
		infos, err := st.KeyInfos(ctx)
		if err != nil {
			return err
		}
		stamp := func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.UTC().Format(time.RFC3339)
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "PURPOSE\tGENERATION\tSTATE\tCREATED\tSTARTED BY\tRESEALED\tRECORDED\tRETIRED")
		for _, k := range infos {
			by := k.StartedBy
			if by == "" {
				by = "-"
			}
			fmt.Fprintf(out, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", k.Purpose, k.Generation, k.State,
				stamp(&k.CreatedAt), by, stamp(k.ResealedAt), stamp(k.RecordedAt), stamp(k.RetiredAt))
		}
		if err := out.Flush(); err != nil {
			return err
		}
		for _, k := range infos {
			if k.LastError != "" {
				fmt.Fprintf(e.stdout, "last error (%s generation %d, %s): %s\n", k.Purpose, k.Generation,
					stamp(k.LastErrorAt), k.LastError)
			}
		}
		return nil
	})
}

// rotationKind is one organization column of a rotation as the command prints it: its heading, what a total of
// it is called, and where its counts are in one organization's share.
type rotationKind struct {
	column, noun string
	counts       func(store.RotationCount) (done, skipped int)
}

// rotationKinds lists the nine organization kinds in the order the store rotates them.
func rotationKinds() []rotationKind {
	return []rotationKind{
		{"VARIABLES", "variables", func(c store.RotationCount) (int, int) { return c.Variables, c.SkippedVariables }},
		{"CLOUD_CREDENTIALS", "cloud credentials",
			func(c store.RotationCount) (int, int) { return c.CloudCredentials, c.SkippedCloudCredentials }},
		{"GIT_SOURCES", "git sources", func(c store.RotationCount) (int, int) { return c.GitSources, c.SkippedGitSources }},
		{"REGISTRIES", "registries", func(c store.RotationCount) (int, int) { return c.Registries, c.SkippedRegistries }},
		{"TUNNEL_CREDENTIALS", "tunnel credentials",
			func(c store.RotationCount) (int, int) { return c.TunnelCredentials, c.SkippedTunnelCredentials }},
		{"DATABASES", "databases", func(c store.RotationCount) (int, int) { return c.Databases, c.SkippedDatabases }},
		{"STORAGE_TARGETS", "storage targets",
			func(c store.RotationCount) (int, int) { return c.StorageTargets, c.SkippedStorageTargets }},
		{"ENGINE_TARGETS", "engine targets",
			func(c store.RotationCount) (int, int) { return c.EngineTargets, c.SkippedEngineTargets }},
		{"HOOK_SECRETS", "hook secrets",
			func(c store.RotationCount) (int, int) { return c.HookSecrets, c.SkippedHookSecrets }},
	}
}

// rotationSummary renders totals as "1 variables, 2 cloud credentials, ... and 3 hook secrets".
func rotationSummary(kinds []rotationKind, totals []int) string {
	parts := make([]string, len(kinds))
	for i, k := range kinds {
		parts[i] = fmt.Sprintf("%d %s", totals[i], k.noun)
	}
	return strings.Join(parts, ", ")
}

// rotated renders one cell of the rotation table: the rows re-encrypted and,
// in brackets, the ones already under the new key.
func rotated(done, skipped int) string {
	return fmt.Sprintf("%d (%d skipped)", done, skipped)
}
