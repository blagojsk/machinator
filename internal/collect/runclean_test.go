package collect

import (
	"context"
	"strings"
	"testing"
)

func TestRunCleanGivesTheChildExactlyTheEnvironment(t *testing.T) {
	t.Setenv("MACHINATOR_AGENT_TOKEN", "sentinel-agent-token")
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{"one variable", []string{"A=b"}, "A=b\n"},
		{"two variables", []string{"A=b", "C=d e"}, "A=b\nC=d e\n"},
		{"none", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := ExecRunner{}.RunClean(context.Background(), tc.env, "/usr/bin/env")
			if err != nil {
				t.Fatalf("RunClean: %v", err)
			}
			if got := string(out); got != tc.want || strings.Contains(got, "sentinel") {
				t.Errorf("the child's environment was %q, want %q", got, tc.want)
			}
		})
	}
}
