package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestCloudCredentialCommands covers add, list and remove: a credential's
// token is never shown after it is set, and add refuses an unknown
// provider, a missing name and a missing token before it ever reaches the
// database.
func TestCloudCredentialCommands(t *testing.T) {
	dsn := storetest.DSN(t)
	key := randomKey(t)

	code, stdout, stderr := runCLI(t, "cloud", "credential", "add",
		"--provider", "hetzner", "--name", "prod", "--token", "sk-hetzner-secret",
		"--secrets-key", key, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("credential add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "cloud credential prod (hetzner) added to default (id ") {
		t.Errorf("credential add printed:\n%s", stdout)
	}
	if strings.Contains(stdout, "sk-hetzner-secret") {
		t.Fatalf("credential add printed the token:\n%s", stdout)
	}
	credentialID := parenID(t, stdout)

	t.Run("list never shows the token", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "cloud", "credential", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("credential list: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "prod") || !strings.Contains(stdout, "hetzner") {
			t.Errorf("credential list printed:\n%s", stdout)
		}
		if strings.Contains(stdout, "sk-hetzner-secret") {
			t.Fatalf("credential list printed the token:\n%s", stdout)
		}
	})

	t.Run("remove by name", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, "cloud", "credential", "remove", "prod", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("credential remove: exit %d, stderr: %s", code, stderr)
		}
		if !strings.Contains(stdout, "removed prod") {
			t.Errorf("credential remove printed:\n%s", stdout)
		}

		code, stdout, stderr = runCLI(t, "cloud", "credential", "list", "--database-url", dsn)
		if code != exitOK {
			t.Fatalf("credential list after remove: exit %d, stderr: %s", code, stderr)
		}
		if strings.Contains(stdout, "prod") {
			t.Errorf("credential list still shows the removed credential:\n%s", stdout)
		}
	})

	t.Run("remove by id refuses a second time", func(t *testing.T) {
		code, _, stderr := runCLI(t, "cloud", "credential", "remove", credentialID, "--database-url", dsn)
		if code != exitError {
			t.Fatalf("removing an already-removed credential: exit %d, want %d; stderr: %s", code, exitError, stderr)
		}
	})

	tests := []struct {
		name string
		args []string
	}{
		{"unknown provider", []string{"--provider", "aws", "--name", "x", "--token", "y"}},
		{"missing name", []string{"--provider", "hetzner", "--name", "", "--token", "y"}},
		{"missing token", []string{"--provider", "hetzner", "--name", "x", "--token", ""}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"cloud", "credential", "add"}, tc.args...)
			args = append(args, "--secrets-key", key, "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code == exitOK {
				t.Fatalf("accepted; stderr: %s", stderr)
			}
		})
	}
}

// TestCloudServerAddRequiresPublicURL is what the flow refuses before it
// ever reaches a credential, a host or a provider: the cloud-provisioning
// spec is explicit that there is no point creating a server whose agent
// has nowhere to report to.
func TestCloudServerAddRequiresPublicURL(t *testing.T) {
	dsn := storetest.DSN(t)
	t.Setenv("MACHINATOR_HUB_PUBLIC_URL", "")

	code, _, stderr := runCLI(t, "cloud", "server", "add",
		"--credential", "does-not-matter", "--name", "web-1",
		"--region", "fsn1", "--size", "cx22", "--image", "ubuntu-24.04",
		"--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (a usage mistake); stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "--public-url") && !strings.Contains(stderr, "MACHINATOR_HUB_PUBLIC_URL") {
		t.Errorf("stderr does not name the missing public URL:\n%s", stderr)
	}
}

// TestCloudServerAddRequiresEveryFlag checks the other half of the same
// refusal: --public-url alone is not enough without a credential, a name, a
// region, a size and an image.
func TestCloudServerAddRequiresEveryFlag(t *testing.T) {
	dsn := storetest.DSN(t)
	code, _, stderr := runCLI(t, "cloud", "server", "add",
		"--public-url", "https://hub.example.com", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
}

// TestCloudOptionsRequiresCredential is options' own usage check, before it
// would otherwise try to resolve one against the database.
func TestCloudOptionsRequiresCredential(t *testing.T) {
	dsn := storetest.DSN(t)
	code, _, stderr := runCLI(t, "cloud", "options", "--database-url", dsn)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d; stderr: %s", code, exitUsage, stderr)
	}
	if !strings.Contains(stderr, "--credential") {
		t.Errorf("stderr does not name --credential:\n%s", stderr)
	}
}

