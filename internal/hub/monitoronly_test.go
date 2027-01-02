package hub

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/hub/tunnel"
	"github.com/blagojsk/machinator/internal/model"
)

const monitorOnlyText = "refused: machinator only monitors"

// actFixture is an organization that holds one row of everything an act can name, all of it in the project shop, and
// providers that count how often a client of theirs was built.
type actFixture struct {
	*fixture
	actor     model.Principal
	host      model.Host
	relay     model.Host
	project   model.Project
	env       model.Environment
	app       model.Application
	task      model.ApplicationTask
	domain    model.Domain
	db        model.Database
	target    model.StorageTarget
	backup    model.Backup
	tunnel    model.TunnelCredential
	server    model.CloudServer
	runbook   model.Runbook
	run       model.RunbookRun
	preview   model.Preview
	deployed  model.Deployment
	providers *atomic.Int32
}

func newActFixture(t *testing.T) *actFixture {
	t.Helper()
	a := newProviderFixture(t)
	s := storetest.ActTargets(t, a.st, a.org, a.online(t, "web-1"), a.online(t, "edge-1"))
	a.host, a.relay, a.project, a.env, a.app, a.task = s.Host, s.Relay, s.Project, s.Env, s.App, s.Task
	a.domain, a.db, a.target, a.backup, a.tunnel = s.Domain, s.Database, s.Storage, s.Backup, s.Tunnel
	a.server, a.runbook, a.run, a.preview, a.deployed = s.Server, s.Runbook, s.Run, s.Preview, s.Deployed
	a.events.take()
	return a
}

// newProviderFixture is an actFixture with its counted providers and an organization that holds nothing.
func newProviderFixture(t *testing.T) *actFixture {
	t.Helper()
	providers := &atomic.Int32{}
	a := &actFixture{providers: providers}
	a.fixture = newFixture(t, func(c *Config) {
		c.PublicURL = "https://hub.example.test"
		c.CommandTimeout, c.DeployTimeout, c.ProxyTimeout = time.Second, time.Second, time.Second
		c.TunnelProviders = func(model.TunnelProvider, model.TunnelCredentialConfig) (tunnel.Provider, error) {
			providers.Add(1)
			return &fakeTunnelProvider{}, nil
		}
		c.CloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) {
			providers.Add(1)
			return newFakeCloudProvider(), nil
		}
	})
	a.actor = a.principal("operator")
	return a
}

// who an act checks before it refuses.
type actGate int

const (
	gateOrg     actGate = iota // a token restricted to a project is refused
	gateProject                // an operator of the project
	gateAdmin                  // an owner or an admin
	gatePerson                 // a person with the operator role
	gateNone                   // nobody is asked: a platform operator's page, or a call with no caller
)

type act struct {
	name string
	gate actGate
	do   func(context.Context, model.Principal) error
}

