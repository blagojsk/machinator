package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// deployFixture is the fixture in hub_test.go with what a deploy needs on
// top of it: a secrets key, because resolving an application's variables is
// the read a deploy makes, and a short deploy timeout so a host that never
// answers fails inside a test rather than in twenty minutes.
type deployFixture struct {
	*fixture
	actor model.Principal
	host  model.Host
	app   model.Application
}

func newDeployFixture(t *testing.T, hosts ...string) *deployFixture {
	t.Helper()
	ctx := context.Background()
	f := newFixture(t, func(c *Config) {
		c.CommandTimeout = 2 * time.Second
		c.DeployTimeout = 2 * time.Second
	})
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	actor := f.principal("deployer")
	if len(hosts) == 0 {
		hosts = []string{"web-1"}
	}
	online := make([]model.Host, 0, len(hosts))
	for _, name := range hosts {
		online = append(online, f.online(t, name))
	}
	ids := make([]string, 0, len(online))
	for _, h := range online {
		ids = append(ids, h.ID)
	}
	project, err := f.AddProject(ctx, actor, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, actor, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := f.AddApplication(ctx, actor, model.Application{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		Name:          "storefront",
		Kind:          model.KindCompose,
		Source: model.Source{
			"kind": "compose",
			"url":  "https://example.test/acme/shop.git",
			"ref":  "release",
			"path": "deploy/compose.yml",
		},
		Hosts: ids,
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	return &deployFixture{fixture: f, actor: actor, host: online[0], app: app}
}

// setVariable puts one variable on the fixture's application, which is what
// a deploy carries to the host.
func (f *deployFixture) setVariable(t *testing.T, name, value string, secret bool) {
	t.Helper()
	_, err := f.SetVariable(context.Background(), f.actor, model.Variable{
		Scope: model.ApplicationScope, ScopeID: f.app.ID, Name: name, Value: value, Secret: secret,
	})
	if err != nil {
		t.Fatalf("SetVariable(%q): %v", name, err)
	}
}

// deployAgent is fakeAgent for the two deploy kinds: it answers every command
// with a canned success and keeps every DeploySpec it was sent, which is what
// the payload assertions read.
type deployAgent struct {
	mu     sync.Mutex
	sent   []model.Command
	commit string
	images map[string]string
	fail   string // when set, every command comes back with this error instead
	// tunnelRevision is the stack_revision a successful configure_tunnel answers, as an updated agent does.
	tunnelRevision int
}

func (a *deployAgent) reply(cmd model.Command) model.CommandResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent = append(a.sent, cmd)
	res := model.CommandResult{ID: cmd.ID, Output: "$ docker compose up -d\nstarted\n"}
	if a.fail != "" {
		res.Error = a.fail
		return res
	}
	res.OK = true
	res.Commit = a.commit
	res.ImageSet = a.images
	if cmd.Kind == model.ConfigureTunnel {
		res.StackRevision = a.tunnelRevision
	}
	return res
}

func (a *deployAgent) commands() []model.Command {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]model.Command, len(a.sent))
	copy(out, a.sent)
	return out
}

// startDeployAgent answers every host's commands with res.
func startDeployAgent(t *testing.T, f *deployFixture, agent *deployAgent, hostIDs ...string) {
	t.Helper()
	for _, id := range hostIDs {
		fakeAgent(t, f.fixture, id, agent.reply)
	}
}

