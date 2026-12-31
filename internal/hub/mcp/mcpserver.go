// Package mcpserver serves machinator's fleet over the Model Context Protocol,
// on the official SDK. Every tool is thin over [hub.Service]: it decodes what
// the SDK has already parsed and validated, calls one Service method, and
// lets the SDK encode the result — parse, call, encode, and nothing else.
//
// The package is named mcpserver, not mcp, because the SDK already owns that
// import name; machinator needs a different one to import both.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

// instructions is the two or three sentences every connecting model reads
// before it sees a single tool. It is a system-prompt fragment, not
// documentation, which is why it says nothing get_host or list_events
// couldn't say for themselves — only the one thing that applies across all
// of them: restarts need a scope and leave a trace.
const instructions = "Machinator monitors a fleet of hosts: their systemd units, Docker containers, resource use, " +
	"and the events and checks the hub has recorded. Use the read tools to see what is running and what changed. " +
	"restart_unit, start_unit, stop_unit, enable_unit, disable_unit, restart_container, start_container, " +
	"stop_container, start_stack, stop_stack, restart_stack, set_engine, remove_engine, update_agent and " +
	"run_cleanup require the act " +
	"scope and always leave an " +
	"event naming the caller, so use them deliberately, not to poll for a process to come back up. " +
	"stop_unit leaves an enabled unit to start at the next boot; disable_unit leaves a running one running. " +
	"deploy_application and rollback_application take the same scope and answer before the work is done: " +
	"read the outcome with get_deployment rather than assuming the call that queued it said anything about " +
	"how it went. The same is true of create_database, backup_database, verify_backup and restore_backup, " +
	"which list_databases and list_backups are where to read; restore_backup replaces what a database " +
	"currently holds. There is no way to run a command on a host: run_application_task runs one of an " +
	"application's own stored tasks, whose argv list_application_tasks shows, inside that application's " +
	"container. A runbook is a plan of these same act operations, carried out in order and stopping at the " +
	"first failure; start_runbook usually answers with a run waiting for a person's approval, and nothing here " +
	"can approve one. add_snooze and remove_snooze, with the act scope, hold and release notifications, never " +
	"events: list_snoozes shows each snooze with the open alerts it is holding. list_alerts shows every open alert, " +
	"and close_alert, with the act scope, closes one whose problem is gone without the hub having seen it end. " +
	"deploy_application, rollback_application, create_database, backup_database, restore_backup, " +
	"provision_server and start_runbook still answer before the work is done and the outcome is read " +
	"afterwards, but a call that carries a progress token is told as the work moves and answers when it " +
	"ends or after 10 minutes. machinator://fleet, machinator://hosts/{host} and machinator://events are " +
	"read-only resources a client can read and subscribe to instead of polling a tool. " +
	"Every API route a token may call has a tool, and every tool that changes anything requires the act scope."

// NewServer builds an MCP server whose tools act on behalf of principal --
// one organization's token, and the scopes it carries. Read tools are always
// registered; act tools are registered too — a client sees every tool
// machinator has, never a shorter list because its token can't use all of
// them — but refuse at call time when the principal lacks [model.ScopeAct].
func NewServer(svc *hub.Service, principal model.Principal, version string, logger *slog.Logger) *mcp.Server {
	return NewServerWithOptions(svc, principal, version, logger, Options{})
}

