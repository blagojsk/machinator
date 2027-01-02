// Package cli implements the machinator command line: subcommand dispatch,
// configuration from flags and environment, and process exit codes.
//
// Run takes its streams as parameters so tests drive it with buffers. It is
// the only place besides main.go that may touch the process's streams.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
)

// Program is the name the binary was invoked by; main sets it so usage and
// messages match what the user typed.
var Program = "machinator"

// Exit codes follow the Unix convention: 1 for a failure while running,
// 2 for a mistake in how the command was invoked.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// env is the streams a command writes to. Every command takes them from here
// instead of reaching for os.Stdout, which is what lets a test drive the whole
// command line in-process.
type env struct {
	// stdin is read by no command today. It is carried anyway so that the one
	// that eventually needs input takes it from here rather than from os.
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	// cloudProviders builds the client for one cloud provider account, the seam a test hands a fake.
	cloudProviders cloudProviderBuilder
}

// defaultEnv is the one env built outside a test: the process's streams and the real provider clients.
func defaultEnv(stdin io.Reader, stdout, stderr io.Writer) env {
	return env{stdin: stdin, stdout: stdout, stderr: stderr, cloudProviders: cloudProviderFor}
}

// Run executes the command line (arguments without the program name) and
// returns the process exit code.
//
// It is the one entry point that installs a signal handler: SIGINT and SIGTERM
// cancel the context the long-running commands serve under, so stopping the hub
// or the agent is an ordinary shutdown rather than a killed process. Tests call
// the unexported run with a context they cancel themselves.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, args, stdin, stdout, stderr)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runWith(ctx, defaultEnv(stdin, stdout, stderr), args)
}

// runWith is run over an env a test has built.
func runWith(ctx context.Context, e env, args []string) int {
	stderr := e.stderr
	err := dispatch(ctx, e, args)
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		// -h: the FlagSet has already written the usage, and asking for it is
		// not a mistake.
		return exitOK
	}
	var ue *usageError
	if errors.As(err, &ue) {
		// A usageError with no message is one the FlagSet has already reported;
		// printing here as well would print it twice.
		if ue.msg != "" {
			fmt.Fprintf(stderr, "%s: %s\n", Program, ue.msg)
			if ue.usage != nil {
				ue.usage()
			}
		}
		return exitUsage
	}
	fmt.Fprintf(stderr, "%s: %v\n", Program, previewSentence(err))
	return exitError
}

// dispatch routes one command line. Every command is a run* function; the
// switch here is the whole of the dispatch, so a new command is a new function
// and one case.
func dispatch(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		return usagef(func() { printUsage(e.stderr) }, "no command given")
	}
	switch args[0] {
	case "help", "-h", "--help":
		printUsage(e.stdout)
		return nil
	case "version", "--version":
		fmt.Fprintln(e.stdout, Program, version)
		return nil
	case "hub":
		// "hub update" is a one-shot admin command, not a flag of the
		// server; everything else about `hub` is unchanged, flags and all,
		// which is why this is the only line intercepted here rather than a
		// third case inside runHub's own flag parsing.
		if len(args) > 1 && args[1] == "update" {
			return runHubUpdate(ctx, e, args[2:])
		}
		if len(args) > 1 {
			switch args[1] {
			case "migrate":
				return runHubMigrate(ctx, e, args[2:])
			case "backup":
				return runHubBackup(ctx, e, args[2:])
			case "restore":
				return runHubRestore(ctx, e, args[2:])
			case "restore-drill":
				return runHubRestoreDrill(ctx, e, args[2:])
			}
		}
		return runHub(ctx, e, args[1:])
	case "agent":
		return runAgent(ctx, e, args[1:])
	case "docker-proxy":
		return runDockerProxy(ctx, e, args[1:])
	case "org":
		return runOrg(ctx, e, args[1:])
	case "user":
		return runUser(ctx, e, args[1:])
	case "admin":
		return runAdmin(ctx, e, args[1:])
	case "host":
		return runHost(ctx, e, args[1:])
	case "token":
		return runToken(ctx, e, args[1:])
	case "fleet":
		return runFleet(ctx, e, args[1:])
	case "channel":
		return runChannel(ctx, e, args[1:])
	case "route":
		return runRoute(ctx, e, args[1:])
	case "snooze":
		return runSnooze(ctx, e, args[1:])
	case "project":
		return runProject(ctx, e, args[1:])
	case "env":
		return runEnv(ctx, e, args[1:])
	case "app":
		return runApp(ctx, e, args[1:])
	case "source":
		return runSource(ctx, e, args[1:])
	case "registry":
		return runRegistry(ctx, e, args[1:])
	case "tag":
		return runTag(ctx, e, args[1:])
	case "var":
		return runVar(ctx, e, args[1:])
	case "secrets":
		return runSecrets(ctx, e, args[1:])
	case "events":
		return runEvents(ctx, e, args[1:])
	case "status-page":
		return runStatusPage(ctx, e, args[1:])
	case "plan":
		return runPlan(ctx, e, args[1:])
	case "tunnel":
		return runTunnel(ctx, e, args[1:])
	case "cloud":
		return runCloud(ctx, e, args[1:])
	case "rule":
		return runRule(ctx, e, args[1:])
	case "cleanup":
		return runCleanup(ctx, e, args[1:])
	case "db":
		return runDB(ctx, e, args[1:])
	case "storage":
		return runStorage(ctx, e, args[1:])
	case "runbook":
		return runRunbook(ctx, e, args[1:])
	case "remote":
		return runRemote(ctx, e, args[1:])
	}
	return usagef(func() { printUsage(e.stderr) }, "%q is not a %s command", args[0], Program)
}

