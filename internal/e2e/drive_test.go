package e2e

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/hub/web"
	"github.com/blagojsk/machinator/internal/model"
)

// TestDriveCloudPage serves the dashboard over a scratch database so a person or a browser can drive the Cloud page by
// hand: the Project column, the placement select and the Reboot button, as an owner, as an operator granted on shop
// alone, and as a viewer. It is skipped unless MACHINATOR_DRIVE_ADDR names a 127.0.0.1 address, and then serves until
// SIGINT or MACHINATOR_DRIVE_FOR (default 20m, refused at 25m or more). The provider is a fake: nothing leaves the
// machine. The sign-ins are logged with t.Log, so run it with -v.
func TestDriveCloudPage(t *testing.T) {
	addr := os.Getenv("MACHINATOR_DRIVE_ADDR")
	if addr == "" {
		t.Skip("MACHINATOR_DRIVE_ADDR is not set")
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatalf("MACHINATOR_DRIVE_ADDR = %q, want a 127.0.0.1 address such as 127.0.0.1:18090", addr)
	}
	serveFor := 20 * time.Minute
	if v := os.Getenv("MACHINATOR_DRIVE_FOR"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("MACHINATOR_DRIVE_FOR = %q: %v", v, err)
		}
		serveFor = d
	}
	if serveFor >= 25*time.Minute {
		t.Fatalf("MACHINATOR_DRIVE_FOR = %s, want under 25m", serveFor)
	}

	ctx := context.Background()
	st := storetest.Open(t)
	org := st.Org(store.DefaultOrgID)
	if err := st.UseSecretsKey(e2eSecretsKey); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	provider := newFakeCloudProvider()
	svc := hub.New(st, hub.Config{
		PublicURL:      "https://hub.example.test",
		CloudProviders: func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil },
	}, nil)

	users := map[string]model.Role{"owner": model.RoleOwner, "operator": model.RoleOperator, "viewer": model.RoleViewer}
	passwords := map[string]string{}
	ids := map[string]string{}
	for name, role := range users {
		u, password, err := st.CreateUser(ctx, store.NewUser{Email: name + "@drive.test", Name: name})
		if err != nil {
			t.Fatalf("CreateUser(%s): %v", name, err)
		}
		if _, err := st.AddMembership(ctx, store.DefaultOrgID, u.ID, role); err != nil {
			t.Fatalf("AddMembership(%s): %v", name, err)
		}
		passwords[name], ids[name] = password, u.ID
	}
	shop, err := org.AddProject(ctx, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if _, err := org.AddProject(ctx, "billing", ""); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if _, _, err := org.SetGrant(ctx, shop.ID, ids["operator"], model.RoleOperator); err != nil {
		t.Fatalf("SetGrant: %v", err)
	}
	envs, err := org.ListEnvironments(ctx, shop.ID)
	if err != nil {
		t.Fatalf("ListEnvironments: %v", err)
	}
	cred, err := org.AddCloudCredential(ctx, model.Hetzner, "drive", "drive-provider-token")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	seed := model.Principal{OrgID: store.DefaultOrgID, Token: &model.Token{Name: "seed", Scopes: []model.Scope{model.ScopeAct}},
		Reach: model.ReachAll()}
	for _, s := range []struct{ name, project, env string }{
		{"web-running", "billing", ""}, {"web-creating", "shop", envs[0].Name},
	} {
		srv, err := svc.ProvisionServer(ctx, seed, hub.ProvisionRequest{
			Credential: cred.ID, Name: s.name, Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
			Project: s.project, Environment: s.env,
		})
		if err != nil {
			t.Fatalf("ProvisionServer(%s): %v", s.name, err)
		}
		if s.name == "web-running" {
			if err := org.SetCloudServerStatus(ctx, srv.ID, model.CloudServerRunning, "203.0.113.60"); err != nil {
				t.Fatalf("SetCloudServerStatus: %v", err)
			}
		}
	}

	dashboard, err := web.New(svc, "v-drive", nil, nil)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("listen %s: %v", addr, err)
	}
	srv := &http.Server{Handler: dashboard, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	for _, name := range []string{"owner", "operator", "viewer"} {
		t.Logf("sign in at http://%s/login as %s@drive.test, password %s", addr, name, passwords[name])
	}
	t.Logf("serving %s for %s, or until interrupted", strings.TrimSpace(addr), serveFor)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	defer signal.Stop(stop)
	select {
	case <-stop:
	case <-time.After(serveFor):
	}
}