// NewServerWithOptions is [NewServer] with the clock and the registry of
// subscribed sessions supplied by the caller.
func NewServerWithOptions(svc *hub.Service, principal model.Principal, version string, logger *slog.Logger,
	opts Options) *mcp.Server {
	t := &toolset{
		svc: svc, principal: principal, log: orDiscard(logger),
		clock: opts.Clock, feed: opts.Feed, registry: opts.Registry,
	}
	if t.clock == nil {
		t.clock = SystemClock{}
	}
	if t.feed == nil {
		t.feed = svc
	}
	if t.registry == nil {
		t.registry = NewRegistry(t.feed, t.clock)
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "machinator",
		Version: version,
	}, &mcp.ServerOptions{
		Instructions:       instructions,
		SubscribeHandler:   t.subscribe,
		UnsubscribeHandler: t.unsubscribe,
	})
	server.AddReceivingMiddleware(requestPrincipal)
	t.addResources(server)

	mcp.AddTool(server, &mcp.Tool{Name: "status", Description: descStatus}, t.status)
	mcp.AddTool(server, &mcp.Tool{Name: "list_hosts", Description: descListHosts}, t.listHosts)
	mcp.AddTool(server, &mcp.Tool{Name: "get_host", Description: descGetHost}, t.getHost)
	mcp.AddTool(server, &mcp.Tool{Name: "get_metrics", Description: descGetMetrics}, t.getMetrics)
	mcp.AddTool(server, &mcp.Tool{Name: "mount_usage", Description: descMountUsage}, t.mountUsage)
	mcp.AddTool(server, &mcp.Tool{Name: "list_processes", Description: descListProcesses}, t.listProcesses)
	mcp.AddTool(server, &mcp.Tool{Name: "list_listeners", Description: descListListeners}, t.listListeners)
	mcp.AddTool(server, &mcp.Tool{Name: "list_units", Description: descListUnits}, t.listUnits)
	mcp.AddTool(server, &mcp.Tool{Name: "unit_logs", Description: descUnitLogs}, t.unitLogs)
	mcp.AddTool(server, &mcp.Tool{Name: "restart_unit", Description: descRestartUnit}, t.restartUnit)
	mcp.AddTool(server, &mcp.Tool{Name: "start_unit", Description: descStartUnit}, t.startUnit)
	mcp.AddTool(server, &mcp.Tool{Name: "stop_unit", Description: descStopUnit}, t.stopUnit)
	mcp.AddTool(server, &mcp.Tool{Name: "enable_unit", Description: descEnableUnit}, t.enableUnit)
	mcp.AddTool(server, &mcp.Tool{Name: "disable_unit", Description: descDisableUnit}, t.disableUnit)
	mcp.AddTool(server, &mcp.Tool{Name: "list_containers", Description: descListContainers}, t.listContainers)
	mcp.AddTool(server, &mcp.Tool{Name: "list_discovered_applications", Description: descListDiscoveredApplications},
		t.listDiscoveredApplications)
	mcp.AddTool(server, &mcp.Tool{Name: "container_metrics", Description: descContainerMetrics}, t.containerMetrics)
	mcp.AddTool(server, &mcp.Tool{Name: "container_logs", Description: descContainerLogs}, t.containerLogs)
	mcp.AddTool(server, &mcp.Tool{Name: "restart_container", Description: descRestartContainer}, t.restartContainer)
	mcp.AddTool(server, &mcp.Tool{Name: "start_container", Description: descStartContainer}, t.startContainer)
	mcp.AddTool(server, &mcp.Tool{Name: "stop_container", Description: descStopContainer}, t.stopContainer)
	mcp.AddTool(server, &mcp.Tool{Name: "list_stacks", Description: descListStacks}, t.listStacks)
	mcp.AddTool(server, &mcp.Tool{Name: "get_stack", Description: descGetStack}, t.getStack)
	mcp.AddTool(server, &mcp.Tool{Name: "start_stack", Description: descStartStack}, t.startStack)
	mcp.AddTool(server, &mcp.Tool{Name: "stop_stack", Description: descStopStack}, t.stopStack)
	mcp.AddTool(server, &mcp.Tool{Name: "restart_stack", Description: descRestartStack}, t.restartStack)
	mcp.AddTool(server, &mcp.Tool{Name: "list_engines", Description: descListEngines}, t.listEngines)
	mcp.AddTool(server, &mcp.Tool{Name: "engine_metrics", Description: descEngineMetrics}, t.engineMetrics)
	mcp.AddTool(server, &mcp.Tool{Name: "set_engine", Description: descSetEngine}, t.setEngine)
	mcp.AddTool(server, &mcp.Tool{Name: "remove_engine", Description: descRemoveEngine}, t.removeEngine)
	mcp.AddTool(server, &mcp.Tool{Name: "update_agent", Description: descUpdateAgent}, t.updateAgent)
	mcp.AddTool(server, &mcp.Tool{Name: "list_events", Description: descListEvents}, t.listEvents)
	mcp.AddTool(server, &mcp.Tool{Name: "list_checks", Description: descListChecks}, t.listChecks)
	mcp.AddTool(server, &mcp.Tool{Name: "check_results", Description: descCheckResults}, t.checkResults)
	mcp.AddTool(server, &mcp.Tool{Name: "list_channels", Description: descListChannels}, t.listChannels)
	mcp.AddTool(server, &mcp.Tool{Name: "test_channel", Description: descTestChannel}, t.testChannel)
	mcp.AddTool(server, &mcp.Tool{Name: "list_status_pages", Description: descListStatusPages}, t.listStatusPages)
	mcp.AddTool(server, &mcp.Tool{Name: "list_cleanup", Description: descListCleanup}, t.listCleanup)
	mcp.AddTool(server, &mcp.Tool{Name: "run_cleanup", Description: descRunCleanup}, t.runCleanup)
	mcp.AddTool(server, &mcp.Tool{Name: "list_projects", Description: descListProjects}, t.listProjects)
	mcp.AddTool(server, &mcp.Tool{Name: "list_applications", Description: descListApplications}, t.listApplications)
	mcp.AddTool(server, &mcp.Tool{Name: "create_project", Description: descCreateProject}, t.createProject)
	mcp.AddTool(server, &mcp.Tool{Name: "create_application", Description: descCreateApplication}, t.createApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "list_git_sources", Description: descListGitSources}, t.listGitSources)
	mcp.AddTool(server, &mcp.Tool{Name: "create_git_source", Description: descCreateGitSource}, t.createGitSource)
	mcp.AddTool(server, &mcp.Tool{Name: "list_registries", Description: descListRegistries}, t.listRegistries)
	mcp.AddTool(server, &mcp.Tool{Name: "list_project_members", Description: descListProjectMembers}, t.listProjectMembers)
	mcp.AddTool(server, &mcp.Tool{Name: "grant_project_access", Description: descGrantProjectAccess}, t.grantProjectAccess)
	mcp.AddTool(server, &mcp.Tool{Name: "revoke_project_access", Description: descRevokeProjectAccess}, t.revokeProjectAccess)
	mcp.AddTool(server, &mcp.Tool{Name: "create_registry", Description: descCreateRegistry}, t.createRegistry)
	mcp.AddTool(server, &mcp.Tool{Name: "get_application_settings", Description: descGetApplicationSettings},
		t.getApplicationSettings)
	mcp.AddTool(server, &mcp.Tool{Name: "set_application_settings", Description: descSetApplicationSettings},
		t.setApplicationSettings)
	mcp.AddTool(server, &mcp.Tool{Name: "list_application_tasks", Description: descListApplicationTasks},
		t.listApplicationTasks)
	mcp.AddTool(server, &mcp.Tool{Name: "run_application_task", Description: descRunApplicationTask},
		t.runApplicationTask)
	mcp.AddTool(server, &mcp.Tool{Name: "list_variables", Description: descListVariables}, t.listVariables)
	mcp.AddTool(server, &mcp.Tool{Name: "set_variable", Description: descSetVariable}, t.setVariable)
	mcp.AddTool(server, &mcp.Tool{Name: "get_organization", Description: descGetOrganization}, t.getOrganization)
	mcp.AddTool(server, &mcp.Tool{Name: "list_cloud_servers", Description: descListCloudServers}, t.listCloudServers)
	mcp.AddTool(server, &mcp.Tool{Name: "provision_server", Description: descProvisionServer}, t.provisionServer)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_server", Description: descDeleteServer}, t.deleteServer)
	mcp.AddTool(server, &mcp.Tool{Name: "reboot_server", Description: descRebootServer}, t.rebootServer)
	mcp.AddTool(server, &mcp.Tool{Name: "deploy_application", Description: descDeployApplication}, t.deployApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "rollback_application", Description: descRollbackApplication}, t.rollbackApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "list_deployments", Description: descListDeployments}, t.listDeployments)
	mcp.AddTool(server, &mcp.Tool{Name: "get_deployment", Description: descGetDeployment}, t.getDeployment)
	mcp.AddTool(server, &mcp.Tool{Name: "list_previews", Description: descListPreviews}, t.listPreviews)
	mcp.AddTool(server, &mcp.Tool{Name: "get_preview_settings", Description: descGetPreviewSettings},
		t.getPreviewSettings)
	mcp.AddTool(server, &mcp.Tool{Name: "set_preview_settings", Description: descSetPreviewSettings},
		t.setPreviewSettings)
	mcp.AddTool(server, &mcp.Tool{Name: "create_preview", Description: descCreatePreview}, t.createPreview)
	mcp.AddTool(server, &mcp.Tool{Name: "remove_preview", Description: descRemovePreview}, t.removePreview)
	mcp.AddTool(server, &mcp.Tool{Name: "list_domains", Description: descListDomains}, t.listDomains)
	mcp.AddTool(server, &mcp.Tool{Name: "set_domain", Description: descSetDomain}, t.setDomain)
	mcp.AddTool(server, &mcp.Tool{Name: "remove_domain", Description: descRemoveDomain}, t.removeDomain)
	mcp.AddTool(server, &mcp.Tool{Name: "enable_proxy", Description: descEnableProxy}, t.enableProxy)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tunnels", Description: descListTunnels}, t.listTunnels)
	mcp.AddTool(server, &mcp.Tool{Name: "attach_tunnel", Description: descAttachTunnel}, t.attachTunnel)
	mcp.AddTool(server, &mcp.Tool{Name: "detach_tunnel", Description: descDetachTunnel}, t.detachTunnel)
	mcp.AddTool(server, &mcp.Tool{Name: "fleet_overview", Description: descFleetOverview}, t.fleetOverview)
	mcp.AddTool(server, &mcp.Tool{Name: "incident_summary", Description: descIncidentSummary}, t.incidentSummary)
	mcp.AddTool(server, &mcp.Tool{Name: "anomalies", Description: descAnomalies}, t.anomalies)
	mcp.AddTool(server, &mcp.Tool{Name: "list_alert_rules", Description: descListAlertRules}, t.listAlertRules)
	mcp.AddTool(server, &mcp.Tool{Name: "create_alert_rule", Description: descCreateAlertRule}, t.createAlertRule)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_alert_rule", Description: descDeleteAlertRule}, t.deleteAlertRule)
	mcp.AddTool(server, &mcp.Tool{Name: "list_databases", Description: descListDatabases}, t.listDatabases)
	mcp.AddTool(server, &mcp.Tool{Name: "list_backups", Description: descListBackups}, t.listBackups)
	mcp.AddTool(server, &mcp.Tool{Name: "create_database", Description: descCreateDatabase}, t.createDatabase)
	mcp.AddTool(server, &mcp.Tool{Name: "backup_database", Description: descBackupDatabase}, t.backupDatabase)
	mcp.AddTool(server, &mcp.Tool{Name: "verify_backup", Description: descVerifyBackup}, t.verifyBackup)
	mcp.AddTool(server, &mcp.Tool{Name: "restore_backup", Description: descRestoreBackup}, t.restoreBackup)
	mcp.AddTool(server, &mcp.Tool{Name: "list_runbooks", Description: descListRunbooks}, t.listRunbooks)
	mcp.AddTool(server, &mcp.Tool{Name: "create_runbook", Description: descCreateRunbook}, t.createRunbook)
	mcp.AddTool(server, &mcp.Tool{Name: "start_runbook", Description: descStartRunbook}, t.startRunbook)
	mcp.AddTool(server, &mcp.Tool{Name: "get_runbook_run", Description: descGetRunbookRun}, t.getRunbookRun)
	mcp.AddTool(server, &mcp.Tool{Name: "list_alerts", Description: descListAlerts}, t.listAlerts)
	mcp.AddTool(server, &mcp.Tool{Name: "close_alert", Description: descCloseAlert}, t.closeAlert)
	mcp.AddTool(server, &mcp.Tool{Name: "list_snoozes", Description: descListSnoozes}, t.listSnoozes)
	mcp.AddTool(server, &mcp.Tool{Name: "add_snooze", Description: descAddSnooze}, t.addSnooze)
	mcp.AddTool(server, &mcp.Tool{Name: "remove_snooze", Description: descRemoveSnooze}, t.removeSnooze)

	mcp.AddTool(server, &mcp.Tool{Name: "list_releases", Description: descListReleases},
		t.listReleases)
	mcp.AddTool(server, &mcp.Tool{Name: "mount_metrics", Description: descMountMetrics},
		t.mountMetrics)
	mcp.AddTool(server, &mcp.Tool{Name: "get_proxy", Description: descGetProxy},
		t.getProxy)
	mcp.AddTool(server, &mcp.Tool{Name: "export_events", Description: descExportEvents},
		t.exportEvents)
	mcp.AddTool(server, &mcp.Tool{Name: "create_check", Description: descCreateCheck},
		t.createCheck)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_check", Description: descDeleteCheck},
		t.deleteCheck)
	mcp.AddTool(server, &mcp.Tool{Name: "create_channel", Description: descCreateChannel},
		t.createChannel)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_channel", Description: descDeleteChannel},
		t.deleteChannel)
	mcp.AddTool(server, &mcp.Tool{Name: "list_routes", Description: descListRoutes},
		t.listRoutes)
	mcp.AddTool(server, &mcp.Tool{Name: "create_route", Description: descCreateRoute},
		t.createRoute)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_route", Description: descDeleteRoute},
		t.deleteRoute)
	mcp.AddTool(server, &mcp.Tool{Name: "create_status_page", Description: descCreateStatusPage},
		t.createStatusPage)
	mcp.AddTool(server, &mcp.Tool{Name: "update_status_page", Description: descUpdateStatusPage},
		t.updateStatusPage)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_status_page", Description: descDeleteStatusPage},
		t.deleteStatusPage)
	mcp.AddTool(server, &mcp.Tool{Name: "create_cleanup_schedule", Description: descCreateCleanupSchedule},
		t.createCleanupSchedule)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_cleanup_schedule", Description: descDeleteCleanupSchedule},
		t.deleteCleanupSchedule)
	mcp.AddTool(server, &mcp.Tool{Name: "get_project", Description: descGetProject},
		t.getProject)
	mcp.AddTool(server, &mcp.Tool{Name: "update_project", Description: descUpdateProject},
		t.updateProject)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_project", Description: descDeleteProject},
		t.deleteProject)
	mcp.AddTool(server, &mcp.Tool{Name: "list_environments", Description: descListEnvironments},
		t.listEnvironments)
	mcp.AddTool(server, &mcp.Tool{Name: "get_environment", Description: descGetEnvironment},
		t.getEnvironment)
	mcp.AddTool(server, &mcp.Tool{Name: "create_environment", Description: descCreateEnvironment},
		t.createEnvironment)
	mcp.AddTool(server, &mcp.Tool{Name: "update_environment", Description: descUpdateEnvironment},
		t.updateEnvironment)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_environment", Description: descDeleteEnvironment},
		t.deleteEnvironment)
	mcp.AddTool(server, &mcp.Tool{Name: "get_application", Description: descGetApplication},
		t.getApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "update_application", Description: descUpdateApplication},
		t.updateApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_application", Description: descDeleteApplication},
		t.deleteApplication)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_variable", Description: descDeleteVariable},
		t.deleteVariable)
	mcp.AddTool(server, &mcp.Tool{Name: "import_variables", Description: descImportVariables},
		t.importVariables)
	mcp.AddTool(server, &mcp.Tool{Name: "resolved_variables", Description: descResolvedVariables},
		t.resolvedVariables)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tags", Description: descListTags},
		t.listTags)
	mcp.AddTool(server, &mcp.Tool{Name: "set_tag", Description: descSetTag},
		t.setTag)
	mcp.AddTool(server, &mcp.Tool{Name: "remove_tag", Description: descRemoveTag},
		t.removeTag)
	mcp.AddTool(server, &mcp.Tool{Name: "get_alert_rule", Description: descGetAlertRule},
		t.getAlertRule)
	mcp.AddTool(server, &mcp.Tool{Name: "get_git_source", Description: descGetGitSource},
		t.getGitSource)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_git_source", Description: descDeleteGitSource},
		t.deleteGitSource)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_registry", Description: descDeleteRegistry},
		t.deleteRegistry)
	mcp.AddTool(server, &mcp.Tool{Name: "create_tunnel_credential", Description: descCreateTunnelCredential},
		t.createTunnelCredential)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_tunnel_credential", Description: descDeleteTunnelCredential},
		t.deleteTunnelCredential)
	mcp.AddTool(server, &mcp.Tool{Name: "get_database", Description: descGetDatabase},
		t.getDatabase)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_database", Description: descDeleteDatabase},
		t.deleteDatabase)
	mcp.AddTool(server, &mcp.Tool{Name: "destroy_database", Description: descDestroyDatabase},
		t.destroyDatabase)
	mcp.AddTool(server, &mcp.Tool{Name: "get_backup_schedule", Description: descGetBackupSchedule},
		t.getBackupSchedule)
	mcp.AddTool(server, &mcp.Tool{Name: "set_backup_schedule", Description: descSetBackupSchedule},
		t.setBackupSchedule)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_backup_schedule", Description: descDeleteBackupSchedule},
		t.deleteBackupSchedule)
	mcp.AddTool(server, &mcp.Tool{Name: "list_storage_targets", Description: descListStorageTargets},
		t.listStorageTargets)
	mcp.AddTool(server, &mcp.Tool{Name: "create_storage_target", Description: descCreateStorageTarget},
		t.createStorageTarget)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_storage_target", Description: descDeleteStorageTarget},
		t.deleteStorageTarget)
	mcp.AddTool(server, &mcp.Tool{Name: "list_cloud_credentials", Description: descListCloudCredentials},
		t.listCloudCredentials)
	mcp.AddTool(server, &mcp.Tool{Name: "create_cloud_credential", Description: descCreateCloudCredential},
		t.createCloudCredential)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_cloud_credential", Description: descDeleteCloudCredential},
		t.deleteCloudCredential)
	mcp.AddTool(server, &mcp.Tool{Name: "cloud_credential_options", Description: descCloudCredentialOptions},
		t.cloudCredentialOptions)
	mcp.AddTool(server, &mcp.Tool{Name: "get_cloud_server", Description: descGetCloudServer},
		t.getCloudServer)
	mcp.AddTool(server, &mcp.Tool{Name: "get_runbook", Description: descGetRunbook},
		t.getRunbook)
	mcp.AddTool(server, &mcp.Tool{Name: "update_runbook", Description: descUpdateRunbook},
		t.updateRunbook)
	mcp.AddTool(server, &mcp.Tool{Name: "delete_runbook", Description: descDeleteRunbook},
		t.deleteRunbook)
	mcp.AddTool(server, &mcp.Tool{Name: "list_runbook_runs", Description: descListRunbookRuns},
		t.listRunbookRuns)

	return server
}

