package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/release"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// testVersion is the string every test server reports through GET /version,
// distinct from a real build's so a test asserting on it cannot be fooled by
// a coincidental match against the binary's own "dev" default.
const testVersion = "v-test"

// testHub is a running API server over a real store, with short enough
// command timeouts that a test which wants one to expire does not wait thirty
// seconds for it. It carries a second organization beside the one every test
// acts as, so a test can assert that a token reaches none of it.
type testHub struct {
	t          *testing.T
	server     *httptest.Server
	st         *store.Store
	svc        *hub.Service
	org        *store.OrgStore
	orgID      string
	host       model.Host
	hostSecret string
	readToken  string
	actToken   string

	bOrgID     string
	bHost      model.Host
	bCheck     model.Check
	bReadToken string
}

// newTestHub builds a store on a fresh database, a service over it, a host, a
// read token and a read+act token in one organization, a host, a check and a
// read token in a second, and serves New(svc, testVersion, nil) over
// httptest. Each tune runs over the hub's Config before the service is
// built, which is how a test wires in a fake ReleaseSource.
func newTestHub(t *testing.T, tune ...func(*hub.Config)) *testHub {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)

	cfg := hub.Config{
		CommandTimeout: 300 * time.Millisecond,
		LogsTimeout:    300 * time.Millisecond,
		UpdateTimeout:  300 * time.Millisecond,
	}
	for _, f := range tune {
		f(&cfg)
	}
	svc := hub.New(st, cfg, nil)

	ctx := context.Background()
	host, hostSecret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	_, readSecret, err := org.CreateToken(ctx, "reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(reader): %v", err)
	}
	_, actSecret, err := org.CreateToken(ctx, "actor", []model.Scope{model.ScopeRead, model.ScopeAct}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken(actor): %v", err)
	}

	otherOrg, err := st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	bOrg := st.Org(otherOrg.ID)
	bHost, _, err := bOrg.AddHost(ctx, "web-2")
	if err != nil {
		t.Fatalf("AddHost (other org): %v", err)
	}
	bCheck, err := bOrg.AddCheck(ctx, model.Check{
		Name: "b-check", URL: "http://example.com", IntervalSeconds: 60, TimeoutSeconds: 10, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck (other org): %v", err)
	}
	_, bReadSecret, err := bOrg.CreateToken(ctx, "b-reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken (other org): %v", err)
	}

	server := httptest.NewServer(New(svc, testVersion, nil))
	t.Cleanup(server.Close)

	return &testHub{
		t: t, server: server, st: st, svc: svc, org: org,
		orgID: orgID, host: host, hostSecret: hostSecret,
		readToken: readSecret, actToken: actSecret,
		bOrgID: otherOrg.ID, bHost: bHost, bCheck: bCheck, bReadToken: bReadSecret,
	}
}

// do sends a request with the given bearer token (empty for none). The caller
// closes the response body.
func (h *testHub) do(method, path, bearer string, payload any) *http.Response {
	h.t.Helper()
	var reader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatalf("NewRequest: %v", err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// report brings the test host online with a report carrying one failed unit
// and one exited container, and returns the decoded {"commands": [...]}
// response.
func (h *testHub) report(t *testing.T) []model.Command {
	t.Helper()
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com", OS: "Test Linux"},
		Sample: model.Sample{
			CPUPercent: 12.5, MemUsed: 40, MemTotal: 100, DiskUsed: 40, DiskTotal: 100,
		},
		Systemd: true,
		Units: []model.Unit{
			{Name: "nginx.service", Description: "nginx", ActiveState: "failed", SubState: "failed"},
		},
		Docker: true,
		Containers: []model.Container{
			{ID: "c1", Name: "app", Image: "app:latest", State: "exited", Status: "Exited (1)"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	out := decode[struct {
		Commands []model.Command `json:"commands"`
	}](t, resp)
	return out.Commands
}

// decode reads and JSON-decodes the response body, then closes it.
func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	defer resp.Body.Close()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return v
}

// body reads the whole response body as a string and closes it.
func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return string(b)
}

// errorMessage decodes a {"error": "..."} body.
func errorMessage(t *testing.T, resp *http.Response) string {
	t.Helper()
	return decode[map[string]string](t, resp)["error"]
}

func TestAuth(t *testing.T) {
	h := newTestHub(t)

	tests := []struct {
		name         string
		method, path string
		bearer       func() string
		wantStatus   int
	}{
		{"no token on agent endpoint", "GET", "/api/agent/commands", func() string { return "" }, http.StatusUnauthorized},
		{"no token on client endpoint", "GET", "/api/hosts", func() string { return "" }, http.StatusUnauthorized},
		{"host token on client endpoint", "GET", "/api/hosts", func() string { return h.hostSecret }, http.StatusUnauthorized},
		{"api token on agent endpoint", "GET", "/api/agent/commands", func() string { return h.readToken }, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, tt.bearer(), nil)
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if got := resp.Header.Get("WWW-Authenticate"); got != "" {
				t.Errorf("WWW-Authenticate = %q, want none: only /mcp challenges", got)
			}
			if msg := errorMessage(t, resp); msg != "unauthorized" {
				t.Fatalf("error = %q, want %q", msg, "unauthorized")
			}
		})
	}
}

// TestTwoDoors is the pair of the two credentials mixed up the other way:
// a host token, which AddHost returns, presented where an API token belongs,
// and an API token presented where a host's report belongs.
func TestTwoDoors(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/hosts", h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("host token on /api/hosts: status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}

	resp2 := h.do("POST", "/api/agent/report", h.readToken, model.Report{})
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("api token on /api/agent/report: status = %d, want %d", resp2.StatusCode, http.StatusUnauthorized)
	}

	resp3 := h.do("GET", "/api/agent/release/v0.3.1/amd64", h.readToken, nil)
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusUnauthorized {
		t.Fatalf("api token on /api/agent/release: status = %d, want %d", resp3.StatusCode, http.StatusUnauthorized)
	}

	resp4 := h.do("GET", "/api/releases", h.hostSecret, nil)
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusUnauthorized {
		t.Fatalf("host token on /api/releases: status = %d, want %d", resp4.StatusCode, http.StatusUnauthorized)
	}
}

