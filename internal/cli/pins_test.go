package cli

import (
	_ "embed"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// Every command there is, and the ones that went with the features that acted. A command of stays.txt is never dropped,
// and one of goes.txt never comes back.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func commandList(file string) []string { return strings.Split(strings.TrimSpace(file), "\n") }

func TestEveryCommandThatStaysIsKnown(t *testing.T) {
	stays, goes := commandList(staysFile), commandList(goesFile)
	for _, command := range stays {
		t.Run(command, func(t *testing.T) {
			if slices.Contains(goes, command) {
				t.Errorf("%s is in both lists", command)
			}
			args, want := append(strings.Fields(command), "-h"), "Usage: "+Program+" "+command
			switch command {
			case "help":
				args, want = args[:1], Program+":"
			case "version":
				args, want = args[:1], Program
			}
			// The line has to name the command itself: an unknown word after hub is the flags of hub, which exits 0 too.
			code, stdout, stderr := runCLI(t, args...)
			if code != exitOK || !slices.ContainsFunc(strings.Split(stdout+stderr, "\n"), func(line string) bool {
				return line == want || strings.HasPrefix(line, want+" ")
			}) {
				first, _, _ := strings.Cut(stdout+stderr, "\n")
				t.Errorf("exit %d, %q; want exit 0 and a line of %q", code, first, want)
			}
		})
	}
}

// TestTheDispatchHoldsExactlyTheCommandsThatStay reads the switches that route a command line out of the source, so a
// command nobody listed fails it too.
func TestTheDispatchHoldsExactlyTheCommandsThatStay(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string]*ast.FuncDecl{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				funcs[fn.Name.Name] = fn
			}
		}
	}
	dispatched := commandsUnder(funcs, funcs["dispatch"].Body, "")
	slices.Sort(dispatched)
	sameCommands(t, "the dispatch", dispatched, commandList(staysFile))
}

// commandsUnder is the commands body routes to below prefix: one for every word it compares an argument with, and
// prefix itself where it hands the arguments to a command that routes no further.
func commandsUnder(funcs map[string]*ast.FuncDecl, body ast.Node, prefix string) []string {
	var found []string
	word := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		return s, err == nil
	}
	isArg := func(e ast.Expr) bool {
		index, ok := e.(*ast.IndexExpr)
		if !ok {
			return false
		}
		id, ok := index.X.(*ast.Ident)
		return ok && id.Name == "args"
	}
	under := func(w string, stmts []ast.Stmt) {
		name := strings.TrimSpace(prefix + " " + w)
		below := commandsUnder(funcs, &ast.BlockStmt{List: stmts}, name)
		if len(below) == 0 {
			below = []string{name}
		}
		found = append(found, below...)
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SwitchStmt:
			if n.Tag == nil || !isArg(n.Tag) {
				return true
			}
			for _, stmt := range n.Body.List {
				clause := stmt.(*ast.CaseClause)
				var words []string
				for _, e := range clause.List {
					// A group's own help is no command of its own; at the top, help is one.
					if w, ok := word(e); ok && !strings.HasPrefix(w, "-") && (w != "help" || prefix == "") {
						words = append(words, w)
					}
				}
				if len(words) > 0 {
					under(words[0], clause.Body)
				}
			}
			return false
		case *ast.IfStmt:
			var compared string
			ast.Inspect(n.Cond, func(c ast.Node) bool {
				if b, ok := c.(*ast.BinaryExpr); ok && b.Op == token.EQL && isArg(b.X) {
					compared, _ = word(b.Y)
				}
				return true
			})
			if compared == "" {
				return true
			}
			under(compared, n.Body.List)
			return false
		case *ast.CallExpr:
			id, ok := n.Fun.(*ast.Ident)
			if !ok || prefix == "" || !strings.HasPrefix(id.Name, "run") || funcs[id.Name] == nil {
				return true
			}
			if below := commandsUnder(funcs, funcs[id.Name].Body, prefix); len(below) > 0 {
				// A command that also routes further, as hub does, is one itself.
				if !slices.Contains(below, prefix) {
					found = append(found, below...)
				}
			}
		}
		return true
	})
	// hub is a command and a group: what it runs when no word matches is the command itself.
	if prefix == "hub" && len(found) > 0 && !slices.Contains(found, prefix) {
		found = append(found, prefix)
	}
	return found
}

// usageWords is one word of a command in a usage line, or several written as add|list or <add|list>.
var usageWords = regexp.MustCompile(`^<?[a-z][a-z-]*(\|[a-z][a-z-]*)*>?$`)

