package mcpserver_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// countingFeed is the service's broker with its subscriptions counted.
type countingFeed struct {
	svc        *hub.Service
	subscribed atomic.Int32
	released   atomic.Int32
}

func (c *countingFeed) Subscribe(org string) (<-chan hub.Update, func()) {
	c.subscribed.Add(1)
	ch, release := c.svc.Subscribe(org)
	var once sync.Once
	return ch, func() { once.Do(func() { c.released.Add(1); release() }) }
}

func (c *countingFeed) open() int { return int(c.subscribed.Load() - c.released.Load()) }

// hubOnHTTP is the MCP handler of a fixture's service on a real HTTP server.
type hubOnHTTP struct {
	url      string
	registry *mcpserver.Registry
	feed     *countingFeed
	clock    *fakeClock
	f        *fixture
}

func startHubOnHTTP(t *testing.T, f *fixture) *hubOnHTTP {
	t.Helper()
	h := &hubOnHTTP{f: f, clock: newFakeClock(), feed: &countingFeed{svc: f.svc}}
	h.registry = mcpserver.NewRegistry(h.feed, h.clock)
	server := httptest.NewServer(mcpserver.HandlerWithOptions(f.svc, "v-test", nil, mcpserver.Options{
		Clock: h.clock, Feed: h.feed, Registry: h.registry,
	}))
	t.Cleanup(server.Close)
	h.url = server.URL
	return h
}

var tokenSeq int

// tokenFor mints a token of org (the fixture's, or another) and returns its secret.
func tokenFor(t *testing.T, org interface {
	CreateToken(context.Context, string, []model.Scope, time.Time, string) (model.Token, string, error)
}, scopes ...model.Scope) string {
	t.Helper()
	tokenSeq++
	_, secret, err := org.CreateToken(context.Background(), fmt.Sprintf("http-agent-%d", tokenSeq), scopes, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return secret
}

func (h *hubOnHTTP) client(t *testing.T, secret string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint: h.url, HTTPClient: &http.Client{Transport: bearerTransport{secret: secret}},
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "http-test-client", Version: "v0.0.0"}, opts).
		Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// updates collects the resource URIs a client was told changed.
type updates struct{ ch chan string }

func newUpdates() *updates { return &updates{ch: make(chan string, 64)} }

func (u *updates) options() *mcp.ClientOptions {
	return &mcp.ClientOptions{ResourceUpdatedHandler: func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
		u.ch <- r.Params.URI
	}}
}

func (u *updates) expect(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for range want {
		select {
		case uri := <-u.ch:
			got = append(got, uri)
		case <-time.After(10 * time.Second):
			t.Fatalf("got %v, wanted %v", got, want)
		}
	}
	sort.Strings(got)
	sort.Strings(want)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("notified %v, want %v", got, want)
		}
	}
}

func (u *updates) none(t *testing.T) {
	t.Helper()
	select {
	case uri := <-u.ch:
		t.Errorf("unexpected update of %s", uri)
	case <-time.After(100 * time.Millisecond):
	}
}

