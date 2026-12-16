package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeCloudProvider stands in for a real provider client: it holds servers
// in memory and lets a test script exactly what CreateServer, GetServer and
// DeleteServer answer, which is how the ticker's transitions are exercised
// with no network at all.
type fakeCloudProvider struct {
	mu        sync.Mutex
	servers   map[string]cloud.Server // by the provider's own id
	nextID    int
	lastToken string
	lastReq   cloud.CreateRequest
	getCalls  int
	rebooted  []string // provider ids RebootServer was called with
	rebootErr error

	// onCreate, when set, runs inside CreateServer, before it answers.
	onCreate func()

	createErr error
	getErr    map[string]error
	deleteErr map[string]error

	// blockGetServer, when set, makes GetServer wait for it to close before
	// answering -- a test's stand-in for a provider slow enough that
	// startCloudPoll must not let it hold up Run's own goroutine.
	blockGetServer chan struct{}
}

func newFakeCloudProvider() *fakeCloudProvider {
	return &fakeCloudProvider{servers: map[string]cloud.Server{}}
}

func (f *fakeCloudProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onCreate != nil {
		f.onCreate()
	}
	f.lastReq = req
	if f.createErr != nil {
		return cloud.Server{}, f.createErr
	}
	f.nextID++
	s := cloud.Server{ID: fmt.Sprintf("srv-%d", f.nextID), Name: req.Name, Status: "initializing"}
	f.servers[s.ID] = s
	return s, nil
}

func (f *fakeCloudProvider) GetServer(_ context.Context, id string) (cloud.Server, error) {
	f.mu.Lock()
	f.getCalls++
	block := f.blockGetServer
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.getErr[id]; ok {
		return cloud.Server{}, err
	}
	s, ok := f.servers[id]
	if !ok {
		return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	return s, nil
}

// getServerCalls reports how many times GetServer has been called, for a
// test asserting that a poll still in flight was never joined by a second,
// concurrent one.
func (f *fakeCloudProvider) getServerCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getCalls
}

func (f *fakeCloudProvider) DeleteServer(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.deleteErr[id]; ok {
		return err
	}
	if _, ok := f.servers[id]; !ok {
		return &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	delete(f.servers, id)
	return nil
}

// RebootServer records the provider id it was asked to reboot.
func (f *fakeCloudProvider) RebootServer(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rebooted = append(f.rebooted, id)
	return f.rebootErr
}

// rebootCalls returns the provider ids RebootServer was called with.
func (f *fakeCloudProvider) rebootCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rebooted...)
}

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}},
		[]cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
}

// setStatus lets a test move a server directly to whatever state the
// provider would eventually report on its own.
func (f *fakeCloudProvider) setStatus(id, status, ipv4 string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.servers[id]
	s.Status = status
	s.IPv4 = ipv4
	f.servers[id] = s
}

// cloudFixture is a Service over a real store, with a fake provider behind
// one Hetzner credential.
type cloudFixture struct {
	svc      *Service
	st       *store.Store
	org      *store.OrgStore
	orgID    string
	actor    model.Principal
	provider *fakeCloudProvider
	cred     model.CloudCredential
}

func newCloudFixture(t *testing.T, cfg Config) *cloudFixture {
	t.Helper()
	return newCloudFixtureWith(t, cfg, nil)
}

