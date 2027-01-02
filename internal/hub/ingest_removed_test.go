package hub

import (
	"context"
	"maps"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// removedFixture is a fixture with one online host and the helpers the cases of a container that leaves share.
type removedFixture struct {
	*fixture
	host model.Host
}

func newRemovedFixture(t *testing.T) *removedFixture {
	t.Helper()
	f, _ := newCountedFixture(t)
	return &removedFixture{fixture: f, host: f.online(t, "db-1")}
}

func labelled(name, state, project string) model.Container {
	c := container(name, state)
	c.ID = name + "-id"
	c.Labels = map[string]string{composeProjectLabel: project}
	return c
}

func (f *removedFixture) send(t *testing.T, containers ...model.Container) {
	t.Helper()
	r := report()
	r.Containers = containers
	f.ingest(t, f.host, r)
}

func (f *removedFixture) kinds(t *testing.T) map[string]int {
	t.Helper()
	events, err := f.org.Events(context.Background(), store.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range events {
		out[e.Kind]++
	}
	return out
}

func (f *removedFixture) openKinds(t *testing.T) map[string]int {
	t.Helper()
	alerts, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, a := range alerts {
		out[a.Kind]++
	}
	return out
}

// TestContainerThatLeavesIngest: the hub removes nothing, so a running container that leaves the report is a loss
// whatever it is called, a database, an application or a preview of an earlier release included.
func TestContainerThatLeavesIngest(t *testing.T) {
	gone := map[string]int{model.EventContainerExited: 1, model.EventStackDegraded: 1}
	for _, tc := range []struct {
		name    string
		reports [][]model.Container
		want    map[string]int
		open    map[string]int
	}{
		{"a database of an earlier release", [][]model.Container{
			{labelled("machinator-db-036c9d55", "running", "shop-production-db-036c9d55")}, nil}, gone, gone},
		{"its application", [][]model.Container{
			{labelled("web-1", "running", "shop-production-storefront-11d185e6")}, nil}, gone, gone},
		{"its preview", [][]model.Container{
			{labelled("web-1", "running", "shop-preview-storefront-pr-7-7cc323c8")}, nil}, gone, gone},
		{"a stack nobody deployed through it", [][]model.Container{
			{labelled("web-1", "running", "reports-20250101")}, nil}, gone, gone},
		{"a stack of two, which is degraded once", [][]model.Container{
			{labelled("web", "running", "mixed"), labelled("db", "running", "mixed")}, nil},
			map[string]int{model.EventContainerExited: 2, model.EventStackDegraded: 1},
			map[string]int{model.EventContainerExited: 2, model.EventStackDegraded: 1}},
		{"one reported exited", [][]model.Container{
			{labelled("web", "running", "shop")}, {labelled("web", "exited", "shop")}}, gone, gone},
		{"one that had exited and is then removed", [][]model.Container{
			{labelled("web", "running", "shop")}, {labelled("web", "exited", "shop")}, nil},
			map[string]int{model.EventContainerExited: 1, model.EventStackDegraded: 1,
				model.EventContainerRecovered: 1, model.EventStackRecovered: 1}, map[string]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovedFixture(t)
			f.earlier(t, f.host)
			for _, containers := range tc.reports {
				f.send(t, containers...)
			}
			got := f.kinds(t)
			for _, kind := range []string{model.EventContainerExited, model.EventStackDegraded,
				model.EventContainerRecovered, model.EventStackRecovered} {
				if got[kind] != tc.want[kind] {
					t.Errorf("%d %s events, want %d", got[kind], kind, tc.want[kind])
				}
			}
			open := f.openKinds(t)
			delete(open, model.EventRunbookPending)
			if !maps.Equal(open, tc.open) {
				t.Errorf("open alerts = %v, want %v", open, tc.open)
			}
		})
	}
}