func (f *fixture) reportAgain(t *testing.T, host model.Host) {
	t.Helper()
	report := model.Report{Host: model.HostInfo{Hostname: host.Name}, Sample: model.Sample{At: time.Now()}}
	if _, err := f.svc.Ingest(context.Background(), host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
}

func TestSubscribedClientIsToldWhatChanged(t *testing.T) {
	f := newFixture(t)
	host := f.onlineHost(t, "web-1")
	other := f.onlineHost(t, "web-2")
	h := startHubOnHTTP(t, f)
	ctx := context.Background()

	mine := newUpdates()
	cs := h.client(t, tokenFor(t, f.org, model.ScopeRead), mine.options())
	for _, uri := range []string{"machinator://fleet", "machinator://hosts/web-1", "machinator://hosts/" + host.ID} {
		if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: uri}); err != nil {
			t.Fatalf("Subscribe(%s): %v", uri, err)
		}
	}
	if h.registry.Len() != 1 {
		t.Fatalf("registry holds %d sessions, want 1", h.registry.Len())
	}

	foreignOrg, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	theirs := newUpdates()
	theirCS := h.client(t, tokenFor(t, f.st.Org(foreignOrg.ID), model.ScopeRead), theirs.options())
	if err := theirCS.Subscribe(ctx, &mcp.SubscribeParams{URI: "machinator://fleet"}); err != nil {
		t.Fatalf("Subscribe (other org): %v", err)
	}

	t.Run("a report from a subscribed host notifies the host under both names and the fleet", func(t *testing.T) {
		f.reportAgain(t, host)
		mine.expect(t, "machinator://fleet", "machinator://hosts/web-1", "machinator://hosts/"+host.ID)
		theirs.none(t)
	})

	t.Run("a report from another host notifies the fleet only", func(t *testing.T) {
		h.clock.Advance(mcpserver.CoalesceInterval)
		f.reportAgain(t, other)
		mine.expect(t, "machinator://fleet")
		mine.none(t)
	})

	t.Run("an unsubscribed URI is not notified again", func(t *testing.T) {
		if err := cs.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: "machinator://hosts/web-1"}); err != nil {
			t.Fatalf("Unsubscribe: %v", err)
		}
		h.clock.Advance(mcpserver.CoalesceInterval)
		f.reportAgain(t, host)
		mine.expect(t, "machinator://fleet", "machinator://hosts/"+host.ID)
		mine.none(t)
	})

	t.Run("a client that disconnects leaves the registry and the broker", func(t *testing.T) {
		_ = cs.Close()
		_ = theirCS.Close()
		deadline := time.Now().Add(10 * time.Second)
		for h.registry.Len() != 0 || h.feed.open() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("registry %d, open broker subscriptions %d, want 0 and 0", h.registry.Len(), h.feed.open())
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}

func TestManyToolCallsLeaveNothingBehind(t *testing.T) {
	f := newFixture(t)
	h := startHubOnHTTP(t, f)
	secret := tokenFor(t, f.org, model.ScopeRead, model.ScopeAct)
	var wg sync.WaitGroup
	for w := range 10 {
		cs := h.client(t, secret, nil)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				params := &mcp.CallToolParams{Name: "status"}
				if i%2 == 0 {
					params.SetProgressToken(i)
				}
				if _, err := cs.CallTool(context.Background(), params); err != nil {
					t.Errorf("worker %d call %d: %v", w, i, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if h.registry.Len() != 0 {
		t.Errorf("registry holds %d sessions after 100 tool calls, want 0", h.registry.Len())
	}
	if h.feed.subscribed.Load() != 0 {
		t.Errorf("%d broker subscriptions opened by calls that waited on nothing", h.feed.subscribed.Load())
	}
}

func TestCapabilitiesAdvertiseResourcesAndNoPrompts(t *testing.T) {
	f := newFixture(t)
	h := startHubOnHTTP(t, f)
	cs := h.client(t, tokenFor(t, f.org, model.ScopeRead), nil)
	caps := cs.InitializeResult().Capabilities
	if caps.Resources == nil || !caps.Resources.Subscribe {
		t.Errorf("resources capability = %+v, want one that accepts subscriptions", caps.Resources)
	}
	if caps.Prompts != nil {
		t.Errorf("prompts capability = %+v, want none", caps.Prompts)
	}
	if prompts, err := cs.ListPrompts(context.Background(), nil); err == nil && len(prompts.Prompts) != 0 {
		t.Errorf("ListPrompts = %+v, want none", prompts.Prompts)
	}
	mem := connect(t, mcpserver.NewServer(f.svc, f.principal("r", model.ScopeRead), "v-test", nil))
	if c := mem.InitializeResult().Capabilities; c.Prompts != nil || c.Resources == nil || !c.Resources.Subscribe {
		t.Errorf("in-memory capabilities = %+v, want resources with subscribe and no prompts", c)
	}
}

func TestCancelledDeployCallLeavesTheDeployRunning(t *testing.T) {
	f := newFixture(t, func(c *hub.Config) { c.CommandTimeout, c.DeployTimeout = 30*time.Second, 30*time.Second })
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	app := f.onlineDeployApp(t, actor, "web-1")
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	fakeAgent(t, f.svc, app.Hosts[0], func(cmd model.Command) model.CommandResult {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return okAgent(cmd)
	})
	h := startHubOnHTTP(t, f)
	progress := &progressLog{}
	cs := h.client(t, tokenFor(t, f.org, model.ScopeRead, model.ScopeAct), &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			progress.add(r.Params)
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	params := &mcp.CallToolParams{Name: "deploy_application", Arguments: deployArgs(app)}
	params.SetProgressToken("cancel-me")
	errc := make(chan error, 1)
	go func() { _, err := cs.CallTool(ctx, params); errc <- err }()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent never received the deploy")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(progress.all()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no running notification before the cancel")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("the cancelled call returned no error")
	}
	for h.feed.open() != 0 {
		if time.Now().After(deadline.Add(10 * time.Second)) {
			t.Fatalf("%d broker subscriptions still open after the call was cancelled", h.feed.open())
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(release)
	f.settledDeployments(t, actor, app, 1)
	rows, err := f.svc.Deployments(context.Background(), actor, app.ID, 0)
	if err != nil || len(rows) != 1 || rows[0].Status != model.DeploymentSucceeded {
		t.Fatalf("deployments = %+v, %v; want the one deployment to have succeeded", rows, err)
	}
	res, err := h.client(t, tokenFor(t, f.org, model.ScopeRead), nil).
		CallTool(context.Background(), &mcp.CallToolParams{Name: "get_deployment", Arguments: map[string]any{"deployment": rows[0].ID}})
	if err != nil || res.IsError {
		t.Fatalf("get_deployment: %v %+v", err, res)
	}
}
