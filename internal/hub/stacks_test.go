package hub

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func stackContainer(name, state, project, service string) model.Container {
	labels := map[string]string{}
	if project != "" {
		labels["com.docker.compose.project"] = project
	}
	if service != "" {
		labels["com.docker.compose.service"] = service
	}
	return model.Container{ID: name + "-id", Name: name, State: state, Labels: labels}
}

func TestStacks(t *testing.T) {
	five := func(states ...string) []model.Container {
		var out []model.Container
		for i, state := range states {
			name := "shop-s" + string(rune('a'+i)) + "-1"
			out = append(out, stackContainer(name, state, "shop", "s"+string(rune('a'+i))))
		}
		return out
	}
	tests := []struct {
		name       string
		containers []model.Container
		apps, dbs  map[string]bool
		want       map[string]model.StackState // project -> state
		wantOwners map[string]model.StackOwner
		wantLen    int
		check      func(t *testing.T, got []model.Stack)
	}{
		{name: "no containers is an empty, non-nil slice", wantLen: 0,
			check: func(t *testing.T, got []model.Stack) {
				if got == nil {
					t.Error("Stacks = nil, want an empty slice")
				}
			}},
		{name: "two containers of one project are one stack", wantLen: 1,
			containers: []model.Container{
				stackContainer("a-web-1", "running", "a", "web"), stackContainer("a-db-1", "running", "a", "db"),
			},
			want: map[string]model.StackState{"a": model.StackRunning},
			check: func(t *testing.T, got []model.Stack) {
				if !reflect.DeepEqual(got[0].Services, []string{"db", "web"}) {
					t.Errorf("services = %v, want [db web]", got[0].Services)
				}
				if got[0].Containers[0].Name != "a-db-1" {
					t.Errorf("containers = %v, want sorted by name", got[0].Containers)
				}
			}},
		{name: "five services with one exited is partial", wantLen: 1,
			containers: five("running", "running", "running", "running", "exited"),
			want:       map[string]model.StackState{"shop": model.StackPartial}},
		{name: "none running is stopped", wantLen: 1,
			containers: five("exited", "exited"), want: map[string]model.StackState{"shop": model.StackStopped}},
		{name: "restarting is not running", wantLen: 1,
			containers: five("running", "restarting"), want: map[string]model.StackState{"shop": model.StackPartial}},
		{name: "paused is not running", wantLen: 1,
			containers: five("running", "paused"), want: map[string]model.StackState{"shop": model.StackPartial}},
		{name: "created is not running", wantLen: 1,
			containers: five("running", "created"), want: map[string]model.StackState{"shop": model.StackPartial}},
		{name: "dead is not running", wantLen: 1,
			containers: five("running", "dead"), want: map[string]model.StackState{"shop": model.StackPartial}},
		{name: "no service label falls back to the name", wantLen: 1,
			containers: []model.Container{stackContainer("loner", "running", "a", "")},
			check: func(t *testing.T, got []model.Stack) {
				if !reflect.DeepEqual(got[0].Services, []string{"loner"}) {
					t.Errorf("services = %v, want [loner]", got[0].Services)
				}
			}},
		{name: "the environment label is read", wantLen: 1,
			containers: []model.Container{{Name: "a-1", State: "running", Labels: map[string]string{
				"com.docker.compose.project": "a", "com.docker.compose.project.environment": "prod",
			}}},
			check: func(t *testing.T, got []model.Stack) {
				if got[0].Environment != "prod" {
					t.Errorf("environment = %q, want prod", got[0].Environment)
				}
			}},
		{name: "owners come from the trailing id", wantLen: 3,
			containers: []model.Container{
				stackContainer("a", "running", "shop-prod-web-0a1b2c3d", "web"),
				stackContainer("d", "running", "shop-prod-db-1a2b3c4d", "db"),
				stackContainer("f", "running", "foreign-deadbeef", "web"),
			},
			apps: map[string]bool{"0a1b2c3d": true}, dbs: map[string]bool{"1a2b3c4d": true},
			wantOwners: map[string]model.StackOwner{
				"shop-prod-web-0a1b2c3d": model.StackOwnerApplication,
				"shop-prod-db-1a2b3c4d":  model.StackOwnerDatabase,
				"foreign-deadbeef":       model.StackOwnerDiscovered,
			}},
		{name: "a container with no project label is in no stack", wantLen: 0,
			containers: []model.Container{stackContainer("bare", "running", "", "")}},
		{name: "a restore's scratch container is not grouped", wantLen: 0,
			containers: []model.Container{stackContainer(model.VerifyContainer("abcd1234"), "running", "a", "db")}},
		{name: "stacks are sorted by project", wantLen: 2,
			containers: []model.Container{stackContainer("z", "running", "zeta", ""), stackContainer("a", "running", "alpha", "")},
			check: func(t *testing.T, got []model.Stack) {
				if got[0].Project != "alpha" || got[1].Project != "zeta" {
					t.Errorf("projects = %s, %s, want alpha, zeta", got[0].Project, got[1].Project)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Stacks(tt.containers, tt.apps, tt.dbs)
			if len(got) != tt.wantLen {
				t.Fatalf("Stacks = %d stacks, want %d: %+v", len(got), tt.wantLen, got)
			}
			for _, s := range got {
				if want, ok := tt.want[s.Project]; ok && s.State != want {
					t.Errorf("%s state = %s, want %s", s.Project, s.State, want)
				}
				if want, ok := tt.wantOwners[s.Project]; ok && s.Owner != want {
					t.Errorf("%s owner = %s, want %s", s.Project, s.Owner, want)
				}
				if s.Services == nil || s.Containers == nil {
					t.Errorf("%s has a nil list: %+v", s.Project, s)
				}
			}
			if tt.check != nil {
				tt.check(t, got)
			}
		})
	}
}

// stackHost is a host whose snapshot holds the compose project of an application, of a managed database and of a
// foreign tool, with the project names of each.
type stackHost struct {
	f                        *fixture
	host                     model.Host
	app, database, discovery string
}

func newStackHost(t *testing.T) stackHost {
	t.Helper()
	f := newFixture(t)
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatalf("UseSecretsKey: %v", err)
	}
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")
	project, err := f.AddProject(ctx, p, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	app, err := f.AddApplication(ctx, p, model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose, Hosts: []string{host.ID},
	})
	if err != nil {
		t.Fatalf("AddApplication: %v", err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{
		ProjectID: project.ID, EnvironmentID: env.ID, HostID: host.ID,
		Name: "cache", Engine: model.EnginePostgreSQL, Version: "18-alpine",
	}, "s3cr3tpassword")
	if err != nil {
		t.Fatalf("AddDatabase: %v", err)
	}
	dbProject, err := model.ComposeProject(project.Name, env.Name, model.DatabaseService, db.ID)
	if err != nil {
		t.Fatalf("ComposeProject: %v", err)
	}
	appProject := "shop-production-storefront-" + app.ID
	r := report()
	r.Docker = true
	r.Containers = []model.Container{
		stackContainer("app-web", "running", appProject, "web"),
		stackContainer("app-db", "exited", appProject, "db"),
		stackContainer("owndb", "running", dbProject, "db"),
		stackContainer("foreign-web", "running", "foreign", "web"),
	}
	f.ingest(t, host, r)
	f.events.take()
	return stackHost{f: f, host: host, app: appProject, database: dbProject, discovery: "foreign"}
}

func TestServiceStacks(t *testing.T) {
	h := newStackHost(t)
	ctx := context.Background()
	p := h.f.principal("")

	stacks, err := h.f.Stacks(ctx, p, h.host.ID)
	if err != nil {
		t.Fatalf("Stacks: %v", err)
	}
	got := map[string]model.Stack{}
	for _, s := range stacks {
		got[s.Project] = s
	}
	tests := []struct {
		project string
		owner   model.StackOwner
		state   model.StackState
	}{
		{h.app, model.StackOwnerApplication, model.StackPartial},
		{h.database, model.StackOwnerDatabase, model.StackRunning},
		{h.discovery, model.StackOwnerDiscovered, model.StackRunning},
	}
	if len(stacks) != len(tests) {
		t.Fatalf("Stacks = %d, want %d: %+v", len(stacks), len(tests), stacks)
	}
	for _, tt := range tests {
		t.Run(tt.project, func(t *testing.T) {
			s, ok := got[tt.project]
			if !ok {
				t.Fatalf("no stack %s in %+v", tt.project, stacks)
			}
			if s.Owner != tt.owner || s.State != tt.state || s.HostID != h.host.ID {
				t.Errorf("stack = owner %s, state %s, host %s, want %s, %s, %s",
					s.Owner, s.State, s.HostID, tt.owner, tt.state, h.host.ID)
			}
			one, err := h.f.Stack(ctx, p, h.host.ID, tt.project)
			if err != nil || !reflect.DeepEqual(one, s) {
				t.Errorf("Stack = %+v, %v, want %+v", one, err, s)
			}
		})
	}

	t.Run("a project the snapshot does not hold", func(t *testing.T) {
		if _, err := h.f.Stack(ctx, p, h.host.ID, "nothing"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Stack = %v, want ErrNotFound", err)
		}
	})
	t.Run("another organization", func(t *testing.T) {
		other, err := h.f.st.AddOrganization(ctx, "elsewhere")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		stranger := model.Principal{OrgID: other.ID, Token: &model.Token{Name: "x"}, Reach: model.ReachAll()}
		if _, err := h.f.Stack(ctx, stranger, h.host.ID, h.app); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Stack = %v, want ErrNotFound", err)
		}
		if _, err := h.f.ResolveHost(ctx, stranger, h.host.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveHost = %v, want ErrNotFound", err)
		}
		if stacks, err := h.f.Stacks(ctx, stranger, h.host.ID); err != nil || len(stacks) != 0 {
			t.Errorf("Stacks = %v, %v, want none", stacks, err)
		}
	})
	t.Run("a host with none lists an empty list", func(t *testing.T) {
		empty := h.f.addHost(t, "empty")
		stacks, err := h.f.Stacks(ctx, p, empty.ID)
		if err != nil || stacks == nil || len(stacks) != 0 {
			t.Fatalf("Stacks = %v, %v, want an empty non-nil slice", stacks, err)
		}
		b, _ := json.Marshal(stacks)
		if !strings.Contains(string(b), "[]") {
			t.Errorf("marshals to %s, want []", b)
		}
	})
}
