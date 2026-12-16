package model

import (
	"encoding/json"
	"testing"
)

func TestNormalizeContainerHealth(t *testing.T) {
	tests := []struct{ in, want string }{
		{"healthy", "healthy"},
		{"unhealthy", "unhealthy"},
		{"starting", "starting"},
		{"none", "none"},
		{"HEALTHY", ""},
		{"bogus", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := NormalizeContainerHealth(tt.in); got != tt.want {
				t.Errorf("NormalizeContainerHealth(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestContainerDecodesWithoutHealth(t *testing.T) {
	var c Container
	if err := json.Unmarshal([]byte(`{"id":"a","name":"web","state":"running"}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Health != "" || c.ExitCode != nil {
		t.Errorf("Health = %q, ExitCode = %v, want empty and nil", c.Health, c.ExitCode)
	}
}

func TestContainerFinished(t *testing.T) {
	zero, one := 0, 1
	codes := []struct {
		name string
		code *int
	}{{"exit 0", &zero}, {"exit 1", &one}, {"exit unknown", nil}}
	tests := []struct {
		policy   string
		finished bool // for exit 0; every other code is never finished
	}{
		{"", true}, {"no", true}, {"on-failure", true}, {"always", false}, {"unless-stopped", false},
	}
	for _, tt := range tests {
		for _, code := range codes {
			t.Run(tt.policy+" "+code.name, func(t *testing.T) {
				c := Container{State: "exited", ExitCode: code.code, RestartPolicy: tt.policy}
				want := tt.finished && code.code == &zero
				if got := c.Finished(); got != want {
					t.Errorf("Finished() = %v, want %v", got, want)
				}
			})
		}
	}
	t.Run("a container that is not exited is never finished", func(t *testing.T) {
		for _, state := range []string{"running", "restarting", "dead", "created", ""} {
			if (Container{State: state, ExitCode: &zero, RestartPolicy: "no"}).Finished() {
				t.Errorf("state %q: Finished() = true, want false", state)
			}
		}
	})
}

func TestHealthKeysAreMarshalled(t *testing.T) {
	tests := []struct {
		name string
		v    any
		keys []string
	}{
		{"application", Application{}, []string{"health"}},
		{"discovered application", DiscoveredApplication{}, []string{"health"}},
		{"stack", Stack{}, []string{"health"}},
		{"container", Container{}, []string{"health", "exit_code"}},
		{"check", Check{}, []string{"application_id"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(tt.v)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(body, &m); err != nil {
				t.Fatal(err)
			}
			for _, k := range tt.keys {
				if _, ok := m[k]; !ok {
					t.Errorf("%s: key %q missing from %s", tt.name, k, body)
				}
			}
		})
	}
}
