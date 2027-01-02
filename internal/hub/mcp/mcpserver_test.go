package mcpserver_test

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs. It lives
// here rather than in http_test.go because the two files share this package's
// one test binary and TestMain may only be declared once.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// fixture is a hub.Service over a real store on a fresh database, scoped to
// one organization. Every mcpserver test builds one and seeds it through the
// same Service the tools call, never through the store directly, so a seed is
// only ever as real as what an agent's report could produce.
type fixture struct {
	svc   *hub.Service
	st    *store.Store
	org   *store.OrgStore
	orgID string
	// routeSecret is the read token the API tests read routes with, made the
	// first time one is needed.
	routeSecret string
}

// newFixture opens a fresh database and builds a Service over it. tune lets a
// test shorten a timeout it means to reach, exactly as the broker tests in
// internal/hub do.
func newFixture(t *testing.T, tune ...func(*hub.Config)) *fixture {
	t.Helper()
	st, orgID, org := storetest.OrgFixture(t)
	var cfg hub.Config
	for _, f := range tune {
		f(&cfg)
	}
	return &fixture{svc: hub.New(st, cfg, nil), st: st, org: org, orgID: orgID}
}

// principal is a token of the fixture's organization, for building a server
// or for a call to Service that needs one but is not itself under test.
func (f *fixture) principal(name string, scopes ...model.Scope) model.Principal {
	return model.Principal{OrgID: f.orgID, Token: &model.Token{Name: name, Scopes: scopes}, Reach: model.ReachAll()}
}

// fakeAgent stands in for the agent on the other end of a command: it polls in
// a loop, answers every command it is handed with reply, and stops when the
// test cancels it.
//
// The loop is what makes it a stand-in. A poll comes back empty whenever its
// wait ran out before the tool call got as far as queueing, and the real
// poller goes straight back into the next request; a fake that stopped there
// would leave the tool waiting out the whole command timeout and report a hub
// that lost the command.
func fakeAgent(t *testing.T, svc *hub.Service, hostID string, reply func(model.Command) model.CommandResult) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			cmds, err := svc.WaitCommands(ctx, hostID, 2*time.Second)
			if err != nil {
				// Cancellation is how the test stops this loop, not a failure.
				if ctx.Err() == nil {
					t.Errorf("WaitCommands: %v", err)
				}
				return
			}
			for _, cmd := range cmds {
				if err := svc.CompleteCommand(ctx, hostID, reply(cmd)); err != nil {
					t.Errorf("CompleteCommand: %v", err)
				}
			}
		}
	}()
}

// seed reports one host into the fixture through Ingest — a failed unit, an
// exited container, and a sample — then adds a check with one failing
// result. It is the same shape [hub.Service.Ingest] gives every real host: a
// unit_failed and a container_exited event come out of it for free, which is
// what get_host and list_events read back.
func (f *fixture) seed(t *testing.T) model.Host {
	t.Helper()
	ctx := context.Background()

	host, _, err := f.org.AddHost(ctx, "web1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	report := model.Report{
		Host: model.HostInfo{
			Hostname: "web1.internal",
			OS:       "Ubuntu 24.04",
			Kernel:   "6.8.0",
			Arch:     "amd64",
			CPUs:     2,
			MemTotal: 4 << 30,
		},
		Sample: model.Sample{
			At:         time.Now(),
			CPUPercent: 12.5,
			MemUsed:    1 << 30,
			MemTotal:   4 << 30,
			DiskUsed:   10,
			DiskTotal:  100,
			Mounts: []model.Mount{
				{Path: "/", FSType: "ext4", Total: 100, Used: 10},
				{Path: "/data", FSType: "xfs", Total: 200, Used: 150},
			},
		},
		Systemd: true,
		Units: []model.Unit{
			{Name: "nginx.service", Description: "nginx", LoadState: "loaded", ActiveState: "failed", SubState: "failed"},
		},
		Docker: true,
		Containers: []model.Container{
			{ID: "abc123", Name: "web", Image: "nginx:1.27", State: "exited", Status: "Exited (1)", Created: time.Now()},
			{ID: "def456", Name: "billing", Image: "billing:1.0", State: "running", Status: "Up 1 hour", Created: time.Now(),
				Labels: map[string]string{"com.docker.compose.project": "billing"}},
		},
		ContainerSamples: []model.ContainerSample{
			{ContainerID: "abc123", Name: "web", At: time.Now(), CPUPercent: 5, MemUsed: 100, MemLimit: 400},
		},
		Processes: []model.Process{
			{PID: 100, PPID: 1, User: "www-data", Command: "nginx: master process", CPUPercent: 5, RSS: 8 << 20},
		},
		Listeners: []model.Listener{
			{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 100, Command: "nginx: master process"},
		},
		OSUpdates: &model.OSUpdates{
			Pending: new(7), Security: new(2), RebootPackages: []string{"linux-image-6.8.0-50-generic"}, CheckedAt: new(time.Now()),
		},
	}
	if _, err := f.svc.Ingest(ctx, host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	check, err := f.svc.AddCheck(ctx, f.principal("seed", model.ScopeAct), model.Check{
		Name: "home", URL: "https://example.com", IntervalSeconds: 30, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if err := f.org.AddCheckResult(ctx, model.CheckResult{
		CheckID: check.ID, At: time.Now(), OK: false, Status: 500, LatencyMS: 120, Error: "boom",
	}); err != nil {
		t.Fatalf("AddCheckResult: %v", err)
	}

	if _, err := f.svc.AddStatusPage(ctx, f.principal("tester", model.ScopeAct), model.StatusPage{
		Slug: "public", Title: "Public Status", Enabled: true, Checks: []int64{check.ID},
	}); err != nil {
		t.Fatalf("AddStatusPage: %v", err)
	}

	return host
}

// seedOther adds a host and a check in a second organization, so a test can
// assert that a token of the fixture's own organization reaches neither.
func (f *fixture) seedOther(t *testing.T) (model.Host, model.Check) {
	t.Helper()
	ctx := context.Background()
	otherOrg, err := f.st.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	other := f.st.Org(otherOrg.ID)
	host, _, err := other.AddHost(ctx, "web2")
	if err != nil {
		t.Fatalf("AddHost (other org): %v", err)
	}
	check, err := other.AddCheck(ctx, model.Check{
		Name: "b-check", URL: "https://example.com", IntervalSeconds: 30, TimeoutSeconds: 5, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddCheck (other org): %v", err)
	}
	return host, check
}

// connect wires an in-memory client to server, the pattern
// [mcp.NewInMemoryTransports] is for: no network, no goroutine leaks a test
// has to manage beyond the two Close calls it registers.
func connect(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	return connectWith(t, server, nil)
}

// legacyProtocol is what the hub's stateful HTTP handler negotiates with every
// client, a 2026-07-28 one included; an in-memory client otherwise speaks the
// newer protocol, whose subscriptions do not go through resources/subscribe.
var legacyProtocol = &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"}

// connectWith is connect with the client's handlers set, speaking the protocol
// the hub does.
func connectWith(t *testing.T, server *mcp.Server, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()

	// The server side connects first: a client initializes its session during
	// Connect, which needs a server already listening on the other end.
	ss, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "mcpserver-test", Version: "v0.0.0"}, opts)
	cs, err := client.Connect(ctx, clientTransport, legacyProtocol)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool invokes name with args and fails the test on a protocol-level
// error. A tool-level error — IsError true — is not a protocol error and
// comes back as an ordinary result, which is exactly what the caller wants
// to assert on.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	return res
}

// decode re-marshals a tool's StructuredContent and unmarshals it into out.
// StructuredContent arrives on the client as untyped JSON values; this is the
// one conversion every assertion in this file needs.
func decode[T any](t *testing.T, res *mcp.CallToolResult, out *T) {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("unmarshal structured content into %T: %v", out, err)
	}
}

// contentText reads the text of an IsError result's one content item, which
// is where AddTool's wrapper puts a plain error's message.
func contentText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatalf("no content")
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content[0] is %T, not *mcp.TextContent", res.Content[0])
	}
	return tc.Text
}

