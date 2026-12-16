package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

func unit(name, activeState string) model.Unit {
	return model.Unit{
		Name:        name,
		Description: name + " description",
		LoadState:   "loaded",
		ActiveState: activeState,
		SubState:    "running",
	}
}

func container(id, name, state string) model.Container {
	return model.Container{
		ID:      id,
		Name:    name,
		Image:   "nginx:1.27",
		State:   state,
		Status:  "Up 3 hours",
		Created: base.Add(-3 * time.Hour),
		Labels:  map[string]string{},
	}
}

func TestReplaceUnits(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	t.Run("the first snapshot replaces nothing", func(t *testing.T) {
		previous, err := org.ReplaceUnits(ctx, id, []model.Unit{unit("nginx.service", "active")})
		if err != nil {
			t.Fatalf("ReplaceUnits: %v", err)
		}
		if previous == nil {
			t.Fatal("ReplaceUnits returned nil, want an empty slice")
		}
		if len(previous) != 0 {
			t.Errorf("previous = %+v, want none", previous)
		}
	})

	t.Run("the second returns the first", func(t *testing.T) {
		next := []model.Unit{unit("nginx.service", "failed"), unit("cron.service", "active")}
		previous, err := org.ReplaceUnits(ctx, id, next)
		if err != nil {
			t.Fatalf("ReplaceUnits: %v", err)
		}
		if len(previous) != 1 || previous[0] != unit("nginx.service", "active") {
			t.Fatalf("previous = %+v, want the active nginx.service", previous)
		}
		// The new snapshot replaced the old one whole: no row from before is
		// left behind, and the units come back sorted by name.
		got, err := org.Units(ctx, id, "")
		if err != nil {
			t.Fatalf("Units: %v", err)
		}
		want := []model.Unit{unit("cron.service", "active"), unit("nginx.service", "failed")}
		if len(got) != len(want) {
			t.Fatalf("Units = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("unit %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("an empty snapshot clears the host", func(t *testing.T) {
		previous, err := org.ReplaceUnits(ctx, id, nil)
		if err != nil {
			t.Fatalf("ReplaceUnits: %v", err)
		}
		if len(previous) != 2 {
			t.Errorf("previous = %+v, want two units", previous)
		}
		got, err := org.Units(ctx, id, "")
		if err != nil {
			t.Fatalf("Units: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("Units = %+v, want none", got)
		}
	})
}

func TestUnitsFilter(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	web := addHost(t, org, "web-1")
	app := addHost(t, org, "app-1")

	if _, err := org.ReplaceUnits(ctx, web, []model.Unit{
		unit("nginx.service", "failed"),
		unit("cron.service", "active"),
		unit("ssh.service", "failed"),
	}); err != nil {
		t.Fatalf("ReplaceUnits: %v", err)
	}
	if _, err := org.ReplaceUnits(ctx, app, []model.Unit{unit("api.service", "failed")}); err != nil {
		t.Fatalf("ReplaceUnits: %v", err)
	}

	tests := []struct {
		name        string
		host        string
		activeState string
		want        []string
	}{
		{"every unit of a host", web, "", []string{"cron.service", "nginx.service", "ssh.service"}},
		{"only the failed ones", web, "failed", []string{"nginx.service", "ssh.service"}},
		{"a state nothing is in", web, "activating", nil},
		{"another host's units are not mixed in", app, "failed", []string{"api.service"}},
		{"an unknown host has none", "deadbeef", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := org.Units(ctx, tt.host, tt.activeState)
			if err != nil {
				t.Fatalf("Units: %v", err)
			}
			if got == nil {
				t.Fatal("Units returned nil, want an empty slice")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Units = %+v, want %v", got, tt.want)
			}
			for i, want := range tt.want {
				if got[i].Name != want {
					t.Errorf("unit %d = %q, want %q", i, got[i].Name, want)
				}
			}
		})
	}
}

func TestReplaceContainers(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	first := []model.Container{container("aaa", "web", "running")}
	if _, err := org.ReplaceContainers(ctx, id, first); err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}
	previous, err := org.ReplaceContainers(ctx, id, []model.Container{
		container("aaa", "web", "exited"),
		container("bbb", "db", "running"),
	})
	if err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}
	if len(previous) != 1 || !reflect.DeepEqual(previous[0], first[0]) {
		t.Fatalf("previous = %+v, want %+v", previous, first)
	}

	tests := []struct {
		name  string
		state string
		want  []string
	}{
		{"every container, sorted by name", "", []string{"db", "web"}},
		{"only the running ones", "running", []string{"db"}},
		{"only the exited ones", "exited", []string{"web"}},
		{"a state nothing is in", "paused", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := org.Containers(ctx, id, tt.state)
			if err != nil {
				t.Fatalf("Containers: %v", err)
			}
			if got == nil {
				t.Fatal("Containers returned nil, want an empty slice")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("Containers = %+v, want %v", got, tt.want)
			}
			for i, want := range tt.want {
				if got[i].Name != want {
					t.Errorf("container %d = %q, want %q", i, got[i].Name, want)
				}
			}
		})
	}

	t.Run("created survives the round trip", func(t *testing.T) {
		got, err := org.Containers(ctx, id, "running")
		if err != nil {
			t.Fatalf("Containers: %v", err)
		}
		if !got[0].Created.Equal(base.Add(-3 * time.Hour)) {
			t.Errorf("created = %v, want %v", got[0].Created, base.Add(-3*time.Hour))
		}
	})
}

// TestReplaceContainersLabels checks that a container's labels round-trip
// through the store whole, and that a container reported with none reads
// back an empty map rather than a nil one -- the same promise
// encodeSettings and encodeSource make for an application's own JSON
// columns.
func TestReplaceContainersLabels(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	labeled := container("aaa", "web", "running")
	labeled.Labels = map[string]string{
		"com.docker.compose.project": "demo",
		"com.docker.compose.service": "web",
	}
	unlabeled := container("bbb", "db", "running")
	unlabeled.Labels = nil

	if _, err := org.ReplaceContainers(ctx, id, []model.Container{labeled, unlabeled}); err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}

	got, err := org.Containers(ctx, id, "")
	if err != nil {
		t.Fatalf("Containers: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Containers = %+v, want 2", got)
	}
	// Sorted by name: db before web.
	if !reflect.DeepEqual(got[0].Labels, map[string]string{}) {
		t.Errorf("db labels = %v, want an empty map", got[0].Labels)
	}
	if !reflect.DeepEqual(got[1].Labels, labeled.Labels) {
		t.Errorf("web labels = %v, want %v", got[1].Labels, labeled.Labels)
	}
}