// acts is every method of Service that would change something outside the hub, asked for with an input that is valid
// where a row has to be found first and empty where the refusal has to come before the input is read.
func (a *actFixture) acts() []act {
	var out []act
	add := func(name string, gate actGate, do func(context.Context, model.Principal) error) {
		out = append(out, act{name, gate, do})
	}
	command := func(name string, do func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)) {
		add(name, gateOrg, func(ctx context.Context, p model.Principal) error {
			_, err := do(ctx, p, a.host, "nginx")
			return err
		})
	}
	command("RestartUnit", a.RestartUnit)
	command("StartUnit", a.StartUnit)
	command("StopUnit", a.StopUnit)
	command("EnableUnit", a.EnableUnit)
	command("DisableUnit", a.DisableUnit)
	command("RestartContainer", a.RestartContainer)
	command("StartContainer", a.StartContainer)
	command("StopContainer", a.StopContainer)
	command("StartStack", a.StartStack)
	command("StopStack", a.StopStack)
	command("RestartStack", a.RestartStack)
	command("UpdateAgent", a.UpdateAgent)
	add("SetEngine", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, _, err := a.SetEngine(ctx, p, a.host, EngineInput{})
		return err
	})
	add("AddCleanupSchedule", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.AddCleanupSchedule(ctx, p, a.host, model.CleanupSchedule{})
		return err
	})
	add("RunCleanup", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.RunCleanup(ctx, p, a.host, nil)
		return err
	})
	add("CreateRunbook", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.CreateRunbook(ctx, p, model.Runbook{})
		return err
	})
	add("UpdateRunbook", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.UpdateRunbook(ctx, p, a.runbook.ID, model.Runbook{})
		return err
	})
	add("StartRunbook", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.StartRunbook(ctx, p, a.runbook.ID)
		return err
	})
	add("ApproveRun", gatePerson, func(ctx context.Context, p model.Principal) error {
		_, err := a.ApproveRun(ctx, p, a.run.ID)
		return err
	})
	add("AddApplicationTask", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.AddApplicationTask(ctx, p, a.app, model.ApplicationTask{})
		return err
	})
	add("RunApplicationTask", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.RunApplicationTask(ctx, p, a.app, a.task)
		return err
	})
	add("Deploy", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.Deploy(ctx, p, a.app, "no such ref", "")
		return err
	})
	add("Rollback", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.Rollback(ctx, p, a.app, "", "")
		return err
	})
	add("CreateHookSecret", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.CreateHookSecret(ctx, p, a.app)
		return err
	})
	add("HookDeploy", gateNone, func(ctx context.Context, _ model.Principal) error {
		_, err := a.HookDeploy(ctx, "no such application", "", nil)
		return err
	})
	add("GitHubHookDeploy", gateNone, func(ctx context.Context, _ model.Principal) error {
		_, err := a.GitHubHookDeploy(ctx, "no such source", "push", "", nil)
		return err
	})
	add("SetPreviewSettings", gateAdmin, func(ctx context.Context, p model.Principal) error {
		_, err := a.SetPreviewSettings(ctx, p, a.app.ID, PreviewSettingsUpdate{})
		return err
	})
	add("CreatePreview", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.CreatePreview(ctx, p, PreviewRequest{ApplicationID: a.app.ID})
		return err
	})
	add("RemovePreview", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.RemovePreview(ctx, p, a.preview.ID)
		return err
	})
	add("SetDomain", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.SetDomain(ctx, p, a.app, model.Domain{})
		return err
	})
	add("RemoveDomain", gateProject, func(ctx context.Context, p model.Principal) error {
		return a.RemoveDomain(ctx, p, a.app, a.domain)
	})
	add("EnableProxy", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.EnableProxy(ctx, p, a.host, "")
		return err
	})
	add("DisableProxy", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.DisableProxy(ctx, p, a.relay)
		return err
	})
	add("SetHostWildcard", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.SetHostWildcard(ctx, p, a.host, "not a domain")
		return err
	})
	add("AttachTunnel", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.AttachTunnel(ctx, p, a.relay, a.tunnel)
		return err
	})
	add("AttachRelay", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.AttachRelay(ctx, p, a.host, a.relay)
		return err
	})
	add("DetachTunnel", gateOrg, func(ctx context.Context, p model.Principal) error {
		return a.DetachTunnel(ctx, p, a.host)
	})
	add("CreateDatabase", gateProject, func(ctx context.Context, p model.Principal) error {
		_, _, err := a.CreateDatabase(ctx, p, NewDatabase{Project: a.project})
		return err
	})
	add("DestroyDatabase", gateProject, func(ctx context.Context, p model.Principal) error {
		return a.DestroyDatabase(ctx, p, a.db)
	})
	add("SetBackupSchedule", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.SetBackupSchedule(ctx, p, a.db, model.BackupSchedule{})
		return err
	})
	add("BackupDatabase", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.BackupDatabase(ctx, p, a.db, a.target.ID, "")
		return err
	})
	add("VerifyBackup", gateProject, func(ctx context.Context, p model.Principal) error {
		_, err := a.VerifyBackup(ctx, p, a.backup)
		return err
	})
	add("RestoreBackup", gateProject, func(ctx context.Context, p model.Principal) error {
		b := a.backup
		b.Status = model.BackupFailed
		_, _, err := a.RestoreBackup(ctx, p, b)
		return err
	})
	add("ProvisionServer", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.ProvisionServer(ctx, p, ProvisionRequest{})
		return err
	})
	add("DeleteServer", gateOrg, func(ctx context.Context, p model.Principal) error {
		return a.DeleteServer(ctx, p, a.server.ID)
	})
	add("RebootServer", gateOrg, func(ctx context.Context, p model.Principal) error {
		_, err := a.RebootServer(ctx, p, a.server.ID)
		return err
	})
	add("OpenTerminal", gatePerson, func(ctx context.Context, p model.Principal) error {
		_, err := a.OpenTerminal(ctx, p, a.host, "")
		return err
	})
	add("ReapplyDatabaseStack", gateNone, func(ctx context.Context, _ model.Principal) error {
		return a.ReapplyDatabaseStack(ctx, Viewer{User: model.User{IsAdmin: true}}, a.db.ID)
	})
	add("ReapplyTunnel", gateNone, func(ctx context.Context, _ model.Principal) error {
		return a.ReapplyTunnel(ctx, Viewer{User: model.User{IsAdmin: true}}, a.host.ID)
	})
	return out
}