func TestListTools(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var got []string
	for _, tool := range res.Tools {
		got = append(got, tool.Name)
	}
	sort.Strings(got)

	want := []string{
		"add_snooze", "anomalies", "attach_tunnel", "backup_database", "check_results", "close_alert",
		"cloud_credential_options",
		"container_logs", "container_metrics", "create_alert_rule", "create_application", "create_channel",
		"create_check", "create_cleanup_schedule", "create_cloud_credential", "create_database",
		"create_environment", "create_git_source", "create_project", "create_registry", "create_route",
		"create_runbook", "create_status_page", "create_storage_target", "create_tunnel_credential",
		"delete_alert_rule", "delete_application", "delete_backup_schedule", "delete_channel", "delete_check",
		"delete_cleanup_schedule", "delete_cloud_credential", "delete_database", "delete_environment",
		"delete_git_source", "delete_project", "delete_registry", "delete_route", "delete_runbook",
		"delete_server", "delete_status_page", "delete_storage_target", "delete_tunnel_credential",
		"delete_variable", "deploy_application", "destroy_database", "detach_tunnel", "disable_unit", "enable_proxy",
		"enable_unit",
		"engine_metrics", "export_events", "fleet_overview", "get_alert_rule", "get_application", "get_application_settings",
		"get_backup_schedule", "get_cloud_server", "get_database", "get_deployment", "get_environment",
		"get_git_source", "get_host", "get_metrics", "get_organization", "get_project", "get_proxy", "get_runbook",
		"get_runbook_run", "get_stack", "grant_project_access", "import_variables", "incident_summary", "list_alert_rules", "list_alerts",
		"list_application_tasks",
		"list_applications", "list_backups", "list_channels", "list_checks", "list_cleanup",
		"list_cloud_credentials", "list_cloud_servers", "list_containers", "list_databases", "list_deployments",
		"list_discovered_applications", "list_domains", "list_engines", "list_environments", "list_events", "list_git_sources",
		"list_hosts", "list_listeners", "list_processes", "list_project_members", "list_projects", "list_registries", "list_releases",
		"list_routes", "list_runbook_runs", "list_runbooks", "list_snoozes", "list_stacks", "list_status_pages",
		"list_storage_targets", "list_tags", "list_tunnels", "list_units", "list_variables", "mount_metrics",
		"mount_usage", "provision_server", "reboot_server", "remove_domain", "remove_engine", "remove_snooze", "remove_tag", "resolved_variables",
		"restart_container", "restart_stack", "restart_unit", "restore_backup", "revoke_project_access", "rollback_application", "run_application_task",
		"run_cleanup", "set_application_settings", "set_backup_schedule", "set_domain", "set_engine", "set_tag", "set_variable",
		"start_container", "start_runbook", "start_stack", "start_unit", "status", "stop_container", "stop_stack",
		"stop_unit", "test_channel",
		"unit_logs", "update_agent", "update_application", "update_environment", "update_project",
		"update_runbook", "update_status_page", "verify_backup",
		"create_preview", "get_preview_settings", "list_previews", "remove_preview", "set_preview_settings",
	}
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("tools = %v, want %v", got, want)
	}
}