// TestVersion checks that GET /version answers with no bearer at all, and
// with the version the server was built with rather than a hardcoded string —
// a deploy polls this endpoint before any token exists on the box it is
// rolling out.
func TestVersion(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/version", "", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	out := decode[map[string]string](t, resp)
	if out["version"] != testVersion {
		t.Fatalf("version = %q, want %q", out["version"], testVersion)
	}
}

func TestForbidden(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/units/nginx.service/restart", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	if msg := errorMessage(t, resp); msg != "forbidden: act scope required" {
		t.Fatalf("error = %q, want %q", msg, "forbidden: act scope required")
	}
}

// TestOrgBoundaryIsNotFound is the tenancy wall from the client's side: every
// endpoint that names a resource by id or by name answers 404, never 403,
// when the token presented belongs to a different organization than the one
// that resource is in. An act token is used throughout, including for the
// read endpoints, so every row in the table reaches the same organization
// check rather than stopping earlier at a scope check.
func TestOrgBoundaryIsNotFound(t *testing.T) {
	h := newTestHub(t)
	checkID := strconv.FormatInt(h.bCheck.ID, 10)

	tests := []struct {
		name         string
		method, path string
	}{
		{"get host", "GET", "/api/hosts/" + h.bHost.Name},
		{"metrics", "GET", "/api/hosts/" + h.bHost.Name + "/metrics"},
		{"mounts", "GET", "/api/hosts/" + h.bHost.Name + "/mounts"},
		{"mount metrics", "GET", "/api/hosts/" + h.bHost.Name + "/mounts/metrics?path=/"},
		{"processes", "GET", "/api/hosts/" + h.bHost.Name + "/processes"},
		{"listeners", "GET", "/api/hosts/" + h.bHost.Name + "/listeners"},
		{"units", "GET", "/api/hosts/" + h.bHost.Name + "/units"},
		{"unit logs", "GET", "/api/hosts/" + h.bHost.Name + "/units/nginx.service/logs"},
		{"restart unit", "POST", "/api/hosts/" + h.bHost.Name + "/units/nginx.service/restart"},
		{"update agent", "POST", "/api/hosts/" + h.bHost.Name + "/update"},
		{"containers", "GET", "/api/hosts/" + h.bHost.Name + "/containers"},
		{"container metrics", "GET", "/api/hosts/" + h.bHost.Name + "/containers/app/metrics"},
		{"container logs", "GET", "/api/hosts/" + h.bHost.Name + "/containers/app/logs"},
		{"restart container", "POST", "/api/hosts/" + h.bHost.Name + "/containers/app/restart"},
		{"list cleanup schedules", "GET", "/api/hosts/" + h.bHost.Name + "/cleanup"},
		{"create cleanup schedule", "POST", "/api/hosts/" + h.bHost.Name + "/cleanup"},
		{"run cleanup", "POST", "/api/hosts/" + h.bHost.Name + "/cleanup/run"},
		{"get wildcard", "GET", "/api/hosts/" + h.bHost.Name + "/wildcard"},
		{"set wildcard", "POST", "/api/hosts/" + h.bHost.Name + "/wildcard"},
		{"check results", "GET", "/api/checks/" + checkID + "/results"},
		{"delete check", "DELETE", "/api/checks/" + checkID},
		{"events by host", "GET", "/api/events?host=" + h.bHost.Name},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := h.do(tt.method, tt.path, h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
			}
		})
	}
}

// TestOrgSeesOnlyItsOwnFleet checks the other half of the wall: a listing
// endpoint does not merely refuse a foreign id, it never mentions a foreign
// organization's hosts at all.
func TestOrgSeesOnlyItsOwnFleet(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	hosts := decode[[]model.Host](t, h.do("GET", "/api/hosts", h.readToken, nil))
	if len(hosts) != 1 || hosts[0].Name != h.host.Name {
		t.Fatalf("hosts = %+v, want only %q", hosts, h.host.Name)
	}

	st := decode[model.Status](t, h.do("GET", "/api/status", h.readToken, nil))
	if st.Hosts != 1 || st.HostsOnline != 1 {
		t.Fatalf("status = %+v, want a fleet of one", st)
	}
}