// usageError is a mistake in how the command was invoked: it exits 2 and prints
// a one-line message followed by the command's usage. A failure while running
// the command is a plain error and exits 1.
type usageError struct {
	msg   string // "" when the FlagSet has already written the message
	usage func() // nil when there is no usage to add
}

func (e *usageError) Error() string { return e.msg }

// usagef builds a usageError. usage is the FlagSet's own Usage func, so the
// message is followed by the flags of the command that was actually typed.
func usagef(usage func(), format string, a ...any) error {
	return &usageError{msg: fmt.Sprintf(format, a...), usage: usage}
}

// newFlagSet returns the FlagSet for one command. ContinueOnError rather than
// ExitOnError because flag's own exit would take the process down from under a
// test, and the output goes to the stderr the caller was given for the same
// reason.
func newFlagSet(w io.Writer, name, operands string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(w)
	fs.Usage = func() {
		fmt.Fprintln(w, strings.TrimSpace("Usage: "+Program+" "+name+" "+operands))
		hideEnvironment(fs)
		fs.PrintDefaults()
	}
	return fs
}

// envName matches the variable a flag's usage names.
var envName = regexp.MustCompile(`MACHINATOR_[A-Z0-9_]+`)

// hideEnvironment keeps PrintDefaults from showing a value that came from the environment: envOr makes the variable
// the flag's default, and a usage text is no place for a database password or a token. All of them are hidden, not a
// list of the secret ones, so that a new secret needs no entry anywhere.
func hideEnvironment(fs *flag.FlagSet) {
	fs.VisitAll(func(f *flag.Flag) {
		g, ok := f.Value.(flag.Getter)
		if !ok {
			return
		}
		if _, isString := g.Get().(string); !isString {
			return
		}
		for _, key := range envName.FindAllString(f.Usage, -1) {
			if v, ok := os.LookupEnv(key); ok && v == f.DefValue {
				f.DefValue = ""
			}
		}
	})
}

// parseArgs parses flags and positional arguments in any order and returns the
// positionals.
//
// flag.FlagSet stops at the first argument that is not a flag, which would make
// `host add web-1 --database-url URL` a command with an unparsed flag. So
// the parse runs in a loop: whatever it stopped at becomes a positional and the
// rest goes round again. A bare "--" ends flag parsing, as it does everywhere
// else, which is how a positional that starts with a dash is passed.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var afterTerminator []string
	for i, a := range args {
		if a == "--" {
			afterTerminator = args[i+1:]
			args = args[:i]
			break
		}
	}
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			// Parse has written the message and the usage to the FlagSet's
			// output already; the error carries no message of its own.
			return nil, &usageError{}
		}
		args = fs.Args()
		if len(args) == 0 {
			return append(positional, afterTerminator...), nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

// envOr is the default of a flag that has an environment variable: the variable
// when it is set, the built-in default otherwise. Making it the flag's default
// is what makes the flag win without a single if — a flag that was given
// overwrites whatever the variable put there.
//
// LookupEnv rather than Getenv because a variable set to nothing means
// something here: MACHINATOR_AGENT_DOCKER="" disables the Docker collector.
func envOr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

// envDuration is envOr for a duration. A variable that does not parse is a
// mistake in how the command was invoked, not a failure while running it.
func envDuration(key string, def time.Duration) (time.Duration, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, usagef(nil, "%s: %v", key, err)
	}
	return d, nil
}