// TestReadTools drives every read-only tool through a real client and asserts
// on its decoded StructuredContent. One fixture and one connection serve the
// whole table: none of these calls touches the command broker, so there is
// nothing for one case to leave behind that the next would see.
func TestReadTools(t *testing.T) {
	// LogsTimeout is tuned down: incident_summary's host case reaches a log
	// command nobody answers, and the default 15s would make this table
	// slow for no reason none of its other cases need.
	f := newFixture(t, func(cfg *hub.Config) { cfg.LogsTimeout = 200 * time.Millisecond })
	host := f.seed(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name  string
		tool  string
		args  map[string]any
		check func(t *testing.T, res *mcp.CallToolResult)
	}{
		{
			name: "status",
			tool: "status",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got model.Status
				decode(t, res, &got)
				if got.Hosts != 1 || got.HostsOnline != 1 {
					t.Errorf("status = %+v, want 1 host online", got)
				}
				if got.UnitsFailed != 1 {
					t.Errorf("units_failed = %d, want 1", got.UnitsFailed)
				}
				if got.ContainersExited != 1 {
					t.Errorf("containers_exited = %d, want 1", got.ContainersExited)
				}
			},
		},
		{
			name: "list_hosts",
			tool: "list_hosts",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Host
				decode(t, res, &got)
				if len(got) != 1 || got[0].Name != host.Name || got[0].Mode != model.ModeAgent {
					t.Errorf("list_hosts = %+v, want one host named %q in mode %q", got, host.Name, model.ModeAgent)
				}
				if len(got) == 1 && (got[0].OSUpdates == nil || *got[0].OSUpdates.Security != 2) {
					t.Errorf("list_hosts os_updates = %+v, want security 2", got[0].OSUpdates)
				}
			},
		},
		{
			name: "get_host",
			tool: "get_host",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got struct {
					Host                   model.Host                    `json:"host"`
					FailedUnits            []model.Unit                  `json:"failed_units"`
					StoppedContainers      []model.Container             `json:"stopped_containers"`
					DiscoveredApplications []model.DiscoveredApplication `json:"discovered_applications"`
				}
				decode(t, res, &got)
				if got.Host.Name != host.Name || got.Host.Mode != model.ModeAgent {
					t.Errorf("host = %+v, want name %q in mode %q", got.Host, host.Name, model.ModeAgent)
				}
				if got.Host.OSUpdates == nil || *got.Host.OSUpdates.Security != 2 || *got.Host.OSUpdates.Pending != 7 {
					t.Errorf("host os_updates = %+v, want 7 pending and 2 security", got.Host.OSUpdates)
				}
				if len(got.FailedUnits) != 1 || got.FailedUnits[0].Name != "nginx.service" {
					t.Errorf("failed_units = %+v, want [nginx.service]", got.FailedUnits)
				}
				if len(got.StoppedContainers) != 1 || got.StoppedContainers[0].Name != "web" {
					t.Errorf("stopped_containers = %+v, want [web]", got.StoppedContainers)
				}
				if len(got.DiscoveredApplications) != 1 || got.DiscoveredApplications[0].Name != "billing" {
					t.Errorf("discovered_applications = %+v, want [billing]", got.DiscoveredApplications)
				}
			},
		},
		{
			name: "list_discovered_applications",
			tool: "list_discovered_applications",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.DiscoveredApplication
				decode(t, res, &got)
				if len(got) != 1 || got[0].Name != "billing" || got[0].Source != "compose" {
					t.Errorf("list_discovered_applications = %+v, want [billing, source compose]", got)
				}
				if len(got[0].Containers) != 1 || got[0].Containers[0].Name != "billing" {
					t.Errorf("list_discovered_applications[0].Containers = %+v, want [billing]", got[0].Containers)
				}
			},
		},
		{
			name: "get_metrics",
			tool: "get_metrics",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Sample
				decode(t, res, &got)
				if len(got) == 0 {
					t.Errorf("get_metrics returned no samples")
				}
				if text := contentText(t, res); !strings.Contains(text, "tier "+string(model.TierRaw)) {
					t.Errorf("get_metrics content = %q, want it to name tier %q", text, model.TierRaw)
				}
			},
		},
		{
			name: "mount_usage",
			tool: "mount_usage",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Mount
				decode(t, res, &got)
				if len(got) != 2 {
					t.Fatalf("mount_usage = %+v, want 2 mounts", got)
				}
				byPath := make(map[string]model.Mount, len(got))
				for _, m := range got {
					byPath[m.Path] = m
				}
				if m, ok := byPath["/data"]; !ok || m.Used != 150 {
					t.Errorf("mount_usage[/data] = %+v, ok=%v, want used 150", m, ok)
				}
			},
		},
		{
			name: "list_processes",
			tool: "list_processes",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Process
				decode(t, res, &got)
				if len(got) != 1 || got[0].PID != 100 || got[0].User != "www-data" {
					t.Errorf("list_processes = %+v, want the seeded process", got)
				}
			},
		},
		{
			name: "list_listeners",
			tool: "list_listeners",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Listener
				decode(t, res, &got)
				if len(got) != 1 || got[0].Port != 443 || got[0].PID != 100 {
					t.Errorf("list_listeners = %+v, want the seeded listener", got)
				}
			},
		},
		{
			name: "list_units filtered to failed",
			tool: "list_units",
			args: map[string]any{"host": host.Name, "state": "failed"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Unit
				decode(t, res, &got)
				if len(got) != 1 || got[0].Name != "nginx.service" {
					t.Errorf("list_units = %+v, want [nginx.service]", got)
				}
			},
		},
		{
			name: "list_containers filtered to exited",
			tool: "list_containers",
			args: map[string]any{"host": host.Name, "state": "exited"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []hub.ContainerStatus
				decode(t, res, &got)
				if len(got) != 1 || got[0].Name != "web" {
					t.Errorf("list_containers = %+v, want [web]", got)
				}
				if got[0].Latest == nil || got[0].Latest.CPUPercent != 5 {
					t.Errorf("list_containers[0].Latest = %+v, want cpu 5", got[0].Latest)
				}
			},
		},
		{
			name: "container_metrics",
			tool: "container_metrics",
			args: map[string]any{"host": host.Name, "container": "web"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.ContainerSample
				decode(t, res, &got)
				if len(got) == 0 || got[0].CPUPercent != 5 {
					t.Errorf("container_metrics = %+v, want at least one sample at cpu 5", got)
				}
				if text := contentText(t, res); !strings.Contains(text, "tier "+string(model.TierRaw)) {
					t.Errorf("container_metrics content = %q, want it to name tier %q", text, model.TierRaw)
				}
			},
		},
		{
			name: "list_events filtered by kind",
			tool: "list_events",
			args: map[string]any{"kind": "unit_failed"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.Event
				decode(t, res, &got)
				if len(got) == 0 {
					t.Fatalf("list_events returned nothing")
				}
				for _, e := range got {
					if e.Kind != "unit_failed" {
						t.Errorf("event kind = %q, want unit_failed", e.Kind)
					}
				}
			},
		},
		{
			name: "list_checks",
			tool: "list_checks",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []hub.CheckStatus
				decode(t, res, &got)
				if len(got) != 1 || got[0].Latest == nil || got[0].Latest.OK {
					t.Errorf("list_checks = %+v, want one down check", got)
				}
			},
		},
		{
			name: "check_results by name",
			tool: "check_results",
			args: map[string]any{"check": "home"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.CheckResult
				decode(t, res, &got)
				if len(got) != 1 || got[0].OK {
					t.Errorf("check_results = %+v, want one failing result", got)
				}
			},
		},
		{
			name: "list_status_pages",
			tool: "list_status_pages",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.StatusPage
				decode(t, res, &got)
				if len(got) != 1 || got[0].Slug != "public" {
					t.Errorf("list_status_pages = %+v, want one page named public", got)
				}
			},
		},
		{
			name: "fleet_overview",
			tool: "fleet_overview",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got hub.FleetOverview
				decode(t, res, &got)
				if got.Totals.Hosts != 1 || got.Totals.Online != 1 {
					t.Errorf("fleet_overview totals = %+v, want a fleet of one online host", got.Totals)
				}
				if len(got.Hosts) != 1 || got.Hosts[0].UnitsFailed != 1 || got.Hosts[0].ContainersDown != 1 {
					t.Errorf("fleet_overview hosts = %+v, want one with 1 failed unit and 1 down container", got.Hosts)
				}
			},
		},
		{
			name: "incident_summary for a host",
			tool: "incident_summary",
			args: map[string]any{"host": host.Name},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got hub.IncidentSummary
				decode(t, res, &got)
				if got.Subject.Kind != "host" || got.Subject.Name != host.Name {
					t.Errorf("incident_summary subject = %+v, want kind host named %q", got.Subject, host.Name)
				}
				if got.Metrics == nil {
					t.Error("incident_summary metrics = nil, want a metrics object for a host")
				}
			},
		},
		{
			name: "incident_summary for a check",
			tool: "incident_summary",
			args: map[string]any{"check": "home"},
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got hub.IncidentSummary
				decode(t, res, &got)
				if got.Subject.Kind != "check" || got.Subject.Name != "home" {
					t.Errorf("incident_summary subject = %+v, want kind check named home", got.Subject)
				}
				if got.Metrics != nil {
					t.Errorf("incident_summary metrics = %+v, want nil for a check", got.Metrics)
				}
			},
		},
		{
			name: "anomalies with no baseline history is empty",
			tool: "anomalies",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []hub.Anomaly
				decode(t, res, &got)
				if got == nil {
					t.Error("anomalies = nil, want an empty, non-nil slice")
				}
			},
		},
		{
			name: "list_alert_rules starts empty",
			tool: "list_alert_rules",
			check: func(t *testing.T, res *mcp.CallToolResult) {
				var got []model.AlertRule
				decode(t, res, &got)
				if got == nil || len(got) != 0 {
					t.Errorf("list_alert_rules = %+v, want an empty, non-nil slice", got)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if res.IsError {
				t.Fatalf("%s: IsError, content = %v", tt.tool, res.Content)
			}
			tt.check(t, res)
		})
	}
}