// TestTheUsageTextsNameExactlyTheCommandsThatStay reads the help of the program and of every group of commands.
func TestTheUsageTextsNameExactlyTheCommandsThatStay(t *testing.T) {
	stays := commandList(staysFile)
	groups := map[string]bool{}
	for _, command := range stays {
		words := strings.Fields(command)
		for i := 1; i < len(words); i++ {
			groups[strings.Join(words[:i], " ")] = true
		}
	}
	helps := [][]string{{"help"}}
	for group := range groups {
		helps = append(helps, append(strings.Fields(group), "-h"))
	}
	named := map[string]bool{"help": true}
	for _, args := range helps {
		_, stdout, stderr := runCLI(t, args...)
		for _, line := range strings.Split(stdout+stderr, "\n") {
			rest, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(line), "Usage: "), Program+" ")
			if !ok {
				continue
			}
			rest, _, _ = strings.Cut(rest, "  ")
			commands := []string{""}
			for _, field := range strings.Fields(rest) {
				if !usageWords.MatchString(field) || field == "<command>" {
					break
				}
				var longer []string
				for _, command := range commands {
					for _, word := range strings.Split(strings.Trim(field, "<>"), "|") {
						longer = append(longer, strings.TrimSpace(command+" "+word))
					}
				}
				commands = longer
			}
			for _, command := range commands {
				// A line that only names a group, such as "remote <command>", says nothing about one command.
				if command != "" && !(groups[command] && !slices.Contains(stays, command)) {
					named[command] = true
				}
			}
		}
	}
	var got []string
	for command := range named {
		got = append(got, command)
	}
	slices.Sort(got)
	sameCommands(t, "the usage texts", got, stays)
}

func sameCommands(t *testing.T, what string, got, want []string) {
	t.Helper()
	for _, command := range got {
		if !slices.Contains(want, command) {
			t.Errorf("%s: %q is not in stays.txt", what, command)
		}
	}
	for _, command := range want {
		if !slices.Contains(got, command) {
			t.Errorf("%s: %q of stays.txt is missing", what, command)
		}
	}
}

// TestARemovedCommandIsAnUnknownOne runs each command that went beside the same line with a word that never was a
// command in its place, against a database and a hub that count whoever connects.
func TestARemovedCommandIsAnUnknownOne(t *testing.T) {
	const never = "nosuch"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var connected atomic.Int64
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connected.Add(1)
			_ = conn.Close()
		}
	}()
	hub := httptest.NewServer(nil)
	defer hub.Close()
	dsn := "postgres://postgres@" + listener.Addr().String() + "/none?sslmode=disable"
	t.Setenv("MACHINATOR_DATABASE_URL", dsn)
	t.Setenv("MACHINATOR_HUB_URL", "http://"+listener.Addr().String())
	t.Setenv("MACHINATOR_API_TOKEN", "t")
	t.Setenv("MACHINATOR_SECRETS_KEY", storetest.EarlierSecretsKey)

	stays := commandList(staysFile)
	for _, command := range commandList(goesFile) {
		t.Run(command, func(t *testing.T) {
			words := strings.Fields(command)
			// The first word that no command that stays shares is the one that has to be unknown.
			gone := 0
			for gone < len(words)-1 && slices.ContainsFunc(stays, func(s string) bool {
				return strings.HasPrefix(s+" ", strings.Join(words[:gone+1], " ")+" ")
			}) {
				gone++
			}
			unknown := slices.Clone(words)
			unknown[gone] = never
			for _, tail := range [][]string{{"x", "--database-url", dsn}, {"-h"}, nil} {
				code, stdout, stderr := runCLI(t, append(slices.Clone(words), tail...)...)
				wantCode, wantStdout, wantStderr := runCLI(t, append(slices.Clone(unknown), tail...)...)
				wantStderr = strings.Replace(wantStderr, strconv.Quote(never), strconv.Quote(words[gone]), 1)
				if wantCode != exitUsage {
					t.Fatalf("%v is no unknown command: exit %d, %s", unknown, wantCode, wantStderr)
				}
				if code != wantCode || stdout != wantStdout || stderr != wantStderr {
					first, _, _ := strings.Cut(stdout+stderr, "\n")
					t.Errorf("%s %v: exit %d, %q; want it answered as %v is", command, tail, code, first, unknown)
				}
			}
		})
	}
	if n := connected.Load(); n != 0 {
		t.Errorf("a removed command connected %d times", n)
	}
}
