package model

import (
	"errors"
	"testing"
)

func TestCheckBuildVariable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		remote bool
		rule   string // "" when the name is allowed
	}{
		{"DOCKER_HOST", false, RuleDockerName},
		{"DOCKER_CONFIG", false, RuleDockerName},
		{"DOCKER_BUILDKIT", false, RuleDockerPrefix},
		{"BUILDKIT_PROGRESS", false, RuleDockerPrefix},
		{"PATH", false, RuleDockerName},
		{"HOME", false, RuleDockerName},
		{"LD_PRELOAD", false, RuleDockerPrefix},
		{"GIT_SSH_COMMAND", false, RuleDockerPrefix},
		{"SSL_CERT_FILE", false, RuleDockerPrefix},
		{"GODEBUG", false, RuleRuntimeName},
		{"BASH_ENV", false, RuleRuntimeName},
		{"NPM_TOKEN", false, ""},
		{"DOCKERFILE_PATH", false, ""},
		{"MY_PATH", false, ""},
		{"GOOGLE_KEY", false, ""},
		{"XDOCKER_HOST", false, ""},
		{"HTTP_PROXY", false, ""},
		{"https_proxy", false, ""},
		{"HTTP_PROXY", true, RuleProxyRemoteHD},
		{"no_proxy", true, RuleProxyRemoteHD},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckBuildVariable(tc.name, tc.remote)
			if tc.rule == "" {
				if err != nil {
					t.Fatalf("%s refused: %v", tc.name, err)
				}
				return
			}
			var refused *BuildVariableError
			if !errors.As(err, &refused) || refused.Rule != tc.rule || refused.Name != tc.name {
				t.Fatalf("%s: error = %v, want rule %q", tc.name, err, tc.rule)
			}
		})
	}
}

func TestRemoteDockerHost(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]bool{
		"": false, "unix:///var/run/docker.sock": false, "tcp://10.0.0.5:2375": true, "ssh://root@host": true,
	} {
		if got := RemoteDockerHost(host); got != want {
			t.Errorf("RemoteDockerHost(%q) = %v, want %v", host, got, want)
		}
	}
}
