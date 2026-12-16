package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// projectFixture is a Service over a real store with one host, one project
// and its production environment -- what every test below starts from.
type projectFixture struct {
	svc     *Service
	st      *store.Store
	org     *store.OrgStore
	orgID   string
	actor   model.Principal
	host    model.Host
	project model.Project
	env     model.Environment
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	svc := New(st, Config{}, nil)
	actor := model.Principal{
		OrgID: orgID,
		Token: &model.Token{Name: "deployer", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	project, err := svc.AddProject(ctx, actor, "shop", "the storefront")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := svc.ResolveEnvironment(ctx, actor, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	return &projectFixture{
		svc: svc, st: st, org: org, orgID: orgID, actor: actor,
		host: host, project: project, env: env,
	}
}

// testSecretsKey is a master key in the shape MACHINATOR_SECRETS_KEY carries.
func testSecretsKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// actionEvents returns the action events the fixture's organization has
// recorded, which is how every test below checks that a write named its
// actor.
func (f *projectFixture) actionEvents(t *testing.T) []model.Event {
	t.Helper()
	events, err := f.svc.Events(context.Background(), f.actor, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

// TestEveryWriteRecordsAnAction is CLAUDE.md's rule for anything that changes
// the hub's configuration: it writes an action event that names the actor.
func TestEveryWriteRecordsAnAction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)

	app, err := f.svc.AddApplication(ctx, f.actor, model.Application{
		ProjectID:     f.project.ID,
		EnvironmentID: f.env.ID,
		Name:          "storefront",
		Kind:          model.KindCompose,
		Source:        model.SourceOf(model.KindCompose, "github.com/acme/shop"),
		Hosts:         []string{"web-1"},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	if _, err := f.svc.AddEnvironment(ctx, f.actor, f.project.ID, "preview"); err != nil {
		t.Fatalf("AddEnvironment: %v", err)
	}
	if err := f.svc.SetTag(ctx, f.actor, model.TagApplication, app.ID, "payments"); err != nil {
		t.Fatalf("SetTag: %v", err)
	}
	if _, err := f.svc.SetVariable(ctx, f.actor, model.Variable{
		Scope: model.ApplicationScope, ScopeID: app.ID, Name: "TOKEN", Value: "s3cret", Secret: true,
	}); err != nil {
		t.Fatalf("SetVariable: %v", err)
	}

	events := f.actionEvents(t)
	tests := []struct {
		name    string
		subject string
		says    string
	}{
		{"project", "shop", "project shop added by deployer"},
		{"environment", "preview", "environment preview added by deployer"},
		{"application", "storefront", "application storefront added by deployer"},
		{"tag", "storefront", "tag payments added to application storefront by deployer"},
		{"variable", "TOKEN", "secret TOKEN set at application scope by deployer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, e := range events {
				if e.Subject == tc.subject && e.Message == tc.says {
					if e.Actor != "deployer" {
						t.Errorf("actor = %q, want deployer", e.Actor)
					}
					return
				}
			}
			t.Errorf("no action event saying %q; got %+v", tc.says, events)
		})
	}

	// The value is the one thing an event must never carry: the log is not a
	// second copy of the secret.
	t.Run("no event carries a secret's value", func(t *testing.T) {
		for _, e := range events {
			if strings.Contains(e.Message, "s3cret") {
				t.Fatalf("event %q carries the value", e.Message)
			}
		}
	})
}

// TestAddApplicationResolvesHostsAndRefusesForeignOnes is why hosts go
// through ResolveHost rather than straight into the column.
func TestAddApplicationResolvesHostsAndRefusesForeignOnes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	other, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	foreign, _, err := f.st.Org(other.ID).AddHost(ctx, "their-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	t.Run("a name becomes an id", func(t *testing.T) {
		app, err := f.svc.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "by-name",
			Kind: model.KindImage, Hosts: []string{"web-1"},
		})
		if err != nil {
			t.Fatalf("AddApplication: %v", err)
		}
		if len(app.Hosts) != 1 || app.Hosts[0] != f.host.ID {
			t.Errorf("hosts = %v, want [%s]", app.Hosts, f.host.ID)
		}
	})

	t.Run("another organization's host is not found", func(t *testing.T) {
		_, err := f.svc.AddApplication(ctx, f.actor, model.Application{
			ProjectID: f.project.ID, EnvironmentID: f.env.ID, Name: "foreign",
			Kind: model.KindImage, Hosts: []string{foreign.ID},
		})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("AddApplication with a foreign host = %v, want ErrNotFound", err)
		}
	})
}

// TestResolveEnvironmentStaysInsideItsProject: an environment id is unique
// across the organization, so without this check a path naming one project
// and another's environment would answer.
func TestResolveEnvironmentStaysInsideItsProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	other, err := f.svc.AddProject(ctx, f.actor, "billing", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	_, err = f.svc.ResolveEnvironment(ctx, f.actor, other.ID, f.env.ID)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ResolveEnvironment across projects = %v, want ErrNotFound", err)
	}
}

// TestTagRefusesATargetThatIsNotThere: tags carry no foreign key, so the
// service is what stands between a typo and a label on nothing.
func TestTagRefusesATargetThatIsNotThere(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	tests := []struct {
		name   string
		kind   model.TagKind
		target string
	}{
		{"project", model.TagProject, "nope"},
		{"environment", model.TagEnvironment, "nope"},
		{"application", model.TagApplication, "nope"},
		{"host", model.TagHost, "nope"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.svc.SetTag(ctx, f.actor, tc.kind, tc.target, "payments"); err == nil {
				t.Error("a tag was attached to nothing")
			}
		})
	}
}