// TestCloudUsage is TestVersionAndHelp's shape for the new command group: -h
// exits 0 and a bare `cloud` is a usage mistake.
func TestCloudUsage(t *testing.T) {
	code, stdout, _ := runCLI(t, "cloud", "-h")
	if code != exitOK {
		t.Fatalf("cloud -h: exit %d, want %d", code, exitOK)
	}
	if !strings.Contains(stdout, "cloud credential") || !strings.Contains(stdout, "cloud server") {
		t.Errorf("cloud -h printed:\n%s", stdout)
	}

	code, _, stderr := runCLI(t, "cloud")
	if code != exitUsage {
		t.Fatalf("bare cloud: exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "cloud credential") {
		t.Errorf("bare cloud usage printed:\n%s", stderr)
	}
}

// fakeProvider is a cloud.Provider in memory: what a command asked of it is read back from its fields.
type fakeProvider struct {
	created   []cloud.CreateRequest
	deleted   []string
	createErr error
	onCreate  func()
}

func (f *fakeProvider) CreateServer(_ context.Context, req cloud.CreateRequest) (cloud.Server, error) {
	if f.onCreate != nil {
		f.onCreate()
	}
	if f.createErr != nil {
		return cloud.Server{}, f.createErr
	}
	f.created = append(f.created, req)
	return cloud.Server{ID: fmt.Sprintf("srv-%d", len(f.created)), Name: req.Name, Status: "initializing"}, nil
}

func (f *fakeProvider) GetServer(context.Context, string) (cloud.Server, error) {
	return cloud.Server{}, &cloud.Error{Provider: "fake", Status: http.StatusNotFound, Message: "not found"}
}

func (f *fakeProvider) DeleteServer(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeProvider) RebootServer(context.Context, string) error { return nil }

func (f *fakeProvider) Options(context.Context) (regions, sizes, images []cloud.Option, err error) {
	return []cloud.Option{{ID: "fsn1", Name: "Falkenstein"}}, []cloud.Option{{ID: "cx22", Name: "CX22"}},
		[]cloud.Option{{ID: "ubuntu-24.04", Name: "Ubuntu 24.04"}}, nil
}

// runFake drives one command line through runWith, with an env whose provider builder returns fake.
func runFake(t *testing.T, fake cloud.Provider, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	e := defaultEnv(strings.NewReader(""), &out, &errb)
	e.cloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) { return fake, nil }
	code = runWith(context.Background(), e, args)
	return code, out.String(), errb.String()
}

// cloudSetup is a database holding the default organization's credential and project shop.
type cloudSetup struct {
	dsn, key string
	st       *store.Store
	org      *store.OrgStore
}

func newCloudSetup(t *testing.T) *cloudSetup {
	t.Helper()
	dsn, key := storetest.DSN(t), randomKey(t)
	if code, _, stderr := runCLI(t, "cloud", "credential", "add", "--provider", "hetzner", "--name", "prod",
		"--token", "sk-secret", "--secrets-key", key, "--database-url", dsn); code != exitOK {
		t.Fatalf("credential add: %d %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "project", "add", "shop", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: %d %s", code, stderr)
	}
	if code, _, stderr := runCLI(t, "project", "add", "billing", "--database-url", dsn); code != exitOK {
		t.Fatalf("project add: %d %s", code, stderr)
	}
	st, org := openOrgStore(t, dsn, "default")
	if err := st.UseSecretsKey(key); err != nil {
		t.Fatal(err)
	}
	return &cloudSetup{dsn: dsn, key: key, st: st, org: org}
}

func (c *cloudSetup) addArgs(name string, extra ...string) []string {
	return append([]string{"cloud", "server", "add", "--credential", "prod", "--name", name, "--region", "fsn1",
		"--size", "cx22", "--image", "ubuntu-24.04", "--public-url", "https://hub.example.com",
		"--secrets-key", c.key, "--database-url", c.dsn}, extra...)
}

func (c *cloudSetup) hosts(t *testing.T) int {
	t.Helper()
	hosts, err := c.org.ListHosts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(hosts)
}