// newCloudFixtureWith is newCloudFixture with an event handler on the service.
func newCloudFixtureWith(t *testing.T, cfg Config, events EventHandler) *cloudFixture {
	t.Helper()
	ctx := context.Background()
	st, orgID, org := storetest.OrgFixture(t)
	if err := st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	provider := newFakeCloudProvider()
	if cfg.CloudProviders == nil {
		cfg.CloudProviders = func(_ model.CloudProvider, token string) (cloud.Provider, error) {
			provider.lastToken = token
			return provider, nil
		}
	}
	svc := New(st, cfg, events)
	actor := model.Principal{
		OrgID: orgID,
		Token: &model.Token{Name: "operator", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}
	cred, err := svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-hetzner-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	return &cloudFixture{svc: svc, st: st, org: org, orgID: orgID, actor: actor, provider: provider, cred: cred}
}

// events returns the organization's events of one kind.
func (f *cloudFixture) events(t *testing.T, kind string) []model.Event {
	t.Helper()
	events, err := f.svc.Events(context.Background(), f.actor, store.EventFilter{Kind: kind})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

func TestProvisionServerRefusesWithoutPublicURL(t *testing.T) {
	t.Parallel()
	f := newCloudFixture(t, Config{}) // no PublicURL configured
	_, err := f.svc.ProvisionServer(context.Background(), f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if !errors.Is(err, ErrPublicURLRequired) {
		t.Fatalf("ProvisionServer = %v, want ErrPublicURLRequired", err)
	}
}

// TestProvisionServerCreatesHostAndCloudInitCarriesTokenAndPublicURL is the
// one property the cloud-provisioning spec's flow rests on: the host
// exists before the provider is asked, and the exact token nobody else
// was shown is what travels inside the cloud-init body.
func TestProvisionServerCreatesHostAndCloudInitCarriesTokenAndPublicURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{
		PublicURL:    "https://hub.example.com",
		InstallerURL: "https://hub.example.com/install.sh",
	})

	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	if server.Status != model.CloudServerCreating {
		t.Errorf("status = %q, want creating", server.Status)
	}
	if server.ProviderID == "" {
		t.Error("provider_id is empty, want the fake provider's assigned id")
	}
	if server.HostID == "" {
		t.Fatal("host_id is empty")
	}

	host, err := f.org.HostByID(ctx, server.HostID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if host.Name != "web-1" {
		t.Errorf("host name = %q, want web-1", host.Name)
	}

	userData := f.provider.lastReq.UserData
	if !strings.Contains(userData, "#cloud-config") {
		t.Errorf("cloud-init does not start as a #cloud-config: %q", userData)
	}
	if !strings.Contains(userData, "--hub 'https://hub.example.com'") {
		t.Errorf("cloud-init does not carry the public URL: %q", userData)
	}
	match := regexp.MustCompile(`MACHINATOR_AGENT_TOKEN=([0-9a-f]+)`).FindStringSubmatch(userData)
	if len(match) != 2 {
		t.Fatalf("cloud-init does not carry the host token in its env file: %q", userData)
	}
	if strings.Contains(userData, "--token") {
		t.Errorf("cloud-init puts a token on a command line: %q", userData)
	}
	resolved, err := f.st.HostByToken(ctx, match[1])
	if err != nil {
		t.Fatalf("HostByToken(the cloud-init's own token): %v", err)
	}
	if resolved.ID != host.ID {
		t.Errorf("the cloud-init's token resolves to host %s, want %s", resolved.ID, host.ID)
	}

	t.Run("the credential's token reached the provider, not the request", func(t *testing.T) {
		if f.provider.lastToken != "sk-hetzner-secret" {
			t.Errorf("provider was built with token %q, want the credential's own", f.provider.lastToken)
		}
	})

	t.Run("an action event names the actor", func(t *testing.T) {
		events := f.events(t, model.EventAction)
		found := false
		for _, e := range events {
			if e.Subject == "web-1" && e.Actor == "operator" {
				found = true
			}
		}
		if !found {
			t.Errorf("no action event for web-1 naming operator: %+v", events)
		}
	})
}

func TestProvisionServerRollsBackTheHostWhenTheProviderFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	f.provider.createErr = &cloud.Error{Provider: "hetzner", Status: 422, Message: "server_type is invalid"}

	_, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "bad-type", Image: "ubuntu-24.04",
	})
	if err == nil {
		t.Fatal("ProvisionServer: want an error")
	}
	if _, err := f.org.HostByName(ctx, "web-1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("HostByName after a failed create = %v, want ErrNotFound: the host should have been removed", err)
	}
}

// TestCleanupOrphanedProvisioningDeletesTheProviderResourceAndTheHost covers
// ProvisionServer's own compensation for a persistence failure after the
// provider has already created the machine: AddCloudServer or
// SetCloudServerProviderID failing (a database outage, say) between a
// successful CreateServer and the row that would ever let anything delete
// that server again. Without this, the exact scenario the store side
// integration exercises through the real database is a machine that goes on
// existing, and billing, forever.
func TestCleanupOrphanedProvisioningDeletesTheProviderResourceAndTheHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	host, _, err := f.org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	created, err := f.provider.CreateServer(ctx, cloud.CreateRequest{Name: "web-1"})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	f.svc.cleanupOrphanedProvisioning(ctx, f.actor, f.provider, created.ID, host)

	if _, err := f.provider.GetServer(ctx, created.ID); err == nil {
		t.Error("the provider still has the server")
	}
	if _, err := f.org.HostByID(ctx, host.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("HostByID after cleanup = %v, want ErrNotFound", err)
	}
}

// TestPollCloudMovesACreatingServerToRunning is the ticker's own job: once
// the fake provider reports running with an address, pollCloud stores that
// and emits server_provisioned.
func TestPollCloudMovesACreatingServerToRunning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	f.provider.setStatus(server.ProviderID, "running", "203.0.113.5")
	f.svc.pollCloud(ctx)

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerRunning || got.IPv4 != "203.0.113.5" {
		t.Errorf("got %+v, want running at 203.0.113.5", got)
	}
	events := f.events(t, model.EventServerProvisioned)
	if len(events) != 1 || events[0].Subject != "web-1" {
		t.Errorf("server_provisioned events = %+v", events)
	}
}

