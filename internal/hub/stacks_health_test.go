package hub

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// shopContainer is one container of the compose project "shop".
func shopContainer(service, state, health string, exit *int) model.Container {
	c := stackContainer("shop-"+service+"-1", state, "shop", service)
	c.Health, c.ExitCode = health, exit
	return c
}

func TestStackStateLeavesFinishedContainersOut(t *testing.T) {
	run := func(s string) model.Container { return shopContainer(s, "running", "", nil) }
	tests := []struct {
		name       string
		containers []model.Container
		want       model.StackState
	}{
		{"two running and one exited 0", []model.Container{run("a"), run("b"), shopContainer("m", "exited", "", intp(0))},
			model.StackRunning},
		{"one exited 0 under always", []model.Container{run("a"), run("b"),
			withPolicy(shopContainer("m", "exited", "", intp(0)), "always")}, model.StackPartial},
		{"one exited 1", []model.Container{run("a"), run("b"), shopContainer("m", "exited", "", intp(1))},
			model.StackPartial},
		{"a nil exit code", []model.Container{run("a"), run("b"), shopContainer("m", "exited", "", nil)},
			model.StackPartial},
		{"every container exited 0", []model.Container{
			shopContainer("a", "exited", "", intp(0)), shopContainer("b", "exited", "", intp(0)),
		}, model.StackStopped},
		{"a restarting container with exit code 0", []model.Container{run("a"), shopContainer("m", "restarting", "", intp(0))},
			model.StackPartial},
		{"a dead container with exit code 0", []model.Container{run("a"), shopContainer("m", "dead", "", intp(0))},
			model.StackPartial},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stacks := Stacks(tt.containers, nil, nil)
			if len(stacks) != 1 || stacks[0].State != tt.want {
				t.Fatalf("Stacks = %+v, want one in state %s", stacks, tt.want)
			}
			if len(stacks[0].Containers) != len(tt.containers) {
				t.Errorf("stack lists %d containers, want all %d: a finished container stays in its stack",
					len(stacks[0].Containers), len(tt.containers))
			}
		})
	}
}

func TestServiceStackHealth(t *testing.T) {
	tests := []struct {
		name       string
		containers []model.Container
		offline    bool
		wantState  model.StackState
		wantHealth model.ApplicationHealth
	}{
		{"running with an unhealthy container", []model.Container{
			shopContainer("a", "running", "", nil), shopContainer("b", "running", "unhealthy", nil),
		}, false, model.StackRunning, model.ApplicationDegraded},
		{"running and every container well", []model.Container{
			shopContainer("a", "running", "healthy", nil), shopContainer("b", "running", "none", nil),
		}, false, model.StackRunning, model.ApplicationHealthy},
		{"stopped", []model.Container{
			shopContainer("a", "exited", "", intp(1)), shopContainer("b", "exited", "", intp(2)),
		}, false, model.StackStopped, model.ApplicationDown},
		{"partial", []model.Container{
			shopContainer("a", "running", "", nil), shopContainer("b", "exited", "", intp(1)),
		}, false, model.StackPartial, model.ApplicationDegraded},
		{"stopped, every container exited 0", []model.Container{
			shopContainer("a", "exited", "", intp(0)), shopContainer("b", "exited", "", intp(0)),
		}, false, model.StackStopped, model.ApplicationUnknown},
		{"a stack on an offline host, whatever its state", []model.Container{
			shopContainer("a", "running", "", nil),
		}, true, model.StackRunning, model.ApplicationUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, func(c *Config) { c.OfflineAfter = time.Minute })
			ctx := context.Background()
			host := f.addHost(t, "web-1")
			r := report()
			r.Containers = tt.containers
			f.ingest(t, host, r)
			if tt.offline {
				f.clock.advance(time.Hour)
				f.checkOffline(ctx)
			}
			p := f.principal("claude")
			stacks, err := f.Stacks(ctx, p, host.ID)
			if err != nil || len(stacks) != 1 {
				t.Fatalf("Stacks = %+v, %v, want one", stacks, err)
			}
			if stacks[0].State != tt.wantState || stacks[0].Health != tt.wantHealth {
				t.Errorf("stack = state %s health %s, want %s and %s",
					stacks[0].State, stacks[0].Health, tt.wantState, tt.wantHealth)
			}
			one, err := f.Stack(ctx, p, host.ID, "shop")
			if err != nil || one.Health != tt.wantHealth {
				t.Errorf("Stack = %+v, %v, want health %s", one, err, tt.wantHealth)
			}
		})
	}
}

// TestIngestStackEventsFinishedContainers: a container that finished with exit code 0 raises its own
// container_exited and nothing at the stack's level.
func TestIngestStackEventsFinishedContainers(t *testing.T) {
	const (
		degraded  = model.EventStackDegraded
		recovered = model.EventStackRecovered
		exited    = model.EventContainerExited
		back      = model.EventContainerRecovered
	)
	with := func(containers ...model.Container) model.Report {
		r := report()
		r.Containers = containers
		return r
	}
	run := func(s string) model.Container { return shopContainer(s, "running", "", nil) }
	type step struct {
		report model.Report
		want   []string
		open   int // open stack_degraded alerts afterwards
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"a service exits 0 and the stack stays running", []step{
			{with(run("a"), run("m")), nil, 0},
			{with(run("a"), shopContainer("m", "exited", "", intp(0))), []string{exited}, 0},
		}},
		{"a service under restart policy no exits 0 and the stack stays running", []step{
			{with(run("a"), run("m")), nil, 0},
			{with(run("a"), withPolicy(shopContainer("m", "exited", "", intp(0)), "no")), []string{exited}, 0},
		}},
		{"a service under unless-stopped exits 0 and the stack degrades", []step{
			{with(run("a"), run("m")), nil, 0},
			{with(run("a"), withPolicy(shopContainer("m", "exited", "", intp(0)), "unless-stopped")),
				[]string{exited, degraded}, 1},
		}},
		{"a service exits 1 and the stack degrades", []step{
			{with(run("a"), run("m")), nil, 0},
			{with(run("a"), shopContainer("m", "exited", "", intp(1))), []string{exited, degraded}, 1},
		}},
		{"a service exits with no known code and the stack degrades", []step{
			{with(run("a"), run("m")), nil, 0},
			{with(run("a"), shopContainer("m", "exited", "", nil)), []string{exited, degraded}, 1},
		}},
		{"a failing service is removed and the one left exited 0: the stack recovers", []step{
			{with(run("a"), shopContainer("m", "exited", "", intp(0)), run("f")), nil, 0},
			{with(run("a"), shopContainer("m", "exited", "", intp(0)), shopContainer("f", "exited", "", intp(1))),
				[]string{exited, degraded}, 1},
			{with(run("a"), shopContainer("m", "exited", "", intp(0))), []string{back, recovered}, 0},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := newCountedFixture(t)
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				f.ingest(t, host, s.report)
				if got := f.events.takeKinds(); !kindsEqual(got, append([]string{}, s.want...)) {
					t.Errorf("step %d emitted %v, want %v", i, got, s.want)
				}
				open := 0
				for _, k := range openKinds(t, f.org) {
					if k == degraded {
						open++
					}
				}
				if open != s.open {
					t.Errorf("step %d left %d stack_degraded alerts open, want %d", i, open, s.open)
				}
				f.clock.advance(10 * time.Second)
			}
		})
	}
}
