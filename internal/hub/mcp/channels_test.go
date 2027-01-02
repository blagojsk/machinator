package mcpserver_test

import (
	"context"
	"errors"
	"testing"

	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"

	"github.com/blagojsk/machinator/v2/internal/hub"
)

// fakeTester is the hub.ChannelTester a test drives directly, without a
// network call. It also implements hub.EventHandler with a no-op Handle, the
// minimum hub.New needs to accept it as the service's notifier -- newFixture
// always passes nil, which is enough for every other tool in this package
// but not for test_channel, the one tool with something to hand a notifier.
type fakeTester struct{ err error }

func (f *fakeTester) Handle(context.Context, string, model.Event) error { return nil }
func (f *fakeTester) SendTest(context.Context, string, int64) error     { return f.err }

func TestListChannelsTool(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.AddChannel(ctx, f.principal("tester"), model.Channel{
		Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": "https://x"}, Enabled: true,
	}); err != nil {
		t.Fatalf("AddChannel: %v", err)
	}

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res := callTool(t, cs, "list_channels", nil)
	if res.IsError {
		t.Fatalf("list_channels: IsError, content = %v", res.Content)
	}
	var got []model.Channel
	decode(t, res, &got)
	if len(got) != 1 || got[0].Name != "ops" {
		t.Fatalf("list_channels = %+v, want the one channel that was added", got)
	}
	if got[0].Config["url"] != "<redacted>" {
		t.Errorf("config = %+v, want url redacted", got[0].Config)
	}
}

func TestTestChannelTool(t *testing.T) {
	t.Run("forbidden without act scope", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		ch, err := f.svc.AddChannel(ctx, f.principal("tester"), model.Channel{
			Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": "https://x"}, Enabled: true,
		})
		if err != nil {
			t.Fatalf("AddChannel: %v", err)
		}

		server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "test_channel", map[string]any{"channel": ch.Name})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("ok with an act token", func(t *testing.T) {
		st, orgID, org := storetest.OrgFixture(t)
		tester := &fakeTester{}
		svc := hub.New(st, hub.Config{}, tester)
		ctx := context.Background()
		ch, err := org.AddChannel(ctx, model.Channel{
			Name: "ops", Kind: model.ChannelWebhook, Config: map[string]string{"url": "https://x"}, Enabled: true,
		})
		if err != nil {
			t.Fatalf("AddChannel: %v", err)
		}

		actor := model.Principal{OrgID: orgID, Token: &model.Token{Name: "actor", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}}, Reach: model.ReachAll()}
		server := mcpserver.NewServer(svc, actor, "v-test", nil)
		cs := connect(t, server)

		res := callTool(t, cs, "test_channel", map[string]any{"channel": ch.Name})
		if res.IsError {
			t.Fatalf("test_channel: IsError, content = %v", res.Content)
		}
		var got hub.ChannelTestResult
		decode(t, res, &got)
		if !got.OK || got.Error != "" {
			t.Errorf("result = %+v, want ok with no error", got)
		}

		tester.err = errors.New("dial tcp: connection refused")
		res = callTool(t, cs, "test_channel", map[string]any{"channel": ch.Name})
		if res.IsError {
			t.Fatalf("test_channel: IsError, content = %v", res.Content)
		}
		decode(t, res, &got)
		if got.OK || got.Error == "" {
			t.Errorf("result = %+v, want ok false with a reason", got)
		}
	})

	t.Run("an unknown channel is a tool error", func(t *testing.T) {
		f := newFixture(t)
		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "test_channel", map[string]any{"channel": "does-not-exist"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != `not found: channel "does-not-exist"` {
			t.Errorf("content = %q", text)
		}
	})
}
