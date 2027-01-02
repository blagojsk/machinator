package hub

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestIngestStores(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.principal("")
	host := f.addHost(t, "web-1")

	r := report()
	r.Units = []model.Unit{unit("nginx.service", "active", "running")}
	r.Containers = []model.Container{container("api", containerRunning)}
	f.ingest(t, host, r)

	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventHostOnline {
		t.Fatalf("emitted %+v, want one host_online", events)
	}
	if want := "web-1 reported for the first time"; events[0].Message != want {
		t.Errorf("message = %q, want %q", events[0].Message, want)
	}

	got, err := f.ResolveHost(ctx, p, host.ID)
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if !got.Online || got.Info.Hostname != r.Host.Hostname {
		t.Errorf("host = %+v, want an online host carrying the reported info", got)
	}
	if got.Latest == nil || got.Latest.CPUPercent != r.Sample.CPUPercent {
		t.Errorf("latest sample = %+v, want the reported one", got.Latest)
	}
	// A sample that arrived without a time is stamped on the way in, so a
	// chart of it is not a row at the zero instant.
	if got.Latest != nil && !got.Latest.At.Equal(base) {
		t.Errorf("sample at %v, want %v", got.Latest.At, base)
	}

	units, err := f.Units(ctx, p, host.ID, "")
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if len(units) != 1 || units[0].Name != "nginx.service" {
		t.Errorf("units = %+v, want the reported one", units)
	}
	containers, err := f.Containers(ctx, p, host.ID, "")
	if err != nil {
		t.Fatalf("Containers: %v", err)
	}
	if len(containers) != 1 || containers[0].Name != "api" {
		t.Errorf("containers = %+v, want the reported one", containers)
	}
}