// settled polls the store until every deployment of the application has
// finished, and returns them. A deploy is deliberately asynchronous, so this
// is what every assertion about an outcome waits on.
func (f *deployFixture) settled(t *testing.T, want int) []model.Deployment {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last []model.Deployment
	for time.Now().Before(deadline) {
		rows, err := f.Deployments(context.Background(), f.actor, f.app.ID, 0)
		if err != nil {
			t.Fatalf("Deployments: %v", err)
		}
		last = rows
		done := 0
		for _, d := range rows {
			if d.Status.Done() {
				done++
			}
		}
		if done >= want && len(rows) >= want {
			// What a deployment goes on to do (its event, its preview, its routes) runs after its row is done.
			f.waitBackground()
			return rows
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d finished deployment(s); have %+v", want, last)
	return nil
}

func TestDeployQueuesOneRowPerHostAndRecordsWhatCameBack(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t, "web-1", "web-2")
	f.setVariable(t, "LOG_LEVEL", "debug", false)
	f.setVariable(t, "TOKEN", "s3cret", true)
	agent := &deployAgent{
		commit: "0123456789abcdef0123456789abcdef01234567",
		images: map[string]string{"web": "nginx@sha256:aa"},
	}
	startDeployAgent(t, f, agent, f.app.Hosts...)

	queued, err := f.Deploy(ctx, f.actor, f.app, "", "")
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if len(queued) != 2 {
		t.Fatalf("Deploy returned %d rows, want one per host", len(queued))
	}
	// The rows come back before the agent has seen anything: a request never
	// waits on a deploy.
	for _, d := range queued {
		if d.Status != model.DeploymentQueued {
			t.Errorf("a returned row is %q, want %q", d.Status, model.DeploymentQueued)
		}
		if d.Number != queued[0].Number {
			t.Errorf("rows of one deploy have numbers %d and %d, want one shared", queued[0].Number, d.Number)
		}
		if d.Actor != "deployer" {
			t.Errorf("actor = %q, want the principal's own", d.Actor)
		}
	}

	rows := f.settled(t, 2)
	for _, d := range rows {
		if d.Status != model.DeploymentSucceeded {
			t.Fatalf("deployment on %s = %q, log %q", d.HostID, d.Status, d.Log)
		}
		if d.Commit != agent.commit {
			t.Errorf("commit = %q, want %q", d.Commit, agent.commit)
		}
		if d.ImageSet["web"] != "nginx@sha256:aa" {
			t.Errorf("image set = %v, want the agent's", d.ImageSet)
		}
		if d.FinishedAt.IsZero() {
			t.Error("finished_at is unset on a finished deployment")
		}
	}
	// The log is on the deployment and not in a listing, which is what keeps
	// a page of history from carrying a fleet's build output.
	if rows[0].Log != "" {
		t.Errorf("a listed deployment carries a log: %q", rows[0].Log)
	}
	one, err := f.Deployment(ctx, f.actor, rows[0].ID)
	if err != nil {
		t.Fatalf("Deployment: %v", err)
	}
	if !strings.Contains(one.Log, "docker compose") {
		t.Errorf("the deployment's log is %q, want the agent's output", one.Log)
	}
}

func TestDeployPayloadCarriesEverythingTheHostNeeds(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	f.setVariable(t, "TOKEN", "s3cret", true)
	agent := &deployAgent{commit: "abcdef1", images: map[string]string{"web": "nginx@sha256:aa"}}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)

	sent := agent.commands()
	if len(sent) != 1 {
		t.Fatalf("the host received %d commands, want 1", len(sent))
	}
	cmd := sent[0]
	if cmd.Kind != model.DeployApplication {
		t.Errorf("kind = %q, want %q", cmd.Kind, model.DeployApplication)
	}
	if cmd.Target != f.app.Name {
		t.Errorf("target = %q, want the application's name", cmd.Target)
	}
	if cmd.Deploy == nil {
		t.Fatal("the command carries no deploy")
	}
	spec := *cmd.Deploy
	for _, c := range []struct{ got, want, what string }{
		{spec.ApplicationID, f.app.ID, "application id"},
		{spec.ApplicationName, "storefront", "application name"},
		{spec.Project, "shop", "project"},
		{spec.Environment, "production", "environment"},
		{string(spec.Kind), string(model.KindCompose), "kind"},
		{spec.Source.URL, "https://example.test/acme/shop.git", "source url"},
		{spec.Source.Ref, "release", "source ref"},
		{spec.Source.Path, "deploy/compose.yml", "compose path"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.what, c.got, c.want)
		}
	}
	// The one place a secret leaves the hub in clear: it has to become the
	// application's .env, and no ciphertext the hub sealed can be opened on
	// the host.
	if spec.Variables["TOKEN"] != "s3cret" {
		t.Errorf("TOKEN = %q, want the value in clear", spec.Variables["TOKEN"])
	}
}