// TestToolErrors covers the two failures every host- or name-scoped tool can
// hit before it ever reaches the broker: a name model.ValidName refuses, and
// a host or check that does not resolve.
func TestToolErrors(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name     string
		tool     string
		args     map[string]any
		wantText string
	}{
		{
			name:     "unit_logs with a bad name",
			tool:     "unit_logs",
			args:     map[string]any{"host": host.Name, "unit": "not a valid unit!"},
			wantText: "invalid name",
		},
		{
			name:     "unit_logs with a bad since",
			tool:     "unit_logs",
			args:     map[string]any{"host": host.Name, "unit": "nginx.service", "since": "not a time"},
			wantText: "invalid since",
		},
		{
			name:     "get_host unknown",
			tool:     "get_host",
			args:     map[string]any{"host": "does-not-exist"},
			wantText: "not found:",
		},
		{
			name:     "incident_summary with neither host nor check",
			tool:     "incident_summary",
			wantText: "host or check is required",
		},
		{
			name:     "incident_summary with both host and check",
			tool:     "incident_summary",
			args:     map[string]any{"host": host.Name, "check": "home"},
			wantText: "host and check cannot both be given",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("%s: IsError = false, want true", tt.tool)
			}
			text := contentText(t, res)
			if !strings.Contains(text, tt.wantText) {
				t.Errorf("%s: content = %q, want it to contain %q", tt.tool, text, tt.wantText)
			}
		})
	}
}

