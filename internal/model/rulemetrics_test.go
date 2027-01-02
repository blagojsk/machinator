package model

import (
	"errors"
	"testing"
)

func TestRuleMetricError(t *testing.T) {
	tests := []struct {
		metric string
		want   string
	}{
		{"cpu_percent", ""},
		{"memory_percent", ""},
		{"disk_max_percent", ""},
		{"load1", ""},
		{"postgresql.connections_used_percent", `invalid rule metric: unknown metric "postgresql.connections_used_percent"`},
		{"nginx.active_connections", `invalid rule metric: unknown metric "nginx.active_connections"`},
		{"nginx.requests", `invalid rule metric: unknown metric "nginx.requests"`},
		{"", `invalid rule metric: unknown metric ""`},
	}
	for _, tt := range tests {
		t.Run(tt.metric, func(t *testing.T) {
			if got := ValidRuleMetric(tt.metric); got != (tt.want == "") {
				t.Errorf("ValidRuleMetric = %v", got)
			}
			err := RuleMetricError(tt.metric)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("RuleMetricError = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidRuleMetric) || !errors.Is(err, ErrRefused) || err.Error() != tt.want {
				t.Errorf("RuleMetricError = %v, want %q", err, tt.want)
			}
		})
	}
}