// TestIngestDiff walks a host through a sequence of reports and asserts which
// events each one produced. The first report of every sequence brings the host
// online, which is why host_online heads the first expectation.
func TestIngestDiff(t *testing.T) {
	failed := unit("nginx.service", unitFailed, "failed")
	active := unit("nginx.service", "active", "running")

	withUnits := func(units ...model.Unit) model.Report {
		r := report()
		r.Units = units
		return r
	}
	withContainers := func(containers ...model.Container) model.Report {
		r := report()
		r.Containers = containers
		return r
	}
	noSystemd := func() model.Report {
		r := report()
		r.Systemd = false
		return r
	}
	noDocker := func() model.Report {
		r := report()
		r.Docker = false
		return r
	}

	tests := []struct {
		name    string
		reports []model.Report
		want    [][]string
	}{
		{
			name:    "a first report brings the host online",
			reports: []model.Report{report()},
			want:    [][]string{{model.EventHostOnline}},
		},
		{
			name:    "a unit already failed on the first report is a failure",
			reports: []model.Report{withUnits(failed)},
			want:    [][]string{{model.EventHostOnline, model.EventUnitFailed}},
		},
		{
			name:    "a unit that stays failed says nothing more",
			reports: []model.Report{withUnits(failed), withUnits(failed), withUnits(failed)},
			want:    [][]string{{model.EventHostOnline, model.EventUnitFailed}, {}, {}},
		},
		{
			name:    "a unit that recovers says so",
			reports: []model.Report{withUnits(failed), withUnits(active)},
			want:    [][]string{{model.EventHostOnline, model.EventUnitFailed}, {model.EventUnitRecovered}},
		},
		{
			name:    "a failed unit that disappears counts as recovered",
			reports: []model.Report{withUnits(failed), withUnits()},
			want:    [][]string{{model.EventHostOnline, model.EventUnitFailed}, {model.EventUnitRecovered}},
		},
		{
			name:    "a host that loses systemd releases its failures",
			reports: []model.Report{withUnits(failed), noSystemd()},
			want:    [][]string{{model.EventHostOnline, model.EventUnitFailed}, {model.EventUnitRecovered}},
		},
		{
			name:    "a unit that was healthy and goes away says nothing",
			reports: []model.Report{withUnits(active), withUnits()},
			want:    [][]string{{model.EventHostOnline}, {}},
		},
		{
			name:    "a container that stops has exited",
			reports: []model.Report{withContainers(container("api", containerRunning)), withContainers(container("api", "exited"))},
			want:    [][]string{{model.EventHostOnline}, {model.EventContainerExited}},
		},
		{
			name: "a container that comes back has recovered",
			reports: []model.Report{
				withContainers(container("api", containerRunning)),
				withContainers(container("api", "exited")),
				withContainers(container("api", containerRunning)),
			},
			want: [][]string{
				{model.EventHostOnline},
				{model.EventContainerExited},
				{model.EventContainerRecovered},
			},
		},
		{
			name:    "a container first seen exited says nothing",
			reports: []model.Report{withContainers(container("api", "exited")), withContainers(container("api", "exited"))},
			want:    [][]string{{model.EventHostOnline}, {}},
		},
		{
			name: "an exited container that is removed counts as recovered",
			reports: []model.Report{
				withContainers(container("api", containerRunning)),
				withContainers(container("api", "exited")),
				withContainers(),
			},
			want: [][]string{
				{model.EventHostOnline},
				{model.EventContainerExited},
				{model.EventContainerRecovered},
			},
		},
		{
			name: "a running container that disappears has exited",
			reports: []model.Report{
				withContainers(container("api", containerRunning)),
				withContainers(),
			},
			want: [][]string{{model.EventHostOnline}, {model.EventContainerExited}},
		},
		{
			name:    "docker going away says nothing about a running container",
			reports: []model.Report{withContainers(container("api", containerRunning)), noDocker()},
			want:    [][]string{{model.EventHostOnline}, {}},
		},
		{
			name:    "docker going away still recovers an already exited container",
			reports: []model.Report{withContainers(container("api", "exited")), noDocker()},
			want:    [][]string{{model.EventHostOnline}, {model.EventContainerRecovered}},
		},
		{
			name:    "disk crossing the threshold and coming back",
			reports: []model.Report{withDisk(report(), 10), withDisk(report(), 95), withDisk(report(), 20)},
			want: [][]string{
				{model.EventHostOnline},
				{model.EventDiskHigh},
				{model.EventDiskNormal},
			},
		},
		{
			name:    "disk that is already full on the first report",
			reports: []model.Report{withDisk(report(), 95), withDisk(report(), 96), withDisk(report(), 99)},
			want:    [][]string{{model.EventHostOnline, model.EventDiskHigh}, {}, {}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.addHost(t, "web-1")
			for i, r := range tt.reports {
				f.ingest(t, host, r)
				if got := f.events.takeKinds(); !kindsEqual(got, tt.want[i]) {
					t.Errorf("report %d emitted %v, want %v", i, got, tt.want[i])
				}
				// Every report is a fresh moment, as it is on a real host.
				f.clock.advance(10 * time.Second)
			}
		})
	}
}

func TestIngestWithoutSystemdClearsUnits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	r := report()
	r.Units = []model.Unit{unit("nginx.service", "active", "running")}
	f.ingest(t, host, r)

	gone := report()
	gone.Systemd = false
	gone.Units = []model.Unit{unit("nginx.service", "active", "running")} // ignored: systemd is not there
	f.ingest(t, host, gone)

	units, err := f.Units(ctx, f.principal(""), host.ID, "")
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if len(units) != 0 {
		t.Errorf("units = %+v, want none once the host has no systemd", units)
	}
}

func TestIngestUnitsFailedLeavesUnitsAlone(t *testing.T) {
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	svc := notifying(t, st, c)
	host, _, err := org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	ctx := context.Background()

	r := report()
	r.Units = []model.Unit{unit("backup.timer", "failed", "missed"), unit("custom-backup.service", "failed", "failed")}
	if _, err := svc.Ingest(ctx, host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	failed := report()
	failed.UnitsFailed = true
	failed.Units = []model.Unit{}
	c.advance(10 * time.Second)
	if _, err := svc.Ingest(ctx, host, failed); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventUnitFailed, model.EventUnitFailed}) {
		t.Errorf("open alerts = %v, want both unit_failed alerts kept", got)
	}
	units, err := org.Units(ctx, host.ID, "failed")
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if len(units) != 2 || units[0].Name != "backup.timer" || units[1].Name != "custom-backup.service" {
		t.Errorf("failed units = %+v, want backup.timer and custom-backup.service kept", units)
	}
}

