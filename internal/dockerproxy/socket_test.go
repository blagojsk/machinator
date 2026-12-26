package dockerproxy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlyCollectReachesDockersSocket holds this package to the rule that internal/collect alone names or dials
// Docker's socket.
func TestOnlyCollectReachesDockersSocket(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		read++
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"docker.sock", "DefaultDockerSocket"} {
			if strings.Contains(string(source), banned) {
				t.Errorf("%s names %s", name, banned)
			}
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			if path := strings.Trim(spec.Path.Value, `"`); path == "syscall" || path == "os/exec" {
				t.Errorf("%s imports %s", name, path)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && (strings.Contains(id.Name, "Dial") || id.Name == "UnixSocket") {
				t.Errorf("%s uses %s", name, id.Name)
			}
			return true
		})
	}
	if read == 0 {
		t.Fatal("no source was read")
	}
}
