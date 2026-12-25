package hub

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/backup"
	"github.com/blagojsk/machinator/internal/deploy"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/model"
	"github.com/blagojsk/machinator/internal/tunnel"
)

// sentinels maps a made-up secret to the name of the field it stands for. A
// finding names the field and the argument's index and never the value.
type sentinels map[string]string

// first returns the field whose sentinel s holds, if any.
func (s sentinels) first(text string) (string, bool) {
	for value, field := range s {
		if strings.Contains(text, value) {
			return field, true
		}
	}
	return "", false
}

// audit fails the test for every argument of argv that holds a sentinel.
func audit(t *testing.T, builder string, argv []string, s sentinels) {
	t.Helper()
	for i, arg := range argv {
		if field, ok := s.first(arg); ok {
			t.Errorf("%s: argument %d holds the %s sentinel", builder, i, field)
		}
	}
}

// interpolate expands a compose file the way compose does: $$ is a dollar, and
// ${NAME} and $NAME are the variable's value from .env.
func interpolate(text string, variables map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '$' {
			b.WriteByte(text[i])
			i++
			continue
		}
		rest := text[i+1:]
		switch {
		case strings.HasPrefix(rest, "$"):
			b.WriteByte('$')
			i += 2
		case strings.HasPrefix(rest, "{"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				b.WriteByte('$')
				i++
				continue
			}
			b.WriteString(variables[rest[1:end]])
			i += end + 2
		default:
			name := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`).FindString(rest)
			if name == "" {
				b.WriteByte('$')
				i++
				continue
			}
			b.WriteString(variables[name])
			i += 1 + len(name)
		}
	}
	return b.String()
}

// commandEntries returns the lines of a compose file that belong to a
// `command:` key, the key's own line included.
func commandEntries(compose string) []string {
	var out []string
	lines := strings.Split(compose, "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimLeft(lines[i], " ")
		if !strings.HasPrefix(trimmed, "command:") {
			continue
		}
		indent := len(lines[i]) - len(trimmed)
		out = append(out, lines[i])
		for i+1 < len(lines) {
			next := lines[i+1]
			nextTrim := strings.TrimLeft(next, " ")
			if nextTrim != "" && len(next)-len(nextTrim) <= indent && !strings.HasPrefix(nextTrim, "- ") {
				break
			}
			i++
			out = append(out, next)
		}
	}
	return out
}

// cloudInitRuncmd returns the lines of a cloud-config's runcmd list.
func cloudInitRuncmd(config string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(config, "\n") {
		switch {
		case line == "runcmd:":
			in = true
		case in && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-")):
			out = append(out, line)
		case in && line != "":
			in = false
		}
	}
	return out
}

// recordedCall is one program a fake runner was asked to run.
type recordedCall struct {
	name string
	args []string
	env  []string
}

// argvRecorder is every runner seam of the agent in one fake: it records each call
// and answers a commit for rev-parse, so a deploy goes as far as it can.
type argvRecorder struct {
	mu    sync.Mutex
	calls []recordedCall
}

func (r *argvRecorder) record(env []string, name string, args []string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordedCall{name: name, args: slices.Clone(args), env: slices.Clone(env)})
	if name == "git" && slices.Contains(args, "rev-parse") {
		return []byte(strings.Repeat("a", 40) + "\n")
	}
	return nil
}

func (r *argvRecorder) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return r.record(nil, name, args), nil
}

func (r *argvRecorder) RunEnv(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
	return r.record(env, name, args), nil
}

func (r *argvRecorder) RunClean(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
	return r.record(env, name, args), nil
}

func (r *argvRecorder) RunStdin(_ context.Context, env []string, _ string, name string, args ...string) ([]byte, error) {
	return r.record(env, name, args), nil
}

func (r *argvRecorder) RunStream(_ context.Context, in io.Reader, out io.Writer, name string, args ...string) ([]byte, error) {
	if in != nil {
		_, _ = io.Copy(io.Discard, in)
	}
	r.record(nil, name, args)
	return nil, nil
}

func (r *argvRecorder) recorded() []recordedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// backupBuilder names the function of internal/backup that built one argv.
func backupBuilder(call recordedCall) string {
	joined := strings.Join(call.args, " ")
	switch {
	case call.name != "docker":
		return call.name
	case slices.Contains(call.args, "run") || slices.Contains(call.args, "create"):
		return "backup.createCommand"
	case strings.Contains(joined, "CONFIG SET save"):
		return "backup.saveOffCommand"
	case strings.Contains(joined, "SAVE"):
		return "backup.saveCommand"
	case strings.Contains(joined, "pg_dump"), strings.Contains(joined, "mysqldump"), strings.Contains(joined, "mariadb-dump"),
		strings.Contains(joined, "--rdb"):
		return "backup.dumpCommand"
	case strings.Contains(joined, "pg_restore"), (strings.Contains(joined, " mysql --user root") || strings.Contains(joined, " mariadb --user root")) &&
		slices.Contains(call.args, "-i"):
		return "backup.restoreCommand"
	case strings.Contains(joined, "pg_isready"), strings.Contains(joined, "SELECT 1"),
		strings.Contains(joined, "PING"):
		return "backup.readyCommand"
	case strings.Contains(joined, "psql"), strings.Contains(joined, "SHOW TABLES"), strings.Contains(joined, "DBSIZE"):
		return "backup.checkCommand"
	}
	return "backup (docker " + strings.Join(call.args[:min(2, len(call.args))], " ") + ")"
}

// runBackups drives a backup and a restore of one engine through a recording
// runner and returns what the agent asked docker to run.
func runBackups(t *testing.T, engine model.DatabaseEngine, password string) []recordedCall {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 255, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		}
	}))
	t.Cleanup(server.Close)
	rec := &argvRecorder{}
	b := backup.New(rec, server.Client(), t.TempDir())
	spec := model.BackupSpec{
		DatabaseID: "0a1b2c3d",
		Engine:     engine,
		Version:    engine.DefaultVersion(),
		Container:  model.DatabaseContainer("0a1b2c3d"),
		Name:       "orders",
		Password:   password,
		Key:        "machinator/00000000/0a1b2c3d/dump.gz",
		Storage: model.BackupStorage{
			Endpoint: server.URL, Region: "eu-central-1", Bucket: "dumps",
			AccessKeyID: "AKIDSENTINEL", SecretAccessKey: "secret-key-sentinel", PathStyle: true,
		},
	}
	ctx := context.Background()
	_, _ = b.Backup(ctx, spec)
	_, _ = b.Restore(ctx, spec)
	return rec.recorded()
}

// deployRecorded runs one deploy through a recording runner.
func deployRecorded(t *testing.T, spec model.DeploySpec) []recordedCall {
	t.Helper()
	rec := &argvRecorder{}
	d := deploy.New(rec, t.TempDir())
	_, _ = d.Deploy(context.Background(), spec, nil)
	return rec.recorded()
}

// builderEntry is one place that assembles an argv or a shell line, and the
// table row that drives it.
type builderEntry struct {
	row     string   // the sweep table row of design.md that drives it
	covers  []string // the functions the row calls, as "package.Function" or "package.Type.Method"
	runtime func(t *testing.T)
}

// noSecret lists the functions of the audited packages that run or build a
// command no secret reaches, each with the reason; the source scan compares
// the table and this list with the functions it finds.
var noSecret = map[string]string{
	"collect.ExecRunner.Run":              "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.RunEnv":           "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.RunStream":        "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.RunClean":         "the os/exec seam itself, handed an argv and an environment",
	"collect.ExecRunner.RunStdin":         "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.Stream":           "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.Interactive":      "the os/exec seam itself, handed an argv",
	"collect.Systemd.Available":           "systemctl --version",
	"collect.Systemd.listUnits":           "systemctl list-units",
	"collect.Systemd.Restart":             "systemctl <verb> <unit>",
	"collect.Systemd.Tail":                "journalctl for a unit",
	"collect.Systemd.fleetState":          "systemctl list-units, no secret",
	"collect.Systemd.show":                "systemctl show, no secret",
	"collect.Systemd.status":              "systemctl, no secret",
	"collect.OSUpdates.check":             "the package manager's own listing",
	"proxy.Configurer.docker":             "the proxy's docker exec reloads a configuration and carries no secret",
	"tunnel.Configurer.relayCommands":     "chown of a directory the relay user owns",
	"tunnel.Configurer.ConfigureRelay":    "chown of a directory; the relay key is written to a 0600 file",
	"tunnel.Configurer.ensureSocketDir":   "chown of a directory",
	"tunnel.checkedKeys":                  "public keys, a list and not an argv",
	"collect.OSUpdates.Refresh":           "the package manager's own listing",
	"collect.OSUpdates.readReboot":        "reads a file",
	"collect.OSUpdates.reconcileReboot":   "reads a file",
	"collect.ParseUnitGlobs":              "unit patterns, a list and not an argv",
	"collect.ParseActUnits":               "unit names, a list and not an argv",
	"collect.Systemd.Logs":                "journalctl for a unit",
	"collect.Systemd.Restarts":            "systemctl show",
	"collect.Systemd.Units":               "systemctl list-units",
	"collect.Systemd.UnknownUnits":        "unit names",
	"collect.Systemd.readTimers":          "systemctl list-timers",
	"collect.Systemd.unknownNames":        "unit names",
	"collect.Systemd.verb":                "systemctl verb",
	"collect.Terminal.Open":               "a shell the operator types into; no argv is built from a secret",
	"collect.scrubPGEnv":                  "removes variables from an environment",
	"deploy.Deployer.applicationFiles":    "compose file names",
	"deploy.Deployer.databaseDirectories": "directory names of a database id",
	"deploy.namedVolumes":                 "volume names",
	"deploy.sortedAnyKeys":                "map keys",
	"deploy.sortedKeys":                   "map keys",
	"proxy.networksOf":                    "network names",
}

// scanned finds, in the packages a secret could reach an argv through, every
// function that calls a runner or exec.Command or returns an argv.
func scanned(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..")
	var found []string
	for _, pkg := range []string{"backup", "deploy", "tunnel", "proxy", "collect", "hub/cloud"} {
		fset := token.NewFileSet()
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pkg), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range matches {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(fset, file, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", file, err)
			}
			for _, decl := range parsed.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if callsARunner(fn) || returnsAnArgv(fn) {
					found = append(found, parsed.Name.Name+"."+qualified(fn))
				}
			}
		}
	}
	sort.Strings(found)
	return found
}

// qualified is a function's name with its receiver type, if it has one.
func qualified(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	expr := fn.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

var runnerMethods = map[string]bool{
	"Command": true, "CommandContext": true, "Run": true, "RunEnv": true, "RunStdin": true,
	"RunStream": true, "Stream": true, "Interactive": true,
}

// callsARunner reports whether fn calls exec.Command or a runner's method.
func callsARunner(fn *ast.FuncDecl) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && runnerMethods[sel.Sel.Name] {
			found = true
		}
		return true
	})
	return found
}

// returnsAnArgv reports whether fn returns a []string, which is what a
// builder of an argument list or of an environment does.
func returnsAnArgv(fn *ast.FuncDecl) bool {
	if fn.Type.Results == nil {
		return false
	}
	for _, field := range fn.Type.Results.List {
		if arr, ok := field.Type.(*ast.ArrayType); ok && arr.Len == nil {
			if ident, ok := arr.Elt.(*ast.Ident); ok && ident.Name == "string" {
				return true
			}
		}
	}
	return false
}

// TestEveryCommandBuilderKeepsSecretsOffTheCommandLine is the one test over
// every function that assembles an argv or a shell line (secrets-off-argv,
// task 1.1): each is called with a spec whose every secret field is a distinct
// made-up value, and no argument, and no `command:` entry of a compose file
// once compose has interpolated it, may hold one.
func TestEveryCommandBuilderKeepsSecretsOffTheCommandLine(t *testing.T) {
	const (
		pgPassword      = "sentinel-postgres-password-0001"
		mysqlPassword   = "sentinel-mysql-password-0002"
		redisPassword   = "sentinel-redis-password-0003"
		mariadbPassword = "sentinel-mariadb-password-0011"
		tunnelToken     = "sentinel-tunnel-token-0004"
		gitToken        = "ghs_sentinelGitToken0005"
		buildSecret     = "sentinel-build-value-0006"
		registryPass    = "sentinel-registry-password-0007"
		hostToken       = "sentinel-host-token-0008"
		githubToken     = "sentinel-github-token-0009"
		deployKey       = "sentinel-deploy-key-0010"
	)

	runs := map[model.DatabaseEngine][]recordedCall{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	passwords := map[model.DatabaseEngine]string{
		model.EnginePostgreSQL: pgPassword, model.EngineMySQL: mysqlPassword, model.EngineMariaDB: mariadbPassword,
		model.EngineRedis: redisPassword,
	}
	for _, engine := range model.DatabaseEngines {
		password := passwords[engine]
		wg.Add(1)
		go func() {
			defer wg.Done()
			calls := runBackups(t, engine, password)
			mu.Lock()
			runs[engine] = calls
			mu.Unlock()
		}()
	}
	wg.Wait()

	entries := []builderEntry{
		{
			row: "backup: clients of a PostgreSQL, MySQL or MariaDB database",
			covers: []string{
				"backup.dumpCommand", "backup.restoreCommand", "backup.readyCommand", "backup.checkCommand",
				"backup.Backuper.step", "backup.Backuper.quiet", "backup.redact",
				"backup.clientEnv", "backup.readyEnv", "backup.envFlag", "backup.execArgs",
			},
			runtime: func(t *testing.T) {
				for _, c := range []struct {
					engine   model.DatabaseEngine
					password string
				}{{model.EnginePostgreSQL, pgPassword}, {model.EngineMySQL, mysqlPassword},
					{model.EngineMariaDB, mariadbPassword}} {
					for _, call := range runs[c.engine] {
						if len(call.args) > 0 && call.args[0] == "exec" {
							audit(t, backupBuilder(call)+" ("+string(c.engine)+")", call.args,
								sentinels{c.password: string(c.engine) + " password"})
						}
					}
				}
			},
		},
		{
			row:    "backup: clients of a Redis database",
			covers: []string{"backup.saveOffCommand", "backup.saveCommand"},
			runtime: func(t *testing.T) {
				for _, call := range runs[model.EngineRedis] {
					if len(call.args) > 0 && call.args[0] == "exec" {
						audit(t, backupBuilder(call), call.args, sentinels{redisPassword: "redis password"})
					}
				}
			},
		},
		{
			row:    "backup: the scratch container of a verification",
			covers: []string{"backup.createCommand", "backup.scratchEnv"},
			runtime: func(t *testing.T) {
				for _, c := range []struct {
					engine   model.DatabaseEngine
					password string
				}{{model.EnginePostgreSQL, pgPassword}, {model.EngineMySQL, mysqlPassword},
					{model.EngineMariaDB, mariadbPassword}, {model.EngineRedis, redisPassword}} {
					for _, call := range runs[c.engine] {
						if len(call.args) > 0 && (call.args[0] == "run" || call.args[0] == "create") {
							audit(t, backupBuilder(call)+" ("+string(c.engine)+")", call.args,
								sentinels{c.password: string(c.engine) + " password"})
						}
					}
				}
			},
		},
		{
			row:    "hub: databaseCompose",
			covers: []string{"hub.databaseCompose"},
			runtime: func(t *testing.T) {
				for _, c := range []struct {
					engine   model.DatabaseEngine
					password string
				}{{model.EnginePostgreSQL, pgPassword}, {model.EngineMySQL, mysqlPassword},
					{model.EngineMariaDB, mariadbPassword}, {model.EngineRedis, redisPassword}} {
					db := model.Database{ID: "0a1b2c3d", Name: "orders", Engine: c.engine, Version: c.engine.DefaultVersion()}
					compose := interpolate(mustCompose(t, db), map[string]string{passwordVariable: c.password})
					for i, line := range commandEntries(compose) {
						if strings.Contains(line, c.password) {
							t.Errorf("databaseCompose (%s): command: entry %d holds the %s password sentinel", c.engine, i, c.engine)
						}
					}
				}
			},
		},
		{
			row:    "tunnel: configureCloudflare",
			covers: []string{"tunnel.Configurer.configureCloudflare", "tunnel.Configurer.docker", "tunnel.redact"},
			runtime: func(t *testing.T) {
				rec := &argvRecorder{}
				c := tunnel.New(rec, t.TempDir(), nil)
				_, _ = c.Configure(context.Background(), model.TunnelSpec{
					Provider: model.CloudflareTunnel, Enabled: true, Token: tunnelToken, Hostnames: []string{"app.example.com"},
				})
				for _, call := range rec.recorded() {
					audit(t, "tunnel.configureCloudflare", call.args, sentinels{tunnelToken: "tunnel token"})
				}
			},
		},
		{
			row:    "deploy: git clone and remote set-url",
			covers: []string{"deploy.Deployer.git", "deploy.Deployer.checkout", "deploy.Deployer.sshEnvironment"},
			runtime: func(t *testing.T) {
				calls := deployRecorded(t, model.DeploySpec{
					ApplicationID: "0a1b2c3d", ApplicationName: "web", Project: "p", Environment: "prod",
					Kind:      model.KindCompose,
					Source:    model.DeploySource{URL: "https://github.com/acme/web.git", Ref: "main", Path: "compose.yml"},
					CloneURL:  model.GitHubCloneURL("acme/web", gitToken),
					DeployKey: deployKey,
				})
				for _, call := range calls {
					if call.name == "git" {
						audit(t, "deploy.checkout (git "+firstGitVerb(call.args)+")", call.args,
							sentinels{gitToken: "git token", deployKey: "deploy key"})
					}
				}
			},
		},
		{
			row: "deploy: builds",
			covers: []string{
				"deploy.Deployer.buildImage", "deploy.Deployer.dockerBuild", "deploy.Deployer.execWith", "deploy.buildNames", "deploy.Deployer.compose", "deploy.Deployer.exec",
				"deploy.Deployer.pin", "deploy.Deployer.imageSet", "deploy.Deployer.prepareBuild",
			},
			runtime: func(t *testing.T) {
				for _, kind := range []model.ApplicationKind{model.KindDockerfile, model.KindStatic, model.KindBuildpack} {
					calls := deployRecorded(t, model.DeploySpec{
						ApplicationID: "0a1b2c3d", ApplicationName: "web", Project: "p", Environment: "prod",
						Kind:      kind,
						Source:    model.DeploySource{URL: "https://github.com/acme/web.git", Ref: "main"},
						BuildArgs: map[string]string{"NPM_TOKEN": buildSecret},
						Variables: map[string]string{"NPM_TOKEN": buildSecret},
					})
					for _, call := range calls {
						if call.name == "docker" || call.name == "pack" {
							audit(t, "deploy.buildImage ("+string(kind)+": "+call.name+")", call.args,
								sentinels{buildSecret: "build-time variable"})
						}
					}
				}
			},
		},
		{
			row:    "deploy: RemoveDatabase",
			covers: []string{"deploy.Deployer.RemoveDatabase", "deploy.Deployer.down"},
			runtime: func(t *testing.T) {
				root := t.TempDir()
				dir := filepath.Join(root, "p-prod-db-0a1b2c3d")
				if err := os.MkdirAll(dir, 0o750); err != nil {
					t.Fatal(err)
				}
				compose := "services:\n  db:\n    container_name: \"" + model.DatabaseContainer("0a1b2c3d") + "\"\n"
				if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(compose), 0o644); err != nil {
					t.Fatal(err)
				}
				env := "MACHINATOR_DATABASE_PASSWORD=" + pgPassword + "\n"
				if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
					t.Fatal(err)
				}
				rec := &argvRecorder{}
				_, _ = deploy.New(rec, root).RemoveDatabase(context.Background(), "0a1b2c3d")
				calls := rec.recorded()
				if len(calls) == 0 {
					t.Fatal("RemoveDatabase ran nothing")
				}
				all := sentinels{pgPassword: "postgresql password", mysqlPassword: "mysql password",
					mariadbPassword: "mariadb password", redisPassword: "redis password", hostToken: "host token"}
				for _, call := range calls {
					audit(t, "deploy.RemoveDatabase ("+call.name+")", call.args, all)
				}
			},
		},
		{
			row:    "deploy: docker login",
			covers: []string{"deploy.Deployer.registryLogin"},
			runtime: func(t *testing.T) {
				calls := deployRecorded(t, model.DeploySpec{
					ApplicationID: "0a1b2c3d", ApplicationName: "web", Project: "p", Environment: "prod",
					Kind:     model.KindImage,
					Source:   model.DeploySource{Image: "registry.example.com/acme/web:1"},
					Registry: &model.RegistryCredential{Server: "registry.example.com", Username: "ci", Password: registryPass},
				})
				for _, call := range calls {
					audit(t, "deploy.registryLogin", call.args, sentinels{registryPass: "registry password"})
				}
			},
		},
		{
			row:    "cloud: CloudInit",
			covers: []string{"cloud.CloudInit"},
			runtime: func(t *testing.T) {
				config := cloud.CloudInit("https://example.com/install.sh", "https://hub.example.com", hostToken, githubToken)
				for _, line := range cloudInitRuncmd(config) {
					audit(t, "cloud.CloudInit runcmd", []string{line}, sentinels{hostToken: "host token", githubToken: "github token"})
				}
			},
		},
	}

	for _, entry := range entries {
		t.Run(entry.row, entry.runtime)
	}

	t.Run("the table lists every builder the source holds", func(t *testing.T) {
		listed := map[string]bool{}
		for _, entry := range entries {
			for _, name := range entry.covers {
				listed[name] = true
			}
		}
		for name := range noSecret {
			listed[name] = true
		}
		for _, name := range scanned(t) {
			if !listed[name] {
				t.Errorf("%s builds or runs a command and is in no row of the table", name)
			}
		}
	})
}

// firstGitVerb is the git subcommand of an argv, skipping -C and -c pairs.
func firstGitVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-C" || args[i] == "-c" {
			i++
			continue
		}
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

// TestTheStoresSetVariableIsCalledFromExactlyThreePlaces is the source assertion of task 3.3: the store's
// SetVariable, the only write that can mark a variable build-time, is called from the Service's private method and
// the two CLI commands, each of the latter after the build-time name check.
func TestTheStoresSetVariableIsCalledFromExactlyThreePlaces(t *testing.T) {
	type site struct{ file, function string }
	var found []site
	checked := map[site]bool{}
	err := filepath.WalkDir(filepath.Join(".."), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			here := site{filepath.ToSlash(path), fn.Name.Name}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "checkBuildTimeName" {
					checked[here] = true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "CheckBuildVariable" || sel.Sel.Name == "checkBuildTimeName" {
					checked[here] = true
				}
				if sel.Sel.Name != "SetVariable" || strings.Contains(exprText(sel.X), "svc") {
					return true
				}
				found = append(found, here)
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []site{
		{"../cli/variables.go", "runVarImport"},
		{"../cli/variables.go", "runVarSet"},
		{"../hub/variables.go", "storeVariable"},
	}
	sort.Slice(found, func(i, j int) bool { return found[i].file+found[i].function < found[j].file+found[j].function })
	if !slices.Equal(found, want) {
		t.Fatalf("the store's SetVariable is called from %v, want exactly %v", found, want)
	}
	for _, s := range want {
		if !checked[s] {
			t.Errorf("%s in %s writes a variable with no build-time name check in the function", s.function, s.file)
		}
	}
}

// exprText is the source of a selector's operand, as far as the audit needs it: the identifiers joined by dots.
func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprText(x.X) + "." + x.Sel.Name
	case *ast.CallExpr:
		return exprText(x.Fun) + "()"
	}
	return ""
}
