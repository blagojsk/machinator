package sshmode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/agent"
	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/alert"
	"github.com/blagojsk/machinator/internal/hub/sshmode/sshtest"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// TestMain makes a PostgreSQL server available before any test runs.
func TestMain(m *testing.M) {
	os.Exit(storetest.Main(m))
}

// settle is how long a test waits for the poller to get somewhere. It is a
// ceiling, not a delay: every wait below polls and returns as soon as what
// it is waiting for has happened.
const settle = 15 * time.Second

// TestRemoteBuildsTheAgentsReport drives the collectors over SSH and checks
// the report against the same fixture internal/collect asserts against
// locally. That the two agree is the whole claim SSH mode makes.
func TestRemoteBuildsTheAgentsReport(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	r := newRemote(connect(t, f, ""))
	if err := r.refresh(t.Context()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	report := agent.BuildReport(t.Context(), "v-test", r.collectors(nil), slog.New(slog.DiscardHandler))

	t.Run("host", func(t *testing.T) {
		if report.Host.Hostname != "web-1.example.net" {
			t.Errorf("Hostname = %q, want web-1.example.net", report.Host.Hostname)
		}
		if report.Host.OS != "Ubuntu 22.04.3 LTS" {
			t.Errorf("OS = %q, want Ubuntu 22.04.3 LTS", report.Host.OS)
		}
		if report.Host.Kernel != "6.8.0-45-generic" {
			t.Errorf("Kernel = %q, want 6.8.0-45-generic", report.Host.Kernel)
		}
		if report.Host.Arch != "arm64" {
			t.Errorf("Arch = %q, want arm64", report.Host.Arch)
		}
		if report.Host.CPUs != 1 {
			t.Errorf("CPUs = %d, want 1", report.Host.CPUs)
		}
		if want := uint64(fixtureMemTotalKB) * 1024; report.Host.MemTotal != want {
			t.Errorf("MemTotal = %d, want %d", report.Host.MemTotal, want)
		}
		if report.Host.AgentVersion != "v-test" {
			t.Errorf("AgentVersion = %q, want v-test", report.Host.AgentVersion)
		}
	})

	t.Run("sample", func(t *testing.T) {
		s := report.Sample
		if want := uint64(fixtureMemTotalKB-fixtureMemAvailKB) * 1024; s.MemUsed != want {
			t.Errorf("MemUsed = %d, want %d", s.MemUsed, want)
		}
		if s.Load1 != 0.52 || s.Load5 != 0.58 || s.Load15 != 0.59 {
			t.Errorf("load = %v/%v/%v, want 0.52/0.58/0.59", s.Load1, s.Load5, s.Load15)
		}
		if want := uint64(987654321 + 1000000); s.NetRx != want {
			t.Errorf("NetRx = %d, want %d -- every interface but lo", s.NetRx, want)
		}
		if want := uint64(fixtureRootKB) * 1024; s.DiskTotal != want {
			t.Errorf("DiskTotal = %d, want %d", s.DiskTotal, want)
		}
		if want := uint64(fixtureRootUsedKB) * 1024; s.DiskUsed != want {
			t.Errorf("DiskUsed = %d, want %d", s.DiskUsed, want)
		}
		var paths []string
		for _, m := range s.Mounts {
			paths = append(paths, m.Path)
		}
		want := []string{"/", "/data", "/mnt/backup", "/pool/data"}
		if !slices.Equal(paths, want) {
			t.Errorf("mounts = %v, want %v", paths, want)
		}
	})

	t.Run("listeners keep their owners", func(t *testing.T) {
		// The one part of a report that needs a symlink read per descriptor
		// locally and one `ls -l` remotely, so it is the part most likely to
		// differ between the two ways of reaching a host.
		byKey := make(map[string]model.Listener, len(report.Listeners))
		for _, l := range report.Listeners {
			byKey[l.Proto+" "+l.Address+" "+strconv.Itoa(l.Port)] = l
		}
		tests := []struct {
			key         string
			wantPID     int
			wantCommand string
		}{
			{"tcp 0.0.0.0 80", 1000, "nginx: master process /usr/sbin/nginx -g daemon off;"},
			{"tcp 127.0.0.1 8080", 3000, "/usr/local/bin/sidecar --port 8080"},
			{"tcp :: 443", 0, ""},
			{"udp 0.0.0.0 68", 1000, "nginx: master process /usr/sbin/nginx -g daemon off;"},
		}
		for _, tt := range tests {
			t.Run(tt.key, func(t *testing.T) {
				l, ok := byKey[tt.key]
				if !ok {
					t.Fatalf("no listener %q among %+v", tt.key, report.Listeners)
				}
				if l.PID != tt.wantPID {
					t.Errorf("PID = %d, want %d", l.PID, tt.wantPID)
				}
				if l.Command != tt.wantCommand {
					t.Errorf("Command = %q, want %q", l.Command, tt.wantCommand)
				}
			})
		}
	})

	t.Run("processes", func(t *testing.T) {
		var pids []int
		for _, p := range report.Processes {
			pids = append(pids, p.PID)
		}
		slices.Sort(pids)
		if want := []int{1000, 2000, 3000}; !slices.Equal(pids, want) {
			t.Errorf("pids = %v, want %v", pids, want)
		}
	})

	t.Run("systemd", func(t *testing.T) {
		if !report.Systemd {
			t.Fatal("Systemd = false, want true")
		}
		var names []string
		for _, u := range report.Units {
			names = append(names, u.Name)
		}
		want := []string{"nginx.service", "machinator-agent.service"}
		if !slices.Equal(names, want) {
			t.Errorf("units = %v, want %v", names, want)
		}
	})

	t.Run("docker over the forwarded socket", func(t *testing.T) {
		if !report.Docker {
			t.Fatal("Docker = false, want true")
		}
		var names []string
		for _, c := range report.Containers {
			names = append(names, c.Name)
		}
		if want := sshtest.ContainerNames(t); !slices.Equal(names, want) {
			t.Errorf("containers = %v, want %v", names, want)
		}
		if len(report.ContainerSamples) != 1 {
			t.Errorf("container samples = %d, want 1 -- only the running container has one",
				len(report.ContainerSamples))
		}
	})
}

// TestRemoteReportsContainerHealth: the health the fake daemon's inspect answers reaches the report gathered over
// the forwarded socket, and an inspect with no health check reads none.
func TestRemoteReportsContainerHealth(t *testing.T) {
	tests := []struct {
		name    string
		inspect string
		want    string
	}{
		{"unhealthy", "docker_inspect_unhealthy.json", "unhealthy"},
		{"healthy", "docker_inspect_healthy.json", "healthy"},
		{"no health check", "", "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := sshtest.New(t, sshtest.Options{Inspect: tt.inspect})
			r := newRemote(connect(t, f, ""))
			if err := r.refresh(t.Context()); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			report := agent.BuildReport(t.Context(), "v-test", r.collectors(nil), slog.New(slog.DiscardHandler))
			running := 0
			for _, c := range report.Containers {
				if c.State != "running" {
					if c.Health != "" {
						t.Errorf("%s is %s and carries health %q, want empty", c.Name, c.State, c.Health)
					}
					continue
				}
				running++
				if c.Health != tt.want {
					t.Errorf("%s health = %q, want %q", c.Name, c.Health, tt.want)
				}
			}
			if running == 0 {
				t.Fatal("no running container in the fixture")
			}
		})
	}
}