func TestIngestUnitsUnknownCarriesRowsForward(t *testing.T) {
	tests := []struct {
		name      string
		first     []model.Unit
		reported  []model.Unit
		unknown   []string
		wantOpen  []string
		wantUnits []string
	}{
		{"a named failed timer keeps its row and alert, a plain service still alerts",
			[]model.Unit{unit("backup.timer", "failed", "missed")}, nil,
			[]string{"backup.timer", "backup.service"},
			[]string{model.EventUnitFailed, model.EventUnitFailed}, []string{"backup.timer", "web.service"}},
		{"a plain service the report lacks and does not name is gone, and its alert resolves",
			[]model.Unit{unit("custom-backup.service", "failed", "failed")}, nil,
			[]string{"x.timer"},
			[]string{model.EventUnitFailed}, []string{"web.service"}},
		{"a name in both the units and units_unknown is one row",
			[]model.Unit{unit("backup.timer", "active", "waiting")},
			[]model.Unit{unit("backup.timer", "active", "waiting")},
			[]string{"backup.timer"},
			[]string{model.EventUnitFailed}, []string{"backup.timer", "web.service"}},
		{"a name with no previous row raises nothing",
			nil, nil, []string{"backup.timer", "backup.service"},
			[]string{model.EventUnitFailed}, []string{"web.service"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := storetest.Open(t)
			c := &clock{now: base}
			st.Clock = c.Now
			o, err := st.AddOrganization(context.Background(), "fixture")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			org := st.Org(o.ID)
			svc := notifying(t, st, c)
			host, _, err := org.AddHost(context.Background(), "web-1")
			if err != nil {
				t.Fatalf("AddHost: %v", err)
			}
			ctx := context.Background()
			r := report()
			r.Units = append([]model.Unit{unit("web.service", "active", "running")}, tt.first...)
			if _, err := svc.Ingest(ctx, host, r); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			next := report()
			next.Units = append([]model.Unit{unit("web.service", "failed", "failed")}, tt.reported...)
			next.UnitsUnknown = tt.unknown
			c.advance(10 * time.Second)
			if _, err := svc.Ingest(ctx, host, next); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
			if got := openKinds(t, org); !reflect.DeepEqual(got, tt.wantOpen) {
				t.Errorf("open alerts = %v, want %v", got, tt.wantOpen)
			}
			all, err := org.Units(ctx, host.ID, "")
			if err != nil {
				t.Fatalf("Units: %v", err)
			}
			var names []string
			for _, u := range all {
				names = append(names, u.Name)
			}
			if !reflect.DeepEqual(names, tt.wantUnits) {
				t.Errorf("units = %v, want %v", names, tt.wantUnits)
			}
		})
	}
}