func TestCloudServerAddPlacement(t *testing.T) {
	c := newCloudSetup(t)
	ctx := context.Background()

	t.Run("--env alone is a usage error and creates no host", func(t *testing.T) {
		code, _, stderr := runCLI(t, c.addArgs("web-0", "--env", "production")...)
		if code != exitUsage || !strings.Contains(stderr, "--env needs --project") {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if c.hosts(t) != 0 {
			t.Error("a host was created")
		}
	})

	refusals := []struct {
		name  string
		extra []string
		want  string
	}{
		{"an unknown project", []string{"--project", "nothing"}, `no project "nothing"`},
		{"an environment that is not in the project", []string{"--project", "shop", "--env", "nothing"},
			`no environment "nothing" in this project`},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is refused, naming it, with no host", func(t *testing.T) {
			code, _, stderr := runCLI(t, c.addArgs("web-0", tt.extra...)...)
			if code != exitError || !strings.Contains(stderr, tt.want) {
				t.Fatalf("exit %d, stderr: %s", code, stderr)
			}
			if c.hosts(t) != 0 {
				t.Error("a host was created")
			}
		})
	}

	t.Run("another project's environment id is refused", func(t *testing.T) {
		billing, err := c.org.ProjectByName(ctx, "billing")
		if err != nil {
			t.Fatal(err)
		}
		other, err := c.org.EnvironmentByName(ctx, billing.ID, "production")
		if err != nil {
			t.Fatal(err)
		}
		fake := &fakeProvider{}
		code, _, stderr := runFake(t, fake, c.addArgs("web-0", "--project", "shop", "--env", other.ID)...)
		if code != exitError || !strings.Contains(stderr, "in project") {
			t.Fatalf("exit %d, stderr: %s", code, stderr)
		}
		if c.hosts(t) != 0 || len(fake.created) != 0 {
			t.Error("something was created")
		}
	})

	t.Run("the whole command stores the ids and list shows the placement", func(t *testing.T) {
		fake := &fakeProvider{}
		if code, _, stderr := runFake(t, fake, c.addArgs("web-1", "--project", "shop", "--env", "production")...); code != exitOK {
			t.Fatalf("add: %d %s", code, stderr)
		}
		if code, _, stderr := runFake(t, fake, c.addArgs("web-2")...); code != exitOK {
			t.Fatalf("add: %d %s", code, stderr)
		}
		if code, _, stderr := runFake(t, fake, c.addArgs("web-3", "--project", "billing")...); code != exitOK {
			t.Fatalf("add: %d %s", code, stderr)
		}
		shop, _ := c.org.ProjectByName(ctx, "shop")
		prod, _ := c.org.EnvironmentByName(ctx, shop.ID, "production")
		row, err := c.org.CloudServerByName(ctx, "web-1")
		if err != nil || row.ProjectID != shop.ID || row.EnvironmentID != prod.ID {
			t.Fatalf("stored %+v, %v, want shop and its production", row, err)
		}
		if row.ProviderID != "srv-1" {
			t.Errorf("provider id = %q", row.ProviderID)
		}

		code, stdout, stderr := runCLI(t, "cloud", "server", "list", "--database-url", c.dsn)
		if code != exitOK {
			t.Fatalf("list: %d %s", code, stderr)
		}
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		if head := strings.Fields(lines[0]); head[len(head)-2] != "ID" || head[len(head)-1] != "PLACEMENT" {
			t.Errorf("header = %q, want it to end ID PLACEMENT", lines[0])
		}
		for name, want := range map[string]string{"web-1": "shop/production", "web-2": "-", "web-3": "billing"} {
			fields := strings.Fields(lineOf(t, stdout, name))
			if got := fields[len(fields)-1]; got != want {
				t.Errorf("%s PLACEMENT = %q, want %q", name, got, want)
			}
		}

		t.Run("remove deletes at the provider through the builder", func(t *testing.T) {
			if code, _, stderr := runFake(t, fake, "cloud", "server", "remove", "web-1", "--secrets-key", c.key,
				"--database-url", c.dsn); code != exitOK {
				t.Fatalf("remove: %d %s", code, stderr)
			}
			if !reflect.DeepEqual(fake.deleted, []string{"srv-1"}) {
				t.Errorf("provider deletes = %v, want [srv-1]", fake.deleted)
			}
			after, _ := c.org.CloudServerByName(ctx, "web-1")
			if after.Status != model.CloudServerDeleted {
				t.Errorf("status = %q", after.Status)
			}
			if _, err := c.org.HostByID(ctx, row.HostID); err == nil {
				t.Error("the host is still there")
			}
		})

		t.Run("options prints what the builder's provider offers", func(t *testing.T) {
			code, stdout, stderr := runFake(t, fake, "cloud", "options", "--credential", "prod", "--secrets-key", c.key,
				"--database-url", c.dsn)
			if code != exitOK {
				t.Fatalf("options: %d %s", code, stderr)
			}
			for _, want := range []string{"REGIONS", "fsn1", "SIZES", "cx22", "IMAGES", "ubuntu-24.04"} {
				if !strings.Contains(stdout, want) {
					t.Errorf("options printed:\n%s\nmissing %q", stdout, want)
				}
			}
		})
	})

	t.Run("cloud server reboot is an unknown command", func(t *testing.T) {
		code, _, stderr := runCLI(t, "cloud", "server", "reboot", "web-1", "--database-url", c.dsn)
		if code != exitUsage || !strings.Contains(stderr, `"reboot" is not a cloud server subcommand`) {
			t.Errorf("exit %d, stderr: %s", code, stderr)
		}
	})
}

