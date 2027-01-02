package hub

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

const monitorOnlyText = "refused: machinator only monitors"

func TestBrokerQueuesOnlyTheLogKinds(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, kind := range model.AllCommandKinds {
		t.Run(string(kind), func(t *testing.T) {
			_, err := f.newCommand(kind, "nginx", 0, "", "")
			if refused := errors.Is(err, ErrMonitorOnly); refused == kind.ReadOnly() {
				t.Errorf("newCommand = %v", err)
			}
			cmd := model.Command{ID: commandID(), Kind: kind, Target: "nginx"}
			_, err = f.runCommand(ctx, host, cmd, time.Second)
			if refused := errors.Is(err, ErrMonitorOnly); refused == kind.ReadOnly() {
				t.Errorf("runCommand = %v", err)
			}
			if err := f.queueOnly(host.ID, cmd); errors.Is(err, ErrMonitorOnly) == kind.ReadOnly() {
				t.Errorf("queueOnly = %v", err)
			}
			if queued := len(f.drain(host.ID)) != 0; queued != kind.ReadOnly() {
				t.Errorf("queued = %v", queued)
			}
		})
	}
	if got := ErrMonitorOnly.Error(); got != monitorOnlyText {
		t.Errorf("the refusal reads %q, want %q", got, monitorOnlyText)
	}
}

// TestOnlyTheBrokerMakesACommand keeps the one place that refuses a kind the only place that builds a command.
func TestOnlyTheBrokerMakesACommand(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if filepath.Clean(path) == filepath.Join("..", "hub", "broker.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || len(lit.Elts) == 0 {
				return true
			}
			name := ""
			switch typ := lit.Type.(type) {
			case *ast.SelectorExpr:
				name = typ.Sel.Name
			case *ast.Ident:
				name = typ.Name
			}
			if name == "Command" {
				t.Errorf("%s builds a model.Command; only the hub's broker may", fset.Position(lit.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// runOnce runs the hub's loops for as long as what it does when it starts takes.
func (f *fixture) runOnce(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// quiet fails the test when a command was queued for a host.
func (f *fixture) quiet(t *testing.T, hosts ...model.Host) {
	t.Helper()
	for _, host := range hosts {
		if cmds := f.drain(host.ID); len(cmds) != 0 {
			t.Errorf("queued %s for %s", cmds[0].Kind, host.Name)
		}
	}
}

// TestStartFailsWhatWasUnderWay: what an earlier release left under way is failed by the first start and by no other,
// with one event for each cloud server and no command. TestFailUnfinishedWork holds the rows.
func TestStartFailsWhatWasUnderWay(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	rows := f.earlier(t, host)
	f.events.take()
	f.runOnce(t)

	var got []string
	for _, e := range f.events.take() {
		if e.Kind != model.EventServerFailed || e.Severity != model.Warning {
			t.Errorf("wrote a %s event of severity %s, want a warning of a server alone", e.Kind, e.Severity)
		}
		got = append(got, e.Message)
	}
	slices.Sort(got)
	if want := []string{
		"server web-10 was left creating and may still exist at hetzner: look there, machinator only monitors",
		"server web-11 was left deleting and may still exist at hetzner: look there, machinator only monitors",
	}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	open, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range open {
		if a.Key == rows.PendingAlertKey {
			t.Error("the alert of the run that waited is still open")
		}
	}
	f.quiet(t, host)

	before := storetest.Rows(t, f.st)
	f.runOnce(t)
	after := storetest.Rows(t, f.st)
	for _, table := range slices.Sorted(maps.Keys(after)) {
		if after[table] != before[table] {
			t.Errorf("a second start changed %s", table)
		}
	}
	if got := f.events.take(); len(got) != 0 {
		t.Errorf("a second start wrote the events %v", got)
	}
	f.quiet(t, host)
}

// TestAReportOfTheFirstRelease sends what an agent of that release can report, every field of it set, to a host with
// stored engines: it is taken, its engine samples are kept nowhere, and nothing but the answer to a log read would
// come back.
func TestAReportOfTheFirstRelease(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	rows := f.earlier(t, host)
	body, err := os.ReadFile(filepath.Join("..", "model", "testdata", "report_1.0.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r model.Report
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Engines) == 0 {
		t.Fatal("the report carries no engine sample")
	}
	for i := range r.Engines {
		r.Engines[i].TargetID = rows.EngineTarget
	}
	before := storetest.Rows(t, f.st)
	if cmds := f.ingest(t, host, r); len(cmds) != 0 {
		t.Errorf("the report was answered with %s", cmds[0].Kind)
	}
	after := storetest.Rows(t, f.st)
	for _, table := range []string{"engine_targets", "postgresql_samples", "nginx_samples"} {
		if after[table] != before[table] {
			t.Errorf("the report changed %s", table)
		}
	}
	if after["samples"] == before["samples"] {
		t.Error("the report's own sample was not stored")
	}
}

func TestRemovingWhatAnEarlierReleaseDeployedReachesNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		remove func(*fixture, model.Principal, storetest.Earlier) error
		event  string
	}{
		{"an application with previews", func(f *fixture, p model.Principal, e storetest.Earlier) error {
			return f.DeleteApplication(ctx, p, e.One.Application)
		}, "application storefront removed by operator"},
		{"the application that holds a live preview", func(f *fixture, p model.Principal, e storetest.Earlier) error {
			return f.DeleteApplication(ctx, p, e.Preview.Application)
		}, "application storefront-pr-7 removed by operator"},
		{"the environment the previews are in", func(f *fixture, p model.Principal, e storetest.Earlier) error {
			return f.DeleteEnvironment(ctx, p, e.PreviewEnvironment)
		}, "environment preview removed by operator"},
		{"an environment", func(f *fixture, p model.Principal, e storetest.Earlier) error {
			return f.DeleteEnvironment(ctx, p, e.One.Environment)
		}, "environment production removed by operator"},
		{"a project", func(f *fixture, p model.Principal, e storetest.Earlier) error {
			return f.DeleteProject(ctx, p, e.One.Project)
		}, "project shop removed by operator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			host, relay := f.online(t, "web-1"), f.online(t, "edge-1")
			rows := storetest.EarlierRelease(t, f.st, f.orgID, host.ID, relay.ID)
			f.events.take()
			if err := tc.remove(f, f.principal("operator"), rows); err != nil {
				t.Fatal(err)
			}
			if got := f.events.take(); len(got) != 1 || got[0].Message != tc.event {
				t.Errorf("events = %+v, want %q alone", got, tc.event)
			}
			f.quiet(t, host, relay)
		})
	}
}
