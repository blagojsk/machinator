package mcpserver_test

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tests in this file drive the MCP SDK itself, over the streamable HTTP
// handler, for the three behaviours the registry of subscribed sessions is
// built on. They need no database: what is under test is the SDK at the
// version go.mod names, so a bump that changes one of them fails here first.

// warnCounter counts the warnings the SDK logs, which is how it reports a
// notification it could not deliver.
type warnCounter struct{ n atomic.Int64 }

func (w *warnCounter) Enabled(context.Context, slog.Level) bool { return true }
func (w *warnCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		w.n.Add(1)
	}
	return nil
}
func (w *warnCounter) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnCounter) WithGroup(string) slog.Handler      { return w }

// sdkProbe is a streamable handler whose getServer counts its calls and
// remembers the server each subscription was made through.
type sdkProbe struct {
	calls atomic.Int64
	warns warnCounter

	mu         sync.Mutex
	subscribed map[string]*mcp.Server
	arrived    chan struct{}
}

func (p *sdkProbe) handler(stateless bool) http.Handler {
	p.subscribed = map[string]*mcp.Server{}
	p.arrived = make(chan struct{}, 64)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		p.calls.Add(1)
		var server *mcp.Server
		server = mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "v0"}, &mcp.ServerOptions{
			Logger: slog.New(&p.warns),
			SubscribeHandler: func(_ context.Context, req *mcp.SubscribeRequest) error {
				p.mu.Lock()
				p.subscribed[req.Params.URI] = server
				p.mu.Unlock()
				select {
				case p.arrived <- struct{}{}:
				default:
				}
				return nil
			},
			UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
		})
		server.AddResource(&mcp.Resource{URI: "machinator://fleet", Name: "fleet"},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{}, nil
			})
		mcp.AddTool(server, &mcp.Tool{Name: "ping"}, func(context.Context, *mcp.CallToolRequest, struct{}) (
			*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: stateless})
}

func (p *sdkProbe) serverFor(t *testing.T, uri string) *mcp.Server {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		p.mu.Lock()
		s := p.subscribed[uri]
		p.mu.Unlock()
		if s != nil {
			return s
		}
		select {
		case <-p.arrived:
		case <-timeout:
			t.Fatalf("no subscription to %s reached SubscribeHandler", uri)
		}
	}
}

func TestSDKSubscriptionPath(t *testing.T) {
	const uri = "machinator://fleet"

	t.Run("getServer is called on every request", func(t *testing.T) {
		probe := &sdkProbe{}
		srv := httptest.NewServer(probe.handler(false))
		defer srv.Close()

		cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "v0"}, nil).Connect(
			context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL},
			&mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer cs.Close()
		before := probe.calls.Load()
		const calls = 25
		for range calls {
			if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ping"}); err != nil {
				t.Fatalf("CallTool: %v", err)
			}
		}
		if got := probe.calls.Load() - before; got < calls {
			t.Errorf("getServer ran %d times for %d tool calls, want at least one per call", got, calls)
		}
	})

	for _, tc := range []struct {
		name      string
		version   string
		stateless bool
		want      string
	}{
		{"a client speaking 2025-11-25", "2025-11-25", false, "2025-11-25"},
		{"a 2026-07-28 client falls back on the stateful handler the hub uses", "2026-07-28", false, "2025-11-25"},
		{"a 2026-07-28 client on a stateless handler", "2026-07-28", true, "2026-07-28"},
	} {
		t.Run("subscribe reaches SubscribeHandler and ResourceUpdated: "+tc.name, func(t *testing.T) {
			probe := &sdkProbe{}
			srv := httptest.NewServer(probe.handler(tc.stateless))
			defer srv.Close()

			updated := make(chan string, 8)
			client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "v0"}, &mcp.ClientOptions{
				ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
					select {
					case updated <- req.Params.URI:
					default:
					}
				},
			})
			cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL},
				&mcp.ClientSessionOptions{ProtocolVersion: tc.version})
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			defer cs.Close()
			if got := cs.InitializeResult().ProtocolVersion; got != tc.want {
				t.Fatalf("negotiated %q, want %q", got, tc.want)
			}
			// Under the 2026-07-28 protocol Subscribe is a held request, so it cannot be waited on.
			go func() { _ = cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: uri}) }()
			server := probe.serverFor(t, uri)
			// The SDK records the subscription only after SubscribeHandler returns, and sends an update to nobody before
			// that, so the update is sent until one arrives.
			timeout := time.After(5 * time.Second)
			for {
				err := server.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{URI: uri})
				if err != nil {
					t.Fatalf("ResourceUpdated: %v", err)
				}
				select {
				case got := <-updated:
					if got != uri {
						t.Errorf("notified of %q, want %q", got, uri)
					}
					return
				case <-time.After(10 * time.Millisecond):
				case <-timeout:
					t.Fatal("the subscribed client was never notified")
				}
			}
		})
	}

	t.Run("a notification for a session with no stream open is dropped, not held", func(t *testing.T) {
		probe := &sdkProbe{}
		srv := httptest.NewServer(probe.handler(false))
		defer srv.Close()

		client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "v0"}, nil)
		cs, err := client.Connect(context.Background(),
			&mcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		if err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer cs.Close()
		if err := cs.Subscribe(context.Background(), &mcp.SubscribeParams{URI: uri}); err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		server := probe.serverFor(t, uri)

		const sent = 5000
		for range sent {
			if err := server.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{URI: uri}); err != nil {
				t.Fatalf("ResourceUpdated: %v", err)
			}
		}
		if got := probe.warns.n.Load(); got < sent {
			t.Errorf("the SDK logged %d undelivered warnings for %d notifications, want one each", got, sent)
		}

		// Opening the stream afterwards replays nothing: there is no event store to replay from.
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Mcp-Session-Id", cs.ID())
		req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data:") {
				t.Errorf("a held notification was replayed when the stream opened: %s", sc.Text())
			}
		}
	})
}
