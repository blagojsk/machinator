package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

const restrictedMessage = "forbidden: token is restricted to a project"

// TestSharedDeployInputsNeedEveryProject is the design's table of organization-scoped writes: four need a reach of
// everything, and a restricted token is refused every row, the six that keep the role included.
func TestSharedDeployInputsNeedEveryProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	owner := f.person(t, "owner2@example.test", model.RoleOwner, nil)
	operator := f.person(t, "op2@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
	viewer := f.person(t, "viewer2@example.test", model.RoleViewer, map[string]model.Role{f.shop.ID: model.RoleViewer})
	restricted := f.token(t, "restricted2", f.shop.ID)
	free := f.token(t, "free2", "")
	events := func() int { return len(f.actionEvents(t)) }

	every := []struct {
		name string
		do   func(p model.Principal) error
	}{
		{"variable at the organization scope", func(p model.Principal) error {
			_, err := f.svc.SetVariable(ctx, p, model.Variable{Scope: model.OrganizationScope, Name: "SHARED_" + p.Actor()[:3], Value: "1"})
			return err
		}},
		{"git source", func(p model.Principal) error {
			_, err := f.svc.CreateDeployKeySource(ctx, p, "src-"+p.Actor())
			return err
		}},
		{"registry", func(p model.Principal) error {
			_, err := f.svc.CreateRegistry(ctx, p, "reg-"+p.Actor(), "registry.example.test", "u", "p")
			return err
		}},
		{"storage target", func(p model.Principal) error {
			_, err := f.svc.AddStorageTarget(ctx, p, model.StorageTarget{
				Name: "st-" + p.Actor(), Endpoint: "https://s3.example.test", Region: "r", Bucket: "b", AccessKeyID: "AK"}, "secret")
			return err
		}},
	}
	for _, row := range every {
		for _, tc := range []struct {
			name   string
			p      model.Principal
			refuse bool
		}{{"owner", owner, false}, {"unrestricted token", free, false}, {"operator with one grant", operator, true},
			{"restricted token", restricted, true}, {"viewer with a grant", viewer, true}} {
			t.Run(row.name+"/"+tc.name, func(t *testing.T) {
				before := events()
				err := row.do(tc.p)
				if !tc.refuse {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					return
				}
				if !errors.Is(err, ErrForbidden) {
					t.Fatalf("answered %v, want ErrForbidden", err)
				}
				if events() != before {
					t.Error("a refused write recorded an action event")
				}
			})
		}
	}

	host := f.host
	kept := []struct {
		name string
		do   func(p model.Principal) error
	}{
		{"unit restart", func(p model.Principal) error { _, err := f.svc.RestartUnit(ctx, p, host, "nginx.service"); return err }},
		{"container stop", func(p model.Principal) error { _, err := f.svc.StopContainer(ctx, p, host, "web"); return err }},
		{"stack restart", func(p model.Principal) error { _, err := f.svc.RestartStack(ctx, p, host, "shop"); return err }},
		{"engine delete", func(p model.Principal) error { return f.svc.RemoveEngine(ctx, p, host, "primary") }},
		{"agent update", func(p model.Principal) error { _, err := f.svc.UpdateAgent(ctx, p, host, "v0.3.1"); return err }},
		{"cleanup run", func(p model.Principal) error {
			_, err := f.svc.RunCleanup(ctx, p, host, []model.PruneKind{model.PruneImages})
			return err
		}},
		{"proxy switch", func(p model.Principal) error { _, err := f.svc.EnableProxy(ctx, p, host, "a@example.test"); return err }},
		{"wildcard set", func(p model.Principal) error {
			_, err := f.svc.SetHostWildcard(ctx, p, host, "apps.example.test")
			return err
		}},
		{"tunnel detach", func(p model.Principal) error { return f.svc.DetachTunnel(ctx, p, host) }},
		{"tunnel credential add", func(p model.Principal) error {
			_, err := f.svc.AddTunnelCredential(ctx, p, model.TunnelProvider("cloudflare"), "t", "acct", "tok", "")
			return err
		}},
		{"cloud server delete", func(p model.Principal) error { return f.svc.DeleteServer(ctx, p, "nothing") }},
		{"check add", func(p model.Principal) error {
			_, err := f.svc.AddCheck(ctx, p, model.Check{Name: "c-" + p.Actor(), URL: "https://example.test",
				IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true})
			return err
		}},
		{"alert rule add", func(p model.Principal) error {
			_, err := f.svc.CreateAlertRule(ctx, p, model.AlertRule{}, "")
			return err
		}},
		{"channel add", func(p model.Principal) error {
			_, err := f.svc.AddChannel(ctx, p, webhookChannel("c-"+p.Actor()))
			return err
		}},
		{"channel test", func(p model.Principal) error { _, err := f.svc.TestChannel(ctx, p, 1); return err }},
		{"route add", func(p model.Principal) error { _, err := f.svc.AddRoute(ctx, p, model.Route{}); return err }},
		{"snooze add", func(p model.Principal) error { _, err := f.svc.AddSnooze(ctx, p, SnoozeRequest{}); return err }},
		{"status page add", func(p model.Principal) error { _, err := f.svc.AddStatusPage(ctx, p, model.StatusPage{}); return err }},
		{"runbook add", func(p model.Principal) error { _, err := f.svc.CreateRunbook(ctx, p, model.Runbook{}); return err }},
		{"runbook run", func(p model.Principal) error { _, err := f.svc.StartRunbook(ctx, p, "nothing"); return err }},
		{"host tag", func(p model.Principal) error { return f.svc.SetTag(ctx, p, model.TagHost, host.ID, "edge") }},
	}
	for _, row := range kept {
		t.Run("a restricted token is refused "+row.name, func(t *testing.T) {
			before := events()
			err := row.do(restricted)
			if !errors.Is(err, ErrTokenRestricted) || err.Error() != restrictedMessage {
				t.Fatalf("answered %v, want %q", err, restrictedMessage)
			}
			if events() != before {
				t.Error("a refused write recorded an action event")
			}
		})
	}
	for _, row := range kept {
		switch row.name {
		case "check add", "channel add", "host tag", "runbook add", "route add", "status page add", "snooze add":
		default:
			continue // the rest would send a command to a host
		}
		t.Run("the role is kept for the operator: "+row.name, func(t *testing.T) {
			err := row.do(operator)
			if errors.Is(err, ErrTokenRestricted) || errors.Is(err, ErrNeedsEveryProject) {
				t.Fatalf("the operator was narrowed: %v", err)
			}
		})
	}
	t.Run("a restricted token keeps its reads and its own project's writes", func(t *testing.T) {
		if _, err := f.svc.ListHosts(ctx, restricted); err != nil {
			t.Errorf("ListHosts: %v", err)
		}
		if _, err := f.svc.ListGitSources(ctx, restricted); err != nil {
			t.Errorf("ListGitSources: %v", err)
		}
		if _, err := f.svc.ListRegistries(ctx, restricted); err != nil {
			t.Errorf("ListRegistries: %v", err)
		}
		if _, err := f.svc.SetVariable(ctx, restricted, model.Variable{
			Scope: model.ApplicationScope, ScopeID: f.shopApp.ID, Name: "OWN", Value: "1"}); err != nil {
			t.Errorf("a variable on its own application: %v", err)
		}
		if err := f.svc.SetTag(ctx, restricted, model.TagApplication, f.shopApp.ID, "mine"); err != nil {
			t.Errorf("a tag on its own application: %v", err)
		}
	})
}
