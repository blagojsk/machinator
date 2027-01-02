package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const restrictedMessage = "forbidden: token is restricted to a project"

// TestOrganizationWritesRefuseARestrictedToken: what belongs to the organization and to no project is no business of a
// token restricted to one, which keeps its reads and the writes of its own project, and a member with one grant keeps
// the role they have in the organization.
func TestOrganizationWritesRefuseARestrictedToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	operator := f.person(t, "op2@example.test", model.RoleOperator, map[string]model.Role{f.shop.ID: model.RoleOperator})
	restricted := f.token(t, "restricted2", f.shop.ID)
	events := func() int { return len(f.actionEvents(t)) }

	host := f.host
	kept := []struct {
		name string
		do   func(p model.Principal) error
	}{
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
		case "check add", "channel add", "host tag", "route add", "status page add", "snooze add":
		default:
			continue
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
		if err := f.svc.SetTag(ctx, restricted, model.TagApplication, f.shopApp, "mine"); err != nil {
			t.Errorf("a tag on its own application: %v", err)
		}
	})
}
