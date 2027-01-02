package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub/api"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/model"
)

// mirrored maps a route, "METHOD path" as the API's OpenAPI document spells
// it, to the tool that mirrors it. A route family with a list route and an
// item route maps each of them, the tool named twice when one tool answers
// both.
var mirrored = map[string]string{
	"GET /api/status":                                                            "status",
	"GET /api/organization":                                                      "get_organization",
	"GET /api/releases":                                                          "list_releases",
	"GET /api/overview":                                                          "fleet_overview",
	"GET /api/anomalies":                                                         "anomalies",
	"GET /api/incidents/summary":                                                 "incident_summary",
	"GET /api/hosts":                                                             "list_hosts",
	"GET /api/hosts/{host}":                                                      "get_host",
	"GET /api/hosts/{host}/metrics":                                              "get_metrics",
	"GET /api/hosts/{host}/mounts":                                               "mount_usage",
	"GET /api/hosts/{host}/mounts/metrics":                                       "mount_metrics",
	"GET /api/hosts/{host}/processes":                                            "list_processes",
	"GET /api/hosts/{host}/listeners":                                            "list_listeners",
	"GET /api/hosts/{host}/units":                                                "list_units",
	"GET /api/hosts/{host}/units/{unit}/logs":                                    "unit_logs",
	"POST /api/hosts/{host}/units/{unit}/restart":                                "restart_unit",
	"POST /api/hosts/{host}/units/{unit}/start":                                  "start_unit",
	"POST /api/hosts/{host}/units/{unit}/stop":                                   "stop_unit",
	"POST /api/hosts/{host}/units/{unit}/enable":                                 "enable_unit",
	"POST /api/hosts/{host}/units/{unit}/disable":                                "disable_unit",
	"GET /api/hosts/{host}/containers":                                           "list_containers",
	"GET /api/hosts/{host}/discovered":                                           "list_discovered_applications",
	"GET /api/hosts/{host}/containers/{container}/metrics":                       "container_metrics",
	"GET /api/hosts/{host}/containers/{container}/logs":                          "container_logs",
	"POST /api/hosts/{host}/containers/{container}/restart":                      "restart_container",
	"POST /api/hosts/{host}/containers/{container}/start":                        "start_container",
	"POST /api/hosts/{host}/containers/{container}/stop":                         "stop_container",
	"GET /api/hosts/{host}/engines":                                              "list_engines",
	"POST /api/hosts/{host}/engines":                                             "set_engine",
	"DELETE /api/hosts/{host}/engines/{engine}":                                  "remove_engine",
	"GET /api/hosts/{host}/engines/{engine}/metrics":                             "engine_metrics",
	"GET /api/hosts/{host}/stacks":                                               "list_stacks",
	"GET /api/hosts/{host}/stacks/{stack}":                                       "get_stack",
	"POST /api/hosts/{host}/stacks/{stack}/start":                                "start_stack",
	"POST /api/hosts/{host}/stacks/{stack}/stop":                                 "stop_stack",
	"POST /api/hosts/{host}/stacks/{stack}/restart":                              "restart_stack",
	"POST /api/hosts/{host}/update":                                              "update_agent",
	"GET /api/hosts/{host}/proxy":                                                "get_proxy",
	"POST /api/hosts/{host}/proxy":                                               "enable_proxy",
	"GET /api/hosts/{host}/tunnel":                                               "list_tunnels",
	"POST /api/hosts/{host}/tunnel":                                              "attach_tunnel",
	"DELETE /api/hosts/{host}/tunnel":                                            "detach_tunnel",
	"GET /api/events":                                                            "list_events",
	"GET /api/events/export":                                                     "export_events",
	"GET /api/checks":                                                            "list_checks",
	"POST /api/checks":                                                           "create_check",
	"DELETE /api/checks/{id}":                                                    "delete_check",
	"GET /api/checks/{id}/results":                                               "check_results",
	"GET /api/channels":                                                          "list_channels",
	"POST /api/channels":                                                         "create_channel",
	"DELETE /api/channels/{id}":                                                  "delete_channel",
	"POST /api/channels/{id}/test":                                               "test_channel",
	"GET /api/routes":                                                            "list_routes",
	"POST /api/routes":                                                           "create_route",
	"DELETE /api/routes/{id}":                                                    "delete_route",
	"GET /api/status-pages":                                                      "list_status_pages",
	"POST /api/status-pages":                                                     "create_status_page",
	"PUT /api/status-pages/{id}":                                                 "update_status_page",
	"DELETE /api/status-pages/{id}":                                              "delete_status_page",
	"GET /api/hosts/{host}/cleanup":                                              "list_cleanup",
	"POST /api/hosts/{host}/cleanup":                                             "create_cleanup_schedule",
	"DELETE /api/hosts/{host}/cleanup/{id}":                                      "delete_cleanup_schedule",
	"POST /api/hosts/{host}/cleanup/run":                                         "run_cleanup",
	"GET /api/projects":                                                          "list_projects",
	"POST /api/projects":                                                         "create_project",
	"GET /api/projects/{project}":                                                "get_project",
	"PUT /api/projects/{project}":                                                "update_project",
	"DELETE /api/projects/{project}":                                             "delete_project",
	"GET /api/projects/{project}/environments":                                   "list_environments",
	"POST /api/projects/{project}/environments":                                  "create_environment",
	"GET /api/projects/{project}/environments/{env}":                             "get_environment",
	"PUT /api/projects/{project}/environments/{env}":                             "update_environment",
	"DELETE /api/projects/{project}/environments/{env}":                          "delete_environment",
	"GET /api/applications":                                                      "list_applications",
	"GET /api/projects/{project}/environments/{env}/applications":                "list_applications",
	"POST /api/projects/{project}/environments/{env}/applications":               "create_application",
	"GET /api/projects/{project}/environments/{env}/applications/{app}":          "get_application",
	"PUT /api/projects/{project}/environments/{env}/applications/{app}":          "update_application",
	"DELETE /api/projects/{project}/environments/{env}/applications/{app}":       "delete_application",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/settings": "get_application_settings",
	"PUT /api/projects/{project}/environments/{env}/applications/{app}/settings": "set_application_settings",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/tasks":    "list_application_tasks",
	"POST /api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}/run": "run_application_task",
	"POST /api/projects/{project}/environments/{env}/applications/{app}/deploy":         "deploy_application",
	"POST /api/projects/{project}/environments/{env}/applications/{app}/rollback":       "rollback_application",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/deployments":     "list_deployments",
	"GET /api/deployments/{id}": "get_deployment",
	"GET /api/previews":         "list_previews",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/previews/settings": "get_preview_settings",
	"PUT /api/projects/{project}/environments/{env}/applications/{app}/previews/settings": "set_preview_settings",
	"POST /api/projects/{project}/environments/{env}/applications/{app}/previews":         "create_preview",
	"DELETE /api/previews/{id}": "remove_preview",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/domains":         "list_domains",
	"POST /api/projects/{project}/environments/{env}/applications/{app}/domains":        "set_domain",
	"DELETE /api/projects/{project}/environments/{env}/applications/{app}/domains/{id}": "remove_domain",
	"GET /api/variables":         "list_variables",
	"PUT /api/variables":         "set_variable",
	"DELETE /api/variables/{id}": "delete_variable",
	"POST /api/variables/import": "import_variables",
	"GET /api/projects/{project}/environments/{env}/applications/{app}/variables/resolved": "resolved_variables",
	"GET /api/tags":                                                             "list_tags",
	"PUT /api/tags/{kind}/{id}/{tag}":                                           "set_tag",
	"DELETE /api/tags/{kind}/{id}/{tag}":                                        "remove_tag",
	"GET /api/alert-rules":                                                      "list_alert_rules",
	"GET /api/alert-rules/{id}":                                                 "get_alert_rule",
	"POST /api/alert-rules":                                                     "create_alert_rule",
	"DELETE /api/alert-rules/{id}":                                              "delete_alert_rule",
	"GET /api/git-sources":                                                      "list_git_sources",
	"GET /api/git-sources/{id}":                                                 "get_git_source",
	"POST /api/git-sources":                                                     "create_git_source",
	"DELETE /api/git-sources/{id}":                                              "delete_git_source",
	"GET /api/project-members":                                                  "list_project_members",
	"POST /api/projects/{project}/members":                                      "grant_project_access",
	"DELETE /api/projects/{project}/members/{user}":                             "revoke_project_access",
	"GET /api/registries":                                                       "list_registries",
	"POST /api/registries":                                                      "create_registry",
	"DELETE /api/registries/{id}":                                               "delete_registry",
	"GET /api/tunnel-credentials":                                               "list_tunnels",
	"POST /api/tunnel-credentials":                                              "create_tunnel_credential",
	"DELETE /api/tunnel-credentials/{id}":                                       "delete_tunnel_credential",
	"GET /api/projects/{project}/environments/{env}/databases":                  "list_databases",
	"POST /api/projects/{project}/environments/{env}/databases":                 "create_database",
	"GET /api/projects/{project}/environments/{env}/databases/{db}":             "get_database",
	"DELETE /api/projects/{project}/environments/{env}/databases/{db}":          "delete_database",
	"GET /api/projects/{project}/environments/{env}/databases/{db}/backups":     "list_backups",
	"POST /api/projects/{project}/environments/{env}/databases/{db}/backup":     "backup_database",
	"POST /api/projects/{project}/environments/{env}/databases/{db}/destroy":    "destroy_database",
	"GET /api/projects/{project}/environments/{env}/databases/{db}/schedule":    "get_backup_schedule",
	"POST /api/projects/{project}/environments/{env}/databases/{db}/schedule":   "set_backup_schedule",
	"DELETE /api/projects/{project}/environments/{env}/databases/{db}/schedule": "delete_backup_schedule",
	"POST /api/backups/{id}/verify":                                             "verify_backup",
	"POST /api/backups/{id}/restore":                                            "restore_backup",
	"GET /api/storage-targets":                                                  "list_storage_targets",
	"POST /api/storage-targets":                                                 "create_storage_target",
	"DELETE /api/storage-targets/{id}":                                          "delete_storage_target",
	"GET /api/cloud/credentials":                                                "list_cloud_credentials",
	"POST /api/cloud/credentials":                                               "create_cloud_credential",
	"DELETE /api/cloud/credentials/{id}":                                        "delete_cloud_credential",
	"GET /api/cloud/credentials/{id}/options":                                   "cloud_credential_options",
	"GET /api/cloud/servers":                                                    "list_cloud_servers",
	"GET /api/cloud/servers/{id}":                                               "get_cloud_server",
	"POST /api/cloud/servers":                                                   "provision_server",
	"DELETE /api/cloud/servers/{id}":                                            "delete_server",
	"POST /api/cloud/servers/{id}/reboot":                                       "reboot_server",
	"GET /api/runbooks":                                                         "list_runbooks",
	"POST /api/runbooks":                                                        "create_runbook",
	"GET /api/runbooks/{id}":                                                    "get_runbook",
	"PUT /api/runbooks/{id}":                                                    "update_runbook",
	"DELETE /api/runbooks/{id}":                                                 "delete_runbook",
	"POST /api/runbooks/{id}/run":                                               "start_runbook",
	"GET /api/runbook-runs":                                                     "list_runbook_runs",
	"GET /api/runbook-runs/{id}":                                                "get_runbook_run",
	"GET /api/alerts":                                                           "list_alerts",
	"POST /api/alerts/{id}/close":                                               "close_alert",
	"GET /api/snoozes":                                                          "list_snoozes",
	"POST /api/snoozes":                                                         "add_snooze",
	"DELETE /api/snoozes/{id}":                                                  "remove_snooze",
}

