package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// fakeCloudProvider is this package's own minimal stand-in for a real
// provider: a create call answers immediately with a running server and an
// address, so the dashboard's page never waits on the 30s ticker.
type fakeCloudProvider struct {
	nextID  int
	servers map[string]cloud.Server

	rebooted  []string // provider ids RebootServer was called with
	rebootErr error
	createErr error
}

func (f *fakeCloudProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	if f.createErr != nil {
		return cloud.Server{}, f.createErr
	}
	f.nextID++
	id := "srv-" + strconv.Itoa(f.nextID)
	s := cloud.Server{ID: id, Name: req.Name, Status: "running", IPv4: "203.0.113.30"}
	f.servers[id] = s
	return s, nil
}

func (f *fakeCloudProvider) GetServer(_ context.Context, id string) (cloud.Server, error) {
	s, ok := f.servers[id]
	if !ok {
		return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
	}
	return s, nil
}

func (f *fakeCloudProvider) DeleteServer(_ context.Context, id string) error {
	delete(f.servers, id)
	return nil
}

// RebootServer records the provider id it was asked to reboot.
func (f *fakeCloudProvider) RebootServer(_ context.Context, id string) error {
	f.rebooted = append(f.rebooted, id)
	return f.rebootErr
}

func (f *fakeCloudProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return nil, nil, nil, nil
}

// cloudFixture is a dashboard handler configured to provision, over the
// fake provider above, with an owner, an operator and a viewer in its one
// organization.
type cloudFixture struct {
	handler  http.Handler
	st       *store.Store
	svc      *hub.Service
	orgID    string
	org      *store.OrgStore
	provider *fakeCloudProvider

	owner    account
	operator account
	viewer   account
}

func newCloudFixture(t *testing.T) *cloudFixture {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	if err := st.UseSecretsKey(base64.StdEncoding.EncodeToString(key)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}

	provider := &fakeCloudProvider{servers: map[string]cloud.Server{}}
	svc := hub.New(st, hub.Config{
		PublicURL:      "https://hub.example.com",
		CloudProviders: func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil },
	}, nil)
	handler, err := New(svc, "v-test", nil, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	f := &cloudFixture{handler: handler, st: st, svc: svc, orgID: orgID, org: org, provider: provider}
	f.owner = f.newAccount(t, "owner@example.com", model.RoleOwner)
	f.operator = f.newAccount(t, "operator@example.com", model.RoleOperator)
	f.viewer = f.newAccount(t, "viewer@example.com", model.RoleViewer)
	return f
}

