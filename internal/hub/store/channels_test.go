package store_test

import (
	"context"
	"errors"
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

func TestAddChannelValidation(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	valid := webhookChannel("ops")
	created, err := org.AddChannel(ctx, valid)
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if created.ID == 0 {
		t.Error("AddChannel returned no id")
	}
	if created.CreatedAt.IsZero() {
		t.Error("AddChannel returned no created_at")
	}
	if created.Name != valid.Name || created.Kind != valid.Kind || created.Config["url"] != valid.Config["url"] {
		t.Errorf("AddChannel returned %+v, want it to carry back what was sent", created)
	}

	tests := []struct {
		name string
		c    model.Channel
	}{
		{"no name", model.Channel{Kind: model.ChannelWebhook, Config: map[string]string{"url": "https://x"}}},
		{"a name already taken", webhookChannel("ops")},
		{"an unknown kind", model.Channel{Name: "other", Kind: "carrier-pigeon", Config: map[string]string{}}},
		{"webhook missing url", model.Channel{Name: "other", Kind: model.ChannelWebhook, Config: map[string]string{}}},
		{"slack missing webhook_url", model.Channel{Name: "other", Kind: model.ChannelSlack, Config: map[string]string{}}},
		{"telegram missing chat_id", model.Channel{
			Name: "other", Kind: model.ChannelTelegram, Config: map[string]string{"bot_token": "t"},
		}},
		{"email missing to", model.Channel{Name: "other", Kind: model.ChannelEmail, Config: map[string]string{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			if _, err := org.AddChannel(ctx, tt.c); err == nil {
				t.Errorf("AddChannel(%+v) succeeded, want an error", tt.c)
			}
		})
	}

	if got := count(t, s, `SELECT COUNT(*) FROM channels`); got != 1 {
		t.Errorf("%d channels stored, want only the valid one", got)
	}
}

func TestChannelLookups(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	ops, err := org.AddChannel(ctx, webhookChannel("ops"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddChannel(ctx, webhookChannel("standby")); err != nil {
		t.Fatalf("AddChannel: %v", err)
	}

	t.Run("the list is sorted by name", func(t *testing.T) {
		got, err := org.ListChannels(ctx)
		if err != nil {
			t.Fatalf("ListChannels: %v", err)
		}
		if len(got) != 2 || got[0].Name != "ops" || got[1].Name != "standby" {
			t.Fatalf("ListChannels = %+v, want ops then standby", got)
		}
	})

	t.Run("by id and by name find the same channel", func(t *testing.T) {
		byID, err := org.ChannelByID(ctx, ops.ID)
		if err != nil {
			t.Fatalf("ChannelByID: %v", err)
		}
		byName, err := org.ChannelByName(ctx, "ops")
		if err != nil {
			t.Fatalf("ChannelByName: %v", err)
		}
		if byID.Name != byName.Name || byID.Config["url"] != byName.Config["url"] {
			t.Errorf("ChannelByID = %+v, ChannelByName = %+v", byID, byName)
		}
	})

	tests := []struct {
		name string
		call func() error
	}{
		{"an unknown id", func() error { _, err := org.ChannelByID(ctx, 999); return err }},
		{"an unknown name", func() error { _, err := org.ChannelByName(ctx, "nope"); return err }},
		{"deleting an unknown id", func() error { return org.DeleteChannel(ctx, 999) }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}

	t.Run("deleting a channel takes its routes with it", func(t *testing.T) {
		if _, err := org.AddRoute(ctx, model.Route{ChannelID: ops.ID, MinSeverity: model.Warning}); err != nil {
			t.Fatalf("AddRoute: %v", err)
		}
		if err := org.DeleteChannel(ctx, ops.ID); err != nil {
			t.Fatalf("DeleteChannel: %v", err)
		}
		routes, err := org.ListRoutes(ctx)
		if err != nil {
			t.Fatalf("ListRoutes: %v", err)
		}
		for _, r := range routes {
			if r.ChannelID == ops.ID {
				t.Errorf("routes = %+v, want none left pointed at the deleted channel", routes)
			}
		}
	})
}

// TestChannelsAreScopedByOrganization checks the tenancy boundary at the
// store layer: a channel added in one organization is invisible to another,
// by id, by name and in the list -- the same wall ChannelByID gives a host
// or a check.
func TestChannelsAreScopedByOrganization(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()
	orgBOrg, err := s.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(orgBOrg.ID)

	chA, err := orgA.AddChannel(ctx, webhookChannel("a-ops"))
	if err != nil {
		t.Fatalf("AddChannel(org A): %v", err)
	}

	if _, err := orgB.ChannelByID(ctx, chA.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ChannelByID from org B: err = %v, want store.ErrNotFound", err)
	}
	if _, err := orgB.ChannelByName(ctx, "a-ops"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ChannelByName from org B: err = %v, want store.ErrNotFound", err)
	}
	channelsB, err := orgB.ListChannels(ctx)
	if err != nil {
		t.Fatalf("ListChannels(org B): %v", err)
	}
	if len(channelsB) != 0 {
		t.Errorf("org B's channels = %+v, want none", channelsB)
	}
	if err := orgB.DeleteChannel(ctx, chA.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteChannel from org B: err = %v, want store.ErrNotFound", err)
	}
	// Still there, from org A's own side -- the refused delete above touched
	// nothing.
	if _, err := orgA.ChannelByID(ctx, chA.ID); err != nil {
		t.Errorf("org A's channel was removed by org B's refused delete: %v", err)
	}
}

func TestChannelsForEvent(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")

	allKindsAllHosts, err := org.AddChannel(ctx, webhookChannel("catch-all"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: allKindsAllHosts.ID, MinSeverity: model.Warning}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}

	criticalOnly, err := org.AddChannel(ctx, webhookChannel("critical-only"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: criticalOnly.ID, MinSeverity: model.Critical}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}

	oneHost, err := org.AddChannel(ctx, webhookChannel("one-host"))
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: oneHost.ID, HostID: hostID, MinSeverity: model.Info}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}

	disabledChannel := webhookChannel("disabled")
	disabledChannel.Enabled = false
	disabled, err := org.AddChannel(ctx, disabledChannel)
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(ctx, model.Route{ChannelID: disabled.ID, MinSeverity: model.Info}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}

	t.Run("a critical event on the host matches every route it clears", func(t *testing.T) {
		got, err := org.ChannelsForEvent(ctx, "unit_failed", hostID, model.Critical)
		if err != nil {
			t.Fatalf("ChannelsForEvent: %v", err)
		}
		names := channelNames(got)
		want := []string{"catch-all", "critical-only", "one-host"}
		if !equalStrings(names, want) {
			t.Errorf("channels = %v, want %v", names, want)
		}
	})

	t.Run("a warning event on another host skips the host-scoped and critical-only routes", func(t *testing.T) {
		got, err := org.ChannelsForEvent(ctx, "unit_failed", "some-other-host", model.Warning)
		if err != nil {
			t.Fatalf("ChannelsForEvent: %v", err)
		}
		names := channelNames(got)
		want := []string{"catch-all"}
		if !equalStrings(names, want) {
			t.Errorf("channels = %v, want %v", names, want)
		}
	})

	t.Run("a hostless event only matches routes with no host of their own", func(t *testing.T) {
		got, err := org.ChannelsForEvent(ctx, "check_down", "", model.Info)
		if err != nil {
			t.Fatalf("ChannelsForEvent: %v", err)
		}
		for _, c := range got {
			if c.Name == "one-host" {
				t.Errorf("channels = %v, want one-host excluded for a hostless event", channelNames(got))
			}
		}
	})
}

func channelNames(cs []model.Channel) []string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return names
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