func TestIngestContainersFailedLeavesContainersAlone(t *testing.T) {
	st := storetest.Open(t)
	c := &clock{now: base}
	st.Clock = c.Now
	o, err := st.AddOrganization(context.Background(), "fixture")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	org := st.Org(o.ID)
	svc := notifying(t, st, c)
	host, _, err := org.AddHost(context.Background(), "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	ctx := context.Background()

	r := report()
	r.Docker = true
	r.Containers = []model.Container{container("api", containerRunning)}
	if _, err := svc.Ingest(ctx, host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	r.Containers = []model.Container{container("api", "exited")}
	c.advance(10 * time.Second)
	if _, err := svc.Ingest(ctx, host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventContainerExited}) {
		t.Fatalf("open alerts = %v, want the container_exited alert", got)
	}

	failed := report()
	failed.Docker, failed.ContainersFailed = true, true
	failed.Containers = []model.Container{}
	failed.ContainerSamples = []model.ContainerSample{}
	c.advance(10 * time.Second)
	if _, err := svc.Ingest(ctx, host, failed); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if got := openKinds(t, org); !reflect.DeepEqual(got, []string{model.EventContainerExited}) {
		t.Errorf("open alerts = %v, want the container_exited alert kept", got)
	}
	containers, err := org.Containers(ctx, host.ID, "")
	if err != nil {
		t.Fatalf("Containers: %v", err)
	}
	if len(containers) != 1 || containers[0].Name != "api" {
		t.Errorf("containers = %+v, want api kept", containers)
	}
}

func TestIngestEventDetails(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")

	r := report()
	r.Units = []model.Unit{unit("nginx.service", unitFailed, "failed")}
	r.Containers = []model.Container{container("api", containerRunning)}
	r = withDisk(r, 95)
	f.ingest(t, host, r)

	next := report()
	next.Containers = []model.Container{container("api", "exited")}
	next.Sample.DiskTotal = r.Sample.DiskTotal
	next.Sample.DiskUsed = r.Sample.DiskUsed
	f.clock.advance(10 * time.Second)
	f.ingest(t, host, next)

	// The first report's events, then the second's: the unit failure has to
	// carry the sub state and the description, and the container's exit has to
	// carry Docker's own status text, because that is what an operator reads.
	events := f.events.take()
	byKind := make(map[string]model.Event, len(events))
	for _, e := range events {
		byKind[e.Kind] = e
	}
	tests := []struct {
		kind        string
		subject     string
		severity    model.Severity
		wantInText  string
		wantHostSet bool
	}{
		{model.EventUnitFailed, "nginx.service", model.Critical, "A high performance web server", true},
		{model.EventDiskHigh, "/", model.Warning, "95.0%", true},
		{model.EventContainerExited, "api", model.Warning, "Exited (1) 5 seconds ago", true},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			e, ok := byKind[tt.kind]
			if !ok {
				t.Fatalf("no %s among %v", tt.kind, events)
			}
			if e.Subject != tt.subject {
				t.Errorf("subject = %q, want %q", e.Subject, tt.subject)
			}
			if e.Severity != tt.severity {
				t.Errorf("severity = %q, want %q", e.Severity, tt.severity)
			}
			if !strings.Contains(e.Message, tt.wantInText) {
				t.Errorf("message = %q, want it to mention %q", e.Message, tt.wantInText)
			}
			if tt.wantHostSet && e.HostID != host.ID {
				t.Errorf("host id = %q, want %q", e.HostID, host.ID)
			}
		})
	}
}

// withMount returns r with one extra entry in Sample.Mounts, this full.
func withMount(r model.Report, path string, percent float64) model.Report {
	const total = 100 << 30
	r.Sample.Mounts = append(r.Sample.Mounts, model.Mount{
		Path: path, FSType: "xfs", Total: total, Used: uint64(total * percent / 100),
	})
	return r
}

// TestIngestDiskPerMount drives a host with two mounts through reports that
// cross the threshold on one and not the other, and checks that each mount
// is diffed and alerted independently, by its own path.
func TestIngestDiskPerMount(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")

	// Report 1: "/" healthy, "/data" already over the threshold.
	r1 := withMount(withDisk(report(), 10), "/data", 95)
	f.ingest(t, host, r1)
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventHostOnline, model.EventDiskHigh}) {
		t.Fatalf("report 1 emitted %v, want host_online and one disk_high (for /data only)", got)
	}

	// Report 2: "/" now crosses too; "/data" stays high and says nothing more.
	f.clock.advance(10 * time.Second)
	r2 := withMount(withDisk(report(), 92), "/data", 96)
	events := f.ingestEvents(t, host, r2)
	if len(events) != 1 || events[0].Kind != model.EventDiskHigh || events[0].Subject != "/" {
		t.Fatalf("report 2 emitted %+v, want one disk_high on \"/\"", events)
	}

	// Report 3: both recover.
	f.clock.advance(10 * time.Second)
	r3 := withMount(withDisk(report(), 20), "/data", 30)
	events = f.ingestEvents(t, host, r3)
	byPath := make(map[string]model.Event, len(events))
	for _, e := range events {
		if e.Kind == model.EventDiskNormal {
			byPath[e.Subject] = e
		}
	}
	if len(byPath) != 2 {
		t.Fatalf("report 3 emitted %+v, want disk_normal for both \"/\" and \"/data\"", events)
	}
	if _, ok := byPath["/"]; !ok {
		t.Error("no disk_normal for \"/\"")
	}
	if _, ok := byPath["/data"]; !ok {
		t.Error("no disk_normal for \"/data\"")
	}
}