func (f *cloudFixture) newAccount(t *testing.T, email string, role model.Role) account {
	t.Helper()
	ctx := context.Background()
	user, password, err := f.st.CreateUser(ctx, store.NewUser{Email: email, Name: email})
	if err != nil {
		t.Fatalf("CreateUser(%q): %v", email, err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, role); err != nil {
		t.Fatalf("AddMembership(%q): %v", email, err)
	}
	return account{user: user, password: password}
}

func (f *cloudFixture) get(t *testing.T, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *cloudFixture) post(t *testing.T, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *cloudFixture) signIn(t *testing.T, a account) *http.Cookie {
	t.Helper()
	rec := f.post(t, "/login", url.Values{"email": {a.user.Email}, "password": {a.password}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /login as %s = %d, want %d; body: %s", a.user.Email, rec.Code, http.StatusSeeOther, rec.Body)
	}
	c := cookieNamed(rec, sessionCookie)
	if c == nil || c.Value == "" {
		t.Fatalf("POST /login as %s set no %s cookie", a.user.Email, sessionCookie)
	}
	return c
}

// TestCloudPageListsServersAndCredentials drives the whole page: an owner
// provisions a server through the form, the list shows it running, and a
// viewer sees the same list with no form to write with.
func TestCloudPageListsServersAndCredentials(t *testing.T) {
	f := newCloudFixture(t)
	ctx := context.Background()
	cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}

	ownerSession := f.signIn(t, f.owner)

	createResp := f.post(t, "/cloud", url.Values{
		"credential": {cred.ID}, "name": {"web-1"}, "region": {"fsn1"}, "size": {"cx22"}, "image": {"ubuntu-24.04"},
	}, ownerSession)
	if createResp.Code != http.StatusSeeOther {
		t.Fatalf("POST /cloud = %d, want %d; body: %s", createResp.Code, http.StatusSeeOther, createResp.Body)
	}

	// The row lands "creating", with no address: the page's own handler
	// never runs the cloud ticker (Service.Run is not started by this
	// fixture), so the transition to "running" is applied directly here,
	// exactly as the real ticker would apply it on its next tick.
	created, err := f.org.CloudServerByName(ctx, "web-1")
	if err != nil {
		t.Fatalf("CloudServerByName: %v", err)
	}
	if created.Status != model.CloudServerCreating {
		t.Fatalf("status = %q, want creating", created.Status)
	}
	if err := f.org.SetCloudServerStatus(ctx, created.ID, model.CloudServerRunning, "203.0.113.30"); err != nil {
		t.Fatalf("SetCloudServerStatus: %v", err)
	}

	page := f.get(t, "/cloud", ownerSession)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /cloud = %d, body: %s", page.Code, page.Body)
	}
	body := page.Body.String()
	for _, want := range []string{"web-1", "hetzner", "prod", "running", "203.0.113.30"} {
		if !strings.Contains(body, want) {
			t.Errorf("/cloud does not mention %q:\n%s", want, body)
		}
	}

	t.Run("a viewer sees the list with no form", func(t *testing.T) {
		viewerSession := f.signIn(t, f.viewer)
		page := f.get(t, "/cloud", viewerSession)
		if page.Code != http.StatusOK {
			t.Fatalf("GET /cloud as viewer = %d, body: %s", page.Code, page.Body)
		}
		body := page.Body.String()
		if !strings.Contains(body, "web-1") {
			t.Errorf("viewer's /cloud does not list the server:\n%s", body)
		}
		if strings.Contains(body, "<form") && strings.Contains(body, "Provision") {
			t.Errorf("viewer's /cloud shows the provision form:\n%s", body)
		}
	})

	t.Run("a viewer cannot provision", func(t *testing.T) {
		viewerSession := f.signIn(t, f.viewer)
		resp := f.post(t, "/cloud", url.Values{
			"credential": {cred.ID}, "name": {"denied"}, "region": {"fsn1"}, "size": {"cx22"}, "image": {"ubuntu-24.04"},
		}, viewerSession)
		if resp.Code != http.StatusForbidden {
			t.Fatalf("viewer POST /cloud = %d, want %d", resp.Code, http.StatusForbidden)
		}
	})
}

// TestCloudPageDelete checks that an operator's delete button removes the
// server's host and that the page then shows it deleted, and that a viewer
// is refused the same write.
func TestCloudPageDelete(t *testing.T) {
	f := newCloudFixture(t)
	ctx := context.Background()
	cred, err := f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	actor := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed", Scopes: []model.Scope{model.ScopeAct}}, Reach: model.ReachAll()}
	created, err := f.svc.ProvisionServer(ctx, actor, hub.ProvisionRequest{
		Credential: cred.ID, Name: "web-2", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
	})
	if err != nil {
		t.Fatalf("ProvisionServer: %v", err)
	}

	operatorSession := f.signIn(t, f.operator)

	t.Run("a viewer cannot delete", func(t *testing.T) {
		viewerSession := f.signIn(t, f.viewer)
		resp := f.post(t, "/cloud/"+created.ID+"/delete", url.Values{}, viewerSession)
		if resp.Code != http.StatusForbidden {
			t.Fatalf("viewer delete = %d, want %d", resp.Code, http.StatusForbidden)
		}
	})

	resp := f.post(t, "/cloud/"+created.ID+"/delete", url.Values{}, operatorSession)
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("operator delete = %d, want %d; body: %s", resp.Code, http.StatusSeeOther, resp.Body)
	}

	if _, err := f.org.HostByID(ctx, created.HostID); err == nil {
		t.Error("the host still exists after deleting its server from the page")
	}

	page := f.get(t, "/cloud", operatorSession)
	if !strings.Contains(page.Body.String(), "deleted") {
		t.Errorf("/cloud does not show the server deleted:\n%s", page.Body.String())
	}
}

