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
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// runVar routes `machinator var`. See runHost for how it answers -h, --help,
// help and a bare `var`.
func runVar(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printVarUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printVarUsage(e.stdout)
		return nil
	case "set":
		return runVarSet(ctx, e, args[1:])
	case "list":
		return runVarList(ctx, e, args[1:])
	case "unset":
		return runVarUnset(ctx, e, args[1:])
	case "import":
		return runVarImport(ctx, e, args[1:])
	}
	return usagef(func() { printVarUsage(e.stderr) }, "%q is not a var subcommand", args[0])
}

// runSecrets routes `machinator secrets`, which today is rotation and
// nothing else.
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
	}
	return usagef(func() { printSecretsUsage(e.stderr) }, "%q is not a secrets subcommand", args[0])
}

func printVarUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s var <set|list|unset|import> ...\n", Program)
	fmt.Fprintf(w, "  %s var set NAME=VALUE --scope S [--id ID] [--secret] [--build-time]\n", Program)
	fmt.Fprintf(w, "  %s var list [--scope S] [--id ID]      a secret's value reads as %s\n", Program, model.Redacted)
	fmt.Fprintf(w, "  %s var unset ID\n", Program)
	fmt.Fprintf(w, "  %s var import --scope S [--id ID] --file .env\n", Program)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "--scope is organization, project, environment or application; --id names the")
	fmt.Fprintln(w, "project, environment or application for the last three.")
}

func printSecretsUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s secrets <rotate|status> ...\n", Program)
	fmt.Fprintf(w, "  %s secrets rotate                   a hub that keeps its data keys in the database: start,\n", Program)
	fmt.Fprintf(w, "                                      continue or finish the data key's rotation\n")
	fmt.Fprintf(w, "  %s secrets rotate --new-key K       a hub in direct mode: re-encrypt every sealed value under K\n", Program)
	fmt.Fprintf(w, "  %s secrets status                   the mode, the key's source and every row of secrets_keys\n", Program)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "In direct mode put the new key in MACHINATOR_SECRETS_KEY (or the key file) before the hub starts")
	fmt.Fprintln(w, "again, or it will not open the values. In wrapped mode the key file is not touched; replace it")
	fmt.Fprintln(w, "with the hub's --secrets-key-next-file.")
}

func runVarSet(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "var set", "NAME=VALUE [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	scope := scopeFlag(fs)
	scopeID := fs.String("id", "", "the project, environment or application the scope names")
	secret := fs.Bool("secret", false, "the value is never shown again once it is set")
	buildTime := fs.Bool("build-time", false, "needed while building, not only while running")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "var set takes exactly one NAME=VALUE")
	}
	name, value, ok := strings.Cut(rest[0], "=")
	if !ok {
		return usagef(fs.Usage, "%q is not NAME=VALUE", rest[0])
	}
	variableScope, err := parseScope(*scope, fs.Usage)
	if err != nil {
		return err
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		if err := w.checkScope(ctx, variableScope, *scopeID); err != nil {
			return err
		}
		if *buildTime {
			if err := model.CheckBuildVariable(name, false); err != nil {
				return err
			}
		}
		stored, err := w.org.SetVariable(ctx, model.Variable{
			Scope: variableScope, ScopeID: *scopeID, Name: name, Value: value,
			Secret: *secret, BuildTime: *buildTime,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "%s %s set at %s scope in %s (id %s)\n",
			variableWord(stored), stored.Name, stored.Scope, w.orgName, stored.ID)
		return nil
	})
}

func runVarList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "var list", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	scope := fs.String("scope", "", "limit to organization, project, environment or application")
	scopeID := fs.String("id", "", "limit to the project, environment or application with this id")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	var filter store.VariableFilter
	if *scope != "" {
		parsed, err := parseScope(*scope, fs.Usage)
		if err != nil {
			return err
		}
		filter.Scope = parsed
	}
	filter.ScopeID = *scopeID
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		vars, err := w.org.ListVariables(ctx, filter)
		if err != nil {
			return err
		}
		out := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(out, "NAME\tSCOPE\tSCOPE ID\tVALUE\tBUILD\tID")
		for _, v := range vars {
			fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\t%s\n",
				v.Name, v.Scope, orDash(v.ScopeID), v.Value, yesNo(v.BuildTime), v.ID)
		}
		return out.Flush()
	})
}