// ingestEvents ingests r and returns the events it emitted, so a test can
// assert on more than just the kinds.
func (f *fixture) ingestEvents(t *testing.T, host model.Host, r model.Report) []model.Event {
	t.Helper()
	f.ingest(t, host, r)
	return f.events.take()
}

// withListeners returns r with the given listeners.
func withListeners(r model.Report, listeners ...model.Listener) model.Report {
	r.Listeners = listeners
	return r
}

// TestIngestDiffListeners walks a host through a sequence of reports and
// checks which listener_opened/listener_closed events each one produces.
// Unlike units and containers, there is no third state to hold steady in:
// every difference between two snapshots is exactly one event.
func TestIngestDiffListeners(t *testing.T) {
	nginx := model.Listener{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 100, Command: "nginx"}
	nginxMoved := model.Listener{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 200, Command: "nginx"}
	dns := model.Listener{Proto: "udp", Address: "127.0.0.1", Port: 53, PID: 0}

	tests := []struct {
		name    string
		reports []model.Report
		want    [][]string
	}{
		{
			name:    "a listener already present on the first report opens",
			reports: []model.Report{withListeners(report(), nginx)},
			want:    [][]string{{model.EventHostOnline, model.EventListenerOpened}},
		},
		{
			name: "a listener that stays says nothing more",
			reports: []model.Report{
				withListeners(report(), nginx),
				withListeners(report(), nginx),
			},
			want: [][]string{{model.EventHostOnline, model.EventListenerOpened}, {}},
		},
		{
			name: "a listener that disappears closes",
			reports: []model.Report{
				withListeners(report(), nginx),
				report(),
			},
			want: [][]string{{model.EventHostOnline, model.EventListenerOpened}, {model.EventListenerClosed}},
		},
		{
			name: "the same bind under a new pid is neither an open nor a close",
			reports: []model.Report{
				withListeners(report(), nginx),
				withListeners(report(), nginxMoved),
			},
			want: [][]string{{model.EventHostOnline, model.EventListenerOpened}, {}},
		},
		{
			name: "an unowned listener still opens and closes",
			reports: []model.Report{
				withListeners(report(), dns),
				report(),
			},
			want: [][]string{{model.EventHostOnline, model.EventListenerOpened}, {model.EventListenerClosed}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.addHost(t, "web-1")
			for i, r := range tt.reports {
				f.ingest(t, host, r)
				if got := f.events.takeKinds(); !kindsEqual(got, tt.want[i]) {
					t.Errorf("report %d emitted %v, want %v", i, got, tt.want[i])
				}
				f.clock.advance(10 * time.Second)
			}
		})
	}
}

// TestIngestListenerEventDetails checks the Subject and Message an opened
// listener's event carries: Subject is proto:port, per the hub spec's own
// example, and the message names the owning process when one is known.
func TestIngestListenerEventDetails(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")

	r := withListeners(report(), model.Listener{Proto: "tcp", Address: "0.0.0.0", Port: 443, PID: 100, Command: "nginx"})
	events := f.ingestEvents(t, host, r)

	var opened model.Event
	found := false
	for _, e := range events {
		if e.Kind == model.EventListenerOpened {
			opened, found = e, true
		}
	}
	if !found {
		t.Fatalf("no listener_opened among %+v", events)
	}
	if opened.Subject != "tcp:443" {
		t.Errorf("subject = %q, want %q", opened.Subject, "tcp:443")
	}
	if !strings.Contains(opened.Message, "nginx") || !strings.Contains(opened.Message, "100") {
		t.Errorf("message = %q, want it to name nginx and pid 100", opened.Message)
	}
	if opened.Severity != model.Info {
		t.Errorf("severity = %q, want info", opened.Severity)
	}
}

