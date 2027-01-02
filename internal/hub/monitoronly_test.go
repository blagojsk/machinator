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
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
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
	must(a.st.UseSecretsKey(testSecretsKey(t)))
	a.actor = a.principal("operator")
	a.host, a.relay = a.online(t, "web-1"), a.online(t, "edge-1")

	var err error
	a.project, err = a.org.AddProject(ctx, "shop", "")
	must(err)
	a.env, err = a.org.EnvironmentByName(ctx, a.project.ID, "production")
	must(err)
	a.app, err = a.org.AddApplication(ctx, model.Application{
		ProjectID: a.project.ID, EnvironmentID: a.env.ID, Name: "storefront", Kind: model.KindCompose,
		Source: model.SourceOf(model.KindCompose, "https://example.test/acme/shop.git"), Hosts: []string{a.host.ID},
	})
	must(err)
	a.task, err = a.org.AddApplicationTask(ctx, model.ApplicationTask{
		ApplicationID: a.app.ID, Name: "nightly", Argv: []string{"true"}, Schedule: "every 1h", Enabled: true,
	})
	must(err)
	a.domain, err = a.org.SetDomain(ctx, model.Domain{
		ApplicationID: a.app.ID, HostID: a.host.ID, Domain: "shop.example.test", Port: 8080,
	})
	must(err)
	a.db, err = a.org.AddDatabase(ctx, model.Database{
		ProjectID: a.project.ID, EnvironmentID: a.env.ID, HostID: a.host.ID, Name: "shop",
		Engine: model.EngineRedis, Version: "7",
	}, "pw")
	must(err)
	a.target, err = a.AddStorageTarget(ctx, a.actor, model.StorageTarget{
		Name: "offsite", Endpoint: "https://s3.example.test", Region: "eu", Bucket: "b", AccessKeyID: "AKIAEXAMPLE",
	}, "secret")
	must(err)
	a.backup, err = a.org.AddBackup(ctx, model.Backup{
		DatabaseID: a.db.ID, TargetID: a.target.ID, Key: "k", Actor: "operator",
	})
	must(err)
	a.backup.Status = model.BackupSucceeded
	a.tunnel, err = a.org.AddTunnelCredential(ctx, model.CloudflareTunnel, "edge",
		model.TunnelCredentialConfig{}, "", "")
	must(err)
	must(a.org.SetHostTunnel(ctx, a.host.ID, a.tunnel.ID, "web-1.example.test", "cf-1"))
	must(a.org.SetHostProxy(ctx, a.relay.ID, true, "ops@example.test"))
	a.host, err = a.org.HostByID(ctx, a.host.ID)
	must(err)
	a.relay, err = a.org.HostByID(ctx, a.relay.ID)
	must(err)
	cred, err := a.AddCloudCredential(ctx, a.actor, model.Hetzner, "prod", "token")
	must(err)
	a.server, err = a.org.AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: model.Hetzner, ProviderID: "srv-1", Name: "web-2", Region: "r", Size: "s",
		Image: "i", Status: model.CloudServerRunning, HostID: a.relay.ID,
	})
	must(err)
	a.runbook, err = a.org.AddRunbook(ctx, model.Runbook{
		Name: "deploy", Steps: []model.RunbookStep{{Kind: model.StepDeployApplication, Application: a.app.ID}},
	})
	must(err)
	a.run, err = a.org.AddRunbookRun(ctx, a.runbook.ID, "operator", "")
	must(err)
	a.preview, _, err = a.org.CreatePreview(ctx, store.NewPreview{
		Application: model.Application{
			ProjectID: a.project.ID, EnvironmentID: a.env.ID, Name: "storefront-x", Kind: model.KindCompose,
			Source: a.app.Source, Hosts: []string{a.host.ID},
		},
		BaseApplicationID: a.app.ID, Kind: model.PreviewBranch, Label: "x", Ref: "x", MaxCount: 5,
	})
	must(err)
	rows, err := a.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: a.app.ID, Kind: model.DeployKind, Actor: "operator",
	}, []string{a.host.ID})
	must(err)
	a.deployed = rows[0]
	a.events.take()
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