// exception is a route no tool mirrors, with the reason, which is a row of the
// mcp spec's table of exceptions. A pattern ending in * stands for every route
// under that prefix.
type exception struct {
	route  string
	reason string
}

var exceptions = []exception{
	{"POST /api/hosts/{host}/units/{unit}/tail", "a tool call is one request and one answer: there is no streaming tool"},
	{"POST /api/hosts/{host}/containers/{container}/tail", "a tool call is one request and one answer: there is no streaming tool"},
	{"GET /api/streams/{id}", "a tool call is one request and one answer: there is no streaming tool"},
	{"POST /api/projects/{project}/environments/{env}/applications/{app}/tasks", "no tool defines a task"},
	{"DELETE /api/projects/{project}/environments/{env}/applications/{app}/tasks/{id}", "no tool defines a task"},
	{"POST /api/runbook-runs/{id}/approve", "no tool approves a runbook run"},
	{"POST /api/runbook-runs/{id}/reject", "no tool approves a runbook run"},
	{"POST /api/projects/{project}/environments/{env}/applications/{app}/hook",
		"it answers with the deploy webhook secret: no tool reaches sealed configuration"},
	{"GET /api/hosts/{host}/wildcard", "reachable through get_host's wildcard_domain"},
	{"POST /api/hosts/{host}/wildcard", "reachable through enable_proxy's wildcard"},
	{"GET /api/agent/*", "a host token's door, which an API token cannot open"},
	{"POST /api/agent/*", "a host token's door, which an API token cannot open"},
	{"POST /api/hooks/{application_id}", "no bearer: verified by its own signature and called by a provider"},
	{"POST /api/hooks/github/{source}", "no bearer: verified by its own signature and called by a provider"},
	{"POST /api/billing/webhook/{provider}", "no bearer: verified by its own signature and called by a provider"},
	{"GET /version", "a client reads it over plain HTTP"},
	{"GET /api/openapi.json", "a tool that answered the document describing the tools would be a mirror facing a mirror"},
}

