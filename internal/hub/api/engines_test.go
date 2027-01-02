package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/store"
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

	if _, _, err := h.org.SetEngineTarget(t.Context(), store.EngineTargetInput{HostID: h.host.ID,
		Kind: model.EngineKindPostgreSQL, Name: "external", URL: "postgres://monitor:" + engineSecret + "@db.internal/app",
	}); err != nil {
		t.Fatalf("SetEngineTarget: %v", err)
	}

	t.Run("each read carries the target with latest null and no URL", func(t *testing.T) {
		resp := h.do("GET", path, h.readToken, nil)
		text := body(t, resp)
		if !strings.Contains(text, `"latest":null`) || strings.Contains(text, engineSecret) || strings.Contains(text, "url") {
			t.Errorf("list body = %s", text)
		}
	})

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
	target, _, err := h.org.SetEngineTarget(t.Context(),
		store.EngineTargetInput{HostID: h.host.ID, Kind: model.EngineKindNginx, Name: "web"})
	if err != nil {
		t.Fatalf("SetEngineTarget: %v", err)
	}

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