// TestRemoteWithoutDocker is the absence case over SSH: a host that forwards
// nothing on the Docker socket reports Docker false, and the rest of the
// report is unaffected.
func TestRemoteWithoutDocker(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{NoDocker: true})
	r := newRemote(connect(t, f, ""))
	if err := r.refresh(t.Context()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	report := agent.BuildReport(t.Context(), "v-test", r.collectors(nil), slog.New(slog.DiscardHandler))
	if report.Docker {
		t.Error("Docker = true, want false")
	}
	if len(report.Containers) != 0 || report.Containers == nil {
		t.Errorf("Containers = %v, want an empty non-nil slice", report.Containers)
	}
	if !report.Systemd {
		t.Error("Systemd = false; a missing Docker socket must not affect it")
	}
}

// TestRemoteRefusesADeployOrSelfUpdate is the decision this branch's merge
// with deploys, the proxy, backups and self-update made: an SSH host has no
// agent process to hand any of them to, so agent.Execute must fail them with
// a result naming why, the same way any other unsupported command would,
// rather than hanging or panicking. Deploy and rollback fail through the
// collectors' own unavailableDeploy, configure_proxy through unavailableProxy
// and backup and restore through unavailableBackup; self-update fails through
// the nil *selfUpdater every caller in this package passes, the same as a
// real agent built with no executable path to swap.
func TestRemoteRefusesADeployOrSelfUpdate(t *testing.T) {
	f := sshtest.New(t, sshtest.Options{})
	r := newRemote(connect(t, f, ""))

	tests := []struct {
		name string
		cmd  model.Command
		want string
	}{
		{
			"deploy_application",
			model.Command{ID: "c1", Kind: model.DeployApplication, Target: "myapp", Deploy: &model.DeploySpec{ApplicationID: "app1"}},
			"deploys need the agent; SSH mode carries monitoring and restarts",
		},
		{
			"rollback_application",
			model.Command{ID: "c2", Kind: model.RollbackApplication, Target: "myapp", Deploy: &model.DeploySpec{ApplicationID: "app1"}},
			"deploys need the agent; SSH mode carries monitoring and restarts",
		},
		{
			"configure_proxy",
			model.Command{ID: "c4", Kind: model.ConfigureProxy, Target: "myhost", Proxy: &model.ProxySpec{Enabled: true}},
			"the proxy needs the agent; SSH mode carries monitoring and restarts",
		},
		{
			"backup_database",
			model.Command{ID: "c5", Kind: model.BackupDatabase, Target: "db1", Backup: &model.BackupSpec{DatabaseID: "db1"}},
			"backups need the agent; SSH mode carries monitoring and restarts",
		},
		{
			"restore_database",
			model.Command{ID: "c6", Kind: model.RestoreDatabase, Target: "db1", Backup: &model.BackupSpec{DatabaseID: "db1"}},
			"backups need the agent; SSH mode carries monitoring and restarts",
		},
		{
			"self_update",
			model.Command{ID: "c3", Kind: model.SelfUpdate, Target: "v1.2.3"},
			"self-update is not configured on this agent (no executable path)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := agent.Execute(t.Context(), r.collectors(nil), tt.cmd, nil)
			if result.OK {
				t.Fatal("result.OK = true, want a refusal")
			}
			if result.Error != tt.want {
				t.Errorf("result.Error = %q, want %q", result.Error, tt.want)
			}
		})
	}
}