func TestDeployEvents(t *testing.T) {
	ctx := context.Background()

	t.Run("a deploy that worked", func(t *testing.T) {
		f := newDeployFixture(t)
		startDeployAgent(t, f, &deployAgent{commit: "abcdef1"}, f.host.ID)
		if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
			t.Fatalf("Deploy: %v", err)
		}
		f.settled(t, 1)
		assertEventKinds(t, f, map[string]model.Severity{
			model.EventAction:          model.Info,
			model.EventDeploySucceeded: model.Info,
		})
	})

	t.Run("a deploy the host refused", func(t *testing.T) {
		f := newDeployFixture(t)
		startDeployAgent(t, f, &deployAgent{fail: "no compose file at deploy/compose.yml"}, f.host.ID)
		if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
			t.Fatalf("Deploy: %v", err)
		}
		rows := f.settled(t, 1)
		if rows[0].Status != model.DeploymentFailed {
			t.Fatalf("status = %q, want failed", rows[0].Status)
		}
		one, err := f.Deployment(ctx, f.actor, rows[0].ID)
		if err != nil {
			t.Fatalf("Deployment: %v", err)
		}
		if !strings.Contains(one.Log, "no compose file") {
			t.Errorf("the log is %q, want the host's own reason in it", one.Log)
		}
		assertEventKinds(t, f, map[string]model.Severity{
			model.EventAction:       model.Info,
			model.EventDeployFailed: model.Warning,
		})
	})
}

// assertEventKinds checks that every kind wanted was emitted at the severity
// wanted, and names the application.
//
// The row is written before the event that says so, so it waits for the hub's background work first.
func assertEventKinds(t *testing.T, f *deployFixture, want map[string]model.Severity) {
	t.Helper()
	f.waitBackground()
	events, err := f.Events(context.Background(), f.actor, store.EventFilter{})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	seen := map[string]model.Severity{}
	for _, e := range events {
		if _, ok := want[e.Kind]; !ok {
			continue
		}
		// Creating the project and the application wrote action events too;
		// the one this asserts on is the one a deploy was asked for by.
		if e.Kind == model.EventAction && !strings.Contains(e.Message, "requested by") {
			continue
		}
		seen[e.Kind] = e.Severity
		if e.Subject != f.app.Name {
			t.Errorf("%s subject = %q, want the application's name", e.Kind, e.Subject)
		}
		if e.Actor == "" {
			t.Errorf("%s names no actor", e.Kind)
		}
	}
	for kind, severity := range want {
		got, ok := seen[kind]
		if !ok {
			t.Errorf("no %s event was emitted", kind)
			continue
		}
		if got != severity {
			t.Errorf("%s severity = %q, want %q", kind, got, severity)
		}
	}
}

func TestDeployToAHostThatIsNotPollingFails(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	// No agent at all: the host reported once to come online and has stopped,
	// which is what an operator sees as a box that went away mid-deploy.
	if err := f.org.SetHostOnline(ctx, f.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	rows := f.settled(t, 1)
	if rows[0].Status != model.DeploymentFailed {
		t.Fatalf("status = %q, want failed", rows[0].Status)
	}
	one, err := f.Deployment(ctx, f.actor, rows[0].ID)
	if err != nil {
		t.Fatalf("Deployment: %v", err)
	}
	if !strings.Contains(one.Log, "not reporting") {
		t.Errorf("the log is %q, want it to say the host is not reporting", one.Log)
	}
}

func TestDeployRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("an application on no hosts", func(t *testing.T) {
		f := newDeployFixture(t)
		app := f.app
		app.Hosts = nil
		updated, err := f.UpdateApplication(ctx, f.actor, app)
		if err != nil {
			t.Fatalf("UpdateApplication: %v", err)
		}
		if _, err := f.Deploy(ctx, f.actor, updated, "", ""); !errors.Is(err, ErrNoHosts) {
			t.Errorf("Deploy = %v, want ErrNoHosts", err)
		}
	})

	t.Run("a rollback with nothing to go back to", func(t *testing.T) {
		f := newDeployFixture(t)
		if _, err := f.Rollback(ctx, f.actor, f.app, "", ""); !errors.Is(err, ErrNothingToRollBackTo) {
			t.Errorf("Rollback = %v, want ErrNothingToRollBackTo", err)
		}
	})
}