// requestPrincipal puts the principal the transport authenticated for this
// request on the context its handler runs with, replacing whatever the session
// opened with.
func requestPrincipal(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
			if p, ok := extra.TokenInfo.Extra[principalExtraKey].(model.Principal); ok {
				ctx = withPrincipal(ctx, p)
			}
		}
		return next(ctx, method, req)
	}
}

// orDiscard is what a nil *slog.Logger becomes everywhere in this package: a
// logger that keeps every call site from a nil check of its own, and writes
// nowhere.
func orDiscard(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// bearerPrefix is what an Authorization header carrying a bearer credential
// starts with. A header using any other scheme, or none, is no credential at
// all as far as this package is concerned.
const bearerPrefix = "Bearer "

// Handler serves the endpoint over streamable HTTP. It authenticates the
// bearer token on every request with svc.AuthenticateToken — a request
// without one, or with one that does not resolve, gets a 401 with a JSON
// body and never reaches the SDK — and carries the principal it authenticated
// into the request the SDK serves, so every call of a session acts as the
// token presented with that call, and a session is served only to the token
// that opened it. Mount the result at /mcp.
func Handler(svc *hub.Service, version string, logger *slog.Logger) http.Handler {
	return HandlerWithOptions(svc, version, logger, Options{})
}

// HandlerWithOptions is [Handler] with the clock and the registry of
// subscribed sessions supplied by the caller.
func HandlerWithOptions(svc *hub.Service, version string, logger *slog.Logger, opts Options) http.Handler {
	logger = orDiscard(logger)
	if opts.Clock == nil {
		opts.Clock = SystemClock{}
	}
	if opts.Feed == nil {
		opts.Feed = svc
	}
	if opts.Registry == nil {
		opts.Registry = NewRegistry(opts.Feed, opts.Clock)
	}

	// The server is built when a session opens and serves every later request
	// on it, so it is given no principal: each call acts on the one the wrapper
	// below authenticated for that request, and one that arrives with none has
	// no scope at all.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return NewServerWithOptions(svc, model.Principal{}, version, logger, opts)
	}, nil)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeUnauthorized(w, opts.ResourceMetadataURL)
			return
		}
		principal, err := svc.AuthenticateToken(r.Context(), secret)
		if err != nil {
			if errors.Is(err, hub.ErrOrganizationDisabled) {
				// The token is fine and the organization has stopped paying:
				// the same 402 the API answers, in the same JSON shape, so a
				// client meets one refusal and not two.
				writeJSONStatus(w, http.StatusPaymentRequired, "subscription lapsed")
				return
			}
			writeUnauthorized(w, opts.ResourceMetadataURL)
			return
		}
		// The SDK keeps the first request's UserID with its session and refuses
		// a later request on it whose UserID differs, so a session belongs to the
		// token that opened it, whoever else holds a valid one.
		info := &auth.TokenInfo{
			UserID: strconv.FormatInt(principal.Token.ID, 10),
			Extra:  map[string]any{principalExtraKey: principal},
		}
		verified := auth.RequireBearerToken(func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
			return info, nil
		}, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})
		// A GET only waits for what the server may have to say, so it ends with the hub.
		if r.Method == http.MethodGet {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go func() {
				select {
				case <-svc.Stopping():
					cancel()
				case <-ctx.Done():
				}
			}()
			r = r.WithContext(ctx)
		}
		verified(mcpHandler).ServeHTTP(w, r)
	})
}

