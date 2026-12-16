package model

import "testing"

func TestTunnelProviderValid(t *testing.T) {
	tests := []struct {
		provider TunnelProvider
		want     bool
	}{
		{CloudflareTunnel, true},
		{RelayTunnel, true},
		{"wireguard", false},
		{"", false},
		{"Cloudflare", false},
	}
	for _, tc := range tests {
		t.Run(string(tc.provider), func(t *testing.T) {
			if got := tc.provider.Valid(); got != tc.want {
				t.Errorf("TunnelProvider(%q).Valid() = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}

// TestRelaySocketPath checks that the socket a relay listens on for one host
// is named after that host and nothing else: it is derived rather than
// allocated, which is what makes a re-attach land where the last one did.
func TestRelaySocketPath(t *testing.T) {
	if got, want := RelaySocketPath("ab12cd34"), RelaySocketDir+"/ab12cd34.sock"; got != want {
		t.Errorf("RelaySocketPath = %q, want %q", got, want)
	}
	if RelaySocketPath("ab12cd34") == RelaySocketPath("ab12cd35") {
		t.Error("two hosts share one socket")
	}
	if got := RelaySocketPath("ab12cd34"); got != RelaySocketPath("ab12cd34") {
		t.Errorf("RelaySocketPath is not stable: %q", got)
	}
}

func TestValidRelaySocket(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"a path this hub names", RelaySocketPath("ab12cd34"), true},
		{"somewhere else entirely", "/tmp/ab12cd34.sock", false},
		{"a directory below the relay's own", RelaySocketDir + "/nested/ab12cd34.sock", false},
		{"not eight hex characters", RelaySocketDir + "/host.sock", false},
		{"upper-case hex", RelaySocketDir + "/AB12CD34.sock", false},
		{"no extension", RelaySocketDir + "/ab12cd34", false},
		{"a traversal dressed as a socket", RelaySocketDir + "/../../etc/ab12cd34.sock", false},
		{"empty", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidRelaySocket(tc.path); got != tc.want {
				t.Errorf("ValidRelaySocket(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestValidUpstream checks the one address shape a proxy route may name in
// place of a compose service. An upstream is composed by the hub and never
// typed by anyone, so anything else at all is refused.
func TestValidUpstream(t *testing.T) {
	tests := []struct {
		name     string
		upstream string
		want     bool
	}{
		{"what RelayUpstream produces", RelayUpstream("ab12cd34"), true},
		{"a port instead of a socket", "127.0.0.1:20001", false},
		{"a socket outside the mount", "unix//etc/passwd", false},
		{"an http upstream", "http://10.0.0.1:8080", false},
		{"a compose service", "web:8080", false},
		{"empty", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidUpstream(tc.upstream); got != tc.want {
				t.Errorf("ValidUpstream(%q) = %v, want %v", tc.upstream, got, tc.want)
			}
		})
	}
}

// TestRelayUpstream checks that what a relay's Caddy is told to reach is the
// socket path the relay's proxy container mounts, and not the path on the host.
func TestRelayUpstream(t *testing.T) {
	if got, want := RelayUpstream("ab12cd34"), "unix/"+RelaySocketMount+"/ab12cd34.sock"; got != want {
		t.Errorf("RelayUpstream = %q, want %q", got, want)
	}
}

// TestTunnelCommandKinds checks that the two kinds a tunnel needs are part of
// the vocabulary and that their targets pass the same name check every other
// target does.
func TestTunnelCommandKinds(t *testing.T) {
	for _, kind := range []CommandKind{ConfigureTunnel, ConfigureRelay} {
		if !kind.Valid() {
			t.Errorf("CommandKind(%q).Valid() = false, want true", kind)
		}
		if kind.Streams() {
			t.Errorf("CommandKind(%q).Streams() = true, want false", kind)
		}
	}
	for _, target := range []string{TunnelTarget, RelayTarget} {
		if !ValidName(target) {
			t.Errorf("ValidName(%q) = false, want true", target)
		}
	}
}
