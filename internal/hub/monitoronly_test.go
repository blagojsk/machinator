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

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

const monitorOnlyText = "refused: machinator only monitors"

// actsOf100 is every command kind of 1.0.0 that changed a host, as its hub sent them.
var actsOf100 = []model.CommandKind{
	"restart_unit", "start_unit", "stop_unit", "enable_unit", "disable_unit", "restart_container",
	"start_container", "stop_container", "start_stack", "stop_stack", "restart_stack", "docker_prune",
	"deploy_application", "rollback_application", "build_application", "remove_application",
	"run_application_task", "configure_proxy", "configure_engines", "configure_tunnel", "configure_relay",
	"backup_database", "restore_database", "save_database", "remove_database", "self_update", "open_terminal",
}

func TestBrokerQueuesOnlyTheLogKinds(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	logs := []model.CommandKind{model.UnitLogs, model.ContainerLogs, model.StreamUnitLogs, model.StreamContainerLogs}
	for _, kind := range slices.Concat(logs, actsOf100, []model.CommandKind{"made_up"}) {
		t.Run(string(kind), func(t *testing.T) {
			isLog := slices.Contains(logs, kind)
			_, err := f.newCommand(kind, "nginx", 0, "", "")
			if refused := errors.Is(err, ErrMonitorOnly); refused == isLog {
				t.Errorf("newCommand = %v", err)
			}
			cmd := model.Command{ID: commandID(), Kind: kind, Target: "nginx"}
			_, err = f.runCommand(ctx, host, cmd, time.Second)
			if refused := errors.Is(err, ErrMonitorOnly); refused == isLog {
				t.Errorf("runCommand = %v", err)
			}
			if err := f.queueOnly(host.ID, cmd); errors.Is(err, ErrMonitorOnly) == isLog {
				t.Errorf("queueOnly = %v", err)
			}
			if queued := len(f.drain(host.ID)) != 0; queued != isLog {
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
// with one warning for each, no command and no alert that nothing would resolve. TestFailUnfinishedWork holds the rows.
func TestStartFailsWhatWasUnderWay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	f.Service = New(f.st, Config{Clock: f.clock.Now}, &recordingNotifier{recorder: f.events, EventHandler: notifier})
	host := f.online(t, "web-1")
	rows := f.earlier(t, host)
	storetest.Exec(t, f.st, `INSERT INTO deployments (id, org_id, application_id, host_id, number, kind, status,
			created_at) VALUES ('de000001', $1, $2, $3, 3, 'rollback', 'running', now()),
			('de000002', $1, $2, 'gone', 3, 'rollback', 'queued', now()),
			('de000003', $1, $2, 'gone', 4, 'deploy', 'running', now())`,
		f.orgID, rows.Two.Application, host.ID)
	// The organization has one alert of an earlier release open, for the run that waits.
	if open, err := f.org.OpenAlerts(ctx); err != nil || len(open) != 1 || open[0].Key != rows.PendingAlertKey {
		t.Fatalf("open alerts = %+v, %v, want the waiting run's", open, err)
	}
	f.events.take()
	f.runOnce(t)

	type warning struct{ host, kind, subject, message string }
	byMessage := func(a, b warning) int { return strings.Compare(a.message, b.message) }
	want := []warning{
		{"", model.EventServerFailed, "web-10",
			"server web-10 was left creating and may still exist at hetzner: look there, machinator only monitors"},
		{"", model.EventServerFailed, "web-11",
			"server web-11 was left deleting and may still exist at hetzner: look there, machinator only monitors"},
		{host.ID, model.EventDeployFailed, "storefront", "deploy 4 of storefront was left running and may be half done" +
			" on web-1: look there, machinator only monitors"},
		{host.ID, model.EventDeployFailed, "api",
			"deploy 2 of api was left queued and did not start: machinator only monitors"},
		{"", model.EventDeployFailed, "api", "rollback 3 of api was left running and may be half done" +
			" on web-1: look there, machinator only monitors"},
		{"", model.EventDeployFailed, "api", "deploy 4 of api was left running and may be half done" +
			" on the removed host gone: look there, machinator only monitors"},
		{host.ID, model.EventBackupFailed, "cache",
			"a backup of cache was left running and may be incomplete: machinator only monitors"},
		{"", model.EventRunbookFailed, "release", "run " + rows.RunningRun + " of runbook release was left running and" +
			" may be half done: look at what its steps act on, machinator only monitors"},
		{"", model.EventRunbookFailed, "release", "run " + rows.ApprovedRun + " of runbook release was left approved and" +
			" did not start: machinator only monitors"},
		{"", model.EventRunbookFailed, "release", "run " + rows.PendingRun + " of runbook release was left waiting for an" +
			" approval and did not start: machinator only monitors"},
	}
	slices.SortFunc(want, byMessage)
	var got []warning
	for _, e := range f.events.take() {
		if e.Severity != model.Warning {
			t.Errorf("%q has the severity %s, want a warning", e.Message, e.Severity)
		}
		got = append(got, warning{e.HostID, e.Kind, e.Subject, e.Message})
	}
	slices.SortFunc(got, byMessage)
	if !slices.Equal(got, want) {
		t.Errorf("events = %q\nwant     %q", got, want)
	}
	stored, err := f.org.Events(ctx, store.EventFilter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range want {
		if !slices.ContainsFunc(stored, func(e model.Event) bool { return e.Message == w.message }) {
			t.Errorf("%q was not stored", w.message)
		}
	}
	if open, err := f.org.OpenAlerts(ctx); err != nil || len(open) != 0 {
		t.Errorf("open alerts = %+v, %v, want none", open, err)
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
// stored engines, for one of them: it is taken, its engine samples are kept nowhere, and nothing but the answer to a log read would
// come back.
func TestAReportOfTheFirstRelease(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	rows := f.earlier(t, host)
	body, err := os.ReadFile(filepath.Join("..", "model", "testdata", "report_1.0.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	const target = `"target_id": "targetid"`
	if !strings.Contains(string(body), target) {
		t.Fatal("the report carries no engine sample")
	}
	body = []byte(strings.ReplaceAll(string(body), target, `"target_id": "`+rows.EngineTarget+`"`))
	var r model.Report
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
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