// envBool is envOr for a switch: unset or empty is false, "true" is true, and anything else is a mistake in how
// the command was invoked.
func envBool(key string) (bool, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, usagef(nil, "%s: %v", key, err)
	}
	return b, nil
}

// envFloat is envOr for a number.
func envFloat(key string, def float64) (float64, error) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, usagef(nil, "%s: %v", key, err)
	}
	return f, nil
}

// newLogger builds the handler every package below logs through. It writes to
// the stderr the command was given, so a test reads the hub's log the same way
// it reads its output.
func newLogger(w io.Writer, level string) (*slog.Logger, error) {
	var l slog.Level
	switch strings.ToLower(level) {
	case "debug":
		l = slog.LevelDebug
	case "info":
		l = slog.LevelInfo
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		return nil, fmt.Errorf("unknown log level %q: use debug, info, warn or error", level)
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: l})), nil
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "%s: application monitoring for a VPS fleet\n", Program)
	fmt.Fprintln(w, "It only monitors: a command that would change a host or a provider is refused.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintf(w, "  %s hub [flags]                  serve the API, MCP endpoint and dashboard\n", Program)
	fmt.Fprintf(w, "  %s hub update [--version V]      binary installs only; see -h for containers\n", Program)
	fmt.Fprintf(w, "  %s hub migrate                  apply this binary's database migrations and exit\n", Program)
	fmt.Fprintf(w, "  %s hub backup                   dump, encrypt and upload this hub's database; see -h\n", Program)
	fmt.Fprintf(w, "  %s hub restore [--key K] [--file F]   write a dump, or a backed up file, to standard output\n",
		Program)
	fmt.Fprintf(w, "  %s hub restore-drill             prove the newest dump restores into a scratch database\n", Program)
	fmt.Fprintf(w, "  %s agent --hub URL [flags]      report this host to a hub\n", Program)
	fmt.Fprintf(w, "  %s docker-proxy                 the read-only Docker proxy a watched host's agent reads through\n",
		Program)
	fmt.Fprintf(w, "  %s org add NAME                 create an organization\n", Program)
	fmt.Fprintf(w, "  %s org list\n", Program)
	fmt.Fprintf(w, "  %s org plan ORG PLAN            move an organization onto a plan\n", Program)
	fmt.Fprintf(w, "  %s org enable ORG               undo a lapsed subscription's disabling\n", Program)
	fmt.Fprintf(w, "  %s user add --org ORG --email E  create a member and print their password\n", Program)
	fmt.Fprintf(w, "  %s admin add --email E           create the platform operator\n", Program)
	fmt.Fprintf(w, "  %s host add NAME --org ORG       register a host and print its token\n", Program)
	fmt.Fprintf(w, "  %s host add NAME --org ORG --check   say whether it can be added, adding nothing\n", Program)
	fmt.Fprintf(w, "  %s host list\n", Program)
	fmt.Fprintf(w, "  %s host remove HOST              by id or by name\n", Program)
	fmt.Fprintf(w, "  %s host rotate HOST --org ORG    give an agent host a new token\n", Program)
	fmt.Fprintf(w, "  %s host update HOST --version V --hub URL --token T   update one host's agent\n", Program)
	fmt.Fprintf(w, "  %s fleet update --version V --hub URL --token T       update every online host's agent\n", Program)
	fmt.Fprintf(w, "  %s token create --name N --org ORG   create an API token and print it\n", Program)
	fmt.Fprintf(w, "  %s token list\n", Program)
	fmt.Fprintf(w, "  %s token revoke ID\n", Program)
	fmt.Fprintf(w, "  %s token rotate ID\n", Program)
	fmt.Fprintf(w, "  %s channel add --name N --kind K --config JSON --org ORG   create a notification channel\n", Program)
	fmt.Fprintf(w, "  %s channel list\n", Program)
	fmt.Fprintf(w, "  %s channel remove ID\n", Program)
	fmt.Fprintf(w, "  %s route add --channel NAME [--kind K] [--host H] --min-severity S --org ORG\n", Program)
	fmt.Fprintf(w, "  %s route list\n", Program)
	fmt.Fprintf(w, "  %s route remove ID\n", Program)
	fmt.Fprintf(w, "  %s snooze add|list|remove ...   hold notifications until a time; see snooze -h\n", Program)
	fmt.Fprintf(w, "  %s events export --org ORG --format csv|jsonl   the audit trail, to stdout\n", Program)
	fmt.Fprintf(w, "  %s status-page add --slug S --title T [--checks 1,2]\n", Program)
	fmt.Fprintf(w, "  %s status-page list\n", Program)
	fmt.Fprintf(w, "  %s status-page remove ID\n", Program)
	fmt.Fprintf(w, "  %s rule add --name N --org ORG --metric M --op gt|lt --threshold T [--host H]\n", Program)
	fmt.Fprintf(w, "  %s rule list\n", Program)
	fmt.Fprintf(w, "  %s rule remove ID\n", Program)
	fmt.Fprintf(w, "  %s cleanup add --host H --kinds images,volumes --every 24h   schedule Docker cleanup\n", Program)
	fmt.Fprintf(w, "  %s cleanup list\n", Program)
	fmt.Fprintf(w, "  %s cleanup remove ID\n", Program)
	fmt.Fprintf(w, "  %s cleanup run --host H --kinds images,volumes   run it now\n", Program)
	fmt.Fprintf(w, "  %s db add|list|show|remove|backup|backups|verify|restore|schedule ...   managed databases\n",
		Program)
	fmt.Fprintf(w, "  %s storage add|list|remove ...   S3-compatible targets backups are written to\n", Program)
	fmt.Fprintf(w, "  %s runbook add|list|show|remove|run|runs|approve|reject ...   plans of act steps, gated on approval\n", Program)
	fmt.Fprintf(w, "  %s remote <command> --hub URL --token TOKEN     drive a hub remotely; see remote -h\n", Program)
	fmt.Fprintf(w, "  %s project add|list|remove ...     projects, and the environments in them\n", Program)
	fmt.Fprintf(w, "  %s env add|list|remove --project P\n", Program)
	fmt.Fprintf(w, "  %s app add|list|remove|set ...     applications, on the hosts they run on\n", Program)
	fmt.Fprintf(w, "  %s source add|list|show|remove ... git credentials an application clones with\n", Program)
	fmt.Fprintf(w, "  %s registry add|list|remove ...    image registries a build pushes to and a deploy pulls from\n", Program)
	fmt.Fprintf(w, "  %s tag add|remove|list ...\n", Program)
	fmt.Fprintf(w, "  %s var set|list|unset|import ...   environment variables and secrets\n", Program)
	fmt.Fprintf(w, "  %s secrets rotate|status ...         rotate the secrets key, or show where it stands\n", Program)
	fmt.Fprintf(w, "  %s plan list                     the hosted mode's plans\n", Program)
	fmt.Fprintf(w, "  %s plan set ID --host-limit N --price MINOR --provider-ref LINK\n", Program)
	fmt.Fprintf(w, "  %s cloud credential add|list|remove ...   provider accounts, by their token\n", Program)
	fmt.Fprintf(w, "  %s cloud server add|list|remove ...       create and delete servers at a provider\n", Program)
	fmt.Fprintf(w, "  %s cloud options --credential C\n", Program)
	fmt.Fprintf(w, "  %s tunnel credential add|list|remove ...  reaching hosts with no public address\n", Program)
	fmt.Fprintf(w, "  %s version\n", Program)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "--org may be left out while the hub has exactly one organization.")
	fmt.Fprintln(w, "cleanup, db and storage talk to a running hub over --hub and --token (an API token with the")
	fmt.Fprintln(w, "act scope for anything that changes something), rather than opening the database the way")
	fmt.Fprintln(w, "host and token do.")
	fmt.Fprintln(w, "Every flag has an environment variable of the same meaning; the flag wins.")
	fmt.Fprintln(w, "Run a command with -h for its flags.")
}

// previewSentence is err, except that a refusal because a preview is involved is answered by its one sentence and
// not by the store's wrapping of it: the three commands that change an application, and the three that delete one
// or what is above one, all end in the store's check.
func previewSentence(err error) error {
	for _, target := range []error{store.ErrIsPreview, store.ErrHasPreviews} {
		if errors.Is(err, target) {
			return target
		}
	}
	return err
}