// untouched fails the test when a row, a queue, an event or a provider differs from what before says.
func (a *actFixture) untouched(t *testing.T, before map[string]string) {
	t.Helper()
	after := storetest.Rows(t, a.st)
	for _, table := range slices.Sorted(maps.Keys(after)) {
		if after[table] != before[table] {
			t.Errorf("table %s changed: %s, was %s", table, after[table], before[table])
		}
	}
	if got := a.events.take(); len(got) != 0 {
		t.Errorf("wrote the events %v", got)
	}
	if n := a.providers.Swap(0); n != 0 {
		t.Errorf("reached a provider %d times", n)
	}
	for _, host := range []model.Host{a.host, a.relay} {
		if cmds := a.drain(host.ID); len(cmds) != 0 {
			t.Errorf("queued %s for %s", cmds[0].Kind, host.Name)
		}
	}
}

func TestEveryActIsRefused(t *testing.T) {
	a := newActFixture(t)
	owner := a.person(model.RoleOwner)
	before := storetest.Rows(t, a.st)
	for _, act := range a.acts() {
		t.Run(act.name, func(t *testing.T) {
			p := a.actor
			if act.gate == gatePerson || act.gate == gateAdmin {
				p = owner
			}
			err := act.do(context.Background(), p)
			if !errors.Is(err, ErrMonitorOnly) || err.Error() != monitorOnlyText {
				t.Errorf("error = %v, want %q", err, monitorOnlyText)
			}
			a.untouched(t, before)
		})
	}
}

// asker is somebody who may not act, with the refusal they get; a nil err is any but the product's.
type asker struct {
	p   model.Principal
	err error
}

