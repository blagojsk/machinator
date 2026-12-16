package agentaos

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The inventory of everything in this package that was modelled from indirect evidence.
//
// The count is written down on purpose. AgentaOS publishes no API reference, so a guess is a normal
// thing to have to make and a normal thing to forget you made — and a marker that can be added without
// anybody noticing is decoration rather than a record. Adding or removing one fails this test and
// forces the number, and the reason, to be looked at.
//
// The Java module gets this from a runtime annotation and reflection. Go has neither, so the marker is
// a "Provisional:" paragraph in a doc comment and the inventory is taken by parsing this package's own
// source — which is also what a reader of the documentation sees, where an annotation is not.
const wantProvisionalCount = 13

// provisionalMarker is the line that opens the evidence paragraph in a doc comment.
const provisionalMarker = "Provisional:"

// provisionalEntry is one marked declaration and what its marker rests on.
type provisionalEntry struct {
	name     string
	evidence string
}

// provisionalInventory parses this package and collects every declaration whose doc comment carries a
// provisional marker. The package comment is skipped: it describes the convention rather than using it.
func provisionalInventory(t *testing.T) []provisionalEntry {
	t.Helper()
	sources, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading this package's directory: %v", err)
	}

	var entries []provisionalEntry
	add := func(name string, doc *ast.CommentGroup) {
		evidence, marked := evidenceIn(doc)
		if marked {
			entries = append(entries, provisionalEntry{name: name, evidence: evidence})
		}
	}
	fileSet := token.NewFileSet()
	for _, source := range sources {
		name := source.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, name, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		for _, declaration := range file.Decls {
			switch typed := declaration.(type) {
			case *ast.FuncDecl:
				add(functionName(typed), typed.Doc)
			case *ast.GenDecl:
				add(specNames(typed), typed.Doc)
				for _, spec := range typed.Specs {
					collectSpec(spec, add)
				}
			}
		}
	}
	slices.SortFunc(entries, func(a, b provisionalEntry) int { return strings.Compare(a.name, b.name) })
	return entries
}

func collectSpec(spec ast.Spec, add func(string, *ast.CommentGroup)) {
	switch typed := spec.(type) {
	case *ast.ValueSpec:
		add(strings.Join(identNames(typed.Names), ", "), typed.Doc)
	case *ast.TypeSpec:
		add(typed.Name.Name, typed.Doc)
		structure, ok := typed.Type.(*ast.StructType)
		if !ok || structure.Fields == nil {
			return
		}
		for _, field := range structure.Fields.List {
			add(typed.Name.Name+"."+strings.Join(identNames(field.Names), ", "), field.Doc)
		}
	}
}

func functionName(function *ast.FuncDecl) string {
	if function.Recv == nil || len(function.Recv.List) == 0 {
		return function.Name.Name
	}
	receiver := function.Recv.List[0].Type
	if star, ok := receiver.(*ast.StarExpr); ok {
		receiver = star.X
	}
	if named, ok := receiver.(*ast.Ident); ok {
		return named.Name + "." + function.Name.Name
	}
	return function.Name.Name
}

func specNames(declaration *ast.GenDecl) string {
	var names []string
	for _, spec := range declaration.Specs {
		switch typed := spec.(type) {
		case *ast.ValueSpec:
			names = append(names, identNames(typed.Names)...)
		case *ast.TypeSpec:
			names = append(names, typed.Name.Name)
		}
	}
	return strings.Join(names, ", ")
}

func identNames(idents []*ast.Ident) []string {
	names := make([]string, 0, len(idents))
	for _, ident := range idents {
		names = append(names, ident.Name)
	}
	return names
}

// evidenceIn is everything a doc comment says after its provisional marker.
func evidenceIn(doc *ast.CommentGroup) (string, bool) {
	if doc == nil {
		return "", false
	}
	text := doc.Text()
	at := strings.Index(text, provisionalMarker)
	if at < 0 {
		return "", false
	}
	return strings.TrimSpace(text[at+len(provisionalMarker):]), true
}

func TestEveryProvisionalElementStatesItsEvidence(t *testing.T) {
	inventory := provisionalInventory(t)

	for _, entry := range inventory {
		t.Run(entry.name, func(t *testing.T) {
			if entry.evidence == "" {
				t.Errorf("%s is marked provisional and says nothing about what it rests on", entry.name)
			}
			// A marker that names no source is the decoration this test exists to prevent.
			if !strings.Contains(entry.evidence, "packages/pay") &&
				!strings.Contains(entry.evidence, "types.ts") &&
				!strings.Contains(entry.evidence, "packages/wallet") {
				t.Errorf("%s states %q, which names no file in the SDK", entry.name, entry.evidence)
			}
		})
	}

	if len(inventory) != wantProvisionalCount {
		names := make([]string, 0, len(inventory))
		for _, entry := range inventory {
			names = append(names, entry.name)
		}
		t.Errorf("the inventory has %d entries, want %d: %v\n"+
			"adding a provisional marker without agreeing the number is what this test exists to catch",
			len(inventory), wantProvisionalCount, names)
	}
}

func TestTheInventoryCoversTheThingsThisAdapterHadToGuessAt(t *testing.T) {
	inventory := provisionalInventory(t)
	named := make(map[string]bool, len(inventory))
	for _, entry := range inventory {
		named[entry.name] = true
	}

	// Each of these is a decision no source states, mirroring the Java module's own inventory.
	for _, want := range []string{
		"EventID",              // AgentaOS sends no event id; this one is synthesised
		"SignatureHeader",      // read from an example app, never from the SDK
		"DefaultPageSize",      // three sources, three different defaults
		"MerchantReferenceKey", // the metadata round trip nothing demonstrates
		"Provider.Reconcile",   // paging a list because no retrieve is declared
		"DunningIsOver",        // which statuses mean the retries have stopped
		"moneyFromMinorUnits",  // the minor-unit exponent for anything but EUR and USD
		"Checkout.X402URL",     // the SDK and the wallet disagree about whether it is returned
	} {
		t.Run(want, func(t *testing.T) {
			if !named[want] {
				t.Errorf("%s is not in the inventory", want)
			}
		})
	}

	t.Run("the five subscription webhooks the README does not document", func(t *testing.T) {
		count := 0
		for name := range named {
			if strings.HasPrefix(name, "EventSubscription") {
				count++
			}
		}
		if count != 5 {
			t.Errorf("%d subscription event types are marked provisional, want 5", count)
		}
	})
}
