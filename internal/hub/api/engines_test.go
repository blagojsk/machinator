package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

const engineSecret = "s3cr3t-engine-pw"

var engineBody = map[string]any{
	"kind": "postgresql", "name": "external", "url": "postgres://monitor:" + engineSecret + "@db.internal/app",
}

func TestEngineRoutes(t *testing.T) {
	h := newTestHub(t)
	installSecretsKey(t, h.st)
	h.report(t)
	path := "/api/hosts/web-1/engines"

	t.Run("the list is an empty array for a host with none", func(t *testing.T) {
		resp := h.do("GET", path, h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if got := strings.TrimSpace(body(t, resp)); got != "[]" {
			t.Errorf("body = %s, want []", got)
		}
	})

	t.Run("post creates with 201 and replaces with 200, and the URL is never echoed", func(t *testing.T) {
		first := h.do("POST", path, h.actToken, engineBody)
		if first.StatusCode != http.StatusCreated {
			t.Fatalf("create status = %d, body = %s", first.StatusCode, body(t, first))
		}
		created := decode[model.EngineTarget](t, first)
		if created.Name != "external" || created.Kind != model.EngineKindPostgreSQL || created.DatabaseID != "" {
			t.Errorf("created = %+v", created)
		}
		second := h.do("POST", path, h.actToken, engineBody)
		if second.StatusCode != http.StatusOK {
			t.Fatalf("replace status = %d, body = %s", second.StatusCode, body(t, second))
		}
		if replaced := decode[model.EngineTarget](t, second); replaced.ID != created.ID {
			t.Errorf("a replace changed the id from %q to %q", created.ID, replaced.ID)
		}
	})

	t.Run("each read carries the target with latest null and no URL", func(t *testing.T) {
		resp := h.do("GET", path, h.readToken, nil)
		text := body(t, resp)
		if !strings.Contains(text, `"latest":null`) || strings.Contains(text, engineSecret) || strings.Contains(text, "url") {
			t.Errorf("list body = %s", text)
		}
		events := body(t, h.do("GET", "/api/events", h.readToken, nil))
		if !strings.Contains(events, "engine external (postgresql) set on web-1 by actor") ||
			strings.Contains(events, engineSecret) {
			t.Errorf("events = %s", events)
		}
	})

	refusals := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"an unknown kind", map[string]any{"kind": "mysql", "name": "m", "url": "x"}, "mysql is not an engine kind"},
		{"postgresql with neither", map[string]any{"kind": "postgresql", "name": "p"},
			"a postgresql engine takes exactly one of database and url"},
		{"nginx with a database", map[string]any{"kind": "nginx", "name": "n", "database": "orders"},
			"an nginx engine takes no database"},
		{"an unknown database", map[string]any{"kind": "postgresql", "name": "p", "database": "nothing"},
			"database nothing is not a postgresql database on this host"},
		{"a url with no password", map[string]any{"kind": "postgresql", "name": "p", "url": "postgres://monitor@db/app"},
			"url must carry a user, a password and a host"},
		{"a kind change", map[string]any{"kind": "nginx", "name": "external"},
			"engine external is a postgresql target; remove it to change its kind"},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is a 400 with its sentence", func(t *testing.T) {
			resp := h.do("POST", path, h.actToken, tt.payload)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", resp.StatusCode, body(t, resp))
			}
			if got := errorMessage(t, resp); got != tt.want {
				t.Errorf("error = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("a read-only token is forbidden before the host is looked up", func(t *testing.T) {
		for _, c := range []struct{ method, path string }{
			{"POST", "/api/hosts/no-such-host/engines"},
			{"DELETE", "/api/hosts/no-such-host/engines/x"},
		} {
			resp := h.do(c.method, c.path, h.readToken, engineBody)
			if resp.StatusCode != http.StatusForbidden || errorMessage(t, resp) != "forbidden: act scope required" {
				t.Errorf("%s %s: status = %d", c.method, c.path, resp.StatusCode)
			}
		}
	})

	t.Run("a host in another organization is 404", func(t *testing.T) {
		for _, c := range []struct{ method, path string }{
			{"GET", "/api/hosts/web-2/engines"},
			{"POST", "/api/hosts/web-2/engines"},
			{"DELETE", "/api/hosts/web-2/engines/external"},
			{"GET", "/api/hosts/web-2/engines/external/metrics"},
		} {
			resp := h.do(c.method, c.path, h.actToken, engineBody)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s: status = %d, want 404", c.method, c.path, resp.StatusCode)
			}
		}
	})

	t.Run("delete answers 204 and then 404", func(t *testing.T) {
		if resp := h.do("DELETE", path+"/external", h.actToken, nil); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if resp := h.do("DELETE", path+"/external", h.actToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("second status = %d, want 404", resp.StatusCode)
		}
	})
}

