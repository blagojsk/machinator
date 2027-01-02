package hub

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func webhookChannel(name string) model.Channel {
	return model.Channel{
		Name:    name,
		Kind:    model.ChannelWebhook,
		Config:  map[string]string{"url": "https://" + name + ".example.com/hook"},
		Enabled: true,
	}
}

func TestResolveChannel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("claude")
	created, err := f.AddChannel(ctx, p, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}

	tests := []struct {
		name     string
		idOrName string
		wantErr  bool
	}{
		{"by id", strconv.FormatInt(created.ID, 10), false},
		{"by name", "ops", false},
		{"an unknown id is not found", "99", true},
		{"an unknown name is not found", "other", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.ResolveChannel(ctx, p, tt.idOrName)
			if tt.wantErr {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("err = %v, want store.ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveChannel(%q): %v", tt.idOrName, err)
			}
			if got.ID != created.ID {
				t.Errorf("id = %d, want %d", got.ID, created.ID)
			}
		})
	}
}

func TestChannelLifecycleEmitsActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("claude")

	created, err := f.AddChannel(ctx, p, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	channels, err := f.ListChannels(ctx, p)
	if err != nil {
		t.Fatalf("ListChannels: %v", err)
	}
	if len(channels) != 1 || channels[0].Name != "ops" {
		t.Fatalf("ListChannels = %+v, want the one that was added", channels)
	}

	blagoj := f.principal("blagoj")
	if err := f.DeleteChannel(ctx, blagoj, created.ID); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	events := f.events.take()
	if len(events) != 2 {
		t.Fatalf("emitted %d events, want 2", len(events))
	}
	for i, want := range []string{"claude", "blagoj"} {
		if events[i].Kind != model.EventAction || events[i].Actor != want || events[i].Subject != "ops" {
			t.Errorf("event %d = %+v, want an action on ops by %s", i, events[i], want)
		}
	}
	if err := f.DeleteChannel(ctx, blagoj, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want store.ErrNotFound", err)
	}
}

