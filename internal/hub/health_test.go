package hub

import (
	"context"
	"fmt"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func intp(n int) *int { return &n }

// hc builds a container for the derivation: its state, its health and its exit code.
func hc(state, health string, exit *int) model.Container {
	return model.Container{ID: state + health, Name: state + health, State: state, Health: health, ExitCode: exit}
}

// withPolicy returns c with its restart policy set.
func withPolicy(c model.Container, policy string) model.Container {
	c.RestartPolicy = policy
	return c
}

func TestApplicationHealth(t *testing.T) {
	const (
		healthy  = model.ApplicationHealthy
		degraded = model.ApplicationDegraded
		down     = model.ApplicationDown
		unknown  = model.ApplicationUnknown
	)
	up := hc("running", "", nil)
	tests := []struct {
		name       string
		containers []model.Container
		checks     []CheckOutcome
		offline    bool
		want       model.ApplicationHealth
	}{
		{"no containers and no checks", nil, nil, false, unknown},
		{"offline with every container stopped", []model.Container{hc("exited", "", intp(1))}, nil, true, unknown},
		{"offline with a running container", []model.Container{up}, nil, true, unknown},
		{"containers with none running", []model.Container{hc("exited", "", intp(1)), hc("created", "", nil)},
			nil, false, down},
		{"no containers and every check down", nil, []CheckOutcome{CheckFailing, CheckFailing}, false, down},
		{"no containers and the only check has no result yet", nil, []CheckOutcome{CheckPending}, false, unknown},
		{"no containers and every check has no result yet", nil, []CheckOutcome{CheckPending, CheckPending}, false,
			unknown},
		{"no containers, one check pending and one down", nil, []CheckOutcome{CheckPending, CheckFailing}, false, down},
		{"no containers, one check pending and one up", nil, []CheckOutcome{CheckPending, CheckPassing}, false, healthy},
		{"a running container and a check with no result yet", []model.Container{up}, []CheckOutcome{CheckPending},
			false, healthy},
		{"only containers that exited 0 and a check with no result yet", []model.Container{hc("exited", "", intp(0))},
			[]CheckOutcome{CheckPending}, false, unknown},
		{"no containers and one of two checks down", nil, []CheckOutcome{CheckFailing, CheckPassing}, false, degraded},
		{"no containers and the check up", nil, []CheckOutcome{CheckPassing}, false, healthy},
		{"one of three exited", []model.Container{up, up, hc("exited", "", intp(137))}, nil, false, degraded},
		{"all running and one unhealthy", []model.Container{up, hc("running", "unhealthy", nil)}, nil, false, degraded},
		{"all running and a check down", []model.Container{up, up}, []CheckOutcome{CheckPassing, CheckFailing},
			false, degraded},
		{"all running with an empty health", []model.Container{up, up}, nil, false, healthy},
		{"starting counts as running and not unhealthy", []model.Container{up, hc("running", "starting", nil)},
			nil, false, healthy},
		{"none counts like the empty string", []model.Container{hc("running", "none", nil), up}, nil, false, healthy},
		{"healthy declared", []model.Container{hc("running", "healthy", nil)}, []CheckOutcome{CheckPassing}, false, healthy},
		{"an exited unhealthy container counts once, as not running",
			[]model.Container{up, hc("exited", "unhealthy", intp(1))}, nil, false, degraded},
		{"a one-shot service that exited 0 beside a running one", []model.Container{up, hc("exited", "", intp(0))},
			nil, false, healthy},
		{"an exited 0 container is left out whatever its health",
			[]model.Container{up, hc("exited", "unhealthy", intp(0))}, nil, false, healthy},
		{"exit 0 under restart policy no beside a running one",
			[]model.Container{up, withPolicy(hc("exited", "", intp(0)), "no")}, nil, false, healthy},
		{"exit 0 under restart policy on-failure beside a running one",
			[]model.Container{up, withPolicy(hc("exited", "", intp(0)), "on-failure")}, nil, false, healthy},
		{"exit 0 under restart policy always beside a running one",
			[]model.Container{up, withPolicy(hc("exited", "", intp(0)), "always")}, nil, false, degraded},
		{"exit 0 under restart policy unless-stopped beside a running one",
			[]model.Container{up, withPolicy(hc("exited", "", intp(0)), "unless-stopped")}, nil, false, degraded},
		{"an application whose only container exited 0 under always",
			[]model.Container{withPolicy(hc("exited", "", intp(0)), "always")}, nil, false, down},
		{"one that exited 1 beside a running one", []model.Container{up, hc("exited", "", intp(1))}, nil, false, degraded},
		{"one with an unknown exit code beside a running one", []model.Container{up, hc("exited", "", nil)},
			nil, false, degraded},
		{"a dead container with exit code 0 is not left out", []model.Container{up, hc("dead", "", intp(0))},
			nil, false, degraded},
		{"a created container with exit code 0 is not left out", []model.Container{up, hc("created", "", intp(0))},
			nil, false, degraded},
		{"an application whose only container exited 0", []model.Container{hc("exited", "", intp(0))},
			nil, false, unknown},
		{"... and whose only check is down", []model.Container{hc("exited", "", intp(0))},
			[]CheckOutcome{CheckFailing}, false, down},
		{"... and whose only check is up", []model.Container{hc("exited", "", intp(0))},
			[]CheckOutcome{CheckPassing}, false, healthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ApplicationHealth(tt.containers, tt.checks, tt.offline); got != tt.want {
				t.Errorf("ApplicationHealth = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFinishedPredicateIsShared: ApplicationHealth and stackState read a finished container through the one
// function, so the two never disagree about it.
func TestFinishedPredicateIsShared(t *testing.T) {
	tests := []struct {
		name string
		c    model.Container
		want bool
	}{
		{"exited 0", hc("exited", "", intp(0)), true},
		{"exited 0 under no", withPolicy(hc("exited", "", intp(0)), "no"), true},
		{"exited 0 under always", withPolicy(hc("exited", "", intp(0)), "always"), false},
		{"exited 0 under unless-stopped", withPolicy(hc("exited", "", intp(0)), "unless-stopped"), false},
		{"exited 1", hc("exited", "", intp(1)), false},
		{"exited, exit code unknown", hc("exited", "", nil), false},
		{"restarting 0", hc("restarting", "", intp(0)), false},
		{"dead 0", hc("dead", "", intp(0)), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Finished(); got != tt.want {
				t.Errorf("Finished = %v, want %v", got, tt.want)
			}
			beside := []model.Container{hc("running", "", nil), tt.c}
			if stateLeftOut := stackState(beside) == model.StackRunning; stateLeftOut != tt.want {
				t.Errorf("stackState counts it out = %v, want %v", stateLeftOut, tt.want)
			}
			if healthLeftOut := ApplicationHealth(beside, nil, false) == model.ApplicationHealthy; healthLeftOut != tt.want {
				t.Errorf("ApplicationHealth counts it out = %v, want %v", healthLeftOut, tt.want)
			}
		})
	}
}

func TestServiceApplicationHealth(t *testing.T) {
	ctx := context.Background()
	type setup struct {
		hosts      int
		containers [][]model.Container // per host
		offline    []bool              // per host: not reporting
		failing    bool                // a bound check whose latest result failed
		pending    bool                // a bound check that has no result yet
	}
	owned := func(id string, name, state, health string, exit *int) model.Container {
		c := hc(state, health, exit)
		c.ID, c.Name = name+"-id", name
		c.Labels = map[string]string{composeProjectLabel: "shop-production-storefront-" + id}
		return c
	}
	tests := []struct {
		name string
		set  func(id string) setup
		want model.ApplicationHealth
	}{
		{"one container exited on one of two hosts", func(id string) setup {
			return setup{hosts: 2, containers: [][]model.Container{
				{owned(id, "web", "running", "", nil)}, {owned(id, "db", "exited", "", intp(1))},
			}}
		}, model.ApplicationDegraded},
		{"both hosts offline", func(id string) setup {
			return setup{hosts: 2, containers: [][]model.Container{
				{owned(id, "web", "running", "", nil)}, {owned(id, "db", "running", "", nil)},
			}, offline: []bool{true, true}}
		}, model.ApplicationUnknown},
		{"one host offline is not every host", func(id string) setup {
			return setup{hosts: 2, containers: [][]model.Container{
				{owned(id, "web", "running", "", nil)}, {owned(id, "db", "running", "", nil)},
			}, offline: []bool{false, true}}
		}, model.ApplicationHealthy},
		{"a bound check failing with everything running", func(id string) setup {
			return setup{hosts: 1, containers: [][]model.Container{{owned(id, "web", "running", "", nil)}},
				failing: true}
		}, model.ApplicationDegraded},
		{"no known containers and a bound check with no result yet", func(string) setup {
			return setup{hosts: 1, containers: [][]model.Container{nil}, pending: true}
		}, model.ApplicationUnknown},
		{"a running container and a bound check with no result yet", func(id string) setup {
			return setup{hosts: 1, containers: [][]model.Container{{owned(id, "web", "running", "", nil)}},
				pending: true}
		}, model.ApplicationHealthy},
		{"nothing reported and no checks", func(string) setup {
			return setup{hosts: 1, containers: [][]model.Container{nil}}
		}, model.ApplicationUnknown},
		{"another application's project is not counted", func(id string) setup {
			other := owned("0badc0de", "web", "exited", "", intp(1))
			return setup{hosts: 1, containers: [][]model.Container{{owned(id, "web2", "running", "", nil), other}}}
		}, model.ApplicationHealthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			p := f.principal("claude")
			set := tt.set("")
			var hosts []model.Host
			var ids []string
			for i := 0; i < set.hosts; i++ {
				h := f.addHost(t, fmt.Sprintf("web-%d", i))
				hosts = append(hosts, h)
				ids = append(ids, h.ID)
			}
			project, err := f.AddProject(ctx, p, "shop", "")
			if err != nil {
				t.Fatalf("AddProject: %v", err)
			}
			env, err := f.ResolveEnvironment(ctx, p, project.ID, "production")
			if err != nil {
				t.Fatalf("ResolveEnvironment: %v", err)
			}
			app, err := f.AddApplication(ctx, p, model.Application{
				ProjectID: project.ID, EnvironmentID: env.ID, Name: "storefront", Kind: model.KindCompose, Hosts: ids,
			})
			if err != nil {
				t.Fatalf("AddApplication: %v", err)
			}
			set = tt.set(app.ID)
			for i, h := range hosts {
				r := report()
				r.Containers = set.containers[i]
				f.ingest(t, h, r)
			}
			for i, off := range set.offline {
				if off {
					if err := f.org.SetHostOnline(ctx, hosts[i].ID, false); err != nil {
						t.Fatalf("SetHostOnline: %v", err)
					}
				}
			}
			if set.failing || set.pending {
				check, err := f.AddCheck(ctx, p, model.Check{
					Name: "site", URL: "https://example.com", IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: true,
					ApplicationID: app.ID,
				})
				if err != nil {
					t.Fatalf("AddCheck: %v", err)
				}
				if set.failing {
					if err := f.org.AddCheckResult(ctx, model.CheckResult{CheckID: check.ID, At: f.clock.Now(),
						OK: false}); err != nil {
						t.Fatalf("AddCheckResult: %v", err)
					}
				}
			}
			got, err := f.Application(ctx, p, app.ID)
			if err != nil {
				t.Fatalf("Application: %v", err)
			}
			if got.Health != tt.want {
				t.Errorf("health = %q, want %q", got.Health, tt.want)
			}
			list, err := f.ListApplications(ctx, p, store.ApplicationFilter{})
			if err != nil || len(list) != 1 || list[0].Health != tt.want {
				t.Errorf("ListApplications = %+v, %v, want one with health %q", list, err, tt.want)
			}
		})
	}
}

func TestUpdateApplicationIgnoresHealthSent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("claude")
	app, _ := f.healthApplication(t, "storefront")
	app.Health = model.ApplicationHealthy
	updated, err := f.UpdateApplication(ctx, p, app)
	if err != nil {
		t.Fatalf("UpdateApplication: %v", err)
	}
	if updated.Health != model.ApplicationUnknown {
		t.Errorf("health = %q, want the derived unknown (no containers reported), not what was sent", updated.Health)
	}
}

func TestDiscoveredApplicationHealth(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")
	c := container("foreign-web", "running")
	c.Labels = map[string]string{composeProjectLabel: "foreign"}
	sick := container("foreign-worker", "running")
	sick.ID, sick.Health = "c0ffe0", model.HealthUnhealthy
	sick.Labels = c.Labels
	r := report()
	r.Containers = []model.Container{c, sick}
	f.ingest(t, host, r)
	got, err := f.DiscoveredApplications(context.Background(), f.principal("claude"), host.ID)
	if err != nil || len(got) != 1 || got[0].Health != model.ApplicationDegraded {
		t.Errorf("DiscoveredApplications = %+v, %v, want one degraded", got, err)
	}
}

// TestApplicationHealthReadsInBulk: a list derives health in a constant number of statements, however long.
func TestApplicationHealthReadsInBulk(t *testing.T) {
	f, counter := newCountedFixture(t)
	ctx := context.Background()
	p := f.principal("claude")
	host := f.addHost(t, "web-1")
	f.ingest(t, host, report())
	project, err := f.AddProject(ctx, p, "shop", "")
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	env, err := f.ResolveEnvironment(ctx, p, project.ID, "production")
	if err != nil {
		t.Fatalf("ResolveEnvironment: %v", err)
	}
	add := func(n int) {
		for i := 0; i < n; i++ {
			_, err := f.AddApplication(ctx, p, model.Application{
				ProjectID: project.ID, EnvironmentID: env.ID, Name: fmt.Sprintf("app-%d-%d", n, i),
				Kind: model.KindCompose, Hosts: []string{host.ID},
			})
			if err != nil {
				t.Fatalf("AddApplication: %v", err)
			}
		}
	}
	listed := func(want int) int {
		t.Helper()
		before := counter.total()
		apps, err := f.ListApplications(ctx, p, store.ApplicationFilter{})
		if err != nil || len(apps) != want {
			t.Fatalf("ListApplications = %d apps, %v, want %d", len(apps), err, want)
		}
		return counter.total() - before
	}
	add(1)
	one := listed(1)
	add(49)
	if fifty := listed(50); fifty != one {
		t.Errorf("listing fifty applications made %d statements, listing one made %d, want the same", fifty, one)
	}
}
