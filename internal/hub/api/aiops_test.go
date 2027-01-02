package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestOverview checks GET /api/overview against the fixture's one online
// host, its failed unit and exited container, and empty lists staying [].
func TestOverview(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("GET", "/api/overview", h.readToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
	}
	got := decode[hub.FleetOverview](t, resp)
	if got.Totals.Hosts != 1 || got.Totals.Online != 1 {
		t.Fatalf("totals = %+v, want a fleet of one online host", got.Totals)
	}
	if len(got.Hosts) != 1 || got.Hosts[0].UnitsFailed != 1 || got.Hosts[0].ContainersDown != 1 {
		t.Fatalf("hosts = %+v, want one host with 1 failed unit and 1 down container", got.Hosts)
	}
	if got.ChecksDown == nil {
		t.Error("checks_down is nil, want an empty, non-nil slice")
	}
}

// TestOverviewCrossOrganizationSeesOnlyItsOwnFleet checks that a token of
// one organization never sees the fixture's second organization on the
// fleet overview -- there is no id here to refuse, so this is the listing
// side of the tenancy wall.
func TestOverviewCrossOrganizationSeesOnlyItsOwnFleet(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("GET", "/api/overview", h.bReadToken, nil)
	got := decode[hub.FleetOverview](t, resp)
	for _, row := range got.Hosts {
		if row.Name == h.host.Name {
			t.Fatalf("the second organization's overview names %q, which belongs to the first", h.host.Name)
		}
	}
}

// TestIncidentSummary covers both subjects, the 400 for naming neither or
// both, and the tenancy wall for a host in another organization.
func TestIncidentSummary(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	t.Run("host", func(t *testing.T) {
		resp := h.do("GET", "/api/incidents/summary?host=web-1", h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
		}
		got := decode[hub.IncidentSummary](t, resp)
		if got.Subject.Kind != "host" || got.Subject.Name != "web-1" {
			t.Errorf("subject = %+v, want kind host named web-1", got.Subject)
		}
		if got.Metrics == nil {
			t.Error("metrics is nil, want a metrics object for a host subject")
		}
		if len(got.FailedUnits) != 1 || got.FailedUnits[0].Name != "nginx.service" {
			t.Errorf("failed_units = %+v, want [nginx.service]", got.FailedUnits)
		}
	})

	t.Run("check", func(t *testing.T) {
		resp := h.do("POST", "/api/checks", h.actToken, map[string]any{"name": "site", "url": "http://example.com"})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create check: status = %d, body = %s", resp.StatusCode, body(t, resp))
		}
		resp.Body.Close()

		resp = h.do("GET", "/api/incidents/summary?check=site", h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
		}
		got := decode[hub.IncidentSummary](t, resp)
		if got.Subject.Kind != "check" || got.Subject.Name != "site" {
			t.Errorf("subject = %+v, want kind check named site", got.Subject)
		}
		if got.Metrics != nil {
			t.Errorf("metrics = %+v, want nil for a check subject", got.Metrics)
		}
		if got.Logs == nil || got.LogsAvailable {
			t.Errorf("logs = %+v, logs_available = %v, want an empty slice and false", got.Logs, got.LogsAvailable)
		}
	})

	t.Run("neither host nor check is 400", func(t *testing.T) {
		resp := h.do("GET", "/api/incidents/summary", h.readToken, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, body(t, resp))
		}
	})

	t.Run("both host and check is 400", func(t *testing.T) {
		resp := h.do("GET", "/api/incidents/summary?host=web-1&check=site", h.readToken, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, body(t, resp))
		}
	})

	t.Run("another organization's host is not found", func(t *testing.T) {
		resp := h.do("GET", "/api/incidents/summary?host="+h.bHost.Name, h.actToken, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status = %d, want 404, body = %s", resp.StatusCode, body(t, resp))
		}
	})
}

