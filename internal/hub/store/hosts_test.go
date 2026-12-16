package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// info is a plausible HostInfo for a report.
func info(hostname string) model.HostInfo {
	return model.HostInfo{
		Hostname:     hostname,
		OS:           "Ubuntu 24.04.1 LTS",
		Kernel:       "6.8.0-45-generic",
		Arch:         "arm64",
		CPUs:         4,
		MemTotal:     16 << 30,
		BootTime:     base.Add(-72 * time.Hour),
		AgentVersion: "v0.1.0",
	}
}

func TestAddHost(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	h, secret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if len(h.ID) != 8 {
		t.Errorf("host id %q is %d characters, want 8", h.ID, len(h.ID))
	}
	if h.OrgID != org.OrgID() {
		t.Errorf("host org = %q, want %q", h.OrgID, org.OrgID())
	}
	if len(secret) != 32 {
		t.Errorf("secret is %d characters, want 32", len(secret))
	}
	// The secret is returned, never stored: the column holds its hash.
	if got := count(t, s, `SELECT COUNT(*) FROM hosts WHERE token_hash = $1`, secret); got != 0 {
		t.Error("the token was stored in clear")
	}
	if got := count(t, s, `SELECT COUNT(*) FROM hosts WHERE token_hash = $1`, store.HashSecret(secret)); got != 1 {
		t.Error("the token hash was not stored")
	}

	tests := []struct {
		name     string
		hostName string
	}{
		{"a duplicate name is refused", "web-1"},
		{"an empty name is refused", ""},
		{"a blank name is refused", "   "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := org.AddHost(ctx, tt.hostName); err == nil {
				t.Errorf("AddHost(%q) succeeded, want an error", tt.hostName)
			}
		})
	}
}

func TestHostByToken(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	h, secret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	// An API token must never resolve through the host lookup.
	_, apiSecret, err := org.CreateToken(ctx, "claude", []model.Scope{model.ScopeRead}, time.Time{}, "")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	tests := []struct {
		name    string
		secret  string
		wantID  string
		wantErr bool
	}{
		{"the right secret resolves", secret, h.ID, false},
		{"a wrong secret does not", "0123456789abcdef0123456789abcdef", "", true},
		{"an empty secret does not", "", "", true},
		{"an API token does not", apiSecret, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.HostByToken(ctx, tt.secret)
			if tt.wantErr {
				if !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("HostByToken: err = %v, want store.ErrNotFound", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("HostByToken: %v", err)
			}
			if got.ID != tt.wantID {
				t.Errorf("HostByToken id = %q, want %q", got.ID, tt.wantID)
			}
		})
	}
}

