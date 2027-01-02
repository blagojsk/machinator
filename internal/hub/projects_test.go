package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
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
	project := storetest.Project(t, st, orgID, "shop")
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

	app := storetest.Application(t, f.st, f.env, "storefront", f.host.ID)
	for _, write := range []struct {
		name string
		do   func() error
	}{
		{"SetTag", func() error { return f.svc.SetTag(ctx, f.actor, model.TagApplication, app, "payments") }},
		{"UnsetTag", func() error { return f.svc.UnsetTag(ctx, f.actor, model.TagApplication, app, "payments") }},
		{"DeleteApplication", func() error { return f.svc.DeleteApplication(ctx, f.actor, app) }},
		{"DeleteEnvironment", func() error { return f.svc.DeleteEnvironment(ctx, f.actor, f.env.ID) }},
		{"DeleteProject", func() error { return f.svc.DeleteProject(ctx, f.actor, f.project.ID) }},
	} {
		if err := write.do(); err != nil {
			t.Fatalf("%s: %v", write.name, err)
		}
	}

	events := f.actionEvents(t)
	tests := []struct {
		name    string
		subject string
		says    string
	}{
		{"tag", "storefront", "tag payments added to application storefront by deployer"},
		{"untag", "storefront", "tag payments removed from application storefront by deployer"},
		{"application", "storefront", "application storefront removed by deployer"},
		{"environment", "production", "environment production removed by deployer"},
		{"project", "shop", "project shop removed by deployer"},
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
}

// TestResolveEnvironmentStaysInsideItsProject: an environment id is unique
// across the organization, so without this check a path naming one project
// and another's environment would answer.
func TestResolveEnvironmentStaysInsideItsProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newProjectFixture(t)
	other := storetest.Project(t, f.st, f.orgID, "billing")
	_, err := f.svc.ResolveEnvironment(ctx, f.actor, other.ID, f.env.ID)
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