// TestIngestReplacesProcesses checks that a report's process inventory
// lands in the store, reachable through Processes -- and that it carries no
// event: a process inventory is not a state machine.
func TestIngestReplacesProcesses(t *testing.T) {
	f := newFixture(t)
	p := f.principal("")
	host := f.addHost(t, "web-1")

	r := report()
	r.Processes = []model.Process{{PID: 1, PPID: 0, User: "root", Command: "init", CPUPercent: 1.5, RSS: 4096}}
	events := f.ingestEvents(t, host, r)
	if !kindsEqual(eventKinds(events), []string{model.EventHostOnline}) {
		t.Fatalf("emitted %v, want only host_online", eventKinds(events))
	}

	got, err := f.Processes(context.Background(), p, host.ID)
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	if len(got) != 1 || got[0].PID != 1 || got[0].Command != "init" {
		t.Fatalf("Processes = %+v, want the reported one", got)
	}

	// A second report with no processes replaces the snapshot, whole.
	f.clock.advance(10 * time.Second)
	f.ingest(t, host, report())
	got, err = f.Processes(context.Background(), p, host.ID)
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Processes = %+v, want none", got)
	}
}

// eventKinds is takeKinds for a slice already taken, so a test that needs
// the events for something else too does not have to call take twice.
func eventKinds(events []model.Event) []string {
	kinds := make([]string, 0, len(events))
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

// TestIngestStoresContainerSamples checks that a report's ContainerSamples
// land in the store, reachable through ContainerMetrics -- the same path
// the API and MCP read.
func TestIngestStoresContainerSamples(t *testing.T) {
	f := newFixture(t)
	p := f.principal("")
	host := f.addHost(t, "web-1")

	r := report()
	r.Containers = []model.Container{container("api", containerRunning)}
	r.ContainerSamples = []model.ContainerSample{
		{ContainerID: "c0ffee", Name: "api", CPUPercent: 12.5, MemUsed: 1 << 20, MemLimit: 4 << 20},
	}
	f.ingest(t, host, r)

	got, _, err := f.ContainerMetrics(context.Background(), p, host.ID, "api", time.Time{}, 0)
	if err != nil {
		t.Fatalf("ContainerMetrics: %v", err)
	}
	if len(got) != 1 || got[0].CPUPercent != 12.5 {
		t.Fatalf("ContainerMetrics = %+v, want one sample at 12.5%% cpu", got)
	}
}

// TestIngestIgnoresAVerificationsScratchContainer covers what a real
// verification leaves behind on a host: a container that exists for the
// length of one command and is gone by the next report. Diffing it would
// raise container_exited every time a backup was verified, and open an alert
// with no container left ever to resolve it.
func TestIngestIgnoresAVerificationsScratchContainer(t *testing.T) {
	f := newFixture(t)
	host := f.online(t, "web-1")
	scratch := "machinator-verify-0a1b2c3d"

	running := report()
	verifying := container(scratch, containerRunning)
	verifying.ID = "5c4a7c4" // the helper's id is fixed; two containers need two
	running.Containers = []model.Container{container("api", containerRunning), verifying}
	f.ingest(t, host, running)
	f.events.take()

	// The verification finished and took its container away. The application
	// container is still reported, so this is not Docker itself going quiet.
	gone := report()
	gone.Containers = []model.Container{container("api", containerRunning)}
	f.ingest(t, host, gone)

	for _, e := range f.events.take() {
		if e.Subject == scratch {
			t.Errorf("a verification's scratch container raised %s: %s", e.Kind, e.Message)
		}
	}
}

// TestIngestAgentVersionChange checks that a report whose HostInfo carries a
// different AgentVersion than the last one emits agent_updated -- the
// report-side half of a self_update, the command-side half of which
// TestUpdateAgentRoundTrip covers.
func TestIngestAgentVersionChange(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")

	first := report()
	first.Host.AgentVersion = "v0.1.0"
	f.ingest(t, host, first)
	if got := f.events.takeKinds(); !kindsEqual(got, []string{model.EventHostOnline}) {
		t.Fatalf("first report emitted %v, want only host_online", got)
	}

	// Same version again: nothing to say.
	same := report()
	same.Host.AgentVersion = "v0.1.0"
	if got := f.ingestEvents(t, host, same); len(got) != 0 {
		t.Errorf("an unchanged version emitted %v, want nothing", got)
	}

	updated := report()
	updated.Host.AgentVersion = "v0.3.1"
	events := f.ingestEvents(t, host, updated)
	if len(events) != 1 || events[0].Kind != model.EventAgentUpdated || events[0].Severity != model.Info {
		t.Fatalf("emitted %+v, want one info agent_updated event", events)
	}
	if want := "web-1's agent updated from v0.1.0 to v0.3.1"; events[0].Message != want {
		t.Errorf("message = %q, want %q", events[0].Message, want)
	}

	// A report that arrives with the field blank says nothing either: there
	// is no "was" to compare the next report against, and inventing one
	// would risk a false agent_updated on the report right after.
	blank := report()
	blank.Host.AgentVersion = ""
	if got := f.ingestEvents(t, host, blank); len(got) != 0 {
		t.Errorf("a report with no AgentVersion emitted %v, want nothing", got)
	}
}

// TestIngestAgentVersionChangeSSHHostIsQuiet is the case a review caught:
// an SSH host's AgentVersion is the hub's own version, not an agent's, so a
// change there is the hub being upgraded -- every SSH host would otherwise
// report one on the same reload and each turn into a false "agent updated"
// for a self_update that never happened.
func TestIngestAgentVersionChangeSSHHostIsQuiet(t *testing.T) {
	f := newFixture(t)
	host := f.addSSHHost(t, "web-1")

	first := report()
	first.Host.AgentVersion = "v0.5.0" // the hub's own version at first contact
	f.ingest(t, host, first)
	f.events.take()

	upgraded := report()
	upgraded.Host.AgentVersion = "v0.6.0" // the hub was upgraded between reports
	if got := f.ingestEvents(t, host, upgraded); len(got) != 0 {
		t.Errorf("an SSH host's changed AgentVersion emitted %v, want nothing", got)
	}
}

// stackContainers is the two containers of the compose project "shop", with the states given for web and db.
func stackContainers(web, db string) []model.Container {
	c := func(name, service, state string) model.Container {
		x := container(name, state)
		x.ID = name + "-id"
		x.Labels = map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": service}
		return x
	}
	return []model.Container{c("shop-db-1", "db", db), c("shop-web-1", "web", web)}
}

// TestIngestStackEvents walks a host through sequences of reports of one compose project, through a real notifier,
// and asserts the events each report raised and how many stack_degraded alerts it left open.
func TestIngestStackEvents(t *testing.T) {
	const (
		degraded  = model.EventStackDegraded
		recovered = model.EventStackRecovered
		exited    = model.EventContainerExited
		back      = model.EventContainerRecovered
	)
	with := func(containers []model.Container) model.Report {
		r := report()
		r.Containers = containers
		return r
	}
	noDocker := func() model.Report {
		r := report()
		r.Docker = false
		return r
	}
	failedLookup := func() model.Report {
		r := report()
		r.ContainersFailed = true
		r.Containers = []model.Container{}
		return r
	}
	up := stackContainers("running", "running")
	dbDown := stackContainers("running", "exited")
	allDown := stackContainers("exited", "exited")
	type step struct {
		report   model.Report
		want     []string // the events after the report's host_online, in order
		wantOpen int      // open stack_degraded alerts afterwards
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"running to partial raises one stack_degraded beside the container's own event", []step{
			{with(up), nil, 0},
			{with(dbDown), []string{exited, degraded}, 1},
		}},
		{"partial to stopped raises no stack event", []step{
			{with(up), nil, 0},
			{with(dbDown), []string{exited, degraded}, 1},
			{with(allDown), []string{exited}, 1},
		}},
		{"back to running raises stack_recovered", []step{
			{with(up), nil, 0},
			{with(dbDown), []string{exited, degraded}, 1},
			{with(up), []string{back, recovered}, 0},
		}},
		{"a first report of a stopped stack raises nothing", []step{
			{with(allDown), nil, 0},
			{with(allDown), nil, 0},
		}},
		{"a stopped stack whose containers vanish raises stack_recovered", []step{
			{with(allDown), nil, 0},
			{with(nil), []string{back, back, recovered}, 0},
		}},
		{"a degraded stack that is pruned closes its alert", []step{
			{with(up), nil, 0},
			{with(allDown), []string{exited, exited, degraded}, 1},
			{with(nil), []string{back, back, recovered}, 0},
		}},
		{"a running stack that vanishes raises stack_degraded", []step{
			{with(up), nil, 0},
			{with(nil), []string{exited, exited, degraded}, 1},
		}},
		{"a project brought down and up again closes every alert it opened", []step{
			{with(up), nil, 0},
			{with(nil), []string{exited, exited, degraded}, 1},
			{with(up), []string{back, back, recovered}, 0},
		}},
		{"a first-seen running stack with no alert open raises nothing", []step{
			{with(up), nil, 0},
			{with(up), nil, 0},
		}},
		{"docker going away raises no stack event", []step{
			{with(up), nil, 0},
			{noDocker(), nil, 0},
		}},
		{"a failed container lookup raises none and keeps the snapshot", []step{
			{with(up), nil, 0},
			{failedLookup(), nil, 0},
			{with(dbDown), []string{exited, degraded}, 1},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			notifier, err := alert.New(f.st, alert.Config{Clock: f.clock.Now})
			if err != nil {
				t.Fatalf("alert.New: %v", err)
			}
			f.Service = New(f.st, Config{Clock: f.clock.Now}, &recordingNotifier{recorder: f.events, EventHandler: notifier})
			host := f.addHost(t, "web-1")
			f.ingest(t, host, report())
			f.events.take()
			for i, s := range tt.steps {
				f.ingest(t, host, s.report)
				got := f.events.takeKinds()
				if got == nil {
					got = []string{}
				}
				want := s.want
				if want == nil {
					want = []string{}
				}
				if !kindsEqual(got, want) {
					t.Errorf("step %d emitted %v, want %v", i, got, want)
				}
				open := 0
				for _, k := range openKinds(t, f.org) {
					if k == degraded {
						open++
					}
				}
				if open != s.wantOpen {
					t.Errorf("step %d left %d stack_degraded alerts open, want %d", i, open, s.wantOpen)
				}
				f.clock.advance(10 * time.Second)
			}
		})
	}
}

func TestIngestStackEventDetails(t *testing.T) {
	f := newFixture(t)
	host := f.addHost(t, "web-1")
	r := report()
	r.Containers = stackContainers("running", "running")
	f.ingest(t, host, r)
	f.events.take()
	r.Containers = stackContainers("exited", "exited")
	f.ingest(t, host, r)
	var degraded model.Event
	for _, e := range f.events.take() {
		if e.Kind == model.EventStackDegraded {
			degraded = e
		}
	}
	if degraded.Subject != "shop" || degraded.Severity != model.Warning || degraded.HostID != host.ID ||
		!strings.Contains(degraded.Message, "db, web not running") {
		t.Errorf("stack_degraded = %+v, want Subject shop, warning and the services named", degraded)
	}
	r.Containers = nil
	f.ingest(t, host, r)
	for _, e := range f.events.take() {
		if e.Kind == model.EventStackRecovered && (e.Severity != model.Info || !strings.Contains(e.Message, "was removed")) {
			t.Errorf("stack_recovered = %+v, want info saying it was removed", e)
		}
	}
}
