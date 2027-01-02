package mcpserver_test

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// stays.txt is every tool. goes.txt is every tool of 1.0.0 that went with the features that act.
var (
	//go:embed testdata/stays.txt
	staysFile string
	//go:embed testdata/goes.txt
	goesFile string
)

func linesOf(file string) []string { return strings.Split(strings.TrimSpace(file), "\n") }

func TestTheToolsListedAreTheOnesThatStay(t *testing.T) {
	stays := linesOf(staysFile)
	f := newFixture(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	listed := registeredTools(t, connect(t, server))
	for _, tool := range stays {
		if !slices.Contains(listed, tool) {
			t.Errorf("%s stays and is not listed", tool)
		}
	}
	for _, tool := range listed {
		if !slices.Contains(stays, tool) {
			t.Errorf("%s is listed and is not in stays.txt", tool)
		}
	}
}

func TestAToolThatWentAnswersLikeAnUnknownOne(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	rows := f.earlier(t, host)
	// What each tool of 1.0.0 took, every one of them a row that exists.
	args := map[string]any{"host": host.Name, "project": rows.One.ProjectName, "environment": "production",
		"application": rows.One.ApplicationName, "database": "cache", "runbook": "release", "unit": "nginx.service",
		"container": "web", "stack": rows.One.ApplicationStack, "id": rows.RunningServer}
	before := storetest.Rows(t, f.st)
	for _, caller := range []struct {
		name   string
		scopes []model.Scope
	}{{"actor", []model.Scope{model.ScopeRead, model.ScopeAct}}, {"reader", []model.Scope{model.ScopeRead}}} {
		cs := connect(t, mcpserver.NewServer(f.svc, f.principal(caller.name, caller.scopes...), "v-test", nil))
		call := func(tool string) string {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
			if err != nil {
				return err.Error()
			}
			return "a result: " + contentText(t, res)
		}
		const unknown = "no_such_tool"
		want := call(unknown)
		if !strings.Contains(want, unknown) || strings.HasPrefix(want, "a result") {
			t.Fatalf("an unknown tool answers %q, want an error that names it", want)
		}
		for _, tool := range linesOf(goesFile) {
			t.Run(caller.name+" calls "+tool, func(t *testing.T) {
				if got := call(tool); got != strings.ReplaceAll(want, unknown, tool) {
					t.Errorf("%q, want what an unknown tool answers: %q", got, strings.ReplaceAll(want, unknown, tool))
				}
			})
		}
	}
	after := storetest.Rows(t, f.st)
	for table, was := range before {
		if after[table] != was {
			t.Errorf("the calls changed %s", table)
		}
	}
	if commands, err := f.svc.WaitCommands(context.Background(), host.ID, 0); err != nil || len(commands) != 0 {
		t.Errorf("queue = %+v, %v; want it empty", commands, err)
	}
}

// A description that names a tool that went sends a model to call it.
func TestNoTextNamesAToolThatWent(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"the instructions": cs.InitializeResult().Instructions}
	for _, tool := range res.Tools {
		if slices.Contains(linesOf(staysFile), tool.Name) {
			schema, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			texts[tool.Name] = tool.Description + string(schema)
		}
	}
	for where, text := range texts {
		for _, tool := range linesOf(goesFile) {
			if strings.Contains(text, tool) {
				t.Errorf("%s names %s", where, tool)
			}
		}
	}
}
