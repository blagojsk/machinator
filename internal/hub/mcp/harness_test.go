package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/v2/internal/hub/api"
	mcpserver "github.com/blagojsk/machinator/v2/internal/hub/mcp"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// toolCase is one call of one tool and everything it is expected to do. The
// parity families' tests are tables of these, run in order against one
// fixture, so a later case may read what an earlier one wrote.
type toolCase struct {
	name string
	tool string
	// args are the call's arguments; argsFn is used instead when they depend
	// on rows an earlier case created.
	args   map[string]any
	argsFn func() map[string]any
	// wantErr, when set, is text the tool error must contain; the call then
	// must have written no event.
	wantErr string
	// events is how many action events the call is expected to write, every
	// one of them naming the actor.
	events int
	check  func(t *testing.T, res *mcp.CallToolResult)
}

// actionEvents is every action event the fixture's organization holds, by id.
func (f *fixture) actionEvents(t *testing.T) map[int64]model.Event {
	t.Helper()
	events, err := f.svc.Events(context.Background(), f.principal("auditor", model.ScopeRead),
		store.EventFilter{Kind: model.EventAction, Limit: 1000})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	out := make(map[int64]model.Event, len(events))
	for _, e := range events {
		out[e.ID] = e
	}
	return out
}

// runToolCases calls each case's tool through cs and checks what it answered
// and which action events it wrote: exactly tc.events of them, each naming
// actor.
func (f *fixture) runToolCases(t *testing.T, cs *mcp.ClientSession, actor string, cases []toolCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.argsFn != nil {
				args = tc.argsFn()
			}
			before := f.actionEvents(t)
			res := callTool(t, cs, tc.tool, args)
			after := f.actionEvents(t)

			if tc.wantErr != "" {
				if !res.IsError {
					t.Fatalf("%s: IsError = false, want an error containing %q", tc.tool, tc.wantErr)
				}
				if text := contentText(t, res); !strings.Contains(text, tc.wantErr) {
					t.Errorf("%s: error = %q, want it to contain %q", tc.tool, text, tc.wantErr)
				}
			} else if res.IsError {
				t.Fatalf("%s: IsError, content = %v", tc.tool, res.Content)
			}

			var fresh []model.Event
			for id, e := range after {
				if _, seen := before[id]; !seen {
					fresh = append(fresh, e)
				}
			}
			if len(fresh) != tc.events {
				t.Errorf("%s wrote %d action events, want %d: %+v", tc.tool, len(fresh), tc.events, fresh)
			}
			for _, e := range fresh {
				if e.Actor != actor {
					t.Errorf("%s wrote an event naming %q, want %q", tc.tool, e.Actor, actor)
				}
			}
			if tc.check != nil && tc.wantErr == "" {
				tc.check(t, res)
			}
		})
	}
}

