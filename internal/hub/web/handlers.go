package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// page carries what every template needs regardless of which page it is:
// which nav link is current, the version the footer shows, and who is looking
// at it -- the layout draws the organization switcher, the admin link and the
// sign-out button out of the last one. Every page's own data type embeds it,
// so those fields promote straight into the template's top-level dot.
//
// A status page leaves Viewer at its zero value: layout.html's nav is
// conditioned on .Viewer.User.ID, so a visitor reading a public status page
// by its slug sees no nav and no credentials it would otherwise dangle in
// front of them.
type page struct {
	Nav     string
	Version string
	Viewer  hub.Viewer
	// StreamID is the live stream this page is showing, and empty on every
	// page that is showing none. It goes into the one /ui/stream connection
	// the layout opens: that connection is what holds the stream open, so a
	// page watching a tail must not open a second one of its own.
	StreamID string
}

// StreamURL is where the layout's own live feed connects, carrying this
// page's stream when it has one.
func (p page) StreamURL() string {
	if p.StreamID == "" {
		return "/ui/stream"
	}
	return "/ui/stream?stream=" + url.QueryEscape(p.StreamID)
}

// newPage builds the page value every signed-in handler renders around: nav,
// version and viewer.
func (s *server) newPage(nav string, viewer hub.Viewer) page {
	return page{Nav: nav, Version: s.version, Viewer: viewer}
}

// render executes a page's template into a buffer before writing anything to
// w, so a template error becomes a clean 500 instead of a half-written page
// with an error message stapled to the end of it.
func (s *server) render(w http.ResponseWriter, name string, data any) {
	s.renderStatus(w, http.StatusOK, name, data)
}

