package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const alertOpenQuery = "SELECT EXISTS (SELECT 1 FROM alerts"

// web is the one container of a health sequence: id says whether it is the same container as the step before.
func web(id, state, health string) model.Container {
	c := container("web", state)
	c.ID, c.Health = id, health
	return c
}

func TestIngestContainerHealth(t *testing.T) {
	const (
		unhealthy = model.EventContainerUnhealthy
		healthy   = model.EventContainerHealthy
		exited    = model.EventContainerExited
		back      = model.EventContainerRecovered
	)
	with := func(containers ...model.Container) model.Report {
		r := report()
		r.Containers = containers
		return r
	}
	noDocker := func() model.Report {
		r := report()
		r.Docker = false
		return r
	}
	type step struct {
		report model.Report
		want   []string // the events after the report's host_online, in order
		stored string   // the health the snapshot holds for web afterwards
		reads  int      // alert lookups the report made
		open   int      // container_unhealthy alerts open afterwards
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"healthy to unhealthy", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
		}},
		{"unhealthy to healthy", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(web("a", "running", "healthy")), []string{healthy}, "healthy", 0, 0},
		}},
		{"a skipped inspect changes nothing and the next known value is diffed", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "")), nil, "healthy", 0, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
		}},
		{"a first-seen unhealthy container raises nothing", []step{
			{with(web("a", "running", "unhealthy")), nil, "unhealthy", 1, 0},
		}},
		{"starting raises nothing", []step{
			{with(web("a", "running", "starting")), nil, "starting", 1, 0},
			{with(web("a", "running", "starting")), nil, "starting", 0, 0},
		}},
		{"starting to unhealthy raises", []step{
			{with(web("a", "running", "starting")), nil, "starting", 1, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
		}},
		{"exited, then running and unhealthy, raises", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "exited", "")), []string{exited}, "", 0, 0},
			{with(web("a", "running", "unhealthy")), []string{back, unhealthy}, "unhealthy", 0, 1},
		}},
		{"unhealthy, exited, starting, healthy resolves at the end and not before", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(web("a", "exited", "")), []string{exited}, "", 0, 1},
			{with(web("a", "running", "starting")), []string{back}, "starting", 0, 1},
			{with(web("a", "running", "healthy")), []string{healthy}, "healthy", 1, 0},
		}},
		{"starting to healthy with no alert open raises nothing and reads once", []step{
			{with(web("a", "running", "starting")), nil, "starting", 1, 0},
			{with(web("a", "running", "healthy")), nil, "healthy", 1, 0},
		}},
		{"an image with no health check reads once, on its first report", []step{
			{with(web("a", "running", "none")), nil, "none", 2, 0},
			{with(web("a", "running", "none")), nil, "none", 0, 0},
			{with(web("a", "running", "none")), nil, "none", 0, 0},
		}},
		{"a skipped inspect between two none reports changes nothing and reads nothing", []step{
			{with(web("a", "running", "none")), nil, "none", 2, 0},
			{with(web("a", "running", "")), nil, "none", 0, 0},
			{with(web("a", "running", "none")), nil, "none", 0, 0},
		}},
		{"recreated from an image with no health check closes the alert", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(web("b", "running", "none")), []string{healthy}, "none", 1, 0},
		}},
		{"recreated from an image with no health check, no alert open, raises nothing", []step{
			{with(web("a", "running", "unhealthy")), nil, "unhealthy", 1, 0},
			{with(web("b", "running", "none")), nil, "none", 1, 0},
		}},
		{"vanished while running and unhealthy, back under a new id healthy, resolves", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(), []string{exited}, "", 0, 1},
			{with(web("b", "running", "healthy")), []string{back, healthy}, "healthy", 2, 0},
		}},
		{"vanished while running and unhealthy, back under a new id with no health check, resolves", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(), []string{exited}, "", 0, 1},
			{with(web("b", "running", "none")), []string{back, healthy}, "none", 2, 0},
		}},
		{"an unseen healthy container with no alert open raises nothing", []step{
			{with(), nil, "", 0, 0},
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
		}},
		{"a recreated container with an empty health does not inherit the old one", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("b", "running", "")), nil, "", 0, 0},
			{with(web("b", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
		}},
		{"unhealthy, exited, removed raises container_recovered and container_healthy", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(web("a", "exited", "")), []string{exited}, "", 0, 1},
			{with(), []string{back, healthy}, "", 1, 0},
		}},
		{"a container that vanished while running raises neither", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{with(), []string{exited}, "", 0, 1},
		}},
		{"a report with docker false raises neither", []step{
			{with(web("a", "running", "healthy")), nil, "healthy", 2, 0},
			{with(web("a", "running", "unhealthy")), []string{unhealthy}, "unhealthy", 0, 1},
			{noDocker(), nil, "", 0, 1},
		}},
		{"a health of bogus is stored empty", []step{
			{with(web("a", "running", "bogus")), nil, "", 1, 0},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, counter := newCountedFixture(t)
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				before := counter.count(alertOpenQuery)
				f.ingest(t, host, s.report)
				got := f.events.takeKinds()
				if !kindsEqual(got, append([]string{}, s.want...)) {
					t.Errorf("step %d emitted %v, want %v", i, got, s.want)
				}
				if reads := counter.count(alertOpenQuery) - before; reads != s.reads {
					t.Errorf("step %d made %d alert lookups, want %d", i, reads, s.reads)
				}
				stored, err := f.org.Containers(context.Background(), host.ID, "")
				if err != nil {
					t.Fatalf("Containers: %v", err)
				}
				health := ""
				for _, c := range stored {
					if c.Name == "web" {
						health = c.Health
					}
				}
				if health != s.stored {
					t.Errorf("step %d stored health %q, want %q", i, health, s.stored)
				}
				open := 0
				for _, k := range openKinds(t, f.org) {
					if k == unhealthy {
						open++
					}
				}
				if open != s.open {
					t.Errorf("step %d left %d container_unhealthy alerts open, want %d", i, open, s.open)
				}
				f.clock.advance(10 * time.Second)
			}
		})
	}
}