// TestReportIsolatedToItsOrganization checks the write side: a report an
// agent posts with its own organization's host token leaves nothing for a
// different organization's token to read, whichever host id it tries.
func TestReportIsolatedToItsOrganization(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("GET", "/api/hosts/"+h.host.ID+"/metrics", h.bReadToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("other org reading this host's metrics: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}

	resp2 := h.do("GET", "/api/hosts/"+h.host.ID+"/units", h.bReadToken, nil)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("other org reading this host's units: status = %d, want %d", resp2.StatusCode, http.StatusNotFound)
	}

	hosts := decode[[]model.Host](t, h.do("GET", "/api/hosts", h.bReadToken, nil))
	for _, hh := range hosts {
		if hh.ID == h.host.ID {
			t.Fatalf("other org's hosts = %+v, want none of them to be %q", hosts, h.host.Name)
		}
	}
}

func TestAgentReportRoundTrip(t *testing.T) {
	h := newTestHub(t)

	if cmds := h.report(t); len(cmds) != 0 {
		t.Fatalf("commands = %v, want none", cmds)
	}

	hosts := decode[[]model.Host](t, h.do("GET", "/api/hosts", h.readToken, nil))
	if len(hosts) != 1 {
		t.Fatalf("hosts = %d, want 1", len(hosts))
	}
	if !hosts[0].Online {
		t.Fatal("host is not online")
	}
	if hosts[0].Latest == nil {
		t.Fatal("host has no latest sample")
	}

	// Decoded into a map rather than model.Host: this is the contract check
	// that "mode" is in the JSON at all, not just that model.Host happens to
	// have a field that would carry it.
	rawHosts := decode[[]map[string]any](t, h.do("GET", "/api/hosts", h.readToken, nil))
	if len(rawHosts) != 1 || rawHosts[0]["mode"] != "agent" {
		t.Errorf(`hosts[0]["mode"] = %v, want "agent"`, rawHosts[0]["mode"])
	}
	rawHost := decode[map[string]any](t, h.do("GET", "/api/hosts/web-1", h.readToken, nil))
	if rawHost["mode"] != "agent" {
		t.Errorf(`host["mode"] = %v, want "agent"`, rawHost["mode"])
	}

	units := decode[[]model.Unit](t, h.do("GET", "/api/hosts/web-1/units?state=failed", h.readToken, nil))
	if len(units) != 1 || units[0].Name != "nginx.service" {
		t.Fatalf("units = %+v, want one failed nginx.service", units)
	}

	events := decode[[]model.Event](t, h.do("GET", "/api/events", h.readToken, nil))
	kinds := map[string]bool{}
	for _, e := range events {
		kinds[e.Kind] = true
	}
	if !kinds[model.EventUnitFailed] {
		t.Errorf("events %v missing %s", kinds, model.EventUnitFailed)
	}
	if !kinds[model.EventHostOnline] {
		t.Errorf("events %v missing %s", kinds, model.EventHostOnline)
	}

	st := decode[model.Status](t, h.do("GET", "/api/status", h.readToken, nil))
	if st.Hosts != 1 || st.HostsOnline != 1 || st.UnitsFailed != 1 {
		t.Fatalf("status = %+v", st)
	}
}

func TestCommandRoundTrip(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	var seen model.Command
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
		seen = out.Commands[0]
		resultResp := h.do("POST", "/api/agent/results", h.hostSecret, model.CommandResult{
			ID: seen.ID, OK: true, Output: "lines",
		})
		defer resultResp.Body.Close()
		if resultResp.StatusCode != http.StatusNoContent {
			t.Errorf("post result status = %d, want %d", resultResp.StatusCode, http.StatusNoContent)
		}
	}()

	resp := h.do("GET", "/api/hosts/web-1/units/nginx.service/logs?lines=50", h.readToken, nil)
	result := decode[model.CommandResult](t, resp)
	<-done

	if !result.OK || result.Output != "lines" {
		t.Fatalf("result = %+v", result)
	}
	if seen.Kind != model.UnitLogs {
		t.Fatalf("command kind = %q, want %q", seen.Kind, model.UnitLogs)
	}
	if seen.Lines != 50 {
		t.Fatalf("command lines = %d, want 50", seen.Lines)
	}
}

// TestCommandRoundTripSinceAndMatch checks that since and match query
// parameters reach the agent's command unchanged, for both the unit and the
// container logs endpoint.
func TestCommandRoundTripSinceAndMatch(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	tests := []struct {
		name string
		path string
		kind model.CommandKind
	}{
		{"unit logs", "/api/hosts/web-1/units/nginx.service/logs?lines=10&since=30m&match=error", model.UnitLogs},
		{"container logs", "/api/hosts/web-1/containers/web/logs?lines=10&since=30m&match=error", model.ContainerLogs},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen model.Command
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
				seen = out.Commands[0]
				resultResp := h.do("POST", "/api/agent/results", h.hostSecret, model.CommandResult{
					ID: seen.ID, OK: true, Output: "filtered",
				})
				defer resultResp.Body.Close()
			}()

			resp := h.do("GET", tt.path, h.readToken, nil)
			result := decode[model.CommandResult](t, resp)
			<-done

			if !result.OK || result.Output != "filtered" {
				t.Fatalf("result = %+v", result)
			}
			if seen.Kind != tt.kind || seen.Lines != 10 || seen.Since != "30m" || seen.Match != "error" {
				t.Errorf("command = %+v, want kind=%s lines=10 since=30m match=error", seen, tt.kind)
			}
		})
	}
}

// TestLogsBadSinceIs400 checks that a since the hub cannot parse is refused
// with a 400 before any command is queued, for both logs endpoints.
func TestLogsBadSinceIs400(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	paths := []string{
		"/api/hosts/web-1/units/nginx.service/logs?since=not-a-time",
		"/api/hosts/web-1/containers/web/logs?since=not-a-time",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			resp := h.do("GET", path, h.readToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
			}
		})
	}

	// Nothing was queued for either bad request: WaitCommands right after
	// finds an empty queue.
	got := decode[struct {
		Commands []model.Command `json:"commands"`
	}](t, h.do("GET", "/api/agent/commands?wait=0", h.hostSecret, nil))
	if len(got.Commands) != 0 {
		t.Errorf("queue = %+v, want it empty after two rejected requests", got.Commands)
	}
}

func TestRestartActionEvent(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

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
		resultResp := h.do("POST", "/api/agent/results", h.hostSecret, model.CommandResult{
			ID: out.Commands[0].ID, OK: true, Output: "restarted",
		})
		resultResp.Body.Close()
	}()

	resp := h.do("POST", "/api/hosts/web-1/units/nginx.service/restart", h.actToken, nil)
	result := decode[model.CommandResult](t, resp)
	<-done
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}

	events := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
	if len(events) != 1 {
		t.Fatalf("action events = %d, want 1", len(events))
	}
	if events[0].Actor != "actor" {
		t.Fatalf("actor = %q, want %q", events[0].Actor, "actor")
	}
}

