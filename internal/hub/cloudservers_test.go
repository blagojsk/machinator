package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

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

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}},
		[]cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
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