func TestRollbackPutsTheEarlierImageSetBack(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	agent := &deployAgent{commit: "1111111", images: map[string]string{"web": "nginx@sha256:one"}}
	startDeployAgent(t, f, agent, f.host.ID)

	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("first Deploy: %v", err)
	}
	f.settled(t, 1)

	agent.mu.Lock()
	agent.commit, agent.images = "2222222", map[string]string{"web": "nginx@sha256:two"}
	agent.mu.Unlock()
	if _, err := f.Deploy(ctx, f.actor, f.app, "", ""); err != nil {
		t.Fatalf("second Deploy: %v", err)
	}
	f.settled(t, 2)

	rows, err := f.Rollback(ctx, f.actor, f.app, "", "")
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if len(rows) != 1 || rows[0].Kind != model.RollbackKind {
		t.Fatalf("Rollback returned %+v, want one rollback row", rows)
	}
	if rows[0].ImageSet["web"] != "nginx@sha256:one" {
		t.Errorf("the rollback pins %v, want the first deploy's image set", rows[0].ImageSet)
	}
	if rows[0].Commit != "1111111" {
		t.Errorf("the rollback checks out %q, want the first deploy's commit", rows[0].Commit)
	}
	if rows[0].RollbackOf == "" {
		t.Error("the rollback names no deployment it is going back to")
	}
	f.settled(t, 3)

	sent := agent.commands()
	last := sent[len(sent)-1]
	if last.Kind != model.RollbackApplication {
		t.Fatalf("the host was sent %q, want %q", last.Kind, model.RollbackApplication)
	}
	if last.Deploy == nil || last.Deploy.ImageSet["web"] != "nginx@sha256:one" {
		t.Errorf("the rollback command carries %+v, want the first image set", last.Deploy)
	}
	if last.Deploy.Commit != "1111111" {
		t.Errorf("the rollback command's commit = %q, want the first deploy's", last.Deploy.Commit)
	}
}

func TestHookDeploy(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	startDeployAgent(t, f, &deployAgent{commit: "abcdef1"}, f.host.ID)

	secret, err := f.CreateHookSecret(ctx, f.actor, f.app)
	if err != nil {
		t.Fatalf("CreateHookSecret: %v", err)
	}
	body := []byte(`{"ref":"refs/heads/release"}`)

	t.Run("a signature that holds deploys", func(t *testing.T) {
		rows, err := f.HookDeploy(ctx, f.app.ID, sign(secret, body), body)
		if err != nil {
			t.Fatalf("HookDeploy: %v", err)
		}
		if len(rows) != 1 || rows[0].Actor != HookActor {
			t.Fatalf("HookDeploy returned %+v, want one row whose actor is %q", rows, HookActor)
		}
		f.settled(t, 1)
	})

	t.Run("every refusal is not found", func(t *testing.T) {
		for _, c := range []struct {
			name      string
			id        string
			signature string
		}{
			{"a wrong signature", f.app.ID, sign("another secret", body)},
			{"no signature at all", f.app.ID, ""},
			{"a signature that is not hex", f.app.ID, "sha256=zz"},
			{"an application nobody holds", "00000000", sign(secret, body)},
		} {
			t.Run(c.name, func(t *testing.T) {
				_, err := f.HookDeploy(ctx, c.id, c.signature, body)
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("HookDeploy = %v, want ErrNotFound", err)
				}
			})
		}
	})

	t.Run("a body that was altered after signing", func(t *testing.T) {
		_, err := f.HookDeploy(ctx, f.app.ID, sign(secret, body), []byte(`{"ref":"refs/heads/main"}`))
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("HookDeploy = %v, want ErrNotFound", err)
		}
	})
}

// TestHookDeployRespectsALapsedOrganization is the lapse gate's other door:
// AuthenticateHost and AuthenticateToken both check requireOpenOrganization
// once their credential has checked out, but a signed deploy hook
// authenticates by its own HMAC and reaches neither, so it has to ask on its
// own -- otherwise a disabled organization's existing hook would go on
// queuing deployments after every other door in the hub had closed.
func TestHookDeployRespectsALapsedOrganization(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	svc := New(f.st, Config{
		CommandTimeout: 2 * time.Second, DeployTimeout: 2 * time.Second, Hosted: true,
	}, f.events)

	secret, err := svc.CreateHookSecret(ctx, f.actor, f.app)
	if err != nil {
		t.Fatalf("CreateHookSecret: %v", err)
	}
	body := []byte(`{"ref":"refs/heads/release"}`)

	if err := f.st.SetOrganizationDisabled(ctx, f.orgID, f.clock.Now()); err != nil {
		t.Fatalf("SetOrganizationDisabled: %v", err)
	}
	if _, err := svc.HookDeploy(ctx, f.app.ID, sign(secret, body), body); !errors.Is(err, ErrOrganizationDisabled) {
		t.Errorf("HookDeploy on a disabled organization = %v, want ErrOrganizationDisabled", err)
	}

	if err := svc.EnableOrganization(ctx, f.orgID, "test"); err != nil {
		t.Fatalf("EnableOrganization: %v", err)
	}
	// Not polling, so the queued deployment settles as failed rather than
	// waiting out CommandTimeout -- irrelevant here, since what this asserts
	// is only that reopening the organization lifts the gate itself.
	if err := f.org.SetHostOnline(ctx, f.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}
	if _, err := svc.HookDeploy(ctx, f.app.ID, sign(secret, body), body); errors.Is(err, ErrOrganizationDisabled) {
		t.Error("HookDeploy on a reopened organization still refused as disabled")
	}
}