// TestExportEvents is the audit trail export: both formats, and the
// organization boundary the rest of the API holds.
func TestExportEvents(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()
	if _, err := h.org.AddEvent(ctx, model.Event{
		Kind: model.EventAction, Subject: "nginx.service", Message: "restarted by claude", Actor: "claude",
	}); err != nil {
		t.Fatalf("AddEvent: %v", err)
	}
	// A second organization's own event must never appear in this one's
	// export -- the same boundary every other endpoint holds.
	if _, err := h.st.Org(h.bOrgID).AddEvent(ctx, model.Event{
		Kind: model.EventAction, Subject: "other-org-only", Actor: "someone-else",
	}); err != nil {
		t.Fatalf("AddEvent (other org): %v", err)
	}

	t.Run("jsonl is the default", func(t *testing.T) {
		resp := h.do("GET", "/api/events/export", h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/x-ndjson" {
			t.Errorf("Content-Type = %q, want application/x-ndjson", ct)
		}
		text := body(t, resp)
		if strings.Contains(text, "other-org-only") {
			t.Error("export crossed the organization boundary")
		}
		var ev model.Event
		if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &ev); err != nil {
			t.Fatalf("decode line: %v (%s)", err, text)
		}
		if ev.Actor != "claude" || ev.Subject != "nginx.service" {
			t.Errorf("event = %+v", ev)
		}
	})

	t.Run("csv", func(t *testing.T) {
		resp := h.do("GET", "/api/events/export?format=csv", h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "text/csv" {
			t.Errorf("Content-Type = %q, want text/csv", ct)
		}
		text := body(t, resp)
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if len(lines) != 2 {
			t.Fatalf("csv lines = %d, want a header and one row:\n%s", len(lines), text)
		}
		if lines[0] != "id,at,host_id,kind,subject,message,severity,actor" {
			t.Errorf("csv header = %q", lines[0])
		}
		if !strings.Contains(lines[1], "nginx.service") || !strings.Contains(lines[1], "claude") {
			t.Errorf("csv row = %q", lines[1])
		}
	})

	// csv.Writer buffers; a header with no rows behind it is the case with
	// nothing to trigger a later flush, which is exactly what a since in the
	// future produces here.
	t.Run("csv with no matching events still writes the header", func(t *testing.T) {
		since := url.QueryEscape(time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339))
		resp := h.do("GET", "/api/events/export?format=csv&since="+since, h.readToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		text := strings.TrimSpace(body(t, resp))
		if text != "id,at,host_id,kind,subject,message,severity,actor" {
			t.Errorf("csv body = %q, want only the header", text)
		}
	})

	t.Run("an unknown format is 400", func(t *testing.T) {
		resp := h.do("GET", "/api/events/export?format=xml", h.readToken, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
		resp.Body.Close()
	})

	t.Run("no token is 401", func(t *testing.T) {
		resp := h.do("GET", "/api/events/export", "", nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", resp.StatusCode)
		}
		resp.Body.Close()
	})
}

func TestRestartNoPoller(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/units/nginx.service/restart", h.actToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusGatewayTimeout, body(t, resp))
	}
}

func TestRestartHostOffline(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	if err := h.org.SetHostOnline(context.Background(), h.host.ID, false); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	resp := h.do("POST", "/api/hosts/web-1/units/nginx.service/restart", h.actToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusServiceUnavailable, body(t, resp))
	}
}

func TestRestartInvalidName(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/units/a;b/restart", h.actToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
	}
}

func TestRestartUnknownHost(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/hosts/does-not-exist/units/nginx.service/restart", h.actToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
}