// excepted reports whether route is covered by one of exceptions.
func excepted(route string, exceptions []exception) bool {
	for _, e := range exceptions {
		if prefix, ok := strings.CutSuffix(e.route, "*"); ok {
			if strings.HasPrefix(route, prefix) {
				return true
			}
		} else if e.route == route {
			return true
		}
	}
	return false
}

// route is one operation of the API's OpenAPI document.
type route struct {
	key   string // "METHOD path"
	scope string // the x-scope: read, act, agent, or empty for none
}

// apiRoutes reads the API's own OpenAPI document, built over f's Service.
func apiRoutes(t *testing.T, f *fixture) []route {
	t.Helper()
	_, secret, err := f.org.CreateToken(context.Background(), "doc-reader", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	api.New(f.svc, "v-test", nil).ServeHTTP(rec, req)
	var doc api.Document
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode the OpenAPI document: %v", err)
	}
	var out []route
	for path, item := range doc.Paths {
		for method, op := range map[string]*api.Operation{
			http.MethodGet: item.Get, http.MethodPost: item.Post, http.MethodPut: item.Put, http.MethodDelete: item.Delete,
		} {
			if op != nil {
				out = append(out, route{key: method + " " + path, scope: op.XScope})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// parityProblems is everything wrong between the API's routes and the tools:
// a route in neither the mirror table nor the exceptions, a mirror that names
// a tool nothing registers, a tool whose scope is not its route's, a route
// table row naming no route, an exception that excepts nothing, and a
// registered tool no route maps to.
func parityProblems(routes []route, mirrors map[string]string, excs []exception, registered []string,
	scopes map[string]model.Scope) []string {
	var problems []string
	known := map[string]bool{}
	for _, name := range registered {
		known[name] = true
	}
	inDoc := map[string]bool{}
	mapped := map[string]bool{}
	for _, r := range routes {
		inDoc[r.key] = true
		tool, ok := mirrors[r.key]
		switch {
		case !ok && !excepted(r.key, excs):
			problems = append(problems, "route "+r.key+" has no tool and is not an exception")
		case ok && !known[tool]:
			problems = append(problems, "route "+r.key+" maps to "+tool+", which is not registered")
		case ok && (r.scope == "read" || r.scope == "act") && string(scopes[tool]) != r.scope:
			problems = append(problems, "route "+r.key+" is "+r.scope+" and its tool "+tool+" is "+string(scopes[tool]))
		}
		if ok {
			mapped[tool] = true
		}
	}
	for key := range mirrors {
		if !inDoc[key] {
			problems = append(problems, "the mirror table names "+key+", which is not a route")
		}
	}
	for _, e := range excs {
		matched := false
		for _, r := range routes {
			if excepted(r.key, []exception{e}) {
				matched = true
			}
		}
		// The billing webhook exists only when the hub is hosted.
		if !matched && !strings.Contains(e.route, "/api/billing/") {
			problems = append(problems, "the exception "+e.route+" excepts no route")
		}
	}
	for _, name := range registered {
		if !mapped[name] {
			problems = append(problems, "tool "+name+" mirrors no route")
		}
	}
	sort.Strings(problems)
	return problems
}

// registeredTools is every tool name a server registers, sorted.
func registeredTools(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

// TestToolsMirrorRoutes is the gate that keeps the two catalogues mirrors of
// each other: every operation the API's own OpenAPI document lists is either
// the route of a registered tool carrying the route's scope, or an exception
// the mcp spec names.
func TestToolsMirrorRoutes(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	routes := apiRoutes(t, f)
	registered := registeredTools(t, cs)

	t.Run("every route is mirrored or excepted, and every tool mirrors one", func(t *testing.T) {
		for _, p := range parityProblems(routes, mirrored, exceptions, registered, mcpserver.ToolScopes) {
			t.Error(p)
		}
	})

	t.Run("every registered tool declares a scope", func(t *testing.T) {
		for _, name := range registered {
			if _, ok := mcpserver.ToolScopes[name]; !ok {
				t.Errorf("tool %s has no entry in the scope table", name)
			}
		}
		if len(mcpserver.ToolScopes) != len(registered) {
			t.Errorf("the scope table holds %d tools, the server registers %d",
				len(mcpserver.ToolScopes), len(registered))
		}
	})

	// The gate is only worth having if it fails: each of the four ways the two
	// catalogues part is made here and must be reported.
	t.Run("each way the catalogues part is reported", func(t *testing.T) {
		without := func(key string) map[string]string {
			out := map[string]string{}
			for k, v := range mirrored {
				if k != key {
					out[k] = v
				}
			}
			return out
		}
		with := func(key, tool string) map[string]string {
			out := without(key)
			out[key] = tool
			return out
		}
		scopes := func(tool string, scope model.Scope) map[string]model.Scope {
			out := map[string]model.Scope{}
			for k, v := range mcpserver.ToolScopes {
				out[k] = v
			}
			out[tool] = scope
			return out
		}
		tests := []struct {
			name       string
			mirrors    map[string]string
			registered []string
			scopes     map[string]model.Scope
			want       string
		}{
			{"a route in neither column", without("DELETE /api/checks/{id}"), registered, mcpserver.ToolScopes,
				"route DELETE /api/checks/{id} has no tool and is not an exception"},
			{"a tool name that is not registered", with("DELETE /api/checks/{id}", "delete_czech"), registered,
				mcpserver.ToolScopes, "maps to delete_czech, which is not registered"},
			{"a tool whose scope differs from its route's", mirrored, registered,
				scopes("resolved_variables", model.ScopeRead), "its tool resolved_variables is read"},
			{"a registered tool no route maps to", mirrored, append([]string{"surplus_tool"}, registered...),
				mcpserver.ToolScopes, "tool surplus_tool mirrors no route"},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				problems := parityProblems(routes, tc.mirrors, exceptions, tc.registered, tc.scopes)
				if !strings.Contains(strings.Join(problems, "\n"), tc.want) {
					t.Errorf("problems = %q, want one containing %q", problems, tc.want)
				}
			})
		}
	})
}

// argsFor builds arguments that satisfy a tool's input schema and name nothing
// that exists, by giving every required property a value of its type.
func argsFor(t *testing.T, schema any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var s struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	args := map[string]any{}
	for _, name := range s.Required {
		kind := s.Properties[name].Type
		if list, ok := kind.([]any); ok && len(list) > 0 {
			kind = list[0]
			for _, k := range list {
				if k != "null" {
					kind = k
				}
			}
		}
		switch kind {
		case "integer", "number":
			args[name] = 999999
		case "boolean":
			args[name] = false
		case "array":
			args[name] = []any{}
		case "object":
			args[name] = map[string]any{}
		default:
			args[name] = "does-not-exist"
		}
	}
	return args
}

// TestEveryActToolRefusesAReadOnlyToken calls every tool the scope table marks
// act with a token that only reads and arguments naming nothing that exists:
// each is refused for the scope before anything is looked up.
func TestEveryActToolRefusesAReadOnlyToken(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	acts := 0
	for _, tool := range res.Tools {
		if mcpserver.ToolScopes[tool.Name] != model.ScopeAct {
			continue
		}
		acts++
		t.Run(tool.Name, func(t *testing.T) {
			got := callTool(t, cs, tool.Name, argsFor(t, tool.InputSchema))
			if !got.IsError {
				t.Fatalf("IsError = false, want the act scope refused")
			}
			if text := contentText(t, got); text != "forbidden: token lacks act scope" {
				t.Errorf("content = %q, want %q", text, "forbidden: token lacks act scope")
			}
		})
	}
	if acts < 60 {
		t.Errorf("only %d act tools were walked, want every one of them", acts)
	}
}

// TestToolInputsAreTheTablesInputs checks every tool's input schema against
// the property names the mcp spec's table gives it, held in testdata.
func TestToolInputsAreTheTablesInputs(t *testing.T) {
	raw, err := os.ReadFile("testdata/tool_inputs.json")
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	var want map[string][]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("decode testdata: %v", err)
	}
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(res.Tools) != len(want) {
		t.Errorf("the server registers %d tools, the table has %d", len(res.Tools), len(want))
	}
	for _, tool := range res.Tools {
		t.Run(tool.Name, func(t *testing.T) {
			expected, ok := want[tool.Name]
			if !ok {
				t.Fatalf("no row in the table")
			}
			schema, _ := json.Marshal(tool.InputSchema)
			var s struct {
				Properties map[string]any `json:"properties"`
			}
			_ = json.Unmarshal(schema, &s)
			var got []string
			for name := range s.Properties {
				got = append(got, name)
			}
			sort.Strings(got)
			sort.Strings(expected)
			if strings.Join(got, ",") != strings.Join(expected, ",") {
				t.Errorf("input = %v, want %v", got, expected)
			}
		})
	}
}

// TestInstructionsSayEveryRouteHasATool reads the initialize result's
// instructions for the sentence that tells a model the catalogue is complete.
func TestInstructionsSayEveryRouteHasATool(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	got := cs.InitializeResult().Instructions
	for _, want := range []string{
		"Every API route a token may call has a tool",
		"requires the act scope",
		"event naming the caller",
		"refused: machinator only monitors",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions do not contain %q: %s", want, got)
		}
	}
}