// placedCloud is the cloud fixture with projects shop and billing, an operator granted on shop alone, and three
// servers: web-shop in shop/production, web-billing in billing and web-loose with no placement.
type placedCloud struct {
	*cloudFixture
	shop, billing         model.Project
	shopProd              model.Environment
	cred                  model.CloudCredential
	grantedOperator       account
	servers               map[string]model.CloudServer
	owner0, granted, view *http.Cookie
}

func newPlacedCloud(t *testing.T) *placedCloud {
	t.Helper()
	ctx := context.Background()
	f := &placedCloud{cloudFixture: newCloudFixture(t), servers: map[string]model.CloudServer{}}
	var err error
	if f.shop, err = f.org.AddProject(ctx, "shop", ""); err != nil {
		t.Fatal(err)
	}
	if f.billing, err = f.org.AddProject(ctx, "billing", ""); err != nil {
		t.Fatal(err)
	}
	envs, err := f.org.ListEnvironments(ctx, f.shop.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range envs {
		if e.Name == "production" {
			f.shopProd = e
		}
	}
	if f.cred, err = f.org.AddCloudCredential(ctx, model.Hetzner, "prod", "sk-secret"); err != nil {
		t.Fatal(err)
	}
	f.grantedOperator = f.newAccount(t, "granted@example.com", model.RoleOperator)
	if _, _, err := f.org.SetGrant(ctx, f.shop.ID, f.grantedOperator.user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	owner := model.Principal{OrgID: f.orgID, Token: &model.Token{Name: "seed", Scopes: []model.Scope{model.ScopeAct}},
		Reach: model.ReachAll()}
	for _, s := range []struct{ name, project, env string }{
		{"web-shop", "shop", "production"}, {"web-billing", "billing", ""}, {"web-loose", "", ""},
	} {
		srv, err := f.svc.ProvisionServer(ctx, owner, hub.ProvisionRequest{
			Credential: f.cred.ID, Name: s.name, Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
			Project: s.project, Environment: s.env,
		})
		if err != nil {
			t.Fatalf("ProvisionServer(%s): %v", s.name, err)
		}
		if err := f.org.SetCloudServerStatus(ctx, srv.ID, model.CloudServerRunning, "203.0.113.31"); err != nil {
			t.Fatal(err)
		}
		f.servers[s.name] = srv
	}
	f.owner0 = f.signIn(t, f.owner)
	f.granted = f.signIn(t, f.grantedOperator)
	f.view = f.signIn(t, f.viewer)
	return f
}

// placementCell is the Project column of the row naming server.
func placementCell(t *testing.T, page, server string) string {
	t.Helper()
	re := regexp.MustCompile(`<td>` + server + `</td>\s*<td>[^<]*</td>\s*<td>[^<]*</td>\s*<td>([^<]*)</td>`)
	m := re.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no row for %s in:\n%s", server, page)
	}
	return m[1]
}

func TestCloudPagePlacementSelect(t *testing.T) {
	f := newPlacedCloud(t)
	ctx := context.Background()
	prodValue := f.shop.ID + "/" + f.shopProd.ID

	t.Run("an owner is offered every project and environment", func(t *testing.T) {
		page := f.get(t, "/cloud", f.owner0).Body.String()
		for _, want := range []string{
			`value="` + f.shop.ID + `"`, `value="` + prodValue + `"`, `value="` + f.billing.ID + `"`,
			">shop / production<", ">billing / staging<",
		} {
			if !strings.Contains(page, want) {
				t.Errorf("the owner's page does not offer %s", want)
			}
		}
	})

	t.Run("an operator granted on shop is offered shop and not billing", func(t *testing.T) {
		page := f.get(t, "/cloud", f.granted).Body.String()
		if !strings.Contains(page, `value="`+prodValue+`"`) || !strings.Contains(page, ">shop / production<") {
			t.Error("the operator is not offered shop / production")
		}
		if strings.Contains(page, f.billing.ID) || strings.Contains(page, ">billing") {
			t.Error("the operator is offered billing")
		}
	})

	t.Run("a posted placement stores both ids", func(t *testing.T) {
		resp := f.post(t, "/cloud", url.Values{
			"credential": {f.cred.ID}, "name": {"placed-1"}, "region": {"fsn1"}, "size": {"cx22"},
			"image": {"ubuntu-24.04"}, "placement": {prodValue},
		}, f.owner0)
		if resp.Code != http.StatusSeeOther {
			t.Fatalf("POST /cloud = %d, body: %s", resp.Code, resp.Body)
		}
		got, err := f.org.CloudServerByName(ctx, "placed-1")
		if err != nil || got.ProjectID != f.shop.ID || got.EnvironmentID != f.shopProd.ID {
			t.Errorf("stored %+v, %v, want shop and its production", got, err)
		}
	})

	t.Run("a project the operator does not reach redraws with an error and creates nothing", func(t *testing.T) {
		hosts, _ := f.org.ListHosts(ctx)
		resp := f.post(t, "/cloud", url.Values{
			"credential": {f.cred.ID}, "name": {"sneaky"}, "region": {"fsn1"}, "size": {"cx22"},
			"image": {"ubuntu-24.04"}, "placement": {f.billing.ID},
		}, f.granted)
		if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), `class="error"`) {
			t.Fatalf("POST /cloud = %d, body: %s", resp.Code, resp.Body)
		}
		if after, _ := f.org.ListHosts(ctx); len(after) != len(hosts) {
			t.Error("a host was created")
		}
		if !strings.Contains(resp.Body.String(), `value="sneaky"`) {
			t.Error("the page did not echo what was typed")
		}
	})

	t.Run("a refused submission redraws the page", func(t *testing.T) {
		resp := f.post(t, "/cloud", url.Values{
			"credential": {f.cred.ID}, "name": {"x"}, "region": {"fsn1"}, "size": {"cx22"},
			"image": {"ubuntu-24.04"}, "placement": {f.shop.ID + "/nosuchenv"},
		}, f.owner0)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("POST /cloud = %d, want 400", resp.Code)
		}
	})

	t.Run("a viewer's page has no form", func(t *testing.T) {
		page := f.get(t, "/cloud", f.view).Body.String()
		if strings.Contains(page, `name="placement"`) || strings.Contains(page, "Provision") {
			t.Error("the viewer's page carries the provision form")
		}
	})
}