func TestMetrics(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	metricsResp := h.do("GET", "/api/hosts/web-1/metrics?since=1h&step=60", h.readToken, nil)
	if tier := metricsResp.Header.Get(tierHeader); tier != string(model.TierRaw) {
		t.Errorf("%s = %q, want %q", tierHeader, tier, model.TierRaw)
	}
	samples := decode[[]model.Sample](t, metricsResp)
	if len(samples) == 0 {
		t.Fatal("samples is empty, want at least one")
	}

	resp := h.do("GET", "/api/hosts/web-1/metrics?since=garbage", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
}

// TestMounts drives a report carrying two mounts through the hub and checks
// both the list endpoint and the per-mount metrics endpoint, for the root
// mount and for a path that is itself made of segments. path travels as a
// query parameter rather than a URL path segment specifically because of
// the root case: net/http's ServeMux cannot route a single wildcard segment
// whose percent-decoded value is exactly "/" (it collides with the
// wildcard's own trailing-slash bookkeeping), so "/" is the one path value
// that a `/mounts/{path}/metrics`-shaped route could never serve.
func TestMounts(t *testing.T) {
	h := newTestHub(t)
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"},
		Sample: model.Sample{
			DiskUsed: 40, DiskTotal: 100,
			Mounts: []model.Mount{
				{Path: "/", FSType: "ext4", Total: 100, Used: 40},
				{Path: "/mnt/backup", FSType: "xfs", Total: 200, Used: 190},
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	mounts := decode[[]model.Mount](t, h.do("GET", "/api/hosts/web-1/mounts", h.readToken, nil))
	if len(mounts) != 2 {
		t.Fatalf("mounts = %+v, want 2", mounts)
	}
	byPath := make(map[string]model.Mount, len(mounts))
	for _, m := range mounts {
		byPath[m.Path] = m
	}
	if m, ok := byPath["/mnt/backup"]; !ok || m.Used != 190 {
		t.Errorf("mounts[/mnt/backup] = %+v, ok=%v, want used 190", m, ok)
	}

	t.Run("a path made of segments", func(t *testing.T) {
		resp := h.do("GET",
			"/api/hosts/web-1/mounts/metrics?path="+url.QueryEscape("/mnt/backup")+"&since=1h&step=60",
			h.readToken, nil)
		if tier := resp.Header.Get(tierHeader); tier != string(model.TierRaw) {
			t.Errorf("%s = %q, want %q", tierHeader, tier, model.TierRaw)
		}
		got := decode[[]model.MountSample](t, resp)
		if len(got) == 0 {
			t.Fatal("mount metrics is empty, want at least one point")
		}
		if got[0].Used != 190 {
			t.Errorf("mount metrics[0].Used = %d, want 190", got[0].Used)
		}
	})

	t.Run("the root mount", func(t *testing.T) {
		got := decode[[]model.MountSample](t, h.do("GET",
			"/api/hosts/web-1/mounts/metrics?path="+url.QueryEscape("/")+"&since=1h&step=60",
			h.readToken, nil))
		if len(got) == 0 {
			t.Fatal("mount metrics for \"/\" is empty, want at least one point")
		}
		if got[0].Used != 40 {
			t.Errorf("mount metrics[0].Used = %d, want 40", got[0].Used)
		}
	})

	t.Run("no path is a bad request", func(t *testing.T) {
		resp := h.do("GET", "/api/hosts/web-1/mounts/metrics?since=1h&step=60", h.readToken, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400; body = %s", resp.StatusCode, body(t, resp))
		}
		resp.Body.Close()
	})
}

// TestProcessesAndListeners drives a report carrying one process and one
// listener through the hub and checks both list endpoints.
func TestProcessesAndListeners(t *testing.T) {
	h := newTestHub(t)
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"},
		Processes: []model.Process{
			{PID: 1000, PPID: 1, User: "www-data", Command: "nginx: master process", CPUPercent: 5, RSS: 8 << 20},
		},
		Listeners: []model.Listener{
			{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 1000, Command: "nginx: master process"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	procs := decode[[]model.Process](t, h.do("GET", "/api/hosts/web-1/processes", h.readToken, nil))
	if len(procs) != 1 || procs[0].PID != 1000 || procs[0].User != "www-data" {
		t.Fatalf("processes = %+v, want the reported one", procs)
	}

	listeners := decode[[]model.Listener](t, h.do("GET", "/api/hosts/web-1/listeners", h.readToken, nil))
	if len(listeners) != 1 || listeners[0].Port != 443 || listeners[0].PID != 1000 {
		t.Fatalf("listeners = %+v, want the reported one", listeners)
	}
}

// TestContainerMetrics drives a report carrying one container sample
// through the hub and checks both the containers list, which must carry the
// latest sample, and the per-container metrics endpoint.
func TestContainerMetrics(t *testing.T) {
	h := newTestHub(t)
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host:   model.HostInfo{Hostname: "web-1.example.com"},
		Sample: model.Sample{},
		Docker: true,
		Containers: []model.Container{
			{ID: "c1", Name: "app", Image: "app:latest", State: "running", Status: "Up 1 minute"},
		},
		ContainerSamples: []model.ContainerSample{
			{ContainerID: "c1", Name: "app", CPUPercent: 33.3, MemUsed: 1024, MemLimit: 4096, Restarts: 1},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	containers := decode[[]struct {
		Name   string                 `json:"name"`
		Latest *model.ContainerSample `json:"latest"`
	}](t, h.do("GET", "/api/hosts/web-1/containers", h.readToken, nil))
	if len(containers) != 1 {
		t.Fatalf("containers = %+v, want 1", containers)
	}
	if containers[0].Latest == nil || containers[0].Latest.CPUPercent != 33.3 {
		t.Fatalf("containers[0].Latest = %+v, want cpu 33.3", containers[0].Latest)
	}

	metricsResp := h.do("GET", "/api/hosts/web-1/containers/app/metrics?since=1h&step=60", h.readToken, nil)
	if tier := metricsResp.Header.Get(tierHeader); tier != string(model.TierRaw) {
		t.Errorf("%s = %q, want %q", tierHeader, tier, model.TierRaw)
	}
	got := decode[[]model.ContainerSample](t, metricsResp)
	if len(got) == 0 {
		t.Fatal("container metrics is empty, want at least one point")
	}
	if got[0].CPUPercent != 33.3 {
		t.Errorf("container metrics[0].CPUPercent = %v, want 33.3", got[0].CPUPercent)
	}
}

// TestHostDiscovered drives GET /api/hosts/{host}/discovered end to end: a
// container carrying a custom app-label key this hub was configured with is
// grouped into a discovered application, one carrying no such label stays a
// bare container and is absent from the result, and the list is [] rather
// than null for a host with none at all.
func TestHostDiscovered(t *testing.T) {
	h := newTestHub(t, func(c *hub.Config) { c.AppLabels = []string{"deploy.app"} })

	empty := decode[[]model.DiscoveredApplication](t, h.do("GET", "/api/hosts/web-1/discovered", h.readToken, nil))
	if empty == nil || len(empty) != 0 {
		t.Fatalf("discovered with nothing reported = %+v, want []", empty)
	}

	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host:   model.HostInfo{Hostname: "web-1.example.com"},
		Sample: model.Sample{},
		Docker: true,
		Containers: []model.Container{
			{ID: "c1", Name: "billing-api", Image: "billing:latest", State: "running",
				Labels: map[string]string{"deploy.app": "billing", "deploy.app.environment": "production"}},
			{ID: "c2", Name: "bare", Image: "bare:latest", State: "running"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	discovered := decode[[]model.DiscoveredApplication](t, h.do("GET", "/api/hosts/web-1/discovered", h.readToken, nil))
	if len(discovered) != 1 {
		t.Fatalf("discovered = %+v, want 1", discovered)
	}
	app := discovered[0]
	if app.Name != "billing" || app.Environment != "production" || app.Source != "deploy.app" {
		t.Errorf("discovered[0] = %+v, want name billing, environment production, source deploy.app", app)
	}
	if len(app.Containers) != 1 || app.Containers[0].Name != "billing-api" {
		t.Errorf("discovered[0].Containers = %+v, want just billing-api", app.Containers)
	}
}

// TestHostCarriesOSUpdates checks the key a host gained: null until its agent reports os_updates, then the last
// report's value, on the list and on the single host alike.
func TestHostCarriesOSUpdates(t *testing.T) {
	h := newTestHub(t)
	h.report(t)
	for _, path := range []string{"/api/hosts/web-1", "/api/hosts"} {
		raw := decode[json.RawMessage](t, h.do("GET", path, h.readToken, nil))
		var host map[string]any
		if path == "/api/hosts" {
			var list []map[string]any
			if err := json.Unmarshal(raw, &list); err != nil || len(list) != 1 {
				t.Fatalf("GET %s: %v %s", path, err, raw)
			}
			host = list[0]
		} else if err := json.Unmarshal(raw, &host); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if v, ok := host["os_updates"]; !ok || v != nil {
			t.Errorf("GET %s before os_updates: os_updates = %v (present %v), want null", path, v, ok)
		}
	}

	since := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	resp := h.do("POST", "/api/agent/report", h.hostSecret, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"},
		OSUpdates: &model.OSUpdates{
			Pending: new(6), Security: new(2), SecuritySince: &since,
			RebootPackages: []string{"linux-image-6.8.0-50-generic"}, CheckedAt: new(since),
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	got := decode[model.Host](t, h.do("GET", "/api/hosts/web-1", h.readToken, nil))
	if got.OSUpdates == nil || *got.OSUpdates.Security != 2 || *got.OSUpdates.Pending != 6 ||
		got.OSUpdates.SecuritySince == nil || !got.OSUpdates.SecuritySince.Equal(since) ||
		got.OSUpdates.RebootRequiredSince != nil ||
		!reflect.DeepEqual(got.OSUpdates.RebootPackages, []string{"linux-image-6.8.0-50-generic"}) {
		t.Errorf("GET /api/hosts/web-1 os_updates = %+v, want security 2 since %v", got.OSUpdates, since)
	}
	list := decode[[]model.Host](t, h.do("GET", "/api/hosts", h.readToken, nil))
	if len(list) != 1 || list[0].OSUpdates == nil || *list[0].OSUpdates.Security != 2 {
		t.Errorf("GET /api/hosts = %+v, want os_updates.security 2", list)
	}
}

func TestChecks(t *testing.T) {
	h := newTestHub(t)

	newCheck := map[string]any{"name": "site", "url": "http://example.com"}

	resp := h.do("POST", "/api/checks", h.readToken, newCheck)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/checks", h.actToken, newCheck)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.Check](t, resp)
	if created.IntervalSeconds != defaultCheckInterval || created.TimeoutSeconds != defaultCheckTimeout || !created.Enabled {
		t.Fatalf("defaults not applied: %+v", created)
	}

	list := decode[[]hub.CheckStatus](t, h.do("GET", "/api/checks", h.readToken, nil))
	if len(list) != 1 {
		t.Fatalf("checks = %d, want 1", len(list))
	}
	if list[0].Latest != nil {
		t.Fatalf("latest = %+v, want nil", list[0].Latest)
	}

	results := decode[[]model.CheckResult](t, h.do("GET", "/api/checks/site/results", h.readToken, nil))
	if results == nil {
		t.Fatal("results is nil, want an empty slice")
	}

	id := strconv.FormatInt(created.ID, 10)
	resp = h.do("DELETE", "/api/checks/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/checks/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()
}

func TestStatusPages(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("POST", "/api/checks", h.actToken, map[string]any{"name": "site", "url": "http://example.com"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create check: status = %d, body = %s", resp.StatusCode, body(t, resp))
	}
	site := decode[model.Check](t, resp)

	newPage := map[string]any{
		"slug": "acme", "title": "Acme", "description": "our status", "checks": []int64{site.ID},
	}

	resp = h.do("POST", "/api/status-pages", h.readToken, newPage)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("create with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/status-pages", h.actToken, newPage)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: status = %d, want %d, body = %s", resp.StatusCode, http.StatusCreated, body(t, resp))
	}
	created := decode[model.StatusPage](t, resp)
	if created.Slug != "acme" || created.Title != "Acme" || !created.Enabled || len(created.Checks) != 1 {
		t.Fatalf("created page = %+v", created)
	}

	list := decode[[]model.StatusPage](t, h.do("GET", "/api/status-pages", h.readToken, nil))
	if len(list) != 1 || list[0].Slug != "acme" {
		t.Fatalf("status-pages = %+v, want one page named acme", list)
	}

	id := strconv.FormatInt(created.ID, 10)
	update := map[string]any{"slug": "acme", "title": "Acme Status", "checks": []int64{site.ID}}

	resp = h.do("PUT", "/api/status-pages/"+id, h.readToken, update)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("update with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("PUT", "/api/status-pages/"+id, h.actToken, update)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: status = %d, want %d, body = %s", resp.StatusCode, http.StatusOK, body(t, resp))
	}
	updated := decode[model.StatusPage](t, resp)
	if updated.Title != "Acme Status" {
		t.Errorf("updated title = %q, want %q", updated.Title, "Acme Status")
	}

	resp = h.do("PUT", "/api/status-pages/99999", h.actToken, update)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("update unknown id: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()

	resp = h.do("POST", "/api/status-pages", h.actToken, map[string]any{"slug": "Not Valid", "title": "x"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with a bad slug: status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/status-pages/"+id, h.readToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("delete with read token: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/status-pages/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/status-pages/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete again: status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	resp.Body.Close()
}

// TestStatusPagesCrossOrganizationIsNotFound covers the tenant boundary for
// status pages specifically: h's own token cannot see, update or delete a
// page belonging to the second organization newTestHub carries, and every
// refusal is the same 404 a foreign host or check gets -- never a 403 that
// would confirm the page exists. The public page is the one deliberate
// exception, covered by TestStatusPageCrossesOrganizations in
// internal/hub/web, where /status/{slug} is served.
func TestStatusPagesCrossOrganizationIsNotFound(t *testing.T) {
	h := newTestHub(t)
	bPage, err := h.st.Org(h.bOrgID).AddStatusPage(context.Background(), model.StatusPage{
		Slug: "b-status", Title: "B Status", Enabled: true, Checks: []int64{h.bCheck.ID},
	})
	if err != nil {
		t.Fatalf("AddStatusPage (other org): %v", err)
	}
	id := strconv.FormatInt(bPage.ID, 10)

	resp := h.do("PUT", "/api/status-pages/"+id, h.actToken, map[string]any{"slug": "b-status", "title": "Renamed"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("update: status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
	resp.Body.Close()

	resp = h.do("DELETE", "/api/status-pages/"+id, h.actToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete: status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
	resp.Body.Close()

	list := decode[[]model.StatusPage](t, h.do("GET", "/api/status-pages", h.readToken, nil))
	for _, p := range list {
		if p.Slug == "b-status" {
			t.Errorf("status-pages list includes another organization's page: %+v", list)
		}
	}

	// The page itself is untouched: the refused update did not partially
	// apply, and the refused delete left it in place.
	still, err := h.st.Org(h.bOrgID).StatusPageByID(context.Background(), bPage.ID)
	if err != nil || still.Title != "B Status" {
		t.Errorf("other organization's page = %+v, %v, want it unchanged", still, err)
	}
}

func TestEmptyListsAreNotNull(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/events", h.readToken, nil)
	b := body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}

	resp = h.do("GET", "/api/hosts", h.readToken, nil)
	b = body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}

	resp = h.do("GET", "/api/hosts/web-1/processes", h.readToken, nil)
	b = body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}

	resp = h.do("GET", "/api/hosts/web-1/listeners", h.readToken, nil)
	b = body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}

	resp = h.do("GET", "/api/hosts/web-1/discovered", h.readToken, nil)
	b = body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}

	resp = h.do("GET", "/api/status-pages", h.readToken, nil)
	b = body(t, resp)
	if !strings.HasPrefix(strings.TrimSpace(b), "[") {
		t.Fatalf("body = %q, want it to start with [", b)
	}
}

func TestUnknownPathAndMethod(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/does-not-exist", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q, want application/json", ct)
	}
	if errorMessage(t, resp) == "" {
		t.Fatal("error message is empty")
	}
}

func TestWrongMethod(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("PATCH", "/api/hosts", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q, want application/json", ct)
	}
	if allow := resp.Header.Get("Allow"); allow == "" {
		t.Fatal("Allow header is empty")
	}
}

// fakeReleases is a hub.ReleaseSource a test builds by hand rather than
// reaching GitHub: one version, and one architecture's binary, with a fixed
// SHA-256 the test already knows so it can assert the header against it.
type fakeReleases struct {
	versions []string
	binary   []byte
	sha256   string
	err      error
}

func (f *fakeReleases) Versions(context.Context) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.versions, nil
}

func (f *fakeReleases) AgentBinary(_ context.Context, version, arch string) ([]byte, string, error) {
	if f.err != nil {
		return nil, "", f.err
	}
	if version != "v0.3.1" || arch != "amd64" {
		return nil, "", store.ErrNotFound
	}
	return f.binary, f.sha256, nil
}

func TestReleasesUnavailableWithoutASource(t *testing.T) {
	h := newTestHub(t)

	resp := h.do("GET", "/api/releases", h.readToken, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusServiceUnavailable, body(t, resp))
	}
}

func TestAgentReleaseSaysTheDownloadWasTooSlow(t *testing.T) {
	h := newTestHub(t, func(c *hub.Config) { c.Releases = &fakeReleases{err: release.ErrTooSlow} })
	resp := h.do("GET", "/api/agent/release/v0.3.1/amd64", h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
	if text := body(t, resp); !strings.Contains(text, hub.ErrReleaseTooSlow.Error()) {
		t.Errorf("body = %s, want %q", text, hub.ErrReleaseTooSlow)
	}
}

func TestListReleasesMarksCurrent(t *testing.T) {
	fake := &fakeReleases{versions: []string{"v0.3.1", "v0.2.0"}}
	h := newTestHub(t, func(c *hub.Config) { c.Releases = fake; c.Version = "v0.2.0" })

	releases := decode[[]model.Release](t, h.do("GET", "/api/releases", h.readToken, nil))
	if len(releases) != 2 {
		t.Fatalf("releases = %+v, want 2", releases)
	}
	if releases[0].Version != "v0.3.1" || releases[0].Current {
		t.Errorf("releases[0] = %+v, want v0.3.1 not current", releases[0])
	}
	if releases[1].Version != "v0.2.0" || !releases[1].Current {
		t.Errorf("releases[1] = %+v, want v0.2.0 marked current", releases[1])
	}
}

// TestListReleasesMarksCurrentAcrossVersionPrefix is TestListReleasesMarksCurrent
// with the mismatch a real release build actually has: GitHub's tags carry a
// "v" (fakeReleases.versions, same as above), but the running hub's own
// version has no "v" at all. Current has to still find the match.
func TestListReleasesMarksCurrentAcrossVersionPrefix(t *testing.T) {
	fake := &fakeReleases{versions: []string{"v0.3.1", "v0.2.0"}}
	h := newTestHub(t, func(c *hub.Config) { c.Releases = fake; c.Version = "0.2.0" })

	releases := decode[[]model.Release](t, h.do("GET", "/api/releases", h.readToken, nil))
	if len(releases) != 2 {
		t.Fatalf("releases = %+v, want 2", releases)
	}
	if releases[0].Version != "v0.3.1" || releases[0].Current {
		t.Errorf("releases[0] = %+v, want v0.3.1 not current", releases[0])
	}
	if releases[1].Version != "v0.2.0" || !releases[1].Current {
		t.Errorf("releases[1] = %+v, want v0.2.0 marked current despite the hub's own bare version", releases[1])
	}
}

// TestListReleasesMarksNothingCurrentOffATag is a hub built from something other than a clean tag: its version is
// close to a release's but is not it.
func TestListReleasesMarksNothingCurrentOffATag(t *testing.T) {
	for _, version := range []string{"0.3.1+dirty", "0.3.2-0.20261222101500-0123456789ab",
		"0.3.2-0.20261222101500-0123456789ab+dirty"} {
		t.Run(version, func(t *testing.T) {
			fake := &fakeReleases{versions: []string{"v0.3.1", "v0.2.0"}}
			h := newTestHub(t, func(c *hub.Config) { c.Releases = fake; c.Version = version })

			releases := decode[[]model.Release](t, h.do("GET", "/api/releases", h.readToken, nil))
			if len(releases) != 2 {
				t.Fatalf("releases = %+v, want 2", releases)
			}
			for _, r := range releases {
				if r.Current {
					t.Errorf("%s is marked current on a hub running %s", r.Version, version)
				}
			}
		})
	}
}

func TestAgentReleaseStreamsWithChecksumHeader(t *testing.T) {
	binary := []byte("pretend agent binary")
	fake := &fakeReleases{binary: binary, sha256: "deadbeef"}
	h := newTestHub(t, func(c *hub.Config) { c.Releases = fake })

	resp := h.do("GET", "/api/agent/release/v0.3.1/amd64", h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
	}
	if got := resp.Header.Get(model.ReleaseSHA256Header); got != "deadbeef" {
		t.Errorf("checksum header = %q, want %q", got, "deadbeef")
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(got) != string(binary) {
		t.Errorf("body = %q, want %q", got, binary)
	}
}

func TestAgentReleaseUnknownVersionIs404(t *testing.T) {
	fake := &fakeReleases{}
	h := newTestHub(t, func(c *hub.Config) { c.Releases = fake })

	resp := h.do("GET", "/api/agent/release/v9.9.9/amd64", h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusNotFound, body(t, resp))
	}
}

func TestAgentReleaseInvalidVersionIs400(t *testing.T) {
	fake := &fakeReleases{}
	h := newTestHub(t, func(c *hub.Config) { c.Releases = fake })

	resp := h.do("GET", "/api/agent/release/not-a-version/amd64", h.hostSecret, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
	}
}

func TestUpdateAgentActionEvent(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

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
		if out.Commands[0].Kind != model.SelfUpdate || out.Commands[0].Target != "v0.3.1" {
			t.Errorf("command = %+v, want a self_update to v0.3.1", out.Commands[0])
		}
		resultResp := h.do("POST", "/api/agent/results", h.hostSecret, model.CommandResult{
			ID: out.Commands[0].ID, OK: true, Output: "updated; restarting",
		})
		resultResp.Body.Close()
	}()

	resp := h.do("POST", "/api/hosts/web-1/update", h.actToken, map[string]string{"version": "v0.3.1"})
	result := decode[model.CommandResult](t, resp)
	<-done
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}

	events := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
	if len(events) != 1 || events[0].Actor != "actor" || events[0].Subject != "v0.3.1" {
		t.Fatalf("events = %+v, want one action on v0.3.1 by actor", events)
	}
}

func TestUpdateAgentRequiresAct(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/update", h.readToken, map[string]string{"version": "v0.3.1"})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusForbidden, body(t, resp))
	}
}

func TestUpdateAgentInvalidVersionIs400(t *testing.T) {
	h := newTestHub(t)
	h.report(t)

	resp := h.do("POST", "/api/hosts/web-1/update", h.actToken, map[string]string{"version": "not-a-version"})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, http.StatusBadRequest, body(t, resp))
	}
}

func TestLifecycleRoutes(t *testing.T) {
	routes := []struct {
		name, path, target string
	}{
		{"start_unit", "units/%s/start", "nginx.service"},
		{"stop_unit", "units/%s/stop", "nginx.service"},
		{"enable_unit", "units/%s/enable", "nginx.service"},
		{"disable_unit", "units/%s/disable", "nginx.service"},
		{"start_container", "containers/%s/start", "app"},
		{"stop_container", "containers/%s/stop", "app"},
	}
	path := func(host, route, target string) string {
		return "/api/hosts/" + host + "/" + fmt.Sprintf(route, target)
	}
	// answer polls once as the host's agent and posts result for the command it was handed.
	answer := func(t *testing.T, h *testHub, kind model.CommandKind, target string, result model.CommandResult) func() {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			out := decode[struct {
				Commands []model.Command `json:"commands"`
			}](t, h.do("GET", "/api/agent/commands?wait=5", h.hostSecret, nil))
			if len(out.Commands) != 1 || out.Commands[0].Kind != kind || out.Commands[0].Target != target {
				t.Errorf("polled commands = %+v, want one %s of %s", out.Commands, kind, target)
				return
			}
			result.ID = out.Commands[0].ID
			h.do("POST", "/api/agent/results", h.hostSecret, result).Body.Close()
		}()
		return func() { <-done }
	}
	for _, rt := range routes {
		kind := model.CommandKind(rt.name)
		t.Run(rt.name+" ok", func(t *testing.T) {
			h := newTestHub(t)
			h.report(t)
			wait := answer(t, h, kind, rt.target, model.CommandResult{OK: true, Output: "done"})
			resp := h.do("POST", path("web-1", rt.path, rt.target), h.actToken, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
			}
			result := decode[model.CommandResult](t, resp)
			wait()
			if !result.OK || result.Output != "done" {
				t.Errorf("result = %+v, want ok with the host's output", result)
			}
			events := decode[[]model.Event](t, h.do("GET", "/api/events?kind=action", h.readToken, nil))
			if len(events) != 1 || events[0].Actor != "actor" || events[0].Subject != rt.target {
				t.Errorf("action events = %+v, want one by the token on %s", events, rt.target)
			}
		})
		t.Run(rt.name+" tool failed", func(t *testing.T) {
			h := newTestHub(t)
			h.report(t)
			wait := answer(t, h, kind, rt.target, model.CommandResult{Error: "systemctl said no"})
			resp := h.do("POST", path("web-1", rt.path, rt.target), h.actToken, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body(t, resp))
			}
			result := decode[model.CommandResult](t, resp)
			wait()
			if result.OK || result.Error != "systemctl said no" {
				t.Errorf("result = %+v, want ok false with the error", result)
			}
		})
		t.Run(rt.name+" read-only token", func(t *testing.T) {
			h := newTestHub(t)
			resp := h.do("POST", path("does-not-exist", rt.path, rt.target), h.readToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			if msg := errorMessage(t, resp); msg != "forbidden: act scope required" {
				t.Errorf("error = %q, want the act scope refusal", msg)
			}
		})
		t.Run(rt.name+" another organization's host", func(t *testing.T) {
			h := newTestHub(t)
			resp := h.do("POST", path(h.bHost.Name, rt.path, rt.target), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want 404, body = %s", resp.StatusCode, body(t, resp))
			}
		})
		t.Run(rt.name+" invalid name", func(t *testing.T) {
			h := newTestHub(t)
			h.report(t)
			resp := h.do("POST", path("web-1", rt.path, "a;b"), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body = %s", resp.StatusCode, body(t, resp))
			}
		})
		t.Run(rt.name+" host not reporting", func(t *testing.T) {
			h := newTestHub(t)
			h.report(t)
			if err := h.org.SetHostOnline(context.Background(), h.host.ID, false); err != nil {
				t.Fatalf("SetHostOnline: %v", err)
			}
			resp := h.do("POST", path("web-1", rt.path, rt.target), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503, body = %s", resp.StatusCode, body(t, resp))
			}
		})
		t.Run(rt.name+" no answer", func(t *testing.T) {
			h := newTestHub(t)
			h.report(t)
			resp := h.do("POST", path("web-1", rt.path, rt.target), h.actToken, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusGatewayTimeout {
				t.Fatalf("status = %d, want 504, body = %s", resp.StatusCode, body(t, resp))
			}
		})
	}
}
