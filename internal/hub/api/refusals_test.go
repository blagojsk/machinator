package api

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// made posts payload, requires it to be accepted and returns the new row's id.
func (h *testHub) made(t *testing.T, method, path string, payload any) string {
	t.Helper()
	resp := h.do(method, path, h.actToken, payload)
	if resp.StatusCode >= http.StatusMultipleChoices {
		t.Fatalf("%s %s: status = %d, body = %s", method, path, resp.StatusCode, body(t, resp))
	}
	id, _ := decode[map[string]any](t, resp)["id"].(string)
	return id
}

type refusalCase struct {
	name, method, path string
	payload            any
	want               string
}

type object = map[string]any

func (h *testHub) refused(t *testing.T, c refusalCase) {
	t.Helper()
	resp := h.do(c.method, c.path, h.actToken, c.payload)
	status := resp.StatusCode
	if got := errorMessage(t, resp); status != http.StatusBadRequest || got != c.want {
		t.Errorf("status = %d, error = %q, want 400 %q", status, got, c.want)
	}
}

func TestRefusalsAnswer400WithTheirSentence(t *testing.T) {
	h := newTestHub(t)
	project := h.earlier(t).One.Project

	check := object{"name": "home", "url": "http://example.com"}
	h.made(t, "POST", "/api/checks", check)

	cases := []refusalCase{
		{"check name", "POST", "/api/checks", object{"url": "http://x"}, "store: check name is required"},
		{"check url", "POST", "/api/checks", object{"name": "c"}, "store: check url is required"},
		{"check interval", "POST", "/api/checks", object{"name": "c", "url": "http://x", "interval_seconds": 1},
			"store: check interval must be at least 10 seconds"},
		{"check timeout", "POST", "/api/checks", object{"name": "c", "url": "http://x", "timeout_seconds": -1},
			"store: check timeout must be at least 1 second"},
		{"check timeout over interval", "POST", "/api/checks",
			object{"name": "c", "url": "http://x", "interval_seconds": 10, "timeout_seconds": 10},
			"store: check timeout must be shorter than its interval"},
		{"check name taken", "POST", "/api/checks", check, `store: add check "home": check "home" already exists`},

		{"grant role", "POST", "/api/projects/" + project + "/members", object{"user": "a@example.com", "role": "owner"},
			`not a role a grant can carry: "owner": use admin, operator or viewer`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}
}

// A failure that is not the caller's, behind a route that refuses requests, is a 500 that shows no cause; the
// cause goes to the log.
func TestAnUntypedFailureBehindARequestRouteIsALogged500(t *testing.T) {
	h := newTestHub(t)
	project := h.earlier(t).One.Project
	h.memberToken(t, project)
	logged := h.failingWrites(t, "checks", "project_members", "tags")

	for _, c := range []refusalCase{
		{name: "store insert", method: "POST", path: "/api/checks", payload: object{"name": "c", "url": "http://x"}},
		{name: "store update", method: "POST", path: "/api/projects/" + project + "/members",
			payload: object{"user": "member@example.test", "role": "viewer"}},
		{name: "no body", method: "PUT", path: "/api/tags/project/" + project + "/billing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			logged.Reset()
			resp := h.do(c.method, c.path, h.actToken, c.payload)
			status := resp.StatusCode
			if got := errorMessage(t, resp); status != http.StatusInternalServerError || got != "internal error" {
				t.Errorf("status = %d, error = %q, want 500 internal error", status, got)
			}
			if !strings.Contains(logged.String(), "disk on fire") {
				t.Errorf("log = %q, want the cause", logged.String())
			}
		})
	}
}

// failingWrites makes every insert and update of the tables named fail, as a broken store would, and returns what
// the server logs from then on.
func (h *testHub) failingWrites(t *testing.T, tables ...string) *bytes.Buffer {
	t.Helper()
	storetest.Exec(t, h.st, `CREATE FUNCTION fail_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'disk on fire'; END $$`)
	for _, table := range tables {
		storetest.Exec(t, h.st, `CREATE TRIGGER fail_write BEFORE INSERT OR UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION fail_write()`)
	}
	logged := &bytes.Buffer{}
	server := httptest.NewServer(New(h.svc, testVersion, slog.New(slog.NewTextHandler(logged, nil))))
	t.Cleanup(server.Close)
	h.server = server
	return logged
}