func runVarUnset(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "var unset", "ID [flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "var unset takes exactly one variable id")
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		v, err := w.org.VariableByID(ctx, rest[0])
		if err != nil {
			return fmt.Errorf("no variable %q in %s", rest[0], w.orgName)
		}
		if err := w.org.DeleteVariable(ctx, v.ID); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "unset %s\n", v.Name)
		return nil
	})
}

func runVarImport(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "var import", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	key := secretsKeyFlag(fs)
	scope := scopeFlag(fs)
	scopeID := fs.String("id", "", "the project, environment or application the scope names")
	file := fs.String("file", "", "a .env file to read; required")
	secret := fs.Bool("secret", false, "every value imported is a secret")
	buildTime := fs.Bool("build-time", false, "every value imported is needed at build time")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *file == "" {
		return usagef(fs.Usage, "--file is required")
	}
	variableScope, err := parseScope(*scope, fs.Usage)
	if err != nil {
		return err
	}
	// os.ReadFile rather than e.stdin: the flag names a path, and a command
	// that reads a file is not a command that reads the process's input.
	body, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	pairs, err := hub.ParseEnv(string(body))
	if err != nil {
		return err
	}
	return withSecrets(ctx, *dsn, key, *orgName, fs.Usage, func(ctx context.Context, w *orgWork) error {
		if err := w.checkScope(ctx, variableScope, *scopeID); err != nil {
			return err
		}
		if *buildTime {
			for _, pair := range pairs {
				if err := model.CheckBuildVariable(pair.Name, false); err != nil {
					return err
				}
			}
		}
		for _, pair := range pairs {
			_, err := w.org.SetVariable(ctx, model.Variable{
				Scope: variableScope, ScopeID: *scopeID, Name: pair.Name, Value: pair.Value,
				Secret: *secret, BuildTime: *buildTime,
			})
			if err != nil {
				return err
			}
		}
		fmt.Fprintf(e.stdout, "imported %d variables at %s scope in %s\n", len(pairs), variableScope, w.orgName)
		return nil
	})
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
	// Rotation is the one command that crosses organizations: it opens the store itself rather than going
	// through withSecrets' one-organization handle.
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
		if err := useKeys(ctx, st, keys, fs.Usage); err != nil {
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

// scopeFlag registers the scope a variable is written at.
func scopeFlag(fs *flag.FlagSet) *string {
	return fs.String("scope", string(model.OrganizationScope),
		"organization, project, environment or application")
}

// parseScope turns --scope into one. An unknown word is a mistake in the
// invocation, and naming the four is more use than repeating the one that
// does not exist.
func parseScope(s string, usage func()) (model.VariableScope, error) {
	scope := model.VariableScope(strings.TrimSpace(s))
	if !scope.Valid() {
		return "", usagef(usage, "unknown scope %q: use organization, project, environment or application", s)
	}
	return scope, nil
}

// withSecrets is withOrg plus the master key installed, which every variable
// command needs before it can read or write a single row.
func withSecrets(ctx context.Context, dsn string, key *secretsKeyArgs, orgName string, usage func(),
	fn func(context.Context, *orgWork) error) error {
	keys, err := key.resolve()
	if err != nil {
		return err
	}
	return withOrg(ctx, dsn, orgName, usage, func(ctx context.Context, w *orgWork) error {
		if err := useKeys(ctx, w.st, keys, usage); err != nil {
			return err
		}
		return fn(ctx, w)
	})
}

// checkScope refuses a variable on a project, environment or application that
// is not there -- the same check Service makes, made here because the CLI
// writes through the store directly.
func (w *orgWork) checkScope(ctx context.Context, scope model.VariableScope, scopeID string) error {
	var err error
	switch scope {
	case model.OrganizationScope:
		return nil
	case model.ProjectScope:
		_, err = w.org.ProjectByID(ctx, scopeID)
	case model.EnvironmentScope:
		_, err = w.org.EnvironmentByID(ctx, scopeID)
	case model.ApplicationScope:
		_, err = w.org.ApplicationByID(ctx, scopeID)
	}
	if err != nil {
		return fmt.Errorf("no %s %q in %s", scope, scopeID, w.orgName)
	}
	return nil
}

// variableWord is what the confirmation calls one, so an operator can see
// from the line whether the value is still readable.
func variableWord(v model.Variable) string {
	if v.Secret {
		return "secret"
	}
	return "variable"
}
