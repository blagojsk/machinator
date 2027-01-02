package model

import (
	"encoding/json"
	"errors"
	"strings"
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

func TestReportWithNoEnginesMarshalsNeitherKey(t *testing.T) {
	raw, err := json.Marshal(Report{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "engines") {
		t.Errorf("a report with no engines marshals %s", raw)
	}
}

func TestEngineSampleMarshal(t *testing.T) {
	tests := []struct {
		name   string
		sample EngineSample
		has    []string
		hasNot []string
	}{
		{"absent carries neither object", EngineSample{TargetID: "t", Kind: "postgresql"},
			[]string{"target_id", "kind", "at", "present"}, []string{"postgresql", "nginx"}},
		{"present postgresql", EngineSample{TargetID: "t", Kind: "postgresql", Present: true,
			PostgreSQL: &PostgreSQLSample{ConnectionsUsed: 3}}, []string{"postgresql"}, []string{"nginx"}},
		{"present nginx", EngineSample{TargetID: "t", Kind: "nginx", Present: true,
			Nginx: &NginxSample{ActiveConnections: 3}}, []string{"nginx"}, []string{"postgresql"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.sample)
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatal(err)
			}
			for _, k := range tt.has {
				if _, ok := keys[k]; !ok {
					t.Errorf("%s has no %q", raw, k)
				}
			}
			for _, k := range tt.hasNot {
				if _, ok := keys[k]; ok {
					t.Errorf("%s has %q", raw, k)
				}
			}
		})
	}
}