// TestToolsRespectOrgBoundary checks the tenancy wall from the MCP side: a
// token of one organization calling a host- or check-scoped tool with
// another organization's host or check gets the same "not found" a tool sees
// for an id that never existed at all — never a hint that the resource is
// merely someone else's.
func TestToolsRespectOrgBoundary(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	otherHost, otherCheck := f.seedOther(t)

	server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"get_host", "get_host", map[string]any{"host": otherHost.Name}},
		{"get_metrics", "get_metrics", map[string]any{"host": otherHost.Name}},
		{"mount_usage", "mount_usage", map[string]any{"host": otherHost.Name}},
		{"list_processes", "list_processes", map[string]any{"host": otherHost.Name}},
		{"list_listeners", "list_listeners", map[string]any{"host": otherHost.Name}},
		{"list_units", "list_units", map[string]any{"host": otherHost.Name}},
		{"unit_logs", "unit_logs", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"restart_unit", "restart_unit", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"update_agent", "update_agent", map[string]any{"host": otherHost.Name, "version": "v0.3.1"}},
		{"list_containers", "list_containers", map[string]any{"host": otherHost.Name}},
		{"container_metrics", "container_metrics", map[string]any{"host": otherHost.Name, "container": "app"}},
		{"container_logs", "container_logs", map[string]any{"host": otherHost.Name, "container": "app"}},
		{"restart_container", "restart_container", map[string]any{"host": otherHost.Name, "container": "app"}},
		{"start_unit", "start_unit", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"stop_unit", "stop_unit", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"enable_unit", "enable_unit", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"disable_unit", "disable_unit", map[string]any{"host": otherHost.Name, "unit": "nginx.service"}},
		{"start_container", "start_container", map[string]any{"host": otherHost.Name, "container": "app"}},
		{"stop_container", "stop_container", map[string]any{"host": otherHost.Name, "container": "app"}},
		{"list_events", "list_events", map[string]any{"host": otherHost.Name}},
		{"list_cleanup", "list_cleanup", map[string]any{"host": otherHost.Name}},
		{"run_cleanup", "run_cleanup", map[string]any{"host": otherHost.Name, "kinds": []string{"images"}}},
		{"check_results", "check_results", map[string]any{"check": strconv.FormatInt(otherCheck.ID, 10)}},
		{"incident_summary by host", "incident_summary", map[string]any{"host": otherHost.Name}},
		{"incident_summary by check", "incident_summary", map[string]any{"check": strconv.FormatInt(otherCheck.ID, 10)}},
		{"anomalies", "anomalies", map[string]any{"host": otherHost.Name}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := callTool(t, cs, tt.tool, tt.args)
			if !res.IsError {
				t.Fatalf("%s: IsError = false, want true", tt.tool)
			}
			if text := contentText(t, res); !strings.Contains(text, "not found") {
				t.Errorf("%s: content = %q, want it to contain %q", tt.tool, text, "not found")
			}
		})
	}
}

// TestLogsForwardSinceAndMatch checks that unit_logs and container_logs pass
// since and match through to the command an agent receives, unchanged,
// alongside lines.
func TestLogsForwardSinceAndMatch(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)

	tests := []struct {
		name string
		tool string
		args map[string]any
		kind model.CommandKind
	}{
		{
			name: "unit_logs",
			tool: "unit_logs",
			args: map[string]any{"host": host.Name, "unit": "nginx.service", "lines": 10, "since": "30m", "match": "error"},
			kind: model.UnitLogs,
		},
		{
			name: "container_logs",
			tool: "container_logs",
			args: map[string]any{"host": host.Name, "container": "web", "lines": 10, "since": "30m", "match": "error"},
			kind: model.ContainerLogs,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen model.Command
			fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
				seen = cmd
				return model.CommandResult{ID: cmd.ID, OK: true, Output: "filtered", FinishedAt: time.Now()}
			})

			res := callTool(t, cs, tt.tool, tt.args)
			if res.IsError {
				t.Fatalf("%s: IsError, content = %v", tt.tool, res.Content)
			}
			var got model.CommandResult
			decode(t, res, &got)
			if !got.OK || got.Output != "filtered" {
				t.Errorf("%s result = %+v, want ok with %q", tt.tool, got, "filtered")
			}
			if seen.Kind != tt.kind || seen.Lines != 10 || seen.Since != "30m" || seen.Match != "error" {
				t.Errorf("%s: command = %+v, want kind=%s lines=10 since=30m match=error", tt.tool, seen, tt.kind)
			}
		})
	}
}

