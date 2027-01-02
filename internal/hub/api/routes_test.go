package api

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestRoutes(t *testing.T) {
	h := newTestHub(t)

	newChannel := map[string]any{
		"name":   "ops",
		"kind":   "webhook",
		"config": map[string]string{"url": "https://ops.example.com/hook"},
	}
	channel := decode[model.Channel](t, h.do("POST", "/api/channels", h.actToken, newChannel))

	newRoute := map[string]any{"channel_id": channel.ID, "min_severity": "warning"}

	resp := h.do("POST", "/api/routes", h.readToken, newRoute)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/routes", h.actToken, newRoute)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.Route](t, resp)
	if created.ChannelID != channel.ID || created.MinSeverity != model.Warning {
		t.Fatalf("created = %+v, want channel %d at warning", created, channel.ID)
	}

	resp = h.do("POST", "/api/routes", h.actToken, map[string]any{"channel_id": 999, "min_severity": "warning"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with an unknown channel: status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/routes", h.actToken, map[string]any{"channel_id": channel.ID, "min_severity": "urgent"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with an unknown min_severity: status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	resp.Body.Close()

	list := decode[[]model.Route](t, h.do("GET", "/api/routes", h.readToken, nil))
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("routes = %+v, want the one that was added", list)
	}

	id := strconv.FormatInt(created.ID, 10)
	resp = h.do("DELETE", "/api/routes/"+id, h.readToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/routes/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/routes/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()

	// The channel itself is untouched by deleting one of its routes.
	channels := decode[[]model.Channel](t, h.do("GET", "/api/channels", h.readToken, nil))
	if len(channels) != 1 {
		t.Errorf("channels = %+v, want the channel to survive its route's deletion", channels)
	}
}