// TestAnomalies checks that the endpoint answers [] rather than an error
// when there is not yet a week of history to compare against, and 404 for a
// host from another organization.
func TestAnomalies(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("GET", "/api/anomalies", h.readToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
	}
	b := body(t, resp)
	if strings.TrimSpace(b) != "[]" {
		t.Errorf("body = %q, want [] (no baseline history yet)", b)
	}

	resp = h.do("GET", "/api/anomalies?host="+h.bHost.Name, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", resp.StatusCode, body(t, resp))
	}
}

// TestAlertRules covers the CRUD surface: creating requires the act scope
// and resolves a host by name, listing sees it, getting it by id works, and
// deleting removes it. The cross-organization case mirrors
// TestOrgBoundaryIsNotFound's shape for the rest of the API.
func TestAlertRules(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	newRule := map[string]any{
		"name": "high-cpu", "host": "web-1", "metric": "cpu_percent", "op": "gt", "threshold": 90, "severity": "warning",
	}

	resp := h.do("POST", "/api/alert-rules", h.readToken, newRule)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/alert-rules", h.actToken, newRule)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.AlertRule](t, resp)
	if created.HostID != h.host.ID || created.Metric != "cpu_percent" || created.Op != "gt" || created.Threshold != 90 {
		t.Fatalf("created rule = %+v", created)
	}

	list := decode[[]model.AlertRule](t, h.do("GET", "/api/alert-rules", h.readToken, nil))
	if len(list) != 1 || list[0].Name != "high-cpu" {
		t.Fatalf("alert-rules = %+v, want one rule named high-cpu", list)
	}

	got := decode[model.AlertRule](t, h.do("GET", "/api/alert-rules/"+created.ID, h.readToken, nil))
	if got.ID != created.ID {
		t.Fatalf("get by id = %+v, want %+v", got, created)
	}

	resp = h.do("POST", "/api/alert-rules", h.actToken, map[string]any{
		"name": "bad", "metric": "not-a-metric", "op": "gt", "threshold": 1, "severity": "warning",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with a bad metric: status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/alert-rules/"+created.ID, h.readToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/alert-rules/"+created.ID, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/alert-rules/"+created.ID, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()
}

// TestAlertRulesCrossOrganizationIsNotFound checks that a rule in the
// fixture's second organization is unreachable by id from the first.
func TestAlertRulesCrossOrganizationIsNotFound(t *testing.T) {
	h := newTestHub(t)
	bRule, err := h.st.Org(h.bOrgID).AddAlertRule(context.Background(), model.AlertRule{
		Name: "b-rule", Metric: "load1", Op: "gt", Threshold: 5, Severity: model.Warning, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddAlertRule (other org): %v", err)
	}

	resp := h.do("GET", "/api/alert-rules/"+bRule.ID, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get: status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/alert-rules/"+bRule.ID, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete: status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
	resp.Body.Close()
}

// TestAStoredEngineRuleIsListedAndRemoved checks that a rule on an engine metric, which an earlier release stored,
// can still be read and removed.
func TestAStoredEngineRuleIsListedAndRemoved(t *testing.T) {
	h := newTestHub(t)
	rule := h.earlier(t).EngineRule
	stored := func(r model.AlertRule) bool {
		return r.ID == rule && r.Metric == "postgresql.connections_used_percent"
	}
	list := decode[[]model.AlertRule](t, h.do("GET", "/api/alert-rules", h.readToken, nil))
	if len(list) != 1 || !stored(list[0]) {
		t.Errorf("alert rules = %+v, want the stored rule", list)
	}
	if got := decode[model.AlertRule](t, h.do("GET", "/api/alert-rules/"+rule, h.readToken, nil)); !stored(got) {
		t.Errorf("alert rule = %+v, want the stored rule", got)
	}
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		resp := h.do("DELETE", "/api/alert-rules/"+rule, h.actToken, nil)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("delete: status = %d, want %d", resp.StatusCode, want)
		}
	}
}