func TestPollerReportsAndRunsCommands(t *testing.T) {
	st, orgID, org := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{}, nil)
	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	stop := runPoller(t, st, svc)

	host := waitForReport(t, org, added.ID)
	t.Run("the report went through the same ingest", func(t *testing.T) {
		if host.Info.Hostname != "web-1.example.net" {
			t.Errorf("Hostname = %q, want web-1.example.net", host.Info.Hostname)
		}
		if host.Mode != model.ModeSSH {
			t.Errorf("Mode = %q, want ssh", host.Mode)
		}
		if host.Latest == nil {
			t.Fatal("no latest sample")
		}
		if want := uint64(fixtureMemTotalKB) * 1024; host.Latest.MemTotal != want {
			t.Errorf("MemTotal = %d, want %d", host.Latest.MemTotal, want)
		}
		units, err := svc.Units(ctx, principal(orgID), host.ID, "")
		if err != nil {
			t.Fatalf("Units: %v", err)
		}
		if len(units) != 2 {
			t.Errorf("units = %v, want the fixture's two", units)
		}
	})

	t.Run("the host key was pinned on first contact", func(t *testing.T) {
		if host.SSHHostKey != f.HostKeyPub {
			t.Errorf("pinned key = %q, want %q", host.SSHHostKey, f.HostKeyPub)
		}
	})

	t.Run("a restart travels the same queue", func(t *testing.T) {
		result, err := svc.RestartUnit(ctx, principal(orgID), host, "nginx.service")
		if err != nil {
			t.Fatalf("RestartUnit: %v", err)
		}
		if !result.OK {
			t.Fatalf("result = %+v, want ok", result)
		}
		if got := f.Restarted(t); !slices.Contains(got, "nginx.service") {
			t.Errorf("restarted = %v, want nginx.service among them", got)
		}
	})

	for _, unit := range []string{"nginx.service", "machinator-hub.service"} {
		t.Run("a stop of "+unit+" travels the same queue and is never refused", func(t *testing.T) {
			result, err := svc.StopUnit(ctx, principal(orgID), host, unit)
			if err != nil {
				t.Fatalf("StopUnit: %v", err)
			}
			if !result.OK {
				t.Fatalf("result = %+v, want ok", result)
			}
			if got := f.UnitVerbs(t); !slices.Contains(got, "stop "+unit) {
				t.Errorf("verbs = %v, want stop %s among them", got, unit)
			}
		})
	}

	t.Run("logs come back over the same connection", func(t *testing.T) {
		result, err := svc.UnitLogs(ctx, host, "nginx.service", hub.LogQuery{Lines: 10})
		if err != nil {
			t.Fatalf("UnitLogs: %v", err)
		}
		if !result.OK {
			t.Fatalf("result = %+v, want ok", result)
		}
		if !bytes.Contains([]byte(result.Output), []byte("nginx[1]: ready")) {
			t.Errorf("output = %q, want the fixture's journal", result.Output)
		}
	})

	stop()
}