// TestRestartUnit covers the three outcomes restart_unit and restart_container
// share: a read-only token is refused before anything is queued, an act
// token queued against a host nobody is polling times out, and an act token
// with a poller on the other end gets the result back and leaves an action
// event naming the caller.
func TestRestartUnit(t *testing.T) {
	t.Run("forbidden without act scope", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)
		before, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}

		server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "restart_unit", map[string]any{"host": host.Name, "unit": "nginx.service"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q", text)
		}

		after, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(after) != len(before) {
			t.Errorf("action events: before %d, after %d; a forbidden call must not act", len(before), len(after))
		}
	})

	t.Run("times out when nobody is polling", func(t *testing.T) {
		f := newFixture(t, func(cfg *hub.Config) { cfg.CommandTimeout = 100 * time.Millisecond })
		host := f.seed(t)

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "restart_unit", map[string]any{"host": host.Name, "unit": "nginx.service"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "timed out waiting for the host" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("ok with an act token and a poller", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)

		fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
			return model.CommandResult{ID: cmd.ID, OK: true, Output: "restarted", FinishedAt: time.Now()}
		})

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "restart_unit", map[string]any{"host": host.Name, "unit": "nginx.service"})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got model.CommandResult
		decode(t, res, &got)
		if !got.OK || got.Output != "restarted" {
			t.Errorf("CommandResult = %+v, want ok with output %q", got, "restarted")
		}

		events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		var found bool
		for _, e := range events {
			if e.Actor == "actor" && e.Subject == "nginx.service" {
				found = true
			}
		}
		if !found {
			t.Errorf("no action event named actor %q for nginx.service; events = %+v", "actor", events)
		}
	})
}

// TestLifecycleTools covers the six lifecycle tools in the shape of TestRestartUnit: ok with a poller, a read-only
// token refused before anything else, a host in another organization, and a host that is not reporting.
func TestLifecycleTools(t *testing.T) {
	tools := []struct {
		name, field, target string
		kind                model.CommandKind
	}{
		{"start_unit", "unit", "nginx.service", model.StartUnit},
		{"stop_unit", "unit", "nginx.service", model.StopUnit},
		{"enable_unit", "unit", "nginx.service", model.EnableUnit},
		{"disable_unit", "unit", "nginx.service", model.DisableUnit},
		{"start_container", "container", "app", model.StartContainer},
		{"stop_container", "container", "app", model.StopContainer},
	}
	for _, tt := range tools {
		t.Run(tt.name+" ok", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			var ran model.Command
			fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
				ran = cmd
				return model.CommandResult{ID: cmd.ID, OK: true, Output: "from the agent", FinishedAt: time.Now()}
			})
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": host.Name, tt.field: tt.target})
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var got model.CommandResult
			decode(t, res, &got)
			if !got.OK || got.Output != "from the agent" {
				t.Errorf("CommandResult = %+v, want ok with the agent's output", got)
			}
			if ran.Kind != tt.kind || ran.Target != tt.target {
				t.Errorf("the agent was handed %s %q, want %s %q", ran.Kind, ran.Target, tt.kind, tt.target)
			}
			events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead),
				store.EventFilter{Kind: model.EventAction})
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			named := 0
			for _, e := range events {
				if e.Actor == "actor" && e.Subject == tt.target {
					named++
				}
			}
			if named != 1 {
				t.Errorf("action events = %+v, want one naming actor on %s", events, tt.target)
			}
		})
		t.Run(tt.name+" forbidden without act scope", func(t *testing.T) {
			f := newFixture(t)
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": "does-not-exist", tt.field: tt.target})
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); text != "forbidden: token lacks act scope" {
				t.Errorf("content = %q", text)
			}
		})
		t.Run(tt.name+" not reporting", func(t *testing.T) {
			f := newFixture(t)
			host := f.seed(t)
			if err := f.org.SetHostOnline(context.Background(), host.ID, false); err != nil {
				t.Fatalf("SetHostOnline: %v", err)
			}
			cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
			res := callTool(t, cs, tt.name, map[string]any{"host": host.Name, tt.field: tt.target})
			if !res.IsError {
				t.Fatalf("IsError = false, want true")
			}
			if text := contentText(t, res); text != "host unreachable: not reporting" {
				t.Errorf("content = %q", text)
			}
		})
	}
}