func TestTestChannel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	claude := f.principal("claude")
	created, err := f.AddChannel(ctx, claude, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	f.events.take() // the channel's own action event, not what this test asserts on

	blagoj := f.principal("blagoj")

	t.Run("a successful delivery reports ok and still records an action", func(t *testing.T) {
		res, err := f.TestChannel(ctx, blagoj, created.ID)
		if err != nil {
			t.Fatalf("TestChannel: %v", err)
		}
		if !res.OK || res.Error != "" {
			t.Errorf("result = %+v, want OK with no error", res)
		}
		if got := f.events.tested; len(got) != 1 || got[0] != created.ID {
			t.Errorf("SendTest calls = %v, want [%d]", got, created.ID)
		}
		events := f.events.take()
		if len(events) != 1 || events[0].Kind != model.EventAction || events[0].Actor != "blagoj" {
			t.Errorf("events = %+v, want one action by blagoj", events)
		}
	})

	t.Run("a failed delivery reports the reason and is not returned as an error", func(t *testing.T) {
		f.events.testErr = errors.New("dial tcp: connection refused")
		res, err := f.TestChannel(ctx, blagoj, created.ID)
		if err != nil {
			t.Fatalf("TestChannel: %v", err)
		}
		if res.OK || res.Error == "" {
			t.Errorf("result = %+v, want OK false with a reason", res)
		}
		f.events.take()
	})

	t.Run("an unknown channel is not found", func(t *testing.T) {
		if _, err := f.TestChannel(ctx, blagoj, 999); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("no notifier configured is a plain error, not a panic", func(t *testing.T) {
		bare := newFixture(t)
		bare.handler = nil
		bareClaude := bare.principal("claude")
		created, err := bare.AddChannel(ctx, bareClaude, webhookChannel("bare"))
		if err != nil {
			t.Fatalf("AddChannel: %v", err)
		}
		if _, err := bare.TestChannel(ctx, bare.principal("blagoj"), created.ID); err == nil {
			t.Error("TestChannel succeeded, want an error with no notifier configured")
		}
	})
}

func TestRouteLifecycleEmitsActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	claude := f.principal("claude")
	ch, err := f.AddChannel(ctx, claude, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	f.events.take() // the channel's own action event, not what this test asserts on

	created, err := f.AddRoute(ctx, claude, model.Route{ChannelID: ch.ID, MinSeverity: model.Warning})
	if err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	routes, err := f.ListRoutes(ctx, claude)
	if err != nil {
		t.Fatalf("ListRoutes: %v", err)
	}
	if len(routes) != 1 || routes[0].ID != created.ID {
		t.Fatalf("ListRoutes = %+v, want the one that was added", routes)
	}

	blagoj := f.principal("blagoj")
	if err := f.DeleteRoute(ctx, blagoj, created.ID); err != nil {
		t.Fatalf("DeleteRoute: %v", err)
	}
	events := f.events.take()
	if len(events) != 2 {
		t.Fatalf("emitted %d events, want 2", len(events))
	}
	for i, want := range []string{"claude", "blagoj"} {
		if events[i].Kind != model.EventAction || events[i].Actor != want || events[i].Subject != "ops" {
			t.Errorf("event %d = %+v, want an action on channel ops by %s", i, events[i], want)
		}
	}
	if err := f.DeleteRoute(ctx, blagoj, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want store.ErrNotFound", err)
	}

	t.Run("an unknown channel is refused before a row is written", func(t *testing.T) {
		if _, err := f.AddRoute(ctx, claude, model.Route{ChannelID: 999, MinSeverity: model.Warning}); err == nil {
			t.Error("AddRoute succeeded, want an error for an unknown channel")
		}
		f.events.take()
	})
}

// TestChannelsAndRoutesAreIsolatedAcrossOrganizations checks that a channel
// belongs to exactly one organization at the Service layer: org A cannot
// list, resolve, test or delete org B's channel, each answering
// store.ErrNotFound — the same "not found" a foreign host or check gets.
// TestEventInOneOrganizationNeverReachesAnothersChannel, in
// internal/hub/alert, is the matching check one layer down: a route in one
// organization never delivers an event raised in another.
func TestChannelsAndRoutesAreIsolatedAcrossOrganizations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	orgB, err := f.st.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	pA := f.principal("claude")
	pB := model.Principal{OrgID: orgB.ID, Token: &model.Token{Name: "someone-else"}, Reach: model.ReachAll()}

	chB, err := f.AddChannel(ctx, pB, webhookChannel("b-ops"))
	if err != nil {
		t.Fatalf("AddChannel(org B): %v", err)
	}
	f.events.take()

	t.Run("org A cannot list org B's channel", func(t *testing.T) {
		channels, err := f.ListChannels(ctx, pA)
		if err != nil {
			t.Fatalf("ListChannels(org A): %v", err)
		}
		for _, c := range channels {
			if c.ID == chB.ID {
				t.Errorf("org A's ListChannels includes org B's channel %+v", c)
			}
		}
	})

	t.Run("org A cannot resolve org B's channel by id or by name", func(t *testing.T) {
		if _, err := f.ResolveChannel(ctx, pA, strconv.FormatInt(chB.ID, 10)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveChannel(by id) err = %v, want store.ErrNotFound", err)
		}
		if _, err := f.ResolveChannel(ctx, pA, "b-ops"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveChannel(by name) err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("org A cannot test org B's channel", func(t *testing.T) {
		if _, err := f.TestChannel(ctx, pA, chB.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("TestChannel err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("org A cannot delete org B's channel", func(t *testing.T) {
		if err := f.DeleteChannel(ctx, pA, chB.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("DeleteChannel err = %v, want store.ErrNotFound", err)
		}
		// Still there, from org B's own side.
		if _, err := f.ResolveChannel(ctx, pB, strconv.FormatInt(chB.ID, 10)); err != nil {
			t.Errorf("org B's channel was removed by org A's refused delete: %v", err)
		}
	})
}