// TestPollerRunsStackVerbs drives the stack verbs over SSH: the stored snapshot holds the fixture's labelled
// containers, and each verb posts its request for every container of the project over the forwarded socket. SSH
// mode runs no agent on the host, so nothing is refused as the agent's own stack.
func TestPollerRunsStackVerbs(t *testing.T) {
	st, orgID, org := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{}, nil)
	f := sshtest.New(t, sshtest.Options{ComposeProject: "shop"})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	stop := runPoller(t, st, svc)
	defer stop()
	host := waitForReport(t, org, added.ID)
	// Ingest stores the unit snapshot before the container one, so a report that waitForReport has seen may not
	// yet hold the containers the stacks are derived from: the verbs check the stack is on the host first.
	waitFor(t, "the stack shop on "+added.ID, func() bool {
		_, err := svc.Stack(ctx, principal(orgID), added.ID, "shop")
		return err == nil
	})

	tests := []struct {
		name string
		call func(context.Context, model.Principal, model.Host, string) (model.CommandResult, error)
		want []string
	}{
		{"start", svc.StartStack, []string{"789xyz000111 start", "abc123def456 start"}},
		{"stop", svc.StopStack, []string{"789xyz000111 stop", "abc123def456 stop"}},
		{"restart", svc.RestartStack, []string{"789xyz000111 restart", "abc123def456 restart"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := len(f.DockerPosts())
			result, err := tt.call(ctx, principal(orgID), host, "shop")
			if err != nil || !result.OK {
				t.Fatalf("result, err = %+v, %v, want ok", result, err)
			}
			got := f.DockerPosts()[before:]
			sort.Strings(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("docker posts = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestPollerKeepsOrganizationsApart is the cross-organization case for a
// poller that deliberately reads its host list across all of them: what it
// collects still lands in one organization, and a principal of another
// cannot see it.
func TestPollerKeepsOrganizationsApart(t *testing.T) {
	st, firstID, first := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{}, nil)
	ctx := t.Context()

	second, err := st.AddOrganization(ctx, "second")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	other := st.Org(second.ID)

	f := sshtest.New(t, sshtest.Options{})
	mine, err := first.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	theirs, err := other.AddSSHHost(ctx, "web-2", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	stop := runPoller(t, st, svc)
	waitForReport(t, first, mine.ID)
	waitForReport(t, other, theirs.ID)
	stop()

	if _, err := svc.ResolveHost(ctx, principal(firstID), "web-2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("resolving another organization's SSH host: %v, want not found", err)
	}
	if _, err := svc.ResolveHost(ctx, principal(firstID), theirs.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("resolving another organization's SSH host by id: %v, want not found", err)
	}
	hosts, err := svc.ListHosts(ctx, principal(firstID))
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(hosts) != 1 || hosts[0].Name != "web-1" {
		t.Errorf("hosts = %+v, want only web-1", hosts)
	}
}

func TestPollerRefusesAChangedHostKey(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	events := &recorder{}
	svc := hub.New(st, hub.Config{}, events)
	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	const impostor = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIB3sTHl2GRFvVJ7cJDgQ4h1p9nfvKcQqf0uJnG0kFqXc"
	if err := org.SetHostKey(ctx, added.ID, impostor); err != nil {
		t.Fatalf("SetHostKey: %v", err)
	}
	if err := org.SetHostOnline(ctx, added.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	stop := runPoller(t, st, svc)
	waitFor(t, "the host_key_changed event", func() bool {
		return len(events.ofKind(model.EventHostKeyChanged)) > 0
	})

	host, err := org.HostByID(ctx, added.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if host.Online {
		t.Error("the host is still online after its key was refused")
	}
	if host.SSHHostKey != impostor {
		t.Errorf("pinned key = %q, want the refused connection to leave it alone", host.SSHHostKey)
	}
	if host.Latest != nil {
		t.Error("a refused connection reported a sample")
	}

	// host_offline is what actually reaches alerting -- host_key_changed on
	// its own is not in alert.eventPairs, so without this a critical event
	// would notify no one at all.
	if got := events.ofKind(model.EventHostOffline); len(got) != 1 {
		t.Errorf("host_offline events = %d, want exactly 1", len(got))
	}

	// Said once and not again: the reload sees nothing changed, so nothing
	// restarts, and only `host ssh-trust` reopens this.
	time.Sleep(300 * time.Millisecond)
	if got := events.ofKind(model.EventHostKeyChanged); len(got) != 1 {
		t.Errorf("host_key_changed events = %d, want exactly 1", len(got))
	}
	if got := events.ofKind(model.EventHostOffline); len(got) != 1 {
		t.Errorf("host_offline events = %d, want exactly 1", len(got))
	}
	stop()
}

// TestPollerRefusesAChangedHostKeyNotifiesAnOperator is the case a review
// caught: host_key_changed alone reaches no one, because it is not one of
// alert.eventPairs' opening kinds. Wiring a real notifier and a catch-all
// route in front of the same refusal this package's other test drives proves
// an operator is actually told, not just that the right event kind was
// written.
func TestPollerRefusesAChangedHostKeyNotifiesAnOperator(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)

	var posts atomic.Int32
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()
	ch, err := org.AddChannel(t.Context(), model.Channel{
		Name: "ops-webhook", Kind: model.ChannelWebhook,
		Config: map[string]string{"url": webhook.URL}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("AddChannel: %v", err)
	}
	if _, err := org.AddRoute(t.Context(), model.Route{ChannelID: ch.ID, MinSeverity: model.Warning}); err != nil {
		t.Fatalf("AddRoute: %v", err)
	}
	notifier, err := alert.New(st, alert.Config{})
	if err != nil {
		t.Fatalf("alert.New: %v", err)
	}
	svc := hub.New(st, hub.Config{}, notifier)

	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()
	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	const impostor = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIB3sTHl2GRFvVJ7cJDgQ4h1p9nfvKcQqf0uJnG0kFqXc"
	if err := org.SetHostKey(ctx, added.ID, impostor); err != nil {
		t.Fatalf("SetHostKey: %v", err)
	}
	if err := org.SetHostOnline(ctx, added.ID, true); err != nil {
		t.Fatalf("SetHostOnline: %v", err)
	}

	stop := runPoller(t, st, svc)
	defer stop()
	waitFor(t, "a notification for the refused connection", func() bool { return posts.Load() > 0 })
}

// TestEnqueueBlocksRatherThanDrops is the case a review caught: by the time
// commands reaches enqueue, WaitCommands or Ingest has already drained the
// batch out of the service broker under its own lock, so a full local
// channel has nowhere else to put the overflow -- dropping it here would
// lose it outright, not hand it back on a later wait as the old comment
// claimed. A channel of one, fed more than that, proves every command is
// still delivered once the reader catches up, in the order it arrived.
func TestEnqueueBlocksRatherThanDrops(t *testing.T) {
	out := make(chan model.Command, 1)
	commands := []model.Command{{ID: "a"}, {ID: "b"}, {ID: "c"}}

	done := make(chan struct{})
	go func() {
		enqueue(t.Context(), out, commands)
		close(done)
	}()

	var got []string
	for range commands {
		select {
		case cmd := <-out:
			got = append(got, cmd.ID)
		case <-time.After(settle):
			t.Fatal("enqueue did not deliver every command once the channel had room")
		}
	}
	select {
	case <-done:
	case <-time.After(settle):
		t.Fatal("enqueue did not return once every command was delivered")
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("delivered = %v, want %v in order", got, want)
	}
}

// TestEnqueueStopsOnCtxDone is the other half of the same fix: once the
// connection a batch arrived over is gone, there is no executor left for
// enqueue to wait for, so it must give up instead of blocking its caller's
// goroutine forever.
func TestEnqueueStopsOnCtxDone(t *testing.T) {
	out := make(chan model.Command) // unbuffered and never read: every send would block
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		enqueue(ctx, out, []model.Command{{ID: "a"}, {ID: "b"}})
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("enqueue returned before ctx was done")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(settle):
		t.Fatal("enqueue did not stop once ctx was done")
	}
}

// TestConnectAndServeRetriesAPinThatFailedToStore is the case a review
// caught: a first-contact pin that fails to store must not leave the
// connection served with an empty pin, which would let the next reconnect
// trust whatever key answers. The host stays unmonitored until a retry's
// write actually succeeds.
func TestConnectAndServeRetriesAPinThatFailedToStore(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	svc := hub.New(st, hub.Config{}, nil)
	f := sshtest.New(t, sshtest.Options{})
	ctx := t.Context()

	added, err := org.AddSSHHost(ctx, "web-1", "deploy", "127.0.0.1", f.Port, f.ClientKeyPath)
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	var calls atomic.Int32
	original := pinHostKey
	pinHostKey = func(ctx context.Context, st *store.Store, host model.Host, key string) error {
		if calls.Add(1) == 1 {
			return errors.New("injected: store unavailable")
		}
		return original(ctx, st, host, key)
	}
	t.Cleanup(func() { pinHostKey = original })

	stop := runPoller(t, st, svc)
	defer stop()

	waitFor(t, "the first, failing pin attempt", func() bool { return calls.Load() >= 1 })
	host, err := org.HostByID(ctx, added.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if host.SSHHostKey != "" {
		t.Errorf("pinned key = %q after a failed store write, want empty", host.SSHHostKey)
	}
	if host.Online || host.Latest != nil {
		t.Errorf("host = %+v, want a connection whose pin failed to have left it alone", host)
	}

	// The backoff after that refused connection retries it, and the second
	// attempt's write succeeds.
	host = waitForReport(t, org, added.ID)
	if host.SSHHostKey != f.HostKeyPub {
		t.Errorf("pinned key = %q, want %q", host.SSHHostKey, f.HostKeyPub)
	}
	if calls.Load() < 2 {
		t.Errorf("pin attempts = %d, want at least 2", calls.Load())
	}
}

// TestReportBoundsAGatherThatNeverReturns is the case a review caught: a
// remote process wedged in uninterruptible sleep must not park this
// goroutine, and the connection it belongs to, forever. report is bounded by
// p.gatherTimeout regardless of how long the fake server's exec takes.
func TestReportBoundsAGatherThatNeverReturns(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
	}{
		{"a short gather timeout", 100 * time.Millisecond},
		{"a longer gather timeout", 300 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := sshtest.New(t, sshtest.Options{HangExec: true})
			client := connect(t, f, "")
			r := newRemote(client)
			p := &Poller{
				interval:      time.Hour, // long enough that only the first gather matters
				gatherTimeout: tt.timeout,
				log:           slog.New(slog.DiscardHandler),
			}
			out := make(chan model.Command, 1)
			var deliverMu sync.Mutex

			started := time.Now()
			done := make(chan bool, 1)
			go func() {
				done <- p.report(t.Context(), model.Host{Name: "web-1"}, r, r.collectors(nil), out, &deliverMu)
			}()

			select {
			case reported := <-done:
				if reported {
					t.Error("report = true, want false: the gather never returned")
				}
				if elapsed := time.Since(started); elapsed < tt.timeout {
					t.Errorf("report returned after %v, sooner than its own %v timeout", elapsed, tt.timeout)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("report did not return: a hung gather is no longer bounded")
			}
		})
	}
}

func TestReconnects(t *testing.T) {
	base := model.Host{SSHAddress: "10.0.0.1", SSHUser: "deploy", SSHPort: 22, SSHKeyPath: "/k", SSHHostKey: "k1"}
	change := func(f func(*model.Host)) model.Host {
		h := base
		f(&h)
		return h
	}
	tests := []struct {
		name string
		was  model.Host
		now  model.Host
		want bool
	}{
		{"nothing", base, base, false},
		{"address", base, change(func(h *model.Host) { h.SSHAddress = "10.0.0.2" }), true},
		{"user", base, change(func(h *model.Host) { h.SSHUser = "root" }), true},
		{"port", base, change(func(h *model.Host) { h.SSHPort = 2222 }), true},
		{"key path", base, change(func(h *model.Host) { h.SSHKeyPath = "/other" }), true},
		{"pin cleared", base, change(func(h *model.Host) { h.SSHHostKey = "" }), true},
		{"pin replaced", base, change(func(h *model.Host) { h.SSHHostKey = "k2" }), true},
		{
			"pin appearing is the poller's own write",
			change(func(h *model.Host) { h.SSHHostKey = "" }),
			base,
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reconnects(tt.was, tt.now); got != tt.want {
				t.Errorf("reconnects = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewDefaultsGatherTimeout(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want time.Duration
	}{
		{"zero value defaults from the default interval", Config{}, 2 * defaultInterval},
		{"defaults to twice an explicit interval", Config{Interval: 5 * time.Second}, 10 * time.Second},
		{"an explicit timeout is kept as-is", Config{Interval: 5 * time.Second, GatherTimeout: time.Second}, time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New(nil, nil, tt.cfg)
			if p.gatherTimeout != tt.want {
				t.Errorf("gatherTimeout = %v, want %v", p.gatherTimeout, tt.want)
			}
		})
	}
}

func TestNextBackoff(t *testing.T) {
	d := initialBackoff
	for range 20 {
		d = nextBackoff(d)
	}
	if d != maxBackoff {
		t.Errorf("backoff after 20 failures = %v, want the cap %v", d, maxBackoff)
	}
}

// TestConnectedAlive is the case a review caught: a refusal ends runHost's
// goroutine on its own, and reconnects alone cannot tell that from a
// connection still open, since a pin that was never made leaves the row
// exactly as blank as before it connected. alive is what lets a reload
// notice the goroutine is already gone and restart it rather than leave a
// refused-then-trusted-again host offline until something else about its
// row happens to change.
func TestConnectedAlive(t *testing.T) {
	var nilConn *connected
	if nilConn.alive() {
		t.Error("a nil *connected, want not alive: no reload has ever started this host")
	}

	done := make(chan struct{})
	c := &connected{done: done}
	if !c.alive() {
		t.Error("an open done channel, want alive: the goroutine has not returned")
	}
	close(done)
	if c.alive() {
		t.Error("a closed done channel, want not alive: the goroutine already returned")
	}
}

// runPoller starts a poller against st and returns the function that stops
// it, which every test calls before it ends so no goroutine outlives the
// database it reads through.
func runPoller(t *testing.T, st *store.Store, fleet Fleet) (stop func()) {
	t.Helper()
	logs := &syncBuffer{}
	poller := New(st, fleet, Config{
		Interval: 50 * time.Millisecond,
		// Generous and independent of Interval: these tests use a fast
		// interval purely to keep polling snappy, not to exercise the
		// gather timeout, and a real exec against the fixture can take
		// longer than twice 50ms under -race or a loaded machine.
		GatherTimeout: settle,
		ReloadEvery:   50 * time.Millisecond,
		Version:       "v-test",
		Logger:        slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- poller.Run(ctx) }()

	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run: %v", err)
				}
			case <-time.After(settle):
				t.Error("the poller did not stop")
			}
			if t.Failed() {
				t.Logf("poller log:\n%s", logs.String())
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// waitForReport waits until a whole report from the host has landed.
//
// Ingest writes in a transaction per step, and the sample comes several
// steps before the unit snapshot, so a host that is online with a latest
// sample may still have no units a moment later. Waiting for both is what
// makes the reads that follow read one report rather than half of one.
func waitForReport(t *testing.T, org *store.OrgStore, id string) model.Host {
	t.Helper()
	var host model.Host
	waitFor(t, "a report from "+id, func() bool {
		ctx := context.Background()
		h, err := org.HostByID(ctx, id)
		if err != nil || !h.Online || h.Latest == nil {
			return false
		}
		units, err := org.Units(ctx, id, "")
		if err != nil || len(units) == 0 {
			return false
		}
		host = h
		return true
	})
	return host
}

// waitFor polls until done returns true, or fails the test.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(settle)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// principal is a token with both scopes in one organization, which is what a
// test needs to ask the service for anything.
func principal(orgID string) model.Principal {
	return model.Principal{
		OrgID: orgID,
		Token: &model.Token{Name: "test", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}},
		Reach: model.ReachAll(),
	}
}

// recorder is the hub's EventHandler, watched by a test.
type recorder struct {
	mu     sync.Mutex
	events []model.Event
}

func (r *recorder) Handle(_ context.Context, _ string, e model.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *recorder) ofKind(kind string) []model.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found []model.Event
	for _, e := range r.events {
		if e.Kind == kind {
			found = append(found, e)
		}
	}
	return found
}

// syncBuffer is a log destination two goroutines write to while a third
// reads it after the fact.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestRemoteReadsAnEngineThroughTheConnection configures an nginx target the way the hub's command does and reads
// it: the request must leave as a direct-tcpip channel on the SSH connection, to the address the target names, and
// the page it answers must come back as a sample.
func TestRemoteReadsAnEngineThroughTheConnection(t *testing.T) {
	const page = "Active connections: 291 \nserver accepts handled requests\n 16630948 16630948 31070465 \n" +
		"Reading: 6 Writing: 179 Waiting: 106 \n"
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, page)
	}))
	defer stub.Close()
	tests := []struct {
		name        string
		tcpTarget   string
		wantPresent bool
	}{
		{"a host that forwards", strings.TrimPrefix(stub.URL, "http://"), true},
		{"a host that forbids forwarding", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := sshtest.New(t, sshtest.Options{TCPTarget: tt.tcpTarget})
			r := newRemote(connect(t, f, ""))
			c := r.collectors(nil)
			spec := &model.EnginesSpec{Revision: "rev1", Targets: []model.EngineTargetSpec{{
				ID: "11111111", Kind: model.EngineKindNginx, Name: "web", URL: "http://nginx.internal:8080/nginx_status"}}}
			result := agent.Execute(t.Context(), c,
				model.Command{ID: "c1", Kind: model.ConfigureEngines, Target: model.EnginesTarget, Engines: spec}, nil)
			if !result.OK {
				t.Fatalf("configure_engines = %+v", result)
			}
			report := agent.BuildReport(t.Context(), "v-test", c, slog.New(slog.DiscardHandler))
			if report.EnginesRevision != "rev1" || len(report.Engines) != 1 {
				t.Fatalf("report engines = %+v, revision %q", report.Engines, report.EnginesRevision)
			}
			got := report.Engines[0]
			if got.Present != tt.wantPresent {
				t.Errorf("Present = %v, want %v", got.Present, tt.wantPresent)
			}
			if tt.wantPresent && (got.Nginx == nil || got.Nginx.Requests != 31070465) {
				t.Errorf("Nginx = %+v", got.Nginx)
			}
			if forwarded := f.Forwarded(); !slices.Equal(forwarded, []string{"nginx.internal:8080"}) {
				t.Errorf("forwarded = %v, want the target's own host and port", forwarded)
			}
		})
	}
}
