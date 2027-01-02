package hub

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func (f *removedFixture) want(t *testing.T, events, open map[string]int) {
	t.Helper()
	kinds := f.kinds(t)
	for kind, n := range events {
		if kinds[kind] != n {
			t.Errorf("%s events = %d, want %d; all: %v", kind, kinds[kind], n, kinds)
		}
	}
	got := f.openKinds(t)
	for kind, n := range open {
		if got[kind] != n {
			t.Errorf("open %s alerts = %d, want %d", kind, got[kind], n)
		}
	}
	if len(got) != len(open) {
		t.Errorf("open alerts = %v, want %v", got, open)
	}
}

// TestOneOffContainerGone covers a running container that leaves the report, by what its restart policy said.
func TestOneOffContainerGone(t *testing.T) {
	healthy := func(c model.Container, health string) model.Container {
		c.Health = health
		return c
	}
	skipped := healthy(container("job", "running"), "")
	other := withPolicy(container("job", "running"), "unless-stopped")
	other.ID = "another-id"
	tests := []struct {
		name    string
		reports []model.Container
		removed int
		open    map[string]int
	}{
		{"no", []model.Container{withPolicy(container("job", "running"), "no")}, 1, nil},
		{"always", []model.Container{withPolicy(container("job", "running"), "always")}, 0,
			map[string]int{model.EventContainerExited: 1}},
		{"unless-stopped", []model.Container{withPolicy(container("job", "running"), "unless-stopped")}, 0,
			map[string]int{model.EventContainerExited: 1}},
		{"on-failure", []model.Container{withPolicy(container("job", "running"), "on-failure")}, 0,
			map[string]int{model.EventContainerExited: 1}},
		{"not known", []model.Container{container("job", "running")}, 0,
			map[string]int{model.EventContainerExited: 1}},
		{"known once, then its inspect is skipped",
			[]model.Container{withPolicy(healthy(container("job", "running"), "none"), "no"), skipped}, 1, nil},
		{"the name now belongs to another container",
			[]model.Container{withPolicy(container("job", "running"), "no"), other}, 0,
			map[string]int{model.EventContainerExited: 1}},
		{"it was unhealthy", []model.Container{
			withPolicy(healthy(container("job", "running"), "healthy"), "no"),
			withPolicy(healthy(container("job", "running"), "unhealthy"), "no")}, 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRemovedFixture(t)
			for _, c := range tt.reports {
				f.send(t, c)
			}
			f.send(t)
			f.want(t, map[string]int{model.EventContainerRemoved: tt.removed,
				model.EventContainerExited: tt.open[model.EventContainerExited]}, tt.open)
		})
	}
}

// TestOneOffStackGone covers what the going of one-off containers says about their compose project.
func TestOneOffStackGone(t *testing.T) {
	zero := 0
	job := withPolicy(labelled("ci-job-1", "running", "ci"), "no")
	service := withPolicy(labelled("ci-db-1", "running", "ci"), "unless-stopped")
	finished := withPolicy(labelled("ci-migrate-1", "exited", "ci"), "no")
	finished.ExitCode = &zero
	owned := withPolicy(labelled("shop-web-1", "running", "shop-production-web-0a1b2c3d"), "no")
	preview := withPolicy(labelled("shop-web-1", "running", "shop-preview-x-deadbeef"), "no")
	ended := func(c model.Container, policy string) model.Container {
		c.State, c.ExitCode, c.RestartPolicy = "exited", &zero, policy
		return c
	}
	degraded := map[string]int{model.EventContainerExited: 1, model.EventStackDegraded: 1}
	tests := []struct {
		name          string
		before, after []model.Container
		open          map[string]int
	}{
		{"every container was a one-off", []model.Container{job}, nil, nil},
		{"one had finished before", []model.Container{job, finished}, nil, nil},
		{"one that finished stays", []model.Container{job, finished}, []model.Container{finished}, nil},
		{"a service went with it", []model.Container{job, service}, nil, degraded},
		{"a service went and one that finished stays", []model.Container{job, service, finished},
			[]model.Container{finished}, degraded},
		{"a stack named as machinator names its own", []model.Container{owned}, nil, degraded},
		{"a stack named as a preview's that the hub never removed", []model.Container{preview}, nil, degraded},
		{"its only container finished and stays", []model.Container{service}, []model.Container{ended(service, "on-failure")},
			degraded},
		{"machinator's own finished and stays", []model.Container{owned}, []model.Container{ended(owned, "no")}, degraded},
		{"a one-off went as the other finished and stays", []model.Container{job, service},
			[]model.Container{ended(service, "on-failure")}, degraded},
		{"the one-off went and the service runs on", []model.Container{job, service}, []model.Container{service}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRemovedFixture(t)
			f.send(t, tt.before...)
			f.send(t, tt.after...)
			f.want(t, map[string]int{model.EventStackDegraded: tt.open[model.EventStackDegraded]}, tt.open)
		})
	}
}

func TestAFinishedStackSaysSo(t *testing.T) {
	zero := 0
	web := withPolicy(labelled("shop-web-1", "running", "shop"), "on-failure")
	f := newRemovedFixture(t)
	f.send(t, web)
	web.State, web.ExitCode = "exited", &zero
	f.send(t, web)
	events, err := f.org.Events(context.Background(), store.EventFilter{Kind: model.EventStackDegraded})
	if err != nil || len(events) != 1 || events[0].Message != "stack shop is stopped: every container left has finished" {
		t.Errorf("stack_degraded = %+v, %v", events, err)
	}
}

// TestOneOffContainerThatExitsAndStays pins what the rule leaves alone: an exit is an exit until the container is
// removed.
func TestOneOffContainerThatExitsAndStays(t *testing.T) {
	f := newRemovedFixture(t)
	f.send(t, withPolicy(container("job", "running"), "no"))
	f.send(t, container("job", "exited"))
	f.want(t, map[string]int{model.EventContainerExited: 1}, map[string]int{model.EventContainerExited: 1})
	f.send(t)
	f.want(t, map[string]int{model.EventContainerRecovered: 1, model.EventContainerRemoved: 0}, nil)
}

// TestRecreatedContainerResolves covers a container that was gone for a report and is running again under its name.
func TestRecreatedContainerResolves(t *testing.T) {
	service := withPolicy(container("api", "running"), "unless-stopped")
	again := service
	again.ID = "api-again"
	stopped := again
	stopped.State = "exited"
	exited := map[string]int{model.EventContainerExited: 1}

	f := newRemovedFixture(t)
	f.send(t, service)
	f.send(t)
	f.want(t, nil, exited)
	f.send(t, stopped)
	f.want(t, map[string]int{model.EventContainerRecovered: 0}, exited)
	f.send(t, again)
	f.want(t, map[string]int{model.EventContainerRecovered: 1}, nil)

	t.Run("without a report that shows it stopped", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, service)
		f.send(t)
		f.send(t, again)
		f.want(t, map[string]int{model.EventContainerRecovered: 1}, nil)
		f.send(t, again)
		f.want(t, map[string]int{model.EventContainerRecovered: 1}, nil)
	})

	t.Run("a container never seen before says nothing", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, service)
		f.want(t, map[string]int{model.EventContainerRecovered: 0}, nil)
	})
}