// earlier stores the rows of an earlier release, with the two projects on host and the rest on a new host relay-1.
func (f *fixture) earlier(t *testing.T, host model.Host) storetest.Earlier {
	t.Helper()
	relay, _, err := f.org.AddHost(context.Background(), "relay-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	return storetest.EarlierRelease(t, f.st, f.orgID, host.ID, relay.ID)
}

// neighbourProject stores a project of another organization, with one environment and one application, all named by the
// ids it returns in that order.
func (f *fixture) neighbourProject(t *testing.T, orgID string) (project, env, app string) {
	t.Helper()
	project, env, app = "feed0001", "feed0002", "feed0003"
	storetest.Exec(t, f.st, `INSERT INTO projects (id, org_id, name, created_at) VALUES ($1, $2, 'theirs', now())`,
		project, orgID)
	storetest.Exec(t, f.st, `INSERT INTO environments (id, org_id, project_id, name, created_at)
		VALUES ($1, $2, $3, 'production', now())`, env, orgID, project)
	storetest.Exec(t, f.st, `INSERT INTO applications (id, org_id, project_id, environment_id, name, kind, source, hosts,
		created_at, updated_at) VALUES ($1, $2, $3, $4, 'web', 'compose', '{}', '{}', now(), now())`,
		app, orgID, project, env)
	return project, env, app
}

// onlineHost adds a host and reports it once, which is what every command to
// it requires.
func (f *fixture) onlineHost(t *testing.T, name string) model.Host {
	t.Helper()
	host, _, err := f.org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	report := model.Report{Host: model.HostInfo{Hostname: name}, Sample: model.Sample{At: time.Now()}}
	if _, err := f.svc.Ingest(context.Background(), host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return host
}

// otherOrgPrincipal makes a second organization and returns an act token's
// principal of it, for a test that needs a row the fixture's own organization
// must not reach.
func (f *fixture) otherOrgPrincipal(t *testing.T) model.Principal {
	t.Helper()
	org, err := f.st.AddOrganization(context.Background(), "neighbour")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	return model.Principal{OrgID: org.ID, Token: &model.Token{
		Name: "neighbour-actor", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct},
	}, Reach: model.ReachAll()}
}

// actorServer is a connected client whose token carries both scopes and is
// named "actor", which is the name every events assertion looks for.
func (f *fixture) actorServer(t *testing.T) *mcp.ClientSession {
	t.Helper()
	return connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
}

// absentFrom fails the test if any of secrets appears anywhere in res: its
// structured content or its text.
func absentFrom(t *testing.T, res *mcp.CallToolResult, secrets ...string) {
	t.Helper()
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, s := range secrets {
		if strings.Contains(string(raw), s) {
			t.Errorf("the result carries %q: %s", s, raw)
		}
	}
}

// listLen is how many elements a tool answered as a structured list.
func listLen(t *testing.T, res *mcp.CallToolResult) int {
	t.Helper()
	var list []json.RawMessage
	decode(t, res, &list)
	return len(list)
}

// routeBody is what the API answers a read token's GET of path with, over the
// same Service the tool under test calls. The tests compare a tool's
// structured answer with it, which is what "equal to what the route answers"
// means.
func (f *fixture) routeBody(t *testing.T, path string) []byte {
	t.Helper()
	if f.routeSecret == "" {
		var err error
		_, f.routeSecret, err = f.org.CreateToken(
			context.Background(), "route-reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
		if err != nil {
			t.Fatalf("CreateToken: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+f.routeSecret)
	rec := httptest.NewRecorder()
	api.New(f.svc, "v-test", nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes()
}

// sameAsRoute fails the test unless res's structured content is, as JSON, the
// body the route at path answers.
func (f *fixture) sameAsRoute(t *testing.T, res *mcp.CallToolResult, path string) {
	t.Helper()
	var want, got any
	if err := json.Unmarshal(f.routeBody(t, path), &want); err != nil {
		t.Fatalf("decode route body: %v", err)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the tool answered\n  %s\nthe route %s answers\n  %s", raw, path, f.routeBody(t, path))
	}
}

// itoa spells an id the way JSON does.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// rowIn fails the test unless the list route at path holds a row that agrees
// with res's structured content on every field the tool answered: the tool
// answered the row the route lists.
func (f *fixture) rowIn(t *testing.T, res *mcp.CallToolResult, path string) {
	t.Helper()
	var got map[string]any
	decode(t, res, &got)
	var rows []map[string]any
	if err := json.Unmarshal(f.routeBody(t, path), &rows); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	for _, row := range rows {
		if row["id"] != got["id"] {
			continue
		}
		for key, want := range got {
			if !reflect.DeepEqual(row[key], want) {
				t.Errorf("%s lists %s as %v, the tool answered %v", path, key, row[key], want)
			}
		}
		return
	}
	t.Errorf("%s does not list the row the tool answered: %v", path, got)
}

// idOf reads the "id" of a structured answer as the string it is spelled in a
// follow-up call.
func idOf(t *testing.T, res *mcp.CallToolResult) any {
	t.Helper()
	var got map[string]any
	decode(t, res, &got)
	id, ok := got["id"]
	if !ok {
		t.Fatalf("the answer has no id: %v", got)
	}
	return id
}
