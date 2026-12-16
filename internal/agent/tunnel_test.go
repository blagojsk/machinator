package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// fakeTunnel is agent.TunnelConfigurer: it records the specs it was handed and
// answers with whatever the test set, the same contract fakeProxy gives the
// proxy.
type fakeTunnel struct {
	mu      sync.Mutex
	tunnels []model.TunnelSpec
	relays  []model.RelaySpec

	log      string
	err      error
	revision int
}

func (f *fakeTunnel) Configure(_ context.Context, spec model.TunnelSpec) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tunnels = append(f.tunnels, spec)
	return f.log, f.revision, f.err
}

func (f *fakeTunnel) ConfigureRelay(_ context.Context, spec model.RelaySpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relays = append(f.relays, spec)
	return f.log, f.err
}

func TestExecute_ConfigureTunnel(t *testing.T) {
	spec := &model.TunnelSpec{
		Provider:  model.CloudflareTunnel,
		Enabled:   true,
		Token:     "connector-token",
		Hostnames: []string{"shop.example.com"},
	}

	t.Run("a tunnel that came up", func(t *testing.T) {
		tunnel := &fakeTunnel{log: "$ docker run ...\nstarted\n"}
		c := Collectors{Host: fakeHost{}, Tunnel: tunnel}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.ConfigureTunnel, Target: model.TunnelTarget, Tunnel: spec}, nil)

		if !result.OK {
			t.Fatalf("result = %+v, want ok", result)
		}
		if result.Output != tunnel.log {
			t.Errorf("Output = %q, want the configurer's log", result.Output)
		}
		if len(tunnel.tunnels) != 1 || tunnel.tunnels[0].Token != spec.Token {
			t.Errorf("configurer saw %+v, want the spec the command carried", tunnel.tunnels)
		}
	})

	t.Run("the revision the configurer reports is the result's", func(t *testing.T) {
		for _, revision := range []int{0, model.StackRevisionEnvFile} {
			tunnel := &fakeTunnel{revision: revision}
			c := Collectors{Host: fakeHost{}, Tunnel: tunnel}
			result := Execute(context.Background(), c,
				model.Command{ID: "cmd-1", Kind: model.ConfigureTunnel, Target: model.TunnelTarget, Tunnel: spec}, nil)
			if !result.OK || result.StackRevision != revision {
				t.Errorf("revision %d: result = %+v, want ok with stack_revision %d", revision, result, revision)
			}
		}
	})

	t.Run("a tunnel that did not come up still carries its log", func(t *testing.T) {
		tunnel := &fakeTunnel{
			log: "$ docker run ...\nno such image\n",
			err: errors.New("docker run: exit status 1"),
		}
		c := Collectors{Host: fakeHost{}, Tunnel: tunnel}
		result := Execute(context.Background(), c,
			model.Command{ID: "cmd-1", Kind: model.ConfigureTunnel, Target: model.TunnelTarget, Tunnel: spec}, nil)

		if result.OK {
			t.Fatalf("result = %+v, want not ok", result)
		}
		if result.Output != tunnel.log {
			t.Errorf("Output = %q, want the log of the failed attempt", result.Output)
		}
		if !strings.Contains(result.Error, "exit status 1") {
			t.Errorf("Error = %q, want the configurer's own", result.Error)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		tests := []struct {
			name string
			c    Collectors
			cmd  model.Command
			want string
		}{
			{
				name: "no tunnel configurer on this host",
				c:    Collectors{Host: fakeHost{}},
				cmd:  model.Command{ID: "cmd-1", Kind: model.ConfigureTunnel, Target: model.TunnelTarget, Tunnel: spec},
				want: "tunnels not available",
			},
			{
				name: "a command with no tunnel spec in it",
				c:    Collectors{Host: fakeHost{}, Tunnel: &fakeTunnel{}},
				cmd:  model.Command{ID: "cmd-1", Kind: model.ConfigureTunnel, Target: model.TunnelTarget},
				want: "no tunnel in the command",
			},
			{
				name: "no tunnel configurer for a relay either",
				c:    Collectors{Host: fakeHost{}},
				cmd: model.Command{ID: "cmd-1", Kind: model.ConfigureRelay, Target: model.RelayTarget,
					Relay: &model.RelaySpec{}},
				want: "tunnels not available",
			},
			{
				name: "a command with no relay spec in it",
				c:    Collectors{Host: fakeHost{}, Tunnel: &fakeTunnel{}},
				cmd:  model.Command{ID: "cmd-1", Kind: model.ConfigureRelay, Target: model.RelayTarget},
				want: "no relay in the command",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				result := Execute(context.Background(), tt.c, tt.cmd, nil)
				if result.OK {
					t.Fatalf("result = %+v, want not ok", result)
				}
				if result.Error != tt.want {
					t.Errorf("error = %q, want %q", result.Error, tt.want)
				}
			})
		}
	})
}

func TestExecute_ConfigureRelay(t *testing.T) {
	tunnel := &fakeTunnel{log: "# wrote /home/machinator-relay/.ssh/authorized_keys with 2 key(s)\n"}
	c := Collectors{Host: fakeHost{}, Tunnel: tunnel}
	spec := &model.RelaySpec{PublicKeys: []string{"ssh-ed25519 AAAA one", "ssh-ed25519 AAAA two"}}

	result := Execute(context.Background(), c,
		model.Command{ID: "cmd-1", Kind: model.ConfigureRelay, Target: model.RelayTarget, Relay: spec}, nil)

	if !result.OK {
		t.Fatalf("result = %+v, want ok", result)
	}
	if result.Output != tunnel.log {
		t.Errorf("Output = %q, want the configurer's log", result.Output)
	}
	if len(tunnel.relays) != 1 || len(tunnel.relays[0].PublicKeys) != 2 {
		t.Errorf("configurer saw %+v, want the whole key set", tunnel.relays)
	}
}

// TestTimeoutForConfigureTunnel checks that a configure_tunnel is bounded by
// tunnelTimeout rather than the 25-second commandTimeout: the first one on a
// host pulls a connector image, which the hub is deliberately not waiting on
// inside a request. A configure_relay writes one file and gets the ordinary
// bound.
func TestTimeoutForConfigureTunnel(t *testing.T) {
	if got, want := timeoutFor(model.ConfigureTunnel), tunnelTimeout; got != want {
		t.Errorf("timeoutFor(ConfigureTunnel) = %s, want tunnelTimeout %s", got, want)
	}
	if timeoutFor(model.ConfigureTunnel) == commandTimeout {
		t.Error("configure_tunnel must not use the 25-second command timeout")
	}
	if got, want := timeoutFor(model.ConfigureRelay), commandTimeout; got != want {
		t.Errorf("timeoutFor(ConfigureRelay) = %s, want commandTimeout %s", got, want)
	}
}