// TestLifecycleToolDescriptions pins what an AI operator reads before choosing between stop and disable.
func TestLifecycleToolDescriptions(t *testing.T) {
	f := newFixture(t)
	f.seed(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	descriptions := map[string]string{}
	for _, tool := range res.Tools {
		descriptions[tool.Name] = tool.Description
	}
	tests := []struct{ tool, want string }{
		{"stop_unit", "comes back at the next boot"},
		{"stop_unit", "disable_unit"},
		{"disable_unit", "keeps running"},
		{"disable_unit", "stop_unit"},
		{"enable_unit", "does not start the unit now"},
	}
	for _, tt := range tests {
		t.Run(tt.tool+" says "+tt.want, func(t *testing.T) {
			if !strings.Contains(descriptions[tt.tool], tt.want) {
				t.Errorf("description of %s = %q, want it to say %q", tt.tool, descriptions[tt.tool], tt.want)
			}
		})
	}
}

// TestGetOrganization drives the one tool that answers differently in the two
// modes but exists in both, so a client's catalogue never says which mode the
// hub it is talking to was started in.
func TestGetOrganization(t *testing.T) {
	tests := []struct {
		name          string
		hosted        bool
		wantHostLimit float64
		wantStatus    string
	}{
		{name: "self-hosted", hosted: false, wantHostLimit: 0, wantStatus: "none"},
		{name: "hosted", hosted: true, wantHostLimit: 2, wantStatus: "none"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, func(c *hub.Config) { c.Hosted = tc.hosted })
			f.seed(t)
			server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
			cs := connect(t, server)

			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_organization"})
			if err != nil {
				t.Fatalf("CallTool(get_organization): %v", err)
			}
			if res.IsError {
				t.Fatalf("get_organization: IsError, content = %v", res.Content)
			}
			got, ok := res.StructuredContent.(map[string]any)
			if !ok {
				t.Fatalf("StructuredContent = %T, want an object", res.StructuredContent)
			}
			if got["id"] != f.orgID || got["name"] != "fixture" {
				t.Errorf("id/name = %v/%v, want %s/fixture", got["id"], got["name"], f.orgID)
			}
			if got["plan_id"] != "free" {
				t.Errorf("plan_id = %v, want free", got["plan_id"])
			}
			if got["host_limit"] != tc.wantHostLimit {
				t.Errorf("host_limit = %v, want %v", got["host_limit"], tc.wantHostLimit)
			}
			if got["hosts_used"] != float64(1) {
				t.Errorf("hosts_used = %v, want 1", got["hosts_used"])
			}
			if got["subscription_status"] != tc.wantStatus {
				t.Errorf("subscription_status = %v, want %q", got["subscription_status"], tc.wantStatus)
			}
			if got["disabled"] != false {
				t.Errorf("disabled = %v, want false", got["disabled"])
			}
		})
	}
}

// TestCreateAndDeleteAlertRule covers create_alert_rule's act-scope refusal,
// its host resolution by name, list_alert_rules seeing what it created, the
// action event both act tools write, and delete_alert_rule's refusal for a
// read-only token.
func TestCreateAndDeleteAlertRule(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)

	reader := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	readerSession := connect(t, reader)
	res := callTool(t, readerSession, "create_alert_rule", map[string]any{
		"name": "high-cpu", "host": host.Name, "metric": "cpu_percent", "op": "gt", "threshold": 90, "severity": "warning",
	})
	if !res.IsError {
		t.Fatalf("create_alert_rule with a read-only token: IsError = false, want true")
	}
	if text := contentText(t, res); text != "forbidden: token lacks act scope" {
		t.Errorf("content = %q", text)
	}

	actor := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
	actorSession := connect(t, actor)
	res = callTool(t, actorSession, "create_alert_rule", map[string]any{
		"name": "high-cpu", "host": host.Name, "metric": "cpu_percent", "op": "gt", "threshold": 90, "severity": "warning",
	})
	if res.IsError {
		t.Fatalf("create_alert_rule: IsError, content = %v", res.Content)
	}
	var created model.AlertRule
	decode(t, res, &created)
	if created.HostID != host.ID || created.Name != "high-cpu" {
		t.Fatalf("created = %+v, want a rule named high-cpu on %q", created, host.ID)
	}

	list := callTool(t, readerSession, "list_alert_rules", nil)
	var rules []model.AlertRule
	decode(t, list, &rules)
	if len(rules) != 1 || rules[0].ID != created.ID {
		t.Fatalf("list_alert_rules = %+v, want the one just created", rules)
	}

	res = callTool(t, readerSession, "delete_alert_rule", map[string]any{"id": created.ID})
	if !res.IsError {
		t.Fatalf("delete_alert_rule with a read-only token: IsError = false, want true")
	}

	res = callTool(t, actorSession, "delete_alert_rule", map[string]any{"id": created.ID})
	if res.IsError {
		t.Fatalf("delete_alert_rule: IsError, content = %v", res.Content)
	}

	events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var actions int
	for _, e := range events {
		if e.Subject == "high-cpu" {
			actions++
		}
	}
	if actions != 2 {
		t.Errorf("action events naming high-cpu = %d, want 2 (created and removed)", actions)
	}
}

// TestListCleanup checks that list_cleanup returns a host's own schedule.
func TestListCleanup(t *testing.T) {
	f := newFixture(t)
	host := f.seed(t)
	created, err := f.svc.AddCleanupSchedule(context.Background(), f.principal("seed", model.ScopeAct), host,
		model.CleanupSchedule{Kinds: []model.PruneKind{model.PruneImages}, EveryHours: 24, Enabled: true})
	if err != nil {
		t.Fatalf("AddCleanupSchedule: %v", err)
	}

	server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
	cs := connect(t, server)
	res := callTool(t, cs, "list_cleanup", map[string]any{"host": host.Name})
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var got []model.CleanupSchedule
	decode(t, res, &got)
	if len(got) != 1 || got[0].ID != created.ID {
		t.Errorf("list_cleanup = %+v, want just %+v", got, created)
	}
}

