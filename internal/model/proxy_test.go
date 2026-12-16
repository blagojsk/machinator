package model

import (
	"strings"
	"testing"
)

// TestInstantLabel is table-driven over the sanitising InstantLabel does: the
// DNS label alphabet an instant address's first component may use, lower-
// cased, with everything else collapsed to a hyphen and never leading,
// trailing or overrunning the 63-character ceiling a DNS label carries.
func TestInstantLabel(t *testing.T) {
	tests := []struct {
		name        string
		application string
		environment string
		want        string
	}{
		{"the ordinary case", "shop", "production", "shop-production"},
		{"upper case is folded", "Shop", "Production", "shop-production"},
		{"a dot and an underscore become a hyphen", "my.app", "stage_2", "my-app-stage-2"},
		{"a run of invalid characters collapses to one hyphen", "shop!!!", "prod", "shop-prod"},
		{"a leading or trailing hyphen on either name is trimmed", "-shop-", "-prod-", "shop-prod"},
		{"an environment with nothing valid leaves the application alone", "shop", "!!!", "shop"},
		{"an application with nothing valid leaves the environment alone", "!!!", "prod", "prod"},
		{"neither name has anything valid", "!!!", "???", ""},
		{
			"over 63 characters combined truncates the environment, not the application",
			"storefront",
			"a-very-long-environment-name-that-does-not-fit-once-combined-with-the-application",
			"storefront-a-very-long-environment-name-that-does-not-fit-once",
		},
		{
			"an application alone over 63 characters is truncated on its own, dropping the environment",
			"a-very-long-application-name-that-on-its-own-already-overruns-the-limit-by-itself",
			"production",
			"a-very-long-application-name-that-on-its-own-already-overruns-t",
		},
		{
			"truncation never leaves a trailing hyphen",
			strings.Repeat("a", 62) + "-extra",
			"production",
			strings.Repeat("a", 62),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := InstantLabel(tt.application, tt.environment)
			if got != tt.want {
				t.Errorf("InstantLabel(%q, %q) = %q, want %q", tt.application, tt.environment, got, tt.want)
			}
			if len(got) > dnsLabelMax {
				t.Errorf("InstantLabel(%q, %q) = %q, %d characters, want at most %d",
					tt.application, tt.environment, got, len(got), dnsLabelMax)
			}
			if got != "" && (got[0] == '-' || got[len(got)-1] == '-') {
				t.Errorf("InstantLabel(%q, %q) = %q, starts or ends with a hyphen", tt.application, tt.environment, got)
			}
		})
	}
}