func TestRecordReport(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	first := base
	if err := org.RecordReport(ctx, id, info("web-1.example.com"), first); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	h, err := org.HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if !h.Online {
		t.Error("host is offline after a report")
	}
	if !h.FirstSeen.Equal(first) || !h.LastSeen.Equal(first) {
		t.Errorf("first_seen = %v, last_seen = %v, want both %v", h.FirstSeen, h.LastSeen, first)
	}
	if h.Info.Hostname != "web-1.example.com" || h.Info.CPUs != 4 {
		t.Errorf("info = %+v, want the reported one", h.Info)
	}
	if !h.Info.BootTime.Equal(info("").BootTime) {
		t.Errorf("boot time = %v, want %v", h.Info.BootTime, info("").BootTime)
	}

	// A second report moves last_seen and leaves first_seen where it was.
	later := base.Add(time.Minute)
	if err := org.RecordReport(ctx, id, info("web-1.example.com"), later); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	h, err = org.HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if !h.FirstSeen.Equal(first) {
		t.Errorf("first_seen = %v, want it unchanged at %v", h.FirstSeen, first)
	}
	if !h.LastSeen.Equal(later) {
		t.Errorf("last_seen = %v, want %v", h.LastSeen, later)
	}

	t.Run("an unknown host is not found", func(t *testing.T) {
		err := org.RecordReport(ctx, "deadbeef", info("x"), base)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestListHosts(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	web := addHost(t, org, "web-1")
	app := addHost(t, org, "app-1")
	addHost(t, org, "quiet-1")

	if err := org.RecordReport(ctx, web, info("web"), base); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	if err := org.RecordReport(ctx, app, info("app"), base); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	// Two samples for web-1, so "latest" has something to be later than.
	for _, sm := range []model.Sample{sample(base, 10), sample(base.Add(10*time.Second), 42)} {
		if err := org.AddSample(ctx, web, sm); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
	}

	hosts, err := org.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	wantNames := []string{"app-1", "quiet-1", "web-1"}
	if len(hosts) != len(wantNames) {
		t.Fatalf("ListHosts returned %d hosts, want %d", len(hosts), len(wantNames))
	}
	for i, want := range wantNames {
		if hosts[i].Name != want {
			t.Errorf("host %d is %q, want %q", i, hosts[i].Name, want)
		}
	}

	byName := map[string]model.Host{}
	for _, h := range hosts {
		byName[h.Name] = h
	}
	tests := []struct {
		name       string
		host       string
		wantOnline bool
		wantLatest bool
		wantCPU    float64
	}{
		{"a reporting host is online with its newest sample", "web-1", true, true, 42},
		{"a host that reported without samples has none", "app-1", true, false, 0},
		{"a host that never reported is offline", "quiet-1", false, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := byName[tt.host]
			if h.Online != tt.wantOnline {
				t.Errorf("online = %v, want %v", h.Online, tt.wantOnline)
			}
			if (h.Latest != nil) != tt.wantLatest {
				t.Fatalf("latest = %v, want present = %v", h.Latest, tt.wantLatest)
			}
			if tt.wantLatest && h.Latest.CPUPercent != tt.wantCPU {
				t.Errorf("latest cpu = %v, want %v", h.Latest.CPUPercent, tt.wantCPU)
			}
		})
	}
}

func TestHostByIDAndName(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	byID, err := org.HostByID(ctx, id)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	byName, err := org.HostByName(ctx, "web-1")
	if err != nil {
		t.Fatalf("HostByName: %v", err)
	}
	if byID.ID != byName.ID {
		t.Errorf("HostByID = %q, HostByName = %q, want the same host", byID.ID, byName.ID)
	}

	tests := []struct {
		name string
		call func() error
	}{
		{"an unknown id", func() error { _, err := org.HostByID(ctx, "deadbeef"); return err }},
		{"an unknown name", func() error { _, err := org.HostByName(ctx, "nope"); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is not found", func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("err = %v, want store.ErrNotFound", err)
			}
		})
	}
}

func TestHostIsNotFoundAcrossOrganizations(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()
	id := addHost(t, orgA, "web-1")

	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(other.ID)

	t.Run("by id", func(t *testing.T) {
		if _, err := orgB.HostByID(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
	t.Run("by name", func(t *testing.T) {
		if _, err := orgB.HostByName(ctx, "web-1"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestSilentHosts(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	fresh := addHost(t, org, "fresh")
	stale := addHost(t, org, "stale")
	addHost(t, org, "never")

	if err := org.RecordReport(ctx, fresh, info("fresh"), base); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	if err := org.RecordReport(ctx, stale, info("stale"), base.Add(-5*time.Minute)); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}

	// A host that never reported is not silent: it was never online to fall out
	// of, and the hub has no host_online to follow with a host_offline.
	silent, err := s.Across().SilentHostsAcrossOrganizations(ctx, base.Add(-time.Minute))
	if err != nil {
		t.Fatalf("SilentHostsAcrossOrganizations: %v", err)
	}
	if len(silent) != 1 || silent[0].Name != "stale" {
		t.Fatalf("SilentHostsAcrossOrganizations = %+v, want just stale", silent)
	}

	t.Run("marking it offline takes it off the list", func(t *testing.T) {
		if err := org.SetHostOnline(ctx, stale, false); err != nil {
			t.Fatalf("SetHostOnline: %v", err)
		}
		silent, err := s.Across().SilentHostsAcrossOrganizations(ctx, base.Add(-time.Minute))
		if err != nil {
			t.Fatalf("SilentHostsAcrossOrganizations: %v", err)
		}
		if len(silent) != 0 {
			t.Errorf("SilentHostsAcrossOrganizations = %+v, want none", silent)
		}
	})

	t.Run("an unknown host cannot be marked", func(t *testing.T) {
		if err := org.SetHostOnline(ctx, "deadbeef", true); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func TestRemoveHostCascades(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	doomed := addHost(t, org, "doomed")
	keeper := addHost(t, org, "keeper")

	for _, id := range []string{doomed, keeper} {
		if err := org.RecordReport(ctx, id, info(id), base); err != nil {
			t.Fatalf("RecordReport: %v", err)
		}
		if err := org.AddSample(ctx, id, sample(base, 10)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
		if _, err := org.ReplaceUnits(ctx, id, []model.Unit{{Name: "nginx.service", ActiveState: "active"}}); err != nil {
			t.Fatalf("ReplaceUnits: %v", err)
		}
		if _, err := org.ReplaceContainers(ctx, id, []model.Container{{ID: "abc" + id, Name: "web", State: "running"}}); err != nil {
			t.Fatalf("ReplaceContainers: %v", err)
		}
		if _, err := org.AddEvent(ctx, model.Event{HostID: id, Kind: model.EventHostOnline, Severity: model.Info}); err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
		if _, err := org.OpenAlert(ctx, store.Alert{Key: "unit_failed|" + id + "|nginx.service", Kind: model.EventUnitFailed, HostID: id}); err != nil {
			t.Fatalf("OpenAlert: %v", err)
		}
	}

	if err := org.RemoveHost(ctx, doomed); err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}

	tests := []struct {
		name  string
		query string
	}{
		{"samples", `SELECT COUNT(*) FROM samples WHERE host_id = $1`},
		{"units", `SELECT COUNT(*) FROM units WHERE host_id = $1`},
		{"containers", `SELECT COUNT(*) FROM containers WHERE host_id = $1`},
		{"events", `SELECT COUNT(*) FROM events WHERE host_id = $1`},
		{"alerts", `SELECT COUNT(*) FROM alerts WHERE host_id = $1`},
	}
	for _, tt := range tests {
		t.Run(tt.name+" of the removed host are gone", func(t *testing.T) {
			if got := count(t, s, tt.query, doomed); got != 0 {
				t.Errorf("%d rows left, want 0", got)
			}
		})
		t.Run(tt.name+" of the other host survive", func(t *testing.T) {
			if got := count(t, s, tt.query, keeper); got != 1 {
				t.Errorf("%d rows left, want 1", got)
			}
		})
	}

	t.Run("removing it twice is not found", func(t *testing.T) {
		if err := org.RemoveHost(ctx, doomed); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

// checkAgentHost asserts h is an agent host with none of the SSH fields an
// SSH host would carry.
func checkAgentHost(t *testing.T, h model.Host) {
	t.Helper()
	if h.Mode != model.ModeAgent {
		t.Errorf("mode = %q, want %q", h.Mode, model.ModeAgent)
	}
	if h.SSHAddress != "" || h.SSHUser != "" || h.SSHKeyPath != "" || h.SSHHostKey != "" {
		t.Errorf("host = %+v, want every SSH string field empty", h)
	}
}

func TestAddHostReadsBackAsAgentMode(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	t.Run("HostByID", func(t *testing.T) {
		h, err := org.HostByID(ctx, id)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		checkAgentHost(t, h)
	})
	t.Run("HostByName", func(t *testing.T) {
		h, err := org.HostByName(ctx, "web-1")
		if err != nil {
			t.Fatalf("HostByName: %v", err)
		}
		checkAgentHost(t, h)
	})
	t.Run("ListHosts", func(t *testing.T) {
		hosts, err := org.ListHosts(ctx)
		if err != nil {
			t.Fatalf("ListHosts: %v", err)
		}
		if len(hosts) != 1 {
			t.Fatalf("ListHosts returned %d hosts, want 1", len(hosts))
		}
		checkAgentHost(t, hosts[0])
	})
	t.Run("HostsAcrossOrganizations", func(t *testing.T) {
		hosts, err := s.Across().HostsAcrossOrganizations(ctx)
		if err != nil {
			t.Fatalf("HostsAcrossOrganizations: %v", err)
		}
		if len(hosts) != 1 {
			t.Fatalf("HostsAcrossOrganizations returned %d hosts, want 1", len(hosts))
		}
		checkAgentHost(t, hosts[0])
	})
}

func TestAddSSHHost(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	h, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.5", 2222, "/keys/gw-1")
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	if len(h.ID) != 8 {
		t.Errorf("host id %q is %d characters, want 8", h.ID, len(h.ID))
	}
	if h.Mode != model.ModeSSH {
		t.Errorf("mode = %q, want %q", h.Mode, model.ModeSSH)
	}
	if h.SSHUser != "deploy" || h.SSHAddress != "10.0.0.5" || h.SSHPort != 2222 || h.SSHKeyPath != "/keys/gw-1" {
		t.Errorf("host = %+v, want the given user, address, port and key path", h)
	}
	if h.SSHHostKey != "" {
		t.Errorf("host key = %q, want empty until first contact", h.SSHHostKey)
	}

	t.Run("reads back through HostByID", func(t *testing.T) {
		got, err := org.HostByID(ctx, h.ID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.Mode != model.ModeSSH || got.SSHUser != "deploy" || got.SSHAddress != "10.0.0.5" ||
			got.SSHPort != 2222 || got.SSHKeyPath != "/keys/gw-1" {
			t.Errorf("HostByID = %+v, want the added host", got)
		}
	})
	t.Run("reads back through ListHosts", func(t *testing.T) {
		hosts, err := org.ListHosts(ctx)
		if err != nil {
			t.Fatalf("ListHosts: %v", err)
		}
		if len(hosts) != 1 || hosts[0].Mode != model.ModeSSH || hosts[0].SSHAddress != "10.0.0.5" {
			t.Errorf("ListHosts = %+v, want one ssh host at 10.0.0.5", hosts)
		}
	})

	t.Run("a missing port defaults to 22", func(t *testing.T) {
		h, err := org.AddSSHHost(ctx, "gw-2", "deploy", "10.0.0.6", 0, "/keys/gw-2")
		if err != nil {
			t.Fatalf("AddSSHHost: %v", err)
		}
		if h.SSHPort != 22 {
			t.Errorf("port = %d, want 22", h.SSHPort)
		}
	})

	badArgs := []struct {
		name, hostName, user, address string
	}{
		{"an empty user is refused", "gw-3", "", "10.0.0.7"},
		{"an empty address is refused", "gw-4", "deploy", ""},
		{"an empty name is refused", "", "deploy", "10.0.0.8"},
	}
	for _, tt := range badArgs {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := org.AddSSHHost(ctx, tt.hostName, tt.user, tt.address, 22, "/keys/x"); err == nil {
				t.Errorf("AddSSHHost(%q, %q, %q) succeeded, want an error", tt.hostName, tt.user, tt.address)
			}
		})
	}

	t.Run("a name another ssh host already holds is refused", func(t *testing.T) {
		if _, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.9", 22, "/keys/x"); err == nil {
			t.Error("AddSSHHost with a duplicate name succeeded, want an error")
		}
	})
	t.Run("a name an agent host already holds is refused", func(t *testing.T) {
		addHost(t, org, "agent-1")
		if _, err := org.AddSSHHost(ctx, "agent-1", "deploy", "10.0.0.10", 22, "/keys/x"); err == nil {
			t.Error("AddSSHHost with an agent host's name succeeded, want an error")
		}
	})
}

// TestSSHHostsAcrossOrganizations builds two organizations, each holding one
// agent host and one SSH host, and checks that only the SSH ones come back,
// from both organizations, sorted by name.
func TestSSHHostsAcrossOrganizations(t *testing.T) {
	s, orgA := newStore(t)
	ctx := context.Background()
	addHost(t, orgA, "agent-a")
	if _, err := orgA.AddSSHHost(ctx, "ssh-a", "deploy", "10.0.0.1", 22, "/keys/a"); err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	orgB := s.Org(other.ID)
	addHost(t, orgB, "agent-b")
	if _, err := orgB.AddSSHHost(ctx, "ssh-b", "deploy", "10.0.0.2", 22, "/keys/b"); err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	hosts, err := s.Across().SSHHostsAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("SSHHostsAcrossOrganizations: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("SSHHostsAcrossOrganizations returned %d hosts, want 2: %+v", len(hosts), hosts)
	}
	if hosts[0].Name != "ssh-a" || hosts[1].Name != "ssh-b" {
		t.Fatalf("SSHHostsAcrossOrganizations = %+v, want ssh-a then ssh-b", hosts)
	}
	if hosts[0].OrgID != orgA.OrgID() || hosts[1].OrgID != other.ID {
		t.Errorf("org ids = %q, %q, want %q, %q", hosts[0].OrgID, hosts[1].OrgID, orgA.OrgID(), other.ID)
	}

	t.Run("a disabled organization's SSH hosts are excluded", func(t *testing.T) {
		if err := s.SetOrganizationDisabled(ctx, other.ID, time.Now()); err != nil {
			t.Fatalf("SetOrganizationDisabled: %v", err)
		}
		hosts, err := s.Across().SSHHostsAcrossOrganizations(ctx)
		if err != nil {
			t.Fatalf("SSHHostsAcrossOrganizations: %v", err)
		}
		if len(hosts) != 1 || hosts[0].Name != "ssh-a" {
			t.Fatalf("SSHHostsAcrossOrganizations = %+v, want only ssh-a once %q is disabled", hosts, other.ID)
		}

		if err := s.SetOrganizationDisabled(ctx, other.ID, time.Time{}); err != nil {
			t.Fatalf("SetOrganizationDisabled (clear): %v", err)
		}
		hosts, err = s.Across().SSHHostsAcrossOrganizations(ctx)
		if err != nil {
			t.Fatalf("SSHHostsAcrossOrganizations: %v", err)
		}
		if len(hosts) != 2 {
			t.Fatalf("SSHHostsAcrossOrganizations = %+v, want both hosts once %q is re-enabled", hosts, other.ID)
		}
	})
}

func TestSetHostKey(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	h, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.5", 22, "/keys/gw-1")
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	agentID := addHost(t, org, "agent-1")

	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBspam gw-1"
	if err := org.SetHostKey(ctx, h.ID, key); err != nil {
		t.Fatalf("SetHostKey: %v", err)
	}
	got, err := org.HostByID(ctx, h.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if got.SSHHostKey != key {
		t.Errorf("host key = %q, want %q", got.SSHHostKey, key)
	}

	t.Run("an empty key clears the pin", func(t *testing.T) {
		if err := org.SetHostKey(ctx, h.ID, ""); err != nil {
			t.Fatalf("SetHostKey: %v", err)
		}
		got, err := org.HostByID(ctx, h.ID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.SSHHostKey != "" {
			t.Errorf("host key = %q, want empty", got.SSHHostKey)
		}
	})

	t.Run("an agent host's id is not found", func(t *testing.T) {
		if err := org.SetHostKey(ctx, agentID, key); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("another organization's ssh host is not found", func(t *testing.T) {
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		orgB := s.Org(other.ID)
		if err := orgB.SetHostKey(ctx, h.ID, key); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want store.ErrNotFound", err)
		}
	})
}

// TestHostByTokenIgnoresSSHHosts covers the credential the two modes never
// share: an agent host's token still resolves once SSH hosts exist beside
// it, and there is no exported way to read token_hash directly, so a second
// AddSSHHost succeeding is the proof the first left it NULL rather than
// occupying the UNIQUE index with an empty string.
func TestHostByTokenIgnoresSSHHosts(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	_, secret, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if _, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.5", 22, "/keys/gw-1"); err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	if _, err := org.AddSSHHost(ctx, "gw-2", "deploy", "10.0.0.6", 22, "/keys/gw-2"); err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}

	got, err := s.HostByToken(ctx, secret)
	if err != nil {
		t.Fatalf("HostByToken: %v", err)
	}
	if got.Name != "web-1" {
		t.Errorf("HostByToken = %+v, want web-1", got)
	}

	if _, err := s.HostByToken(ctx, "0123456789abcdef0123456789abcdef"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("HostByToken with an unrelated secret: err = %v, want store.ErrNotFound", err)
	}
}

func TestRemoveSSHHost(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	h, err := org.AddSSHHost(ctx, "gw-1", "deploy", "10.0.0.5", 22, "/keys/gw-1")
	if err != nil {
		t.Fatalf("AddSSHHost: %v", err)
	}
	if err := org.RemoveHost(ctx, h.ID); err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}
	if _, err := org.HostByID(ctx, h.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want store.ErrNotFound", err)
	}
}

func TestSetHostWildcard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, org := newStore(t)
	h, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if h.WildcardDomain != "" {
		t.Fatalf("a new host's wildcard domain = %q, want empty", h.WildcardDomain)
	}

	if err := org.SetHostWildcard(ctx, h.ID, "apps.web-1.example.com"); err != nil {
		t.Fatalf("SetHostWildcard: %v", err)
	}
	got, err := org.HostByID(ctx, h.ID)
	if err != nil {
		t.Fatalf("HostByID: %v", err)
	}
	if got.WildcardDomain != "apps.web-1.example.com" {
		t.Errorf("WildcardDomain = %q, want %q", got.WildcardDomain, "apps.web-1.example.com")
	}

	t.Run("reflected in ListHosts", func(t *testing.T) {
		hosts, err := org.ListHosts(ctx)
		if err != nil {
			t.Fatalf("ListHosts: %v", err)
		}
		var found bool
		for _, listed := range hosts {
			if listed.ID != h.ID {
				continue
			}
			found = true
			if listed.WildcardDomain != "apps.web-1.example.com" {
				t.Errorf("WildcardDomain in list = %q, want %q", listed.WildcardDomain, "apps.web-1.example.com")
			}
		}
		if !found {
			t.Fatal("the host was not found in ListHosts")
		}
	})

	t.Run("clearing it stores empty", func(t *testing.T) {
		if err := org.SetHostWildcard(ctx, h.ID, ""); err != nil {
			t.Fatalf("SetHostWildcard: %v", err)
		}
		got, err := org.HostByID(ctx, h.ID)
		if err != nil {
			t.Fatalf("HostByID: %v", err)
		}
		if got.WildcardDomain != "" {
			t.Errorf("WildcardDomain after clearing = %q, want empty", got.WildcardDomain)
		}
	})

	t.Run("another organization's host is ErrNotFound", func(t *testing.T) {
		_, _, theirHost := secondOrgApp(t, st)
		if err := org.SetHostWildcard(ctx, theirHost.ID, "apps.example.com"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("SetHostWildcard(the other organization's host) = %v, want ErrNotFound", err)
		}
	})
}

func TestRemoveHostRemovesItsTags(t *testing.T) {
	ctx := context.Background()

	t.Run("its tags go and no other target's do", func(t *testing.T) {
		_, org := newStore(t)
		doomed := addHost(t, org, "doomed")
		keeper := addHost(t, org, "keeper")
		project, err := org.AddProject(ctx, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, tag := range []struct {
			kind   model.TagKind
			target string
			tag    string
		}{
			{model.TagHost, doomed, "edge"}, {model.TagHost, doomed, "eu"},
			{model.TagHost, keeper, "edge"},
			{model.TagProject, project.ID, "mine"},
			// The same id under another kind must survive.
			{model.TagProject, doomed, "lookalike"},
		} {
			if err := org.SetTag(ctx, tag.kind, tag.target, tag.tag); err != nil {
				t.Fatal(err)
			}
		}
		if err := org.RemoveHost(ctx, doomed); err != nil {
			t.Fatalf("RemoveHost: %v", err)
		}
		gone, err := org.Tags(ctx, store.TagFilter{Kind: model.TagHost, TargetID: doomed})
		if err != nil || len(gone) != 0 {
			t.Errorf("tags of the removed host = %v, %v, want none", gone, err)
		}
		for _, want := range []store.TagFilter{
			{Kind: model.TagHost, TargetID: keeper}, {Kind: model.TagProject, TargetID: project.ID},
			{Kind: model.TagProject, TargetID: doomed},
		} {
			if got, err := org.Tags(ctx, want); err != nil || len(got) != 1 {
				t.Errorf("tags %+v = %v, %v, want one", want, got, err)
			}
		}
	})

	t.Run("a host that does not exist is not found and deletes no tag", func(t *testing.T) {
		_, org := newStore(t)
		if err := org.SetTag(ctx, model.TagHost, "ghost000", "edge"); err != nil {
			t.Fatal(err)
		}
		if err := org.RemoveHost(ctx, "ghost000"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemoveHost = %v, want ErrNotFound", err)
		}
		if got, _ := org.Tags(ctx, store.TagFilter{TargetID: "ghost000"}); len(got) != 1 {
			t.Errorf("tags = %v, want the tag kept", got)
		}
	})

	t.Run("another organization's handle removes nothing", func(t *testing.T) {
		st, org := newStore(t)
		host := addHost(t, org, "web")
		if err := org.SetTag(ctx, model.TagHost, host, "edge"); err != nil {
			t.Fatal(err)
		}
		other, err := st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Org(other.ID).RemoveHost(ctx, host); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RemoveHost = %v, want ErrNotFound", err)
		}
		if got, _ := org.Tags(ctx, store.TagFilter{TargetID: host}); len(got) != 1 {
			t.Errorf("tags = %v, want the tag kept", got)
		}
	})
}