// sign is what a git host puts in X-Hub-Signature-256.
func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestDispatchPicksUpADeploymentNoRequestHandedOver(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	startDeployAgent(t, f, &deployAgent{commit: "abcdef1"}, f.host.ID)

	// Exactly what `mach app deploy` writes: a queued row in a database no
	// hub process handed anything to.
	rows, err := f.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: f.app.ID, Kind: model.DeployKind, Actor: "cli",
	}, f.app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	if rows[0].Status != model.DeploymentQueued {
		t.Fatalf("the row is %q, want queued", rows[0].Status)
	}

	f.dispatchDeployments(ctx)
	settled := f.settled(t, 1)
	if settled[0].Status != model.DeploymentSucceeded {
		t.Errorf("status = %q, want succeeded", settled[0].Status)
	}
	if settled[0].Actor != "cli" {
		t.Errorf("actor = %q, want the one the row carried", settled[0].Actor)
	}
}

// Several rows for one host -- what a restart leaves behind, or what the
// management CLI queues in a row -- have to reach that host in the order they
// were queued. A goroutine per row would decide that by a race, and the last
// command to arrive is the one that decides what runs on the host.
//
// Each row carries a commit of its own so the order the host saw is read off
// the commands themselves rather than inferred: five rows arriving in the one
// right order by chance is 1 in 120.
func TestDispatchRunsOneHostsDeploymentsInOrder(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	agent := &deployAgent{commit: "abcdef1"}
	startDeployAgent(t, f, agent, f.host.ID)

	deploy, err := f.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: f.app.ID, Kind: model.DeployKind, Actor: "cli",
	}, f.app.Hosts)
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}
	if len(f.app.Hosts) != 1 {
		t.Fatalf("the fixture gave the application %d hosts; this test needs one", len(f.app.Hosts))
	}

	want := []string{"aaaaaa1", "aaaaaa2", "aaaaaa3", "aaaaaa4"}
	for _, commit := range want {
		if _, err := f.org.AddDeployments(ctx, model.Deployment{
			ApplicationID: f.app.ID, Kind: model.RollbackKind, Actor: "cli",
			RollbackOf: deploy[0].ID, Commit: commit, ImageSet: map[string]string{"web": "acme/web@sha256:" + commit},
		}, f.app.Hosts); err != nil {
			t.Fatalf("AddDeployments: %v", err)
		}
	}

	f.dispatchDeployments(ctx)
	f.settled(t, len(want)+1)

	sent := agent.commands()
	if len(sent) != len(want)+1 {
		t.Fatalf("the host saw %d commands, want %d", len(sent), len(want)+1)
	}
	if sent[0].Kind != model.DeployApplication {
		t.Errorf("the host saw %s first, want the deploy that was queued first", sent[0].Kind)
	}
	got := make([]string, 0, len(want))
	for _, cmd := range sent[1:] {
		if cmd.Deploy == nil {
			t.Fatalf("a %s command carried no deploy", cmd.Kind)
		}
		got = append(got, cmd.Deploy.Commit)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the host saw the rollbacks as %v, want them in the order they were queued, %v", got, want)
	}
}

func TestDeploymentsOfAnotherOrganizationAreNotFound(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	startDeployAgent(t, f, &deployAgent{commit: "abcdef1"}, f.host.ID)
	queued, err := f.Deploy(ctx, f.actor, f.app, "", "")
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	f.settled(t, 1)

	other, err := f.st.AddOrganization(ctx, "somebody-else")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	stranger := model.Principal{OrgID: other.ID, Token: &model.Token{Name: "stranger"}, Reach: model.ReachAll()}

	if _, err := f.Deployment(ctx, stranger, queued[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Deployment for another organization = %v, want ErrNotFound", err)
	}
	if _, err := f.Deployments(ctx, stranger, f.app.ID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Deployments for another organization = %v, want ErrNotFound", err)
	}
	if _, err := f.Deploy(ctx, stranger, f.app, "", ""); err == nil {
		t.Error("Deploy for another organization's application succeeded")
	}
}