// TestPollCloudMarksAFailedServer mirrors the running case for the provider
// reporting an outright failure.
func TestPollCloudMarksAFailedServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	f.provider.setStatus(server.ProviderID, "error", "")
	f.svc.pollCloud(ctx)

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerFailed {
		t.Errorf("status = %q, want failed", got.Status)
	}
	events := f.events(t, model.EventServerFailed)
	if len(events) != 1 || events[0].Severity != model.Critical {
		t.Errorf("server_failed events = %+v", events)
	}
}

// TestPollCloudLeavesAStillCreatingServerAlone is what every tick before the
// provider is done looks like: no status change, no event.
func TestPollCloudLeavesAStillCreatingServerAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	f.svc.pollCloud(ctx) // the fake provider still reports "initializing"

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerCreating {
		t.Errorf("status = %q, want it left creating", got.Status)
	}
	if events := f.events(t, model.EventServerProvisioned); len(events) != 0 {
		t.Errorf("server_provisioned events = %+v, want none yet", events)
	}
}

// TestStartCloudPollNeverBlocksOnASlowProvider is [P2] Move cloud polling
// off the shared ticker loop: Run calls startCloudPoll from the same select
// that drives every other ticker, so it must return immediately no matter
// how long the provider behind it takes to answer, and a tick that lands
// while a sweep is still in flight must be skipped rather than started
// again on top of it.
func TestStartCloudPollNeverBlocksOnASlowProvider(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	f.provider.setStatus(server.ProviderID, "running", "203.0.113.5")

	block := make(chan struct{})
	f.provider.mu.Lock()
	f.provider.blockGetServer = block
	f.provider.mu.Unlock()

	done := make(chan struct{})
	go func() {
		f.svc.startCloudPoll(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("startCloudPoll blocked on the provider instead of returning immediately")
	}

	// A second tick while the first sweep is still stuck in GetServer must
	// not start a concurrent sweep of its own.
	f.svc.startCloudPoll(ctx)
	time.Sleep(50 * time.Millisecond)
	if got := f.provider.getServerCalls(); got != 1 {
		t.Fatalf("GetServer called %d times while the first sweep was still in flight, want 1", got)
	}

	close(block)
	deadline := time.Now().Add(time.Second)
	for {
		got, err := f.org.CloudServerByID(ctx, server.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.Status == model.CloudServerRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never reached running once the provider unblocked, status = %q", got.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The token is back once the sweep finished: a later tick polls again --
	// a second, still-creating server is what proves it, since the first is
	// running now and pollCloud has nothing left to ask about it.
	if _, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-2", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	}); err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	f.svc.startCloudPoll(ctx)
	deadline = time.Now().Add(time.Second)
	for f.provider.getServerCalls() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("startCloudPoll never ran a second sweep after the first one finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPollCreatingDoesNotClobberAConcurrentDelete covers the race
// SetCloudServerStatusIfCreating exists for. pollCloud reads every in-flight
// server once per tick and then, for each, calls a provider that can take a
// while to answer before it writes anything -- so srv here is the same
// stale, still-"creating" snapshot pollCloud would still be holding if a
// concurrent DeleteServer moved the row to "deleting" (as it does, before
// ever calling a provider) in the meantime. The write must not overwrite
// that with "running", or the ticker would never retry the delete
// pollDeleting is the only path back to.
func TestPollCreatingDoesNotClobberAConcurrentDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	if server.Status != model.CloudServerCreating {
		t.Fatalf("server.Status = %q, want creating", server.Status)
	}
	// The provider is ready to report "running" ...
	f.provider.setStatus(server.ProviderID, "running", "203.0.113.5")
	// ... but a concurrent DeleteServer got there first, exactly as it does
	// before ever calling the provider -- the database row changes under
	// pollCreating while server, its stale in-memory argument, still says
	// "creating".
	if err := f.org.SetCloudServerStatus(ctx, server.ID, model.CloudServerDeleting, server.IPv4); err != nil {
		t.Fatalf("SetCloudServerStatus: %v", err)
	}

	f.svc.pollCreating(ctx, f.org, server)

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerDeleting {
		t.Errorf("status = %q, want it left deleting", got.Status)
	}
	if events := f.events(t, model.EventServerProvisioned); len(events) != 0 {
		t.Errorf("server_provisioned events = %+v, want none: the server is being deleted", events)
	}
}

func TestDeleteServerRemovesTheHostAndRecordsBoth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	if err := f.svc.DeleteServer(ctx, f.actor, server.ID); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerDeleted {
		t.Errorf("status = %q, want deleted", got.Status)
	}
	if got.DeletedAt.IsZero() {
		t.Error("deleted_at is zero")
	}
	if _, err := f.org.HostByID(ctx, server.HostID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("HostByID after delete = %v, want ErrNotFound", err)
	}
	if _, err := f.provider.GetServer(ctx, server.ProviderID); err == nil {
		t.Error("the fake provider still has the server")
	}

	t.Run("both events are recorded", func(t *testing.T) {
		actions := f.events(t, model.EventAction)
		var namesIt bool
		for _, e := range actions {
			if e.Subject == "web-1" && strings.Contains(e.Message, "deletion requested by operator") {
				namesIt = true
			}
		}
		if !namesIt {
			t.Errorf("no action event naming the delete: %+v", actions)
		}
		deletes := f.events(t, model.EventServerDeleted)
		if len(deletes) != 1 || deletes[0].Subject != "web-1" {
			t.Errorf("server_deleted events = %+v", deletes)
		}
	})
}

// TestDeleteServerRecordsTheActorEvenWhenTheProviderCallFails covers the
// case pollDeleting's own retry runs with no principal at all: the action
// event has to name who asked for the deletion the moment it is accepted,
// not once every step -- including a call to a provider that may be down --
// has finished, or a crash or an outage between the two would complete a
// destructive operation with no actor on record, which CLAUDE.md never
// allows.
func TestDeleteServerRecordsTheActorEvenWhenTheProviderCallFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	f.provider.deleteErr = map[string]error{server.ProviderID: errors.New("provider unreachable")}

	if err := f.svc.DeleteServer(ctx, f.actor, server.ID); err == nil {
		t.Fatal("DeleteServer: want an error from the provider outage")
	}

	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerDeleting {
		t.Errorf("status = %q, want deleting -- still in flight for the ticker's retry", got.Status)
	}

	actions := f.events(t, model.EventAction)
	var namesIt bool
	for _, e := range actions {
		if e.Subject == "web-1" && strings.Contains(e.Message, "deletion requested by operator") {
			namesIt = true
		}
	}
	if !namesIt {
		t.Errorf("no action event naming who asked for the delete, despite the provider outage: %+v", actions)
	}

	t.Run("the ticker's retry then finishes it with no principal", func(t *testing.T) {
		f.provider.deleteErr = nil
		f.svc.pollCloud(ctx)
		got, err := f.org.CloudServerByID(ctx, server.ID)
		if err != nil {
			t.Fatalf("CloudServerByID: %v", err)
		}
		if got.Status != model.CloudServerDeleted {
			t.Errorf("status = %q, want deleted", got.Status)
		}
	})
}

// TestDeleteServerTreatsAProviderNotFoundAsAlreadyDeleted covers a delete
// retried against a server the provider has already forgotten -- the ticker
// finishing what a crash interrupted, or simply asking twice.
func TestDeleteServerTreatsAProviderNotFoundAsAlreadyDeleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
		Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}
	// Gone at the provider already, out from under machinator.
	if err := f.provider.DeleteServer(ctx, server.ProviderID); err != nil {
		t.Fatalf("provider.DeleteServer: %v", err)
	}

	if err := f.svc.DeleteServer(ctx, f.actor, server.ID); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	got, err := f.org.CloudServerByID(ctx, server.ID)
	if err != nil {
		t.Fatalf("CloudServerByID: %v", err)
	}
	if got.Status != model.CloudServerDeleted {
		t.Errorf("status = %q, want deleted", got.Status)
	}
}

func TestCloudOptionsListsWhatTheProviderOffers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	regions, sizes, images, err := f.svc.CloudOptions(ctx, f.actor, f.cred.ID)
	if err != nil {
		t.Fatalf("CloudOptions: %v", err)
	}
	if len(regions) != 1 || regions[0].ID != "fsn1" {
		t.Errorf("regions = %+v", regions)
	}
	if len(sizes) != 1 || sizes[0].ID != "cx22" {
		t.Errorf("sizes = %+v", sizes)
	}
	if len(images) != 1 || images[0].ID != "ubuntu-24.04" {
		t.Errorf("images = %+v", images)
	}
}

func TestDeleteCloudCredentialNeverLeaksTheTokenInAnEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newCloudFixture(t, Config{PublicURL: "https://hub.example.com"})
	if err := f.svc.DeleteCloudCredential(ctx, f.actor, f.cred.ID); err != nil {
		t.Fatalf("DeleteCloudCredential: %v", err)
	}
	for _, e := range f.events(t, model.EventAction) {
		if strings.Contains(e.Message, "sk-hetzner-secret") {
			t.Errorf("event message leaks the token: %q", e.Message)
		}
	}
}