func TestIngestContainerHealthEventDetails(t *testing.T) {
	f, _ := newCountedFixture(t)
	host := f.addHost(t, "web-1")
	steps := []model.Container{
		web("a", "running", "healthy"), web("a", "running", "unhealthy"), web("b", "running", "none"),
	}
	for _, c := range steps {
		r := report()
		r.Containers = []model.Container{c}
		f.ingest(t, host, r)
	}
	var got []model.Event
	for _, e := range f.events.take() {
		if e.Kind == model.EventContainerUnhealthy || e.Kind == model.EventContainerHealthy {
			got = append(got, e)
		}
	}
	if len(got) != 2 {
		t.Fatalf("health events = %+v, want container_unhealthy then container_healthy", got)
	}
	tests := []struct {
		i        int
		kind     string
		severity model.Severity
		message  string
	}{
		{0, model.EventContainerUnhealthy, model.Warning, "web is unhealthy: Up 3 hours"},
		{1, model.EventContainerHealthy, model.Info, "web has no health check"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			e := got[tt.i]
			if e.Kind != tt.kind || e.Severity != tt.severity || e.Subject != "web" || e.HostID != host.ID ||
				e.Message != tt.message {
				t.Errorf("event = %+v, want %s %v web %q", e, tt.kind, tt.severity, tt.message)
			}
		})
	}
	if !strings.HasPrefix(got[0].Message, "web") {
		t.Errorf("message = %q", got[0].Message)
	}
}

