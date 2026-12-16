package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// TestCleanupSchedules drives the create, list, run and delete endpoints
// end to end: create needs the act scope, run reaches a real docker_prune
// command through a fake agent, and deleting twice answers not found the
// second time.
func TestCleanupSchedules(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	newSchedule := map[string]any{"kinds": []string{"images", "volumes"}, "every_hours": 24, "when_disk_over": 85}

	resp := h.do("POST", "/api/hosts/web-1/cleanup", h.readToken, newSchedule)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/hosts/web-1/cleanup", h.actToken, newSchedule)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.CleanupSchedule](t, resp)
	if created.EveryHours != 24 || created.WhenDiskOver != 85 || !created.Enabled {
		t.Fatalf("created = %+v, want every_hours=24 when_disk_over=85 enabled", created)
	}
	if len(created.Kinds) != 2 || created.Kinds[0] != model.PruneImages || created.Kinds[1] != model.PruneVolumes {
		t.Errorf("kinds = %v, want [images volumes]", created.Kinds)
	}

	list := decode[[]model.CleanupSchedule](t, h.do("GET", "/api/hosts/web-1/cleanup", h.readToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want just %+v", list, created)
	}

	// Run it now, against a fake agent standing in for the host.
	var ran model.Command
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp := h.do("GET", "/api/agent/commands?wait=5", h.hostSecret, nil)
		out := decode[struct {
			Commands []model.Command `json:"commands"`
		}](t, resp)
		if len(out.Commands) != 1 {
			t.Errorf("polled commands = %d, want 1", len(out.Commands))
			return
		}
		ran = out.Commands[0]
		resultResp := h.do("POST", "/api/agent/results", h.hostSecret, model.CommandResult{
			ID: ran.ID, OK: true, Output: "images: 100 bytes reclaimed\nvolumes: 0 bytes reclaimed",
		})
		resultResp.Body.Close()
	}()

	resp = h.do("POST", "/api/hosts/web-1/cleanup/run", h.readToken, map[string]any{"kinds": []string{"images", "volumes"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("run with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/hosts/web-1/cleanup/run", h.actToken, map[string]any{"kinds": []string{"images", "volumes"}})
	result := decode[model.CommandResult](t, resp)
	<-done
	if !result.OK {
		t.Fatalf("run result = %+v, want ok", result)
	}
	if ran.Kind != model.DockerPrune || ran.Target != "images:volumes" {
		t.Errorf("agent was handed %+v, want a docker_prune of images:volumes", ran)
	}

	events := decode[[]model.Event](t, h.do("GET", "/api/events?kind="+model.EventCleanupRan, h.readToken, nil))
	if len(events) != 1 || events[0].Actor != "actor" {
		t.Fatalf("events = %+v, want one cleanup_ran by actor", events)
	}

	id := strconv.FormatInt(created.ID, 10)
	resp = h.do("DELETE", "/api/hosts/web-1/cleanup/"+id, h.readToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/hosts/web-1/cleanup/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d, body = %s", resp.StatusCode, http.StatusNoContent, body(t, resp))
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/hosts/web-1/cleanup/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()
}

// TestCleanupScheduleValidation checks that a body AddCleanupSchedule
// refuses -- no kinds here, an hours floor missed -- comes back 400, not
// the 500 a plain error would get by default.
func TestCleanupScheduleValidation(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	tests := []struct {
		name string
		body map[string]any
	}{
		{"no kinds", map[string]any{"kinds": []string{}, "every_hours": 24}},
		{"an unknown kind", map[string]any{"kinds": []string{"snapshots"}, "every_hours": 24}},
		{"every_hours zero", map[string]any{"kinds": []string{"images"}, "every_hours": 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do("POST", "/api/hosts/web-1/cleanup", h.actToken, tt.body)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
			}
		})
	}
}

// TestCleanupRunValidation checks that an invalid kinds list on the run
// endpoint is refused before any command is queued.
func TestCleanupRunValidation(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/cleanup/run", h.actToken, map[string]any{"kinds": []string{}})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
	}

	// Nothing was queued: the host's own poll right after finds an empty
	// queue.
	got := decode[struct {
		Commands []model.Command `json:"commands"`
	}](t, h.do("GET", "/api/agent/commands?wait=0", h.hostSecret, nil))
	if len(got.Commands) != 0 {
		t.Errorf("queue = %+v, want it empty after a rejected run", got.Commands)
	}
}

// TestCleanupRunHostOffline checks the run endpoint answers the same 503 a
// restart does when the host is not polling.
func TestCleanupRunHostOffline(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	if err := h.org.SetHostOnline(context.Background(), h.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	resp := h.do("POST", "/api/hosts/web-1/cleanup/run", h.actToken, map[string]any{"kinds": []string{"images"}})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusServiceUnavailable, body(t, resp))
	}
}