func TestCloudPageProjectColumn(t *testing.T) {
	f := newPlacedCloud(t)
	tests := []struct {
		name   string
		cookie *http.Cookie
		want   map[string]string
	}{
		{"owner", f.owner0, map[string]string{"web-shop": "shop / production", "web-billing": "billing", "web-loose": "-"}},
		{"operator granted on shop", f.granted, map[string]string{"web-shop": "shop / production", "web-billing": "-", "web-loose": "-"}},
		{"viewer without a grant", f.view, map[string]string{"web-shop": "-", "web-billing": "-", "web-loose": "-"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := f.get(t, "/cloud", tt.cookie).Body.String()
			for server, want := range tt.want {
				if got := placementCell(t, page, server); got != want {
					t.Errorf("%s: Project = %q, want %q", server, got, want)
				}
			}
		})
	}
}

func TestCloudPageReboot(t *testing.T) {
	f := newPlacedCloud(t)
	ctx := context.Background()
	shopServer := f.servers["web-shop"]
	billingServer := f.servers["web-billing"]

	t.Run("an owner's post reboots at the provider and redirects", func(t *testing.T) {
		resp := f.post(t, "/cloud/"+shopServer.ID+"/reboot", url.Values{}, f.owner0)
		if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/cloud" {
			t.Fatalf("POST = %d to %q, body: %s", resp.Code, resp.Header().Get("Location"), resp.Body)
		}
		if len(f.provider.rebooted) != 1 || f.provider.rebooted[0] != shopServer.ProviderID {
			t.Errorf("provider reboots = %v", f.provider.rebooted)
		}
		page := f.get(t, "/cloud", f.owner0).Body.String()
		if !strings.Contains(page, "running") {
			t.Error("the page does not show the server running")
		}
	})

	t.Run("an operator with no grant on billing reboots a server placed there", func(t *testing.T) {
		before := len(f.provider.rebooted)
		resp := f.post(t, "/cloud/"+billingServer.ID+"/reboot", url.Values{}, f.granted)
		if resp.Code != http.StatusSeeOther {
			t.Fatalf("POST = %d, body: %s", resp.Code, resp.Body)
		}
		if len(f.provider.rebooted) != before+1 {
			t.Error("the provider was not asked")
		}
	})

	t.Run("a viewer's post is 403 and the provider is not asked", func(t *testing.T) {
		before := len(f.provider.rebooted)
		resp := f.post(t, "/cloud/"+shopServer.ID+"/reboot", url.Values{}, f.view)
		if resp.Code != http.StatusForbidden {
			t.Fatalf("POST = %d, want 403", resp.Code)
		}
		if len(f.provider.rebooted) != before {
			t.Error("the provider was asked")
		}
	})

	t.Run("the button is on running rows for a role that may write and for no other", func(t *testing.T) {
		owner := f.get(t, "/cloud", f.owner0).Body.String()
		viewer := f.get(t, "/cloud", f.view).Body.String()
		if got := strings.Count(owner, "/reboot"); got != 3 {
			t.Errorf("the owner's page has %d reboot forms, want one per running server", got)
		}
		if strings.Contains(viewer, "/reboot") || strings.Contains(viewer, ">Reboot<") {
			t.Error("the viewer's page carries a Reboot button")
		}
	})

	t.Run("a creating and a deleted row carry no button", func(t *testing.T) {
		creating := f.servers["web-loose"]
		deleted := shopServer
		if err := f.org.SetCloudServerStatus(ctx, creating.ID, model.CloudServerCreating, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.org.MarkCloudServerDeleted(ctx, deleted.ID); err != nil {
			t.Fatal(err)
		}
		owner := f.get(t, "/cloud", f.owner0).Body.String()
		if strings.Contains(owner, "/cloud/"+creating.ID+"/reboot") || strings.Contains(owner, "/cloud/"+deleted.ID+"/reboot") {
			t.Error("a creating or a deleted row has a Reboot form")
		}
		if !strings.Contains(owner, "/cloud/"+billingServer.ID+"/reboot") {
			t.Error("the running row lost its Reboot form")
		}
	})

	t.Run("a post for a creating server redraws with the sentence", func(t *testing.T) {
		before := len(f.provider.rebooted)
		resp := f.post(t, "/cloud/"+f.servers["web-loose"].ID+"/reboot", url.Values{}, f.owner0)
		if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "cloud server web-loose is creating, not running") {
			t.Fatalf("POST = %d, body: %s", resp.Code, resp.Body)
		}
		if len(f.provider.rebooted) != before {
			t.Error("the provider was asked")
		}
	})

	t.Run("another organization's id is 404", func(t *testing.T) {
		resp := f.post(t, "/cloud/deadbeef/reboot", url.Values{}, f.owner0)
		if resp.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", resp.Code)
		}
	})
}