// renderStatus is render for the one page that answers with something other
// than 200: the sign-in form, redrawn after a credential that did not work.
// The status has to be written after the content type and before the body,
// which is the reason this is a separate function rather than a WriteHeader
// at the call site.
func (s *server) renderStatus(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.templates[name].ExecuteTemplate(&buf, "layout", data); err != nil {
		s.log.Error("web: render template", "page", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		s.log.Error("web: write response", "page", name, "error", err)
	}
}

// serverError logs the real error and tells the visitor nothing beyond that
// it failed — CLAUDE.md's rule for the whole hub is that a page never leaks
// internals, and a store error can carry a file path or a driver's own text.
func (s *server) serverError(w http.ResponseWriter, err error) {
	// A refusal of the principal's own reach is the visitor's to read, not a failure of the hub.
	switch {
	case errors.Is(err, store.ErrNotFound):
		notFound(w, "page")
		return
	case errors.Is(err, hub.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	s.log.Error("web: service error", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// notFound answers a page or a JSON endpoint asked about something that does
// not exist — a host, most often.
func notFound(w http.ResponseWriter, subject string) {
	http.Error(w, subject+" not found", http.StatusNotFound)
}

// fleetPage is what "/" renders: the fleet summary tiles and the host table.
type fleetPage struct {
	page
	Status model.Status
	Hosts  []fleetHostRow
}

// fleetHostRow is one row of the fleet table, with every percentage and byte
// count already computed — the template only formats what this struct
// decided.
type fleetHostRow struct {
	Name     string
	Online   bool
	OS       string
	CPU      float64
	MemUsed  uint64
	MemTotal uint64
	MemPct   float64
	DiskPct  float64
	Load1    float64
	LastSeen time.Time
	// Applications is how many the host's page lists.
	Applications int
}

// newFleetHostRow reads a host's latest sample, if it has reported one yet. A
// host added a moment ago that has never reported has no Latest, and the row
// simply carries zeros — the online badge is what tells the two apart.
func newFleetHostRow(h model.Host) fleetHostRow {
	row := fleetHostRow{Name: h.Name, Online: h.Online, OS: h.Info.OS, LastSeen: h.LastSeen}
	if h.Latest != nil {
		row.CPU = h.Latest.CPUPercent
		row.MemUsed = h.Latest.MemUsed
		row.MemTotal = h.Latest.MemTotal
		row.MemPct = percentOf(h.Latest.MemUsed, h.Latest.MemTotal)
		row.DiskPct = percentOf(h.Latest.DiskUsed, h.Latest.DiskTotal)
		row.Load1 = h.Latest.Load1
	}
	return row
}

// handleFleet serves "/": the fleet summary and the host table.
func (s *server) handleFleet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	status, err := s.svc.Status(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	hosts, err := s.svc.ListHosts(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	applications, err := s.svc.ApplicationCounts(ctx, viewer.Principal(), hosts)
	if err != nil {
		s.serverError(w, err)
		return
	}
	rows := make([]fleetHostRow, 0, len(hosts))
	for _, h := range hosts {
		row := newFleetHostRow(h)
		row.Applications = applications[h.ID]
		rows = append(rows, row)
	}
	s.render(w, "fleet", fleetPage{
		page:   s.newPage("fleet", viewer),
		Status: status,
		Hosts:  rows,
	})
}

// hostPage is what "/hosts/{host}" renders: the host's header, the
// applications that run on it, its compose stacks, its units, containers, mounts,
// processes and listeners, and what the inline chart
// script needs in order to fetch metrics.
type hostPage struct {
	page
	Host         model.Host
	Applications []hostApplicationRow
	Stacks       []model.Stack
	Units        []model.Unit
	Containers   []hub.ContainerStatus
	Mounts       []mountRow
	Processes    []model.Process
	Listeners    []model.Listener
	Uptime       time.Duration
	HostParam    string // the path segment this page was reached by, escaped for reuse in a URL
	MetricsBase  string
	// Access is which containers' logs the viewer may read, by name.
	Access map[string]bool
}

// hostApplicationRow is one application running on this host, with its
// project's and environment's names already resolved -- the template only
// formats what this struct decided.
type hostApplicationRow struct {
	Name        string
	Project     string
	Environment string
	Kind        model.ApplicationKind
	Health      model.ApplicationHealth
	// Found is how a discovered application was found, and empty for one of a project.
	Found string
	// State is a discovered compose application's, and empty for every other.
	State model.StackState
	// Containers and Unit are what a discovered application runs as: the one or the other.
	Containers []model.Container
	Unit       *model.Unit
}

// discoveredRows are the rows of the applications that were discovered, which belong to no project.
func discoveredRows(found []model.DiscoveredApplication) []hostApplicationRow {
	rows := make([]hostApplicationRow, 0, len(found))
	for _, d := range found {
		rows = append(rows, hostApplicationRow{
			Name: d.Name, Environment: d.Environment, Health: d.Health, Found: d.Source, State: d.State,
			Containers: d.Containers, Unit: d.Unit,
		})
	}
	return rows
}

// mountRow is one row of the mounts table, with its percentage and whether
// it is at the alerting threshold already computed -- the template only
// formats what this struct decided.
type mountRow struct {
	Path    string
	FSType  string
	Used    uint64
	Total   uint64
	Percent float64
	High    bool // at or over the hub's own disk threshold, same test ingest uses to alert
}

// handleHost serves "/hosts/{host}": the header, the charts — populated by
// the inline script, not by this handler — and the units, containers and
// mounts tables, failed units first.
func (s *server) handleHost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	param := r.PathValue("host")
	host, err := s.svc.ResolveHost(ctx, viewer.Principal(), param)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}
	units, err := s.svc.Units(ctx, viewer.Principal(), host.ID, "")
	if err != nil {
		s.serverError(w, err)
		return
	}
	sortFailedFirst(units)
	containers, err := s.svc.Containers(ctx, viewer.Principal(), host.ID, "")
	if err != nil {
		s.serverError(w, err)
		return
	}
	rights, err := s.svc.ContainerAccess(ctx, viewer.Principal(), host, containers)
	if err != nil {
		s.serverError(w, err)
		return
	}
	access := make(map[string]bool, len(rights))
	for name, r := range rights {
		access[name] = r.Read
	}
	mounts, err := s.svc.MountUsage(ctx, viewer.Principal(), host.ID, time.Time{})
	if err != nil {
		s.serverError(w, err)
		return
	}
	apps, err := s.svc.ApplicationsOnHost(ctx, viewer.Principal(), host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	appRows, err := s.hostApplicationRows(ctx, viewer.Principal(), apps)
	if err != nil {
		s.serverError(w, err)
		return
	}
	discovered, err := s.svc.DiscoveredApplications(ctx, viewer.Principal(), host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	stacks, err := s.svc.Stacks(ctx, viewer.Principal(), host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	processes, err := s.svc.Processes(ctx, viewer.Principal(), host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	listeners, err := s.svc.Listeners(ctx, viewer.Principal(), host.ID)
	if err != nil {
		s.serverError(w, err)
		return
	}
	var uptime time.Duration
	if !host.Info.BootTime.IsZero() {
		uptime = time.Since(host.Info.BootTime)
	}
	escaped := url.PathEscape(param)
	s.render(w, "host", hostPage{
		page:         s.newPage("", viewer),
		Host:         host,
		Applications: append(appRows, discoveredRows(discovered)...),
		Stacks:       stacks,
		Units:        units,
		Containers:   containers,
		Mounts:       newMountRows(mounts, s.svc.DiskThreshold()),
		Processes:    processes,
		Listeners:    listeners,
		Uptime:       uptime,
		HostParam:    escaped,
		MetricsBase:  "/ui/hosts/" + escaped + "/metrics.json",
		Access:       access,
	})
}

// hostApplicationRows resolves each application's project and environment
// name, with the lookups behind it made once for the whole page.
func (s *server) hostApplicationRows(
	ctx context.Context, p model.Principal, apps []model.Application,
) ([]hostApplicationRow, error) {
	projects, err := s.svc.ListProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	environments, err := s.svc.ListEnvironments(ctx, p, "")
	if err != nil {
		return nil, err
	}
	projectNames := make(map[string]string, len(projects))
	for _, pr := range projects {
		projectNames[pr.ID] = pr.Name
	}
	envNames := make(map[string]string, len(environments))
	for _, e := range environments {
		envNames[e.ID] = e.Name
	}
	rows := make([]hostApplicationRow, 0, len(apps))
	for _, a := range apps {
		rows = append(rows, hostApplicationRow{
			Name:        a.Name,
			Project:     projectNames[a.ProjectID],
			Environment: envNames[a.EnvironmentID],
			Kind:        a.Kind,
			Health:      a.Health,
		})
	}
	return rows, nil
}

// newMountRows turns MountUsage's result into the rows the template shows,
// each with its percentage and whether that percentage is already at the
// hub's disk threshold.
func newMountRows(mounts []model.Mount, threshold float64) []mountRow {
	rows := make([]mountRow, 0, len(mounts))
	for _, m := range mounts {
		pct := percentOf(m.Used, m.Total)
		rows = append(rows, mountRow{
			Path: m.Path, FSType: m.FSType, Used: m.Used, Total: m.Total,
			Percent: pct, High: pct >= threshold,
		})
	}
	return rows
}

// sortFailedFirst reorders units so a failed one is the first thing an
// operator sees. It is stable, so units otherwise tie-break in the name
// order Units already returned them in.
func sortFailedFirst(units []model.Unit) {
	sort.SliceStable(units, func(i, j int) bool {
		return units[i].ActiveState == "failed" && units[j].ActiveState != "failed"
	})
}

// eventFilters is what the filter form on "/events" round-trips: the values
// a visitor typed, echoed back into the inputs and folded into the query
// string the live region polls.
type eventFilters struct {
	Host  string
	Kind  string
	Since string
}

// eventsPage is what "/events" renders.
type eventsPage struct {
	page
	Filters     eventFilters
	QueryString string
	Events      []eventRow
	Snoozes     []snoozeRow
}

// snoozeRow is one active snooze on "/events", with its host id resolved to a
// name and the alerts it holds as one line each. The page only shows them:
// adding or removing a snooze is the API, MCP and CLI's.
type snoozeRow struct {
	Level       model.SnoozeLevel
	Host        string
	Subject     string
	Mode        model.SnoozeMode
	Until       time.Time
	Reason      string
	MinSeverity model.Severity
	CreatedBy   string
	Held        []string
}

// eventRow is one row of the event table, with its host id already resolved
// to a name.
type eventRow struct {
	At       time.Time
	Severity model.Severity
	Host     string
	Kind     string
	Subject  string
	Message  string
	Actor    string
}

// defaultEventsWindow is what "/events" shows when since is empty or does
// not parse. A page read by a person falls back rather than failing; see
// handleMetricsJSON for the endpoint that has to be strict instead.
const defaultEventsWindow = "24h"

// noSuchHostID cannot equal a real host id — store.AddHost mints ids as hex,
// which never contains a NUL — so a host filter naming a host that does not
// exist reads as "match nothing" rather than "match every event".
const noSuchHostID = "\x00no-such-host"

// handleEvents serves "/events": the filter form and the event table, newest
// first.
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	q := r.URL.Query()
	hostFilter := strings.TrimSpace(q.Get("host"))
	kindFilter := strings.TrimSpace(q.Get("kind"))
	sinceFilter := strings.TrimSpace(q.Get("since"))
	if sinceFilter == "" {
		sinceFilter = defaultEventsWindow
	}
	since, err := hub.ParseSince(sinceFilter, time.Now())
	if err != nil {
		sinceFilter = defaultEventsWindow
		since, _ = hub.ParseSince(sinceFilter, time.Now())
	}

	filter := store.EventFilter{Kind: kindFilter, Since: since}
	if hostFilter != "" {
		h, err := s.svc.ResolveHost(ctx, viewer.Principal(), hostFilter)
		switch {
		case err == nil:
			filter.HostID = h.ID
		case errors.Is(err, store.ErrNotFound):
			filter.HostID = noSuchHostID
		default:
			s.serverError(w, err)
			return
		}
	}

	events, err := s.svc.Events(ctx, viewer.Principal(), filter)
	if err != nil {
		s.serverError(w, err)
		return
	}
	hosts, err := s.svc.ListHosts(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	names := make(map[string]string, len(hosts))
	for _, h := range hosts {
		names[h.ID] = h.Name
	}
	rows := make([]eventRow, 0, len(events))
	for _, e := range events {
		name := names[e.HostID]
		if name == "" {
			name = "-"
		}
		rows = append(rows, eventRow{
			At: e.At, Severity: e.Severity, Host: name,
			Kind: e.Kind, Subject: e.Subject, Message: e.Message, Actor: e.Actor,
		})
	}

	snoozes, err := s.svc.ListSnoozes(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	var snoozeRows []snoozeRow
	for _, sn := range snoozes {
		if !sn.Active {
			continue
		}
		row := snoozeRow{
			Level: sn.Level, Host: dashIfEmpty(names[sn.HostID]), Subject: dashIfEmpty(sn.Subject), Mode: sn.Mode,
			Until: sn.Until, Reason: sn.Reason, MinSeverity: sn.MinSeverity, CreatedBy: sn.CreatedBy,
		}
		for _, h := range sn.Held {
			row.Held = append(row.Held, fmt.Sprintf("%s %s on %s (%s)", h.Kind, dashIfEmpty(h.Subject),
				dashIfEmpty(names[h.HostID]), h.Severity))
		}
		snoozeRows = append(snoozeRows, row)
	}

	s.render(w, "events", eventsPage{
		page:        s.newPage("events", viewer),
		Filters:     eventFilters{Host: hostFilter, Kind: kindFilter, Since: sinceFilter},
		QueryString: eventsQuery(hostFilter, kindFilter, sinceFilter),
		Events:      rows,
		Snoozes:     snoozeRows,
	})
}

// dashIfEmpty is "-" for a blank cell, as the event table shows a missing host.
func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// eventsQuery is the query string the live region polls with, so a refresh
// keeps whatever filter is on screen. Since always carries a value: it is
// what defaulted or parsed, never blank.
func eventsQuery(host, kind, since string) string {
	v := url.Values{}
	if host != "" {
		v.Set("host", host)
	}
	if kind != "" {
		v.Set("kind", kind)
	}
	v.Set("since", since)
	return "?" + v.Encode()
}

// checksPage is what "/checks" renders.
type checksPage struct {
	page
	Checks      []hub.CheckStatus
	StatusPages []model.StatusPage
	AlertRules  []alertRuleRow
}

// alertRuleRow is one row of the rules table, with its host id already
// resolved to a name -- "every host" when the rule names none, the same
// convention eventRow follows for a host-scoped event.
type alertRuleRow struct {
	Name       string
	Host       string
	Metric     string
	Op         string
	Threshold  float64
	ForSeconds int
	Severity   model.Severity
	Enabled    bool
}

// handleChecks serves "/checks": every configured check with its latest
// probe, a link to each status page -- its editor is "/status-pages",
// linked from the nav, not from here -- and every threshold alert rule,
// read-only: creating one stays with the API, MCP and the CLI for now.
func (s *server) handleChecks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	checks, err := s.svc.Checks(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	pages, err := s.svc.ListStatusPages(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	rules, err := s.svc.ListAlertRules(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	hosts, err := s.svc.ListHosts(ctx, viewer.Principal())
	if err != nil {
		s.serverError(w, err)
		return
	}
	hostNames := make(map[string]string, len(hosts))
	for _, h := range hosts {
		hostNames[h.ID] = h.Name
	}
	ruleRows := make([]alertRuleRow, 0, len(rules))
	for _, rule := range rules {
		host := "every host"
		if rule.HostID != "" {
			if name, ok := hostNames[rule.HostID]; ok {
				host = name
			} else {
				host = "-"
			}
		}
		ruleRows = append(ruleRows, alertRuleRow{
			Name: rule.Name, Host: host, Metric: rule.Metric, Op: rule.Op,
			Threshold: rule.Threshold, ForSeconds: rule.ForSeconds, Severity: rule.Severity, Enabled: rule.Enabled,
		})
	}

	s.render(w, "checks", checksPage{
		page:        s.newPage("checks", viewer),
		Checks:      checks,
		StatusPages: pages,
		AlertRules:  ruleRows,
	})
}

// adminPage is what "/admin" renders: every organization on the hub and how
// many hosts each holds.
type adminPage struct {
	page
	Organizations []hub.OrganizationHosts
}

// handleAdmin serves "/admin", the platform operator's one page. A visitor
// who is not one is told the page does not exist rather than that they may
// not see it, which is the answer every resource that is not theirs gives.
func (s *server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	orgs, err := s.svc.AdminOrganizations(r.Context(), viewer)
	if err != nil {
		if errors.Is(err, hub.ErrForbidden) {
			notFound(w, "page")
			return
		}
		s.serverError(w, err)
		return
	}
	s.render(w, "admin", adminPage{
		page:          s.newPage("admin", viewer),
		Organizations: orgs,
	})
}

// projectsPage is what "/projects" renders: every project with its
// environments, their applications, and the tags attached at each level.
type projectsPage struct {
	page
	Projects []projectRow
}

// projectRow is one project and everything under it.
type projectRow struct {
	Name         string
	Description  string
	Tags         []string
	Environments []environmentRow
}

// environmentRow is one environment and its applications.
type environmentRow struct {
	Name         string
	Tags         []string
	Applications []applicationRow
}

// applicationRow is one application, with its hosts resolved to names and
// its tags already worked out -- the template only formats what this struct
// decided.
type applicationRow struct {
	Name   string
	Kind   model.ApplicationKind
	Health model.ApplicationHealth
	Hosts  []string
	Tags   []string
}

// handleProjects serves "/projects": every project, its environments, their
// applications, and each level's tags.
// Every list is read once for the whole page and then grouped in Go, so the
// page costs a handful of store calls whatever the number of projects,
// environments or applications on it -- never one per row.
func (s *server) handleProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	principal := viewer.Principal()

	projects, err := s.svc.ListProjects(ctx, principal)
	if err != nil {
		s.serverError(w, err)
		return
	}
	environments, err := s.svc.ListEnvironments(ctx, principal, "")
	if err != nil {
		s.serverError(w, err)
		return
	}
	applications, err := s.svc.ListApplications(ctx, principal, store.ApplicationFilter{})
	if err != nil {
		s.serverError(w, err)
		return
	}
	hosts, err := s.svc.ListHosts(ctx, principal)
	if err != nil {
		s.serverError(w, err)
		return
	}
	tags, err := s.svc.Tags(ctx, principal, store.TagFilter{})
	if err != nil {
		s.serverError(w, err)
		return
	}
	hostNames := make(map[string]string, len(hosts))
	for _, h := range hosts {
		hostNames[h.ID] = h.Name
	}
	tagsByTarget := groupTags(tags)
	environmentsByProject := make(map[string][]model.Environment, len(projects))
	for _, e := range environments {
		environmentsByProject[e.ProjectID] = append(environmentsByProject[e.ProjectID], e)
	}
	applicationsByEnvironment := make(map[string][]model.Application, len(environments))
	for _, a := range applications {
		applicationsByEnvironment[a.EnvironmentID] = append(applicationsByEnvironment[a.EnvironmentID], a)
	}

	rows := make([]projectRow, 0, len(projects))
	for _, project := range projects {
		envs := environmentsByProject[project.ID]
		envRows := make([]environmentRow, 0, len(envs))
		for _, env := range envs {
			apps := applicationsByEnvironment[env.ID]
			appRows := make([]applicationRow, 0, len(apps))
			for _, app := range apps {
				appRows = append(appRows, applicationRow{
					Name:   app.Name,
					Kind:   app.Kind,
					Health: app.Health,
					Hosts:  hostNamesOf(app.Hosts, hostNames),
					Tags:   tagsByTarget[tagKey{model.TagApplication, app.ID}],
				})
			}
			envRows = append(envRows, environmentRow{
				Name:         env.Name,
				Tags:         tagsByTarget[tagKey{model.TagEnvironment, env.ID}],
				Applications: appRows,
			})
		}
		rows = append(rows, projectRow{
			Name:         project.Name,
			Description:  project.Description,
			Tags:         tagsByTarget[tagKey{model.TagProject, project.ID}],
			Environments: envRows,
		})
	}

	s.render(w, "projects", projectsPage{
		page:     s.newPage("projects", viewer),
		Projects: rows,
	})
}

// tagKey is what a tag is attached to: a kind and the target id.
type tagKey struct {
	kind model.TagKind
	id   string
}

// groupTags buckets every tag Tags returned by its target, so a row's tags
// are a map lookup rather than a call of their own.
func groupTags(tags []model.Tag) map[tagKey][]string {
	out := make(map[tagKey][]string, len(tags))
	for _, t := range tags {
		key := tagKey{t.Kind, t.TargetID}
		out[key] = append(out[key], t.Tag)
	}
	return out
}

// hostNamesOf resolves an application's host ids to names, from the one host
// list the page already read rather than a lookup per application, skipping
// an id that names no host on it.
func hostNamesOf(ids []string, names map[string]string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if name, ok := names[id]; ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// sessionsPage is what "/settings/sessions" renders: every session this
// visitor currently holds, and the button that ends them all.
type sessionsPage struct {
	page
	Sessions []store.Session
}

// handleSessions serves "/settings/sessions": a signed-in user's own list of
// where they are signed in, and nobody else's -- Sessions is scoped to the
// viewer already resolved from the cookie, never a path or a query.
func (s *server) handleSessions(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	sessions, err := s.svc.Sessions(r.Context(), viewer)
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, "sessions", sessionsPage{
		page:     s.newPage("sessions", viewer),
		Sessions: sessions,
	})
}

// handleSignOutEverywhere serves "/settings/sessions/sign-out-everywhere":
// the dashboard's one write on the signed-in visitor's own data. It ends
// every session they hold, this one included, and sends them back to sign in
// fresh.
func (s *server) handleSignOutEverywhere(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	if err := s.svc.SignOutEverywhere(r.Context(), viewer); err != nil {
		s.serverError(w, err)
		return
	}
	clearCookie(w, r, sessionCookie)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// statusPageJSON is the body of "/status/{slug}.json": the same content
// "/status/{slug}" renders, shaped for a machine reading it instead of a
// browser.
type statusPageJSON struct {
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Operational bool                  `json:"operational"`
	Checks      []statusPageCheckJSON `json:"checks"`
}

// statusPageCheckJSON is one check's row in statusPageJSON.
type statusPageCheckJSON struct {
	Name      string              `json:"name"`
	Up        bool                `json:"up"`
	Known     bool                `json:"known"`
	Days      []statusPageDayJSON `json:"days"`
	Uptime30  float64             `json:"uptime_30d"`
	Uptime90  float64             `json:"uptime_90d"`
	LatencyMS int64               `json:"latency_ms"`
}

// statusPageDayJSON is one cell of a check's bar in statusPageJSON.
type statusPageDayJSON struct {
	Date   string `json:"date"` // RFC 3339, midnight UTC
	Status string `json:"status"`
}

// statusPagePage is what "/status/{slug}" renders: the same
// [hub.StatusPageView] the JSON sibling encodes, plus the slug it was asked
// for -- needed for the live region's own hx-get, since the view itself
// carries no path.
type statusPagePage struct {
	page
	Slug string
	hub.StatusPageView
}

// handleStatusPage serves both "/status/{slug}" and "/status/{slug}.json":
// {slug} is one path segment either way, so a request for the JSON sibling
// arrives with ".json" still on the end of it, and this is where the two are
// told apart. Both answer 404 for an unknown or a disabled slug -- a
// visitor is never told which -- and both carry the same short
// Cache-Control: the bar and the uptime figures move once a day at most,
// and thirty seconds is enough that a page linked from many places does not
// hit the store once per visitor.
func (s *server) handleStatusPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=30")
	slug := r.PathValue("slug")
	if trimmed, ok := strings.CutSuffix(slug, ".json"); ok {
		s.handleStatusPageJSON(w, r, trimmed)
		return
	}
	s.handleStatusPageHTML(w, r, slug)
}

func (s *server) handleStatusPageHTML(w http.ResponseWriter, r *http.Request, slug string) {
	view, err := s.svc.StatusPageView(r.Context(), slug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "status page")
			return
		}
		s.serverError(w, err)
		return
	}
	s.render(w, "statuspage", statusPagePage{
		page:           page{Version: s.version},
		Slug:           slug,
		StatusPageView: view,
	})
}

func (s *server) handleStatusPageJSON(w http.ResponseWriter, r *http.Request, slug string) {
	view, err := s.svc.StatusPageView(r.Context(), slug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			w.Header().Set("Content-Type", "application/json")
			writeJSONError(w, http.StatusNotFound, "status page not found")
			return
		}
		s.serverError(w, err)
		return
	}
	out := statusPageJSON{
		Title: view.Title, Description: view.Description, Operational: view.Operational,
		Checks: make([]statusPageCheckJSON, 0, len(view.Checks)),
	}
	for _, c := range view.Checks {
		days := make([]statusPageDayJSON, 0, len(c.Days))
		for _, d := range c.Days {
			days = append(days, statusPageDayJSON{Date: d.Date.Format(time.RFC3339), Status: d.Status})
		}
		out.Checks = append(out.Checks, statusPageCheckJSON{
			Name: c.Name, Up: c.Up, Known: c.Known, Days: days,
			Uptime30: c.Uptime30, Uptime90: c.Uptime90, LatencyMS: c.LatencyMS,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		s.log.Error("web: encode status page", "slug", slug, "error", err)
	}
}

// writeJSONError answers {"error": message} with status -- the one shape a
// caller reading /status/{slug}.json can rely on when the slug does not
// resolve, the same promise /api/* makes for its own 404s.
func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// metricsJSON is the body of "/ui/hosts/{host}/metrics.json" — the only JSON
// the dashboard uses, and never /api/*.
type metricsJSON struct {
	T    []int64   `json:"t"`
	CPU  []float64 `json:"cpu"`
	Mem  []float64 `json:"mem"`
	Disk []float64 `json:"disk"`
}

// defaultMetricsStep matches the 1h range's own step; the host template asks
// for it explicitly, but a caller that omits step gets the same answer.
const defaultMetricsStep = 60

// handleMetricsJSON serves the chart data a host's page fetches after it
// loads, and every 60 seconds after that. since and step follow the same
// rules as the API's, but this is not the API: it is read under the
// dashboard's own basic auth, never a bearer token, and a bad since or step
// is a 400, not a page that quietly falls back.
func (s *server) handleMetricsJSON(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer := viewerFrom(ctx)
	host, err := s.svc.ResolveHost(ctx, viewer.Principal(), r.PathValue("host"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound(w, "host")
			return
		}
		s.serverError(w, err)
		return
	}

	q := r.URL.Query()
	sinceParam := q.Get("since")
	if sinceParam == "" {
		sinceParam = "1h"
	}
	since, err := hub.ParseSince(sinceParam, time.Now())
	if err != nil {
		http.Error(w, "bad since", http.StatusBadRequest)
		return
	}

	step := defaultMetricsStep
	if raw := q.Get("step"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			http.Error(w, "bad step", http.StatusBadRequest)
			return
		}
		step = n
	}

	// The tier is not part of this response: the dashboard's charts ask for
	// 1h or 24h, always well inside the raw window, and metricsJSON's shape
	// is not a contract another package parses the way the API's is.
	samples, _, err := s.svc.Metrics(ctx, viewer.Principal(), host.ID, since, time.Duration(step)*time.Second)
	if err != nil {
		s.serverError(w, err)
		return
	}
	out := metricsJSON{
		T:    make([]int64, len(samples)),
		CPU:  make([]float64, len(samples)),
		Mem:  make([]float64, len(samples)),
		Disk: make([]float64, len(samples)),
	}
	for i, sm := range samples {
		out.T[i] = sm.At.Unix()
		out.CPU[i] = sm.CPUPercent
		out.Mem[i] = percentOf(sm.MemUsed, sm.MemTotal)
		out.Disk[i] = percentOf(sm.DiskUsed, sm.DiskTotal)
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		s.log.Error("web: encode metrics", "host", host.Name, "error", err)
	}
}
