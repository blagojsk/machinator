package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// earlier stores the rows of an earlier release, with the two projects on web-1 and the rest on a new host relay-1.
func (h *testHub) earlier(t *testing.T) storetest.Earlier {
	t.Helper()
	relay, _, err := h.org.AddHost(context.Background(), "relay-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return storetest.EarlierRelease(t, h.st, h.orgID, h.host.ID, relay.ID)
}

// applicationPath is where the API serves the application of a project of an earlier release.
func applicationPath(p storetest.EarlierProject) string {
	return "/api/projects/" + p.Project + "/environments/" + p.Environment + "/applications/" + p.Application
}

// memberToken is a token bound to a new operator of the organization who has an operator's grant on one project.
func (h *testHub) memberToken(t *testing.T, project string) string {
	t.Helper()
	ctx := context.Background()
	user, _, err := h.st.CreateUser(ctx, store.NewUser{Email: "member@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.AddMembership(ctx, h.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.org.SetGrant(ctx, project, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	token, secret, err := h.org.CreateToken(ctx, "member", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, h.st, `INSERT INTO oauth_clients (id, name, redirect_uris, created_at)
		VALUES ('c', 'c', '{}', now())`)
	storetest.Exec(t, h.st, `UPDATE tokens SET client_id = 'c', user_id = $1 WHERE id = $2`, user.ID, token.ID)
	return secret
}

func TestProjectAccessReadsTheProjectsOwnContainers(t *testing.T) {
	h := newTestHub(t)
	rows := h.earlier(t)
	h.stackReport(t,
		composeContainer("one-app", "running", rows.One.ApplicationStack, "web"),
		composeContainer("one-db", "running", rows.One.DatabaseStack, "db"),
		composeContainer("two-app", "running", rows.Two.ApplicationStack, "web"),
		composeContainer("two-db", "running", rows.Two.DatabaseStack, "db"),
		model.Container{ID: "plain-id", Name: "plain", State: "running"},
	)
	_, restricted, err := h.org.CreateToken(context.Background(), "r", []model.Scope{model.ScopeRead}, time.Time{},
		rows.One.Project)
	if err != nil {
		t.Fatal(err)
	}
	const containers = "/api/hosts/web-1/containers"
	refusal := func(container string) string {
		if container == "plain" {
			return `{"error":"forbidden: this needs access to every project"}`
		}
		return `{"error":"forbidden: this needs access to the container's project"}`
	}
	everyone := body(t, h.do("GET", containers, h.readToken, nil))
	for _, name := range []string{"one-app", "one-db", "two-app", "two-db", "plain"} {
		if !strings.Contains(everyone, `"`+name+`"`) {
			t.Fatalf("the container list lacks %s: %s", name, everyone)
		}
	}
	readers := map[string]string{"restricted token": restricted, "member": h.memberToken(t, rows.One.Project)}
	for who, token := range readers {
		t.Run(who, func(t *testing.T) {
			for _, container := range []string{"one-app", "one-db"} {
				// No agent polls here, so a read that is allowed ends at the host and not at a refusal.
				resp := h.do("GET", containers+"/"+container+"/logs", token, nil)
				if got := body(t, resp); resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
					t.Errorf("logs of %s = %d %s, want them read", container, resp.StatusCode, got)
				}
				resp = h.do("POST", containers+"/"+container+"/tail", token, nil)
				if resp.StatusCode != http.StatusAccepted {
					t.Errorf("tail of %s = %d %s, want 202", container, resp.StatusCode, body(t, resp))
					continue
				}
				id := decode[struct {
					StreamID string `json:"stream_id"`
				}](t, resp).StreamID
				_, stop := h.watchStream(t, id, token)
				stop()
			}
			for _, container := range []string{"two-app", "two-db", "plain"} {
				for _, door := range []struct{ method, path string }{{"GET", "/logs"}, {"POST", "/tail"}} {
					resp := h.do(door.method, containers+"/"+container+door.path, token, nil)
					got := strings.TrimSpace(body(t, resp))
					if resp.StatusCode != http.StatusForbidden || got != refusal(container) {
						t.Errorf("%s of %s = %d %s, want 403 %s", door.path, container, resp.StatusCode, got, refusal(container))
					}
				}
				id := h.startTail(t, containers+"/"+container+"/tail", nil)
				resp := h.do("GET", "/api/streams/"+id, token, nil)
				resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("stream of %s = %d, want 404", container, resp.StatusCode)
				}
			}
			if got := body(t, h.do("GET", containers, token, nil)); got != everyone {
				t.Errorf("containers = %s, want what a token of every project gets: %s", got, everyone)
			}
		})
	}
}

// A kept answer still has every key it had, with what the rows of an earlier release hold for a feature that went.
func TestAKeptAnswerKeepsTheKeysOfAFeatureThatWent(t *testing.T) {
	h := newTestHub(t)
	rows := h.earlier(t)
	h.stackReport(t, composeContainer("one-app", "running", rows.One.ApplicationStack, "web"),
		composeContainer("one-db", "running", rows.One.DatabaseStack, "db"))
	relay := decode[model.Host](t, h.do("GET", "/api/hosts/relay-1", h.readToken, nil)).ID
	const preview = "/api/projects/shop/environments/preview/applications/storefront-pr-7"
	for _, tc := range []struct {
		path string
		want map[string]any
	}{
		{"/api/hosts/web-1", map[string]any{"proxy_enabled": true, "proxy_email": "ops@example.test",
			"wildcard_domain": "apps.example.test", "tunnel_id": "c6eb52b1", "tunnel_hostname": "web-1.example.test",
			"tunnel_provider_id": "cf-1"}},
		{applicationPath(rows.Two), map[string]any{"source_id": "4d13281c", "registry_id": rows.Registry,
			"build_host_id": relay, "base_dir": "services/api", "watch_paths": []any{"services/api"}, "preview_of": "",
			"settings": map[string]any{}}},
		{preview, map[string]any{"source_id": rows.GitSource, "preview_of": rows.One.Application}},
		{"/api/hosts/web-1/stacks/" + rows.One.ApplicationStack, map[string]any{"owner": "application"}},
		{"/api/hosts/web-1/stacks/" + rows.One.DatabaseStack, map[string]any{"owner": "database"}},
	} {
		got := decode[map[string]any](t, h.do("GET", tc.path, h.readToken, nil))
		for key, want := range tc.want {
			if value, ok := got[key]; !ok || !reflect.DeepEqual(value, want) {
				t.Errorf("GET %s: %s = %v, want %v", tc.path, key, value, want)
			}
		}
	}
}

// A viewer of a project reads it and is refused every change to it, whatever the scopes of the token.
func TestAViewerOfAProjectMayNotChangeIt(t *testing.T) {
	h := newTestHub(t)
	shop := h.earlier(t).One
	viewer := h.memberToken(t, shop.Project)
	storetest.Exec(t, h.st, `UPDATE tokens SET scopes = '{read,act}' WHERE name = 'member'`)
	storetest.Exec(t, h.st, `UPDATE project_members SET role = 'viewer' WHERE project_id = $1`, shop.Project)

	project := "/api/projects/" + shop.Project
	for _, route := range []struct{ method, path string }{
		{"DELETE", project}, {"DELETE", project + "/environments/" + shop.Environment},
		{"DELETE", applicationPath(shop)}, {"PUT", "/api/tags/project/" + shop.Project + "/billing"},
		{"DELETE", "/api/tags/project/" + shop.Project + "/payments"},
	} {
		resp := h.do(route.method, route.path, viewer, nil)
		status := resp.StatusCode
		if got := errorMessage(t, resp); status != http.StatusForbidden || got != "forbidden" {
			t.Errorf("%s %s = %d %q, want 403 forbidden", route.method, route.path, status, got)
		}
	}
	resp := h.do("GET", applicationPath(shop), viewer, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("reading the application = %d, want 200", resp.StatusCode)
	}
}