func TestEngineMetricsRoute(t *testing.T) {
	// The clock is pinned mid-hour: the samples at now-3, -2 and -1 minutes share one hour, so a step of an hour
	// is one bucket whatever the wall clock reads.
	now := time.Date(2026, 3, 10, 10, 30, 0, 0, time.UTC)
	h := newTestHub(t, func(c *hub.Config) { c.Clock = func() time.Time { return now } })
	installSecretsKey(t, h.st)
	h.report(t)
	resp := h.do("POST", "/api/hosts/web-1/engines", h.actToken, map[string]any{"kind": "nginx", "name": "web"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body(t, resp))
	}
	target := decode[model.EngineTarget](t, resp)

	samples := []model.EngineSample{
		{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-3 * time.Minute), Present: true,
			Nginx: &model.NginxSample{ActiveConnections: 2, Requests: 100}},
		{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-2 * time.Minute), Present: true,
			Nginx: &model.NginxSample{ActiveConnections: 6, Requests: 140}},
		{TargetID: target.ID, Kind: model.EngineKindNginx, At: now.Add(-time.Minute), Present: false},
	}
	if _, err := h.org.AddEngineSamples(t.Context(), h.host.ID, samples); err != nil {
		t.Fatalf("AddEngineSamples: %v", err)
	}
	base := "/api/hosts/web-1/engines/web/metrics"

	t.Run("raw samples carry the raw tier", func(t *testing.T) {
		resp := h.do("GET", base+"?since=1h", h.readToken, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get(tierHeader) != string(model.TierRaw) {
			t.Fatalf("status %d tier %q", resp.StatusCode, resp.Header.Get(tierHeader))
		}
		got := decode[[]model.EngineSample](t, resp)
		if len(got) != 3 || !got[0].Present || got[2].Present || got[2].Nginx != nil {
			t.Errorf("samples = %+v", got)
		}
	})

	t.Run("a step averages the present samples", func(t *testing.T) {
		resp := h.do("GET", base+"?since=1h&step=3600", h.readToken, nil)
		got := decode[[]model.EngineSample](t, resp)
		if len(got) != 1 || !got[0].Present || got[0].Nginx.ActiveConnections != 4 {
			t.Errorf("samples = %+v, want one bucket averaging 4", got)
		}
	})

	for _, tt := range []struct {
		since string
		tier  model.Tier
	}{{"7d", model.Tier5m}, {"400d", model.Tier1h}} {
		t.Run("a window of "+tt.since+" reads the "+string(tt.tier)+" tier", func(t *testing.T) {
			resp := h.do("GET", base+"?since="+tt.since, h.readToken, nil)
			if resp.StatusCode != http.StatusOK || resp.Header.Get(tierHeader) != string(tt.tier) {
				t.Fatalf("status %d tier %q", resp.StatusCode, resp.Header.Get(tierHeader))
			}
			if got := strings.TrimSpace(body(t, resp)); got != "[]" {
				t.Errorf("body = %s, want [] before any rollup", got)
			}
		})
	}

	t.Run("an unknown target is 404 and a bad since is 400", func(t *testing.T) {
		if resp := h.do("GET", "/api/hosts/web-1/engines/nothing/metrics", h.readToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
		if resp := h.do("GET", base+"?since=soon", h.readToken, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
	})
}
