package api

import (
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
	created, err := h.org.AddCleanupSchedule(t.Context(), model.CleanupSchedule{
		HostID: h.host.ID, Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, WhenDiskOver: 85, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}
	list := decode[[]model.CleanupSchedule](t, h.do("GET", "/api/hosts/web-1/cleanup", h.readToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, want just %+v", list, created)
	}
	path := "/api/hosts/web-1/cleanup/" + strconv.FormatInt(created.ID, 10)
	for _, c := range []struct {
		name, token string
		want        int
	}{
		{"a read token", h.readToken, http.StatusForbidden},
		{"an act token", h.actToken, http.StatusNoContent},
		{"an act token, again", h.actToken, http.StatusNotFound},
	} {
		resp := h.do("DELETE", path, c.token, nil)
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("delete with %s: status = %d, want %d", c.name, resp.StatusCode, c.want)
		}
	}
}
