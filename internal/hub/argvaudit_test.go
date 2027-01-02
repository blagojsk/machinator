package hub

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hubbackup"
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

// builderEntry is one place that assembles an argv, and the table row that drives it.
type builderEntry struct {
	row     string
	covers  []string // the functions the row calls, as "package.Function" or "package.Type.Method"
	runtime func(t *testing.T)
}

// noSecret lists the functions of the audited packages that run or build a command no secret reaches, each with the
// reason; the source scan compares the table and this list with the functions it finds.
var noSecret = map[string]string{
	"collect.ExecRunner.Run":            "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.RunStream":      "the os/exec seam itself, handed an argv",
	"collect.ExecRunner.Stream":         "the os/exec seam itself, handed an argv",
	"collect.OSUpdates.Refresh":         "the package manager's own listing",
	"collect.OSUpdates.readReboot":      "reads a file",
	"collect.OSUpdates.reconcileReboot": "reads a file",
	"collect.ParseUnitGlobs":            "unit patterns, a list and not an argv",
	"collect.Systemd.Available":         "systemctl --version",
	"collect.Systemd.Logs":              "journalctl for a unit",
	"collect.Systemd.Restarts":          "systemctl show",
	"collect.Systemd.Tail":              "journalctl for a unit",
	"collect.Systemd.Units":             "systemctl list-units",
	"collect.Systemd.UnknownUnits":      "unit names",
	"collect.Systemd.readTimers":        "systemctl list-timers",
	"collect.Systemd.unknownNames":      "unit names",
	"sshmode.runSession":                "the SSH session's own seam, handed a collector's command",
	"hubbackup.Commands.run":            "hands a runner an argv of the table",
	"hubbackup.Config.fileList":         "file names, a list and not an argv",
	"hubbackup.Config.FileList":         "file names, a list and not an argv",
}

// audited is the packages that build or run a command: the agent's collectors, the same collectors over SSH, and the
// backup commands of the hub.
var audited = []string{"backup", "collect", "hub/sshmode", "hubbackup"}

// scanned finds, in the audited packages, every function that calls a runner or exec.Command or returns an argv.
func scanned(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..")
	var found []string
	for _, pkg := range audited {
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

// TestEveryCommandBuilderKeepsSecretsOffTheCommandLine covers every argv the binary still builds: the dump, check and
// drill commands of `hub backup`, whose configuration carries the store's secret key, and, through the source scan,
// the collectors' systemctl, journalctl and package manager calls, which no secret reaches. Nothing else starts a
// program: only the collectors import os/exec.
func TestEveryCommandBuilderKeepsSecretsOffTheCommandLine(t *testing.T) {
	const storageKey = "sentinel-storage-secret-key-0001"
	entries := []builderEntry{
		{
			row: "hub backup: PostgreSQL's own tools",
			covers: []string{
				"hubbackup.Config.prefixArgv", "hubbackup.Config.tool", "hubbackup.Config.DumpArgv",
				"hubbackup.Config.CheckArgv", "hubbackup.Config.DropdbArgv", "hubbackup.Config.CreatedbArgv",
				"hubbackup.Config.RestoreArgv", "hubbackup.Config.CountArgv",
			},
			runtime: func(t *testing.T) {
				for _, source := range []string{"compose", "local"} {
					c := hubbackup.Config{Source: source, ComposeFile: "/opt/machinator/compose.yml", Database: "machinator",
						DatabaseUser: "machinator", S3AccessKeyID: "AKIDSENTINEL", S3SecretKey: storageKey}
					for name, argv := range map[string][]string{
						"DumpArgv": c.DumpArgv(), "CheckArgv": c.CheckArgv(), "DropdbArgv": c.DropdbArgv(),
						"CreatedbArgv": c.CreatedbArgv(), "RestoreArgv": c.RestoreArgv(), "CountArgv": c.CountArgv(),
					} {
						if len(argv) == 0 {
							t.Errorf("%s (%s) is empty", name, source)
						}
						audit(t, name+" ("+source+")", argv, sentinels{storageKey: "storage secret key"})
					}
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
		found := scanned(t)
		for _, name := range found {
			if !listed[name] {
				t.Errorf("%s builds or runs a command and is in no row of the table", name)
			}
		}
		for name := range listed {
			if !slices.Contains(found, name) {
				t.Errorf("%s is listed and builds no command", name)
			}
		}
	})

	t.Run("only the collectors start a program", func(t *testing.T) {
		var found []string
		err := filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range parsed.Imports {
				if spec.Path.Value == `"os/exec"` {
					found = append(found, filepath.ToSlash(filepath.Dir(path)))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		// The last two are the fixtures of the tests.
		want := []string{"../collect", "sshmode/sshtest", "store/storetest"}
		for i, dir := range found {
			found[i] = strings.TrimPrefix(dir, "../hub/")
		}
		slices.Sort(found)
		if found = slices.Compact(found); !slices.Equal(found, want) {
			t.Errorf("os/exec is imported in %v, want %v", found, want)
		}
	})
}