func TestChannelRouteRuleAndPageWrites(t *testing.T) {
	h := newTestHub(t)
	discord := func(name string) object {
		return object{"name": name, "kind": "discord", "config": object{"webhook_url": "https://example.com/h"}}
	}
	channel := decode[model.Channel](t, h.do("POST", "/api/channels", h.actToken, discord("ops"))).ID
	rule := func(extra object) object {
		r := object{"name": "cpu", "metric": "cpu_percent", "op": "gt", "severity": "warning", "threshold": 90}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	h.made(t, "POST", "/api/alert-rules", rule(nil))
	page := func(slug, title string, checks ...int64) object {
		return object{"slug": slug, "title": title, "checks": checks}
	}
	h.made(t, "POST", "/api/status-pages", page("one", "One"))
	second := decode[model.StatusPage](t, h.do("POST", "/api/status-pages", h.actToken, page("two", "Two")))
	pagePath := fmt.Sprintf("/api/status-pages/%d", second.ID)

	cases := []refusalCase{
		{"channel without a name", "POST", "/api/channels", discord(" "), "store: channel name is required"},
		{"channel kind", "POST", "/api/channels", object{"name": "c", "kind": "x"},
			`store: unknown channel kind "x"`},
		{"channel config", "POST", "/api/channels", object{"name": "c", "kind": "discord"},
			`store: channel kind "discord" requires config field "webhook_url"`},
		{"channel name taken", "POST", "/api/channels", discord("ops"),
			`store: add channel "ops": channel "ops" already exists`},
		{"route severity", "POST", "/api/routes", object{"channel_id": channel, "min_severity": "loud"},
			`store: unknown min_severity "loud"`},
		{"route to no channel", "POST", "/api/routes", object{"channel_id": 999, "min_severity": "info"},
			`channel 999: store: channel 999: not found`},
		{"rule without a name", "POST", "/api/alert-rules", rule(object{"name": " "}),
			"store: alert rule name is required"},
		{"rule metric", "POST", "/api/alert-rules", rule(object{"metric": "x"}),
			`invalid rule metric: unknown metric "x"`},
		{"rule op", "POST", "/api/alert-rules", rule(object{"op": "="}), `store: unknown op "="`},
		{"rule severity", "POST", "/api/alert-rules", rule(object{"severity": "loud"}),
			`store: unknown severity "loud"`},
		{"rule duration", "POST", "/api/alert-rules", rule(object{"for_seconds": -1}),
			"store: for_seconds cannot be negative"},
		{"rule name taken", "POST", "/api/alert-rules", rule(nil),
			`store: add alert rule "cpu": alert rule "cpu" already exists`},
		{"page without a slug", "POST", "/api/status-pages", page("", "T"), "store: status page slug is required"},
		{"page slug", "POST", "/api/status-pages", page("No!", "T"),
			"store: status page slug must be lowercase letters, digits and hyphens"},
		{"page without a title", "PUT", pagePath, page("two", ""), "store: status page title is required"},
		{"page check twice", "POST", "/api/status-pages", page("x", "X", 7, 7),
			`store: add status page "x": store: check 7 is listed twice`},
		{"page check missing", "PUT", pagePath, page("two", "Two", 7),
			fmt.Sprintf("store: update status page %d: store: one or more checks do not exist", second.ID)},
		{"page slug taken", "POST", "/api/status-pages", page("one", "T"),
			`store: add status page "one": status page "one" already exists`},
		{"page renamed to a taken slug", "PUT", pagePath, page("one", "T"),
			fmt.Sprintf(`store: update status page %d: status page "one" already exists`, second.ID)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}

	for _, c := range []refusalCase{
		{name: "rule for no host", method: "POST", path: "/api/alert-rules", payload: rule(object{"host": "nope"})},
		{name: "no such page", method: "PUT", path: "/api/status-pages/999", payload: page("z", "Z")},
	} {
		resp := h.do(c.method, c.path, h.actToken, c.payload)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", c.name, resp.StatusCode)
		}
	}

	logged := h.failingWrites(t, "channels", "routes", "alert_rules", "status_pages")
	for _, c := range []refusalCase{
		{name: "channel", method: "POST", path: "/api/channels", payload: discord("new")},
		{name: "route", method: "POST", path: "/api/routes",
			payload: object{"channel_id": channel, "min_severity": "info"}},
		{name: "alert rule", method: "POST", path: "/api/alert-rules", payload: rule(object{"name": "new"})},
		{name: "new status page", method: "POST", path: "/api/status-pages", payload: page("new", "N")},
		{name: "status page", method: "PUT", path: pagePath, payload: page("two", "Again")},
	} {
		t.Run("failing store: "+c.name, func(t *testing.T) {
			logged.Reset()
			resp := h.do(c.method, c.path, h.actToken, c.payload)
			status := resp.StatusCode
			if got := errorMessage(t, resp); status != http.StatusInternalServerError || got != "internal error" {
				t.Errorf("status = %d, error = %q, want 500 internal error", status, got)
			}
			if !strings.Contains(logged.String(), "disk on fire") {
				t.Errorf("log = %q, want the cause", logged.String())
			}
		})
	}
}

// A duplicate that gets past the read before the insert is refused by the constraint, and reads the same.
func TestANameTakenByARaceIsStillARefusal(t *testing.T) {
	h := newTestHub(t)
	storetest.Exec(t, h.st, `CREATE FUNCTION taken() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE unique_violation USING CONSTRAINT = TG_ARGV[0]; END $$`)
	for table, constraint := range map[string]string{"channels": "channels_org_id_name_key",
		"alert_rules": "alert_rules_org_name_key", "status_pages": "status_pages_slug_key"} {
		storetest.Exec(t, h.st, `CREATE TRIGGER taken BEFORE INSERT OR UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION taken('`+constraint+`')`)
	}
	for _, c := range []refusalCase{
		{"channel", "POST", "/api/channels", object{"name": "ops", "kind": "discord",
			"config": object{"webhook_url": "https://example.com/h"}},
			`store: add channel "ops": channel "ops" already exists`},
		{"alert rule", "POST", "/api/alert-rules", object{"name": "cpu", "metric": "cpu_percent", "op": "gt",
			"severity": "warning"}, `store: add alert rule "cpu": alert rule "cpu" already exists`},
		{"status page", "POST", "/api/status-pages", object{"slug": "one", "title": "One"},
			`store: add status page "one": status page "one" already exists`},
	} {
		t.Run(c.name, func(t *testing.T) { h.refused(t, c) })
	}
}
