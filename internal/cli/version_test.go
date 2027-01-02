package cli

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	info := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: "github.com/blagojsk/machinator/v2", Version: v}}
	}
	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{name: "a clean tagged commit", info: info("v0.34.0"), ok: true, want: "0.34.0"},
		{name: "a modified tree at a tag", info: info("v0.34.0+dirty"), ok: true, want: "0.34.0+dirty"},
		{name: "a commit past a tag", info: info("v0.34.1-0.20261222101500-0123456789ab"), ok: true,
			want: "0.34.1-0.20261222101500-0123456789ab"},
		{name: "a modified tree past a tag", info: info("v0.34.1-0.20261222101500-0123456789ab+dirty"), ok: true,
			want: "0.34.1-0.20261222101500-0123456789ab+dirty"},
		{name: "no VCS information", info: info("(devel)"), ok: true, want: "dev"},
		{name: "no module version", info: info(""), ok: true, want: "dev"},
		{name: "no build info", want: "dev"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildVersion(tc.info, tc.ok); got != tc.want {
				t.Errorf("buildVersion() = %q, want %q", got, tc.want)
			}
		})
	}
}
