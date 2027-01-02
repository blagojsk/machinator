package hub

import (
	"context"
	"errors"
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

// startDeployAgent answers every host's commands with res.
func startDeployAgent(t *testing.T, f *deployFixture, agent *deployAgent, hostIDs ...string) {
	t.Helper()
	for _, id := range hostIDs {
		fakeAgent(t, f.fixture, id, agent.reply)
	}
}

func TestDeploymentsOfAnotherOrganizationAreNotFound(t *testing.T) {
	ctx := context.Background()
	f := newDeployFixture(t)
	queued, err := f.org.AddDeployments(ctx, model.Deployment{
		ApplicationID: f.app.ID, Kind: model.DeployKind, Actor: "deployer",
	}, []string{f.host.ID})
	if err != nil {
		t.Fatalf("AddDeployments: %v", err)
	}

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