// lineOf returns the line of table whose first field is name.
func lineOf(t *testing.T, table, name string) string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == name {
			return line
		}
	}
	t.Fatalf("no row for %q in:\n%s", name, table)
	return ""
}

func TestProvisionCloudServerUndoesWhatItCreated(t *testing.T) {
	c := newCloudSetup(t)
	ctx := context.Background()
	w := &orgWork{st: c.st, org: c.org, orgName: "default"}
	cred, err := c.org.CloudCredentialByName(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	shop, _ := c.org.ProjectByName(ctx, "shop")
	prod, _ := c.org.EnvironmentByName(ctx, shop.ID, "production")
	provision := func(p cloud.Provider, name, project, env string) (model.CloudServer, error) {
		return w.provisionCloudServer(ctx, p, cred, name, "fsn1", "cx22", "ubuntu-24.04", project, env,
			"https://hub.example.com", "https://hub.example.com/install.sh", "")
	}

	t.Run("a placement is stored with both ids", func(t *testing.T) {
		srv, err := provision(&fakeProvider{}, "placed", shop.ID, prod.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := c.org.CloudServerByID(ctx, srv.ID)
		if got.ProjectID != shop.ID || got.EnvironmentID != prod.ID {
			t.Errorf("stored %q/%q", got.ProjectID, got.EnvironmentID)
		}
	})

	t.Run("a project deleted while the provider creates leaves nothing behind", func(t *testing.T) {
		hosts := c.hosts(t)
		rows, _ := c.org.ListCloudServers(ctx)
		fake := &fakeProvider{onCreate: func() {
			if err := c.org.DeleteProject(ctx, shop.ID); err != nil {
				t.Errorf("DeleteProject: %v", err)
			}
		}}
		_, err := provision(fake, "racing", shop.ID, prod.ID)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("error = %v, want ErrNotFound", err)
		}
		if !reflect.DeepEqual(fake.deleted, []string{"srv-1"}) {
			t.Errorf("provider deletes = %v, want [srv-1]", fake.deleted)
		}
		if c.hosts(t) != hosts {
			t.Error("the host was left behind")
		}
		if after, _ := c.org.ListCloudServers(ctx); len(after) != len(rows) {
			t.Error("a cloud_servers row was left behind")
		}
	})

	t.Run("a provider that fails leaves no host", func(t *testing.T) {
		hosts := c.hosts(t)
		fake := &fakeProvider{createErr: &cloud.Error{Provider: "fake", Status: http.StatusUnprocessableEntity, Message: "bad"}}
		if _, err := provision(fake, "failing", "", ""); err == nil {
			t.Fatal("want an error")
		}
		if c.hosts(t) != hosts {
			t.Error("the host was left behind")
		}
	})
}

func TestDefaultEnvBuildsTheRealClients(t *testing.T) {
	e := defaultEnv(nil, nil, nil)
	got, err := e.cloudProviders(model.Hetzner, "token")
	if err != nil {
		t.Fatal(err)
	}
	want := cloud.NewHetzner(cloud.HetznerBaseURL, "token", nil)
	if reflect.TypeOf(got) != reflect.TypeOf(want) {
		t.Errorf("builder returned %T, want %T", got, want)
	}
}