func TestWhoIsAskingComesBeforeTheRefusal(t *testing.T) {
	a := newActFixture(t)
	restricted := model.Principal{
		OrgID: a.orgID, Token: &model.Token{Name: "ci", ProjectID: a.project.ID},
		Reach: model.ReachProjects(map[string]model.Role{a.project.ID: model.RoleAdmin}),
	}
	viewer := a.person(model.RoleViewer)
	viewer.Reach = model.ReachProjects(map[string]model.Role{a.project.ID: model.RoleViewer})
	stranger := a.person(model.RoleOperator)
	stranger.Reach = model.ReachProjects(nil)

	for _, act := range a.acts() {
		want := map[string]asker{}
		switch act.gate {
		case gateOrg:
			want["restricted token"] = asker{restricted, ErrTokenRestricted}
		case gateProject:
			want["viewer"] = asker{viewer, ErrForbidden}
			want["stranger"] = asker{stranger, store.ErrNotFound}
		case gateAdmin:
			want["viewer"] = asker{viewer, ErrNeedsEveryProject}
			want["stranger"] = asker{stranger, store.ErrNotFound}
		case gatePerson:
			want["viewer"] = asker{viewer, nil}
			want["token"] = asker{a.actor, nil}
		}
		for name, tc := range want {
			t.Run(act.name+"/"+name, func(t *testing.T) {
				err := act.do(context.Background(), tc.p)
				if err == nil || errors.Is(err, ErrMonitorOnly) || tc.err != nil && !errors.Is(err, tc.err) {
					t.Errorf("error = %v, want what the caller got before (%v)", err, tc.err)
				}
			})
		}
	}
}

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
	if _, err := f.newSelfUpdateCommand("v1.2.3"); !errors.Is(err, ErrMonitorOnly) {
		t.Errorf("newSelfUpdateCommand = %v", err)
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

func TestStartFailsWhatWasUnderWayAndActsOnNothing(t *testing.T) {
	ctx := context.Background()
	a := newActFixture(t)
	running, err := a.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: a.app.ID, Kind: model.DeployKind, Actor: "operator",
	}, []string{a.host.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.org.ClaimDeployment(ctx, running[0].ID); err != nil {
		t.Fatal(err)
	}
	approved, err := a.org.AddRunbookRun(ctx, a.runbook.ID, "operator", "owner")
	if err != nil {
		t.Fatal(err)
	}
	started, err := a.org.AddRunbookRun(ctx, a.runbook.ID, "operator", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.org.ClaimRunbookRun(ctx, started.ID); err != nil {
		t.Fatal(err)
	}
	deleting, err := a.org.AddCloudServer(ctx, model.CloudServer{
		Provider: model.Hetzner, Name: "web-10", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.org.SetCloudServerStatus(ctx, deleting.ID, model.CloudServerDeleting, ""); err != nil {
		t.Fatal(err)
	}
	a.runOnce(t)

	for _, id := range []string{a.server.ID, deleting.ID} { // the fixture's own is being created
		if got, err := a.org.CloudServerByID(ctx, id); err != nil || got.Status != model.CloudServerFailed {
			t.Errorf("server %s is %s, %v; want failed", id, got.Status, err)
		}
	}
	for _, id := range []string{a.deployed.ID, running[0].ID} {
		if d, err := a.org.DeploymentByID(ctx, id); err != nil || d.Status != model.DeploymentFailed {
			t.Errorf("deployment %s is %s, %v; want failed", id, d.Status, err)
		}
	}
	for id, want := range map[string]model.RunStatus{
		approved.ID: model.RunFailed, started.ID: model.RunFailed, a.run.ID: model.RunPendingApproval,
	} {
		if run, err := a.org.RunbookRunByID(ctx, id); err != nil || run.Status != want {
			t.Errorf("run %s is %s, %v; want %s", id, run.Status, err, want)
		}
	}
	kinds := map[string]int{}
	for _, e := range a.events.take() {
		kinds[e.Kind]++
	}
	if want := map[string]int{model.EventDeployFailed: 2, model.EventRunbookFailed: 2,
		model.EventServerFailed: 2}; !maps.Equal(kinds, want) {
		t.Errorf("wrote the events %v, want %v", kinds, want)
	}

	if _, err := a.org.AddCleanupSchedule(ctx, model.CleanupSchedule{
		HostID: a.host.ID, Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 1, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.org.SetBackupSchedule(ctx, model.BackupSchedule{
		DatabaseID: a.db.ID, TargetID: a.target.ID, EveryHours: 1, Keep: 1,
	}); err != nil {
		t.Fatal(err)
	}
	a.providers.Store(0)
	before := storetest.Rows(t, a.st)
	a.runOnce(t)
	a.untouched(t, before)
}

func TestAReportConfiguresNoEngine(t *testing.T) {
	a := newActFixture(t)
	if _, _, err := a.org.SetEngineTarget(context.Background(), store.EngineTargetInput{
		HostID: a.host.ID, Kind: model.EngineKindNginx, Name: "nginx", URL: "http://127.0.0.1/status",
	}); err != nil {
		t.Fatal(err)
	}
	if cmds := a.ingest(t, a.host, report()); len(cmds) != 0 {
		t.Errorf("the report was answered with %s", cmds[0].Kind)
	}
	if err := a.RemoveEngine(context.Background(), a.actor, a.host, "nginx"); err != nil {
		t.Errorf("RemoveEngine: %v", err)
	}
	if cmds := a.ingest(t, a.host, report()); len(cmds) != 0 {
		t.Errorf("the removal queued %s", cmds[0].Kind)
	}
}

func TestRemovingARecordReachesNothing(t *testing.T) {
	ctx := context.Background()
	for name, remove := range map[string]func(*actFixture) error{
		"application": func(a *actFixture) error { return a.DeleteApplication(ctx, a.actor, a.app.ID) },
		"environment": func(a *actFixture) error { return a.DeleteEnvironment(ctx, a.actor, a.env.ID) },
		"project":     func(a *actFixture) error { return a.DeleteProject(ctx, a.actor, a.project.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			a := newActFixture(t)
			if err := remove(a); err != nil {
				t.Fatal(err)
			}
			if _, err := a.org.ApplicationByID(ctx, a.app.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("the application is still there: %v", err)
			}
			if n := a.providers.Load(); n != 0 {
				t.Errorf("reached a provider %d times", n)
			}
			if cmds := a.drain(a.host.ID); len(cmds) != 0 {
				t.Errorf("queued %s", cmds[0].Kind)
			}
		})
	}
}

func TestRemovingWhatAnEarlierReleaseDeployedReachesNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		remove func(*actFixture, storetest.Earlier) error
		event  string
	}{
		{"an application with previews", func(a *actFixture, e storetest.Earlier) error {
			return a.DeleteApplication(ctx, a.actor, e.One.Application)
		}, "application storefront removed by operator"},
		{"the application that holds a live preview", func(a *actFixture, e storetest.Earlier) error {
			return a.DeleteApplication(ctx, a.actor, e.Preview.Application)
		}, "application storefront-pr-7 removed by operator"},
		{"the environment the previews are in", func(a *actFixture, e storetest.Earlier) error {
			return a.DeleteEnvironment(ctx, a.actor, e.PreviewEnvironment)
		}, "environment preview removed by operator"},
		{"an environment", func(a *actFixture, e storetest.Earlier) error {
			return a.DeleteEnvironment(ctx, a.actor, e.One.Environment)
		}, "environment production removed by operator"},
		{"a project", func(a *actFixture, e storetest.Earlier) error {
			return a.DeleteProject(ctx, a.actor, e.One.Project)
		}, "project shop removed by operator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newProviderFixture(t)
			a.host, a.relay = a.online(t, "web-1"), a.online(t, "edge-1")
			rows := storetest.EarlierRelease(t, a.st, a.orgID, a.host.ID, a.relay.ID)
			if err := tc.remove(a, rows); err != nil {
				t.Fatal(err)
			}
			if got := a.events.take(); len(got) != 1 || got[0].Message != tc.event {
				t.Errorf("events = %+v, want %q alone", got, tc.event)
			}
			if n := a.providers.Load(); n != 0 {
				t.Errorf("reached a provider %d times", n)
			}
			for _, host := range []model.Host{a.host, a.relay} {
				if cmds := a.drain(host.ID); len(cmds) != 0 {
					t.Errorf("queued %s for %s", cmds[0].Kind, host.Name)
				}
			}
		})
	}
}