// bearerToken extracts the secret from a "Bearer <token>" Authorization
// header. Anything else — a missing header, a different scheme, empty
// whitespace after the prefix — reports false, which the caller reads as no
// credential presented rather than guessing at a malformed one.
func bearerToken(header string) (string, bool) {
	secret, ok := strings.CutPrefix(header, bearerPrefix)
	if !ok {
		return "", false
	}
	secret = strings.TrimSpace(secret)
	return secret, secret != ""
}

// writeUnauthorized answers the shape every unauthenticated request in
// machinator answers with: {"error": "..."}, and names where the protected resource metadata lives when it is known.
func writeUnauthorized(w http.ResponseWriter, resourceMetadataURL string) {
	if resourceMetadataURL != "" {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+resourceMetadataURL+`"`)
	}
	writeJSONStatus(w, http.StatusUnauthorized, "unauthorized")
}

// writeJSONStatus is the one error shape this endpoint answers in, which is
// the API's: {"error": ...} and a status, before the SDK is ever reached.
func writeJSONStatus(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// principalExtraKey is where the authenticated principal travels in the
// [auth.TokenInfo] the SDK hands every request of a session.
const principalExtraKey = "machinator.principal"

// principalContextKey carries the principal of the request being handled to
// the tool handler. It is a distinct, unexported type rather than a string so
// no other package can read or, worse, set this value on a context it did not
// build.
type principalContextKey struct{}

// withPrincipal attaches principal to ctx.
func withPrincipal(ctx context.Context, principal model.Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

// principalFromContext retrieves the principal withPrincipal attached, if any.
func principalFromContext(ctx context.Context) (model.Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(model.Principal)
	return principal, ok
}