func TestIngestKeepsTheExitCodeOfAFinishedContainer(t *testing.T) {
	run := func() model.Container { return shopContainer("web", "running", "", nil) }
	job := func(id string, exit *int) model.Container {
		c := shopContainer("job", "exited", "", exit)
		c.ID = id
		return c
	}
	policed := func(c model.Container, policy string) model.Container {
		c.RestartPolicy = policy
		return c
	}
	type step struct {
		report model.Report
		want   []string // the events after the report's host_online, in order
		stored *int     // the exit code the snapshot holds for job afterwards
		policy string   // the restart policy the snapshot holds for job afterwards
	}
	with := func(containers ...model.Container) model.Report {
		r := report()
		r.Containers = containers
		return r
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"a failed inspect keeps the stored code and the stack stays running", []step{
			{with(run(), job("a", intp(0))), nil, intp(0), ""},
			{with(run(), job("a", nil)), nil, intp(0), ""},
		}},
		{"a code the report carries replaces the stored one", []step{
			{with(run(), job("a", intp(0))), nil, intp(0), ""},
			{with(run(), job("a", intp(1))), []string{model.EventStackDegraded}, intp(1), ""},
		}},
		{"a failed inspect keeps the stored restart policy and the stack degrades under always", []step{
			{with(run(), policed(job("a", intp(0)), "always")), nil, intp(0), "always"},
			{with(run(), job("a", nil)), nil, intp(0), "always"},
		}},
		{"a recreated container does not inherit the policy", []step{
			{with(run(), policed(job("a", intp(0)), "always")), nil, intp(0), "always"},
			{with(run(), job("b", nil)), nil, nil, ""},
		}},
		{"a recreated container does not inherit the code", []step{
			{with(run(), job("a", intp(0))), nil, intp(0), ""},
			{with(run(), job("b", nil)), []string{model.EventStackDegraded}, nil, ""},
		}},
		{"a container that was running and exited with no code does not inherit one", []step{
			{with(run(), shopContainer("job", "running", "", nil)), nil, nil, ""},
			{with(run(), job("shop-job-1-id", nil)), []string{model.EventContainerExited, model.EventStackDegraded}, nil, ""},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				f.ingest(t, host, s.report)
				if got := f.events.takeKinds(); !kindsEqual(got, append([]string{}, s.want...)) {
					t.Errorf("step %d emitted %v, want %v", i, got, s.want)
				}
				stored, err := f.org.Containers(context.Background(), host.ID, "")
				if err != nil {
					t.Fatalf("Containers: %v", err)
				}
				var code *int
				var policy string
				for _, c := range stored {
					if c.Labels[composeServiceLabel] == "job" {
						code, policy = c.ExitCode, c.RestartPolicy
					}
				}
				if policy != s.policy {
					t.Errorf("step %d stored restart policy %q, want %q", i, policy, s.policy)
				}
				if (code == nil) != (s.stored == nil) || (code != nil && *code != *s.stored) {
					t.Errorf("step %d stored exit code %v, want %v", i, code, s.stored)
				}
			}
		})
	}
}

func TestCarryHealthReadsTheStoreOnlyForWhatTheAgentInspects(t *testing.T) {
	exited := func(id string, labels map[string]string) model.Container {
		return model.Container{ID: id, Name: id, State: containerExited, Labels: labels}
	}
	compose := map[string]string{composeProjectLabel: "shop"}
	tests := []struct {
		name       string
		containers []model.Container
		wantRead   bool
	}{
		{"an exited compose container with no code may have been skipped", []model.Container{exited("a", compose)}, true},
		{"an exited container outside compose is never inspected", []model.Container{exited("a", nil)}, false},
		{"an exited container with an unrelated label is never inspected",
			[]model.Container{exited("a", map[string]string{"app": "x"})}, false},
		{"a compose container among others still reads", []model.Container{exited("a", nil), exited("b", compose)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.addHost(t, "web-1")
			// A cancelled context makes any store read fail, so an error says the store was read.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			out, err := f.carryHealth(ctx, host, tt.containers)
			if tt.wantRead {
				if err == nil {
					t.Fatal("carryHealth did not read the store")
				}
				return
			}
			if err != nil || len(out) != len(tt.containers) {
				t.Fatalf("carryHealth = %v, %v, want a copy and no store read", out, err)
			}
		})
	}
}