// TestRunCleanup covers run_cleanup's own outcomes beside the ones it
// shares with restart_unit: a read-only token is refused before anything
// is queued, an unknown kind is refused before the broker too, an act
// token queued against a host nobody is polling times out, and an act
// token with a poller on the other end gets the result back and leaves a
// cleanup_ran event naming the caller.
func TestRunCleanup(t *testing.T) {
	t.Run("forbidden without act scope", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)
		server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "run_cleanup", map[string]any{"host": host.Name, "kinds": []string{"images"}})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("an unknown kind is refused before the broker", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)
		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "run_cleanup", map[string]any{"host": host.Name, "kinds": []string{"snapshots"}})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); !strings.Contains(text, "prune kind") {
			t.Errorf("content = %q, want it to mention a prune kind", text)
		}
	})

	t.Run("times out when nobody is polling", func(t *testing.T) {
		f := newFixture(t, func(cfg *hub.Config) { cfg.CommandTimeout = 100 * time.Millisecond })
		host := f.seed(t)
		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "run_cleanup", map[string]any{"host": host.Name, "kinds": []string{"images"}})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "timed out waiting for the host" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("ok with an act token and a poller", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)

		fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
			return model.CommandResult{ID: cmd.ID, OK: true, Output: "images: 100 bytes reclaimed", FinishedAt: time.Now()}
		})

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "run_cleanup", map[string]any{"host": host.Name, "kinds": []string{"images"}})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got model.CommandResult
		decode(t, res, &got)
		if !got.OK || got.Output != "images: 100 bytes reclaimed" {
			t.Errorf("CommandResult = %+v, want ok with the fake's output", got)
		}

		events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventCleanupRan})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		var found bool
		for _, e := range events {
			if e.Actor == "actor" {
				found = true
			}
		}
		if !found {
			t.Errorf("no cleanup_ran event named actor %q; events = %+v", "actor", events)
		}
	})
}

// TestUpdateAgent covers the same three outcomes TestRestartUnit does, for
// update_agent: forbidden without act, timed out with nobody polling, and ok
// with a poller on the other end, leaving an action event naming the caller.
func TestUpdateAgent(t *testing.T) {
	t.Run("forbidden without act scope", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)

		server := mcpserver.NewServer(f.svc, f.principal("reader", model.ScopeRead), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "update_agent", map[string]any{"host": host.Name, "version": "v0.3.1"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "forbidden: token lacks act scope" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("times out when nobody is polling", func(t *testing.T) {
		f := newFixture(t, func(cfg *hub.Config) { cfg.UpdateTimeout = 100 * time.Millisecond })
		host := f.seed(t)

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "update_agent", map[string]any{"host": host.Name, "version": "v0.3.1"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "timed out waiting for the host" {
			t.Errorf("content = %q", text)
		}
	})

	t.Run("ok with an act token and a poller", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)

		fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
			return model.CommandResult{ID: cmd.ID, OK: true, Output: "updated; restarting", FinishedAt: time.Now()}
		})

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "update_agent", map[string]any{"host": host.Name, "version": "v0.3.1"})
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var got model.CommandResult
		decode(t, res, &got)
		if !got.OK || got.Output != "updated; restarting" {
			t.Errorf("CommandResult = %+v, want ok with output %q", got, "updated; restarting")
		}

		events, err := f.svc.Events(context.Background(), f.principal("reader", model.ScopeRead), store.EventFilter{Kind: model.EventAction})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		var found bool
		for _, e := range events {
			if e.Actor == "actor" && e.Subject == "v0.3.1" {
				found = true
			}
		}
		if !found {
			t.Errorf("no action event named actor %q for v0.3.1; events = %+v", "actor", events)
		}
	})

	t.Run("invalid version is refused before anything is queued", func(t *testing.T) {
		f := newFixture(t)
		host := f.seed(t)

		server := mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil)
		cs := connect(t, server)
		res := callTool(t, cs, "update_agent", map[string]any{"host": host.Name, "version": "nginx.service; rm -rf /"})
		if !res.IsError {
			t.Fatalf("IsError = false, want true")
		}
		if text := contentText(t, res); text != "invalid version" {
			t.Errorf("content = %q, want %q", text, "invalid version")
		}
	})
}

// TestCreateAlertRuleEngineMetrics checks create_alert_rule takes an engine metric and refuses a cumulative counter
// with the sentence that says why.
func TestCreateAlertRuleEngineMetrics(t *testing.T) {
	f := newFixture(t)
	session := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	tests := []struct {
		metric string
		want   string // "" when the rule is created
	}{
		{"postgresql.connections_used_percent", ""},
		{"nginx.waiting", ""},
		{"nginx.requests", "a counter only rises"},
		{"postgresql.xact_commit", "a counter only rises"},
	}
	for _, tt := range tests {
		t.Run(tt.metric, func(t *testing.T) {
			res := callTool(t, session, "create_alert_rule", map[string]any{
				"name": "r-" + tt.metric, "metric": tt.metric, "op": "gt", "threshold": 1, "severity": "warning",
			})
			if tt.want == "" {
				if res.IsError {
					t.Fatalf("IsError, content = %v", res.Content)
				}
				return
			}
			if !res.IsError || !strings.Contains(contentText(t, res), tt.want) {
				t.Errorf("IsError = %v, content = %q, want an error saying %q", res.IsError, contentText(t, res), tt.want)
			}
		})
	}
}
