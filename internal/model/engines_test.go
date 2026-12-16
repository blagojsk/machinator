package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestEngineKindValid(t *testing.T) {
	tests := []struct {
		kind EngineKind
		want bool
	}{
		{EngineKindPostgreSQL, true},
		{EngineKindNginx, true},
		{"postgres", false},
		{"mysql", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			if got := tt.kind.Valid(); got != tt.want {
				t.Errorf("EngineKind(%q).Valid() = %v, want %v", tt.kind, got, tt.want)
			}
		})
	}
	if len(EngineKinds) != 2 {
		t.Errorf("EngineKinds lists %d kinds, want 2", len(EngineKinds))
	}
}

func TestNormalizeEngineURL(t *testing.T) {
	tests := []struct {
		name string
		kind EngineKind
		raw  string
		want string
		err  string
	}{
		{"postgresql fills port, database and sslmode", EngineKindPostgreSQL,
			"postgres://monitor:s3cret@db.internal", "postgres://monitor:s3cret@db.internal:5432/monitor?sslmode=prefer", ""},
		{"postgresql keeps what is given", EngineKindPostgreSQL,
			"postgresql://m:p@db:6543/app?sslmode=require", "postgres://m:p@db:6543/app?sslmode=require", ""},
		{"postgresql escapes a password", EngineKindPostgreSQL,
			"postgres://m:p%40ss%20word@db/app", "postgres://m:p%40ss%20word@db:5432/app?sslmode=prefer", ""},
		{"postgresql ipv6 host", EngineKindPostgreSQL,
			"postgres://m:p@[::1]/app", "postgres://m:p@[::1]:5432/app?sslmode=prefer", ""},
		{"postgresql no password", EngineKindPostgreSQL, "postgres://monitor@db.internal/app", "",
			"url must carry a user, a password and a host"},
		{"postgresql empty password", EngineKindPostgreSQL, "postgres://monitor:@db.internal/app", "",
			"url must carry a user, a password and a host"},
		{"postgresql no user", EngineKindPostgreSQL, "postgres://:pw@db.internal/app", "",
			"url must carry a user, a password and a host"},
		{"postgresql no host", EngineKindPostgreSQL, "postgres://monitor:pw@/app", "",
			"url must carry a user, a password and a host"},
		{"postgresql passfile", EngineKindPostgreSQL, "postgres://m:p@db/app?passfile=/root/.pgpass", "",
			"url may carry no parameter but sslmode"},
		{"postgresql service", EngineKindPostgreSQL, "postgres://m:p@db/app?service=prod", "",
			"url may carry no parameter but sslmode"},
		{"postgresql bad sslmode", EngineKindPostgreSQL, "postgres://m:p@db/app?sslmode=maybe", "",
			"url sslmode must be disable, allow, prefer, require, verify-ca or verify-full"},
		{"postgresql wrong scheme", EngineKindPostgreSQL, "mysql://m:p@db/app", "",
			"url must be a postgres or postgresql URL"},
		{"postgresql two path segments", EngineKindPostgreSQL, "postgres://m:p@db/a/b", "",
			"url must name one database"},
		{"postgresql unparseable", EngineKindPostgreSQL, "postgres://m:p@db:notaport/app", "",
			"url is not a valid URL"},
		{"nginx http", EngineKindNginx, "http://10.0.0.5/nginx_status", "http://10.0.0.5/nginx_status", ""},
		{"nginx https", EngineKindNginx, "https://web.internal:8443/status", "https://web.internal:8443/status", ""},
		{"nginx file scheme", EngineKindNginx, "file:///etc/passwd", "", "url must be an http or https URL"},
		{"nginx no host", EngineKindNginx, "http:///status", "", "url must be an http or https URL"},
		{"nginx empty", EngineKindNginx, "", "", "url must be an http or https URL"},
		{"unknown kind", "mysql", "mysql://a:b@c/d", "", "mysql is not an engine kind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeEngineURL(tt.kind, tt.raw)
			if tt.err != "" {
				if err == nil || err.Error() != tt.err {
					t.Fatalf("NormalizeEngineURL(%q) error = %v, want %q", tt.raw, err, tt.err)
				}
				if !errors.Is(err, ErrInvalidEngine) {
					t.Errorf("error %v is not ErrInvalidEngine", err)
				}
				if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), tt.raw) && tt.raw != "" {
					t.Errorf("the refusal %q quotes the URL", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeEngineURL(%q): %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("NormalizeEngineURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestEngineTargetMarshalsNoURL(t *testing.T) {
	raw, err := json.Marshal(EngineTarget{ID: "0a1b2c3d", HostID: "h", Kind: EngineKindNginx, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	for key := range keys {
		if strings.Contains(key, "url") || strings.Contains(key, "cipher") {
			t.Errorf("EngineTarget marshals the key %q", key)
		}
	}
	for _, want := range []string{"id", "host_id", "kind", "name", "database_id", "created_at", "latest"} {
		if _, ok := keys[want]; !ok {
			t.Errorf("EngineTarget has no %q key in %s", want, raw)
		}
	}
}

func TestEngineSampleMarshal(t *testing.T) {
	tests := []struct {
		name   string
		sample EngineSample
		has    []string
		hasNot []string
	}{
		{"absent carries neither object", EngineSample{TargetID: "t", Kind: EngineKindPostgreSQL},
			[]string{"target_id", "kind", "at", "present"}, []string{"postgresql", "nginx"}},
		{"present postgresql", EngineSample{TargetID: "t", Kind: EngineKindPostgreSQL, Present: true,
			PostgreSQL: &PostgreSQLSample{ConnectionsUsed: 3}}, []string{"postgresql"}, []string{"nginx"}},
		{"present nginx", EngineSample{TargetID: "t", Kind: EngineKindNginx, Present: true,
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

func TestValidRuleMetric(t *testing.T) {
	valid := []string{
		"cpu_percent", "memory_percent", "disk_max_percent", "load1",
		"postgresql.connections_used", "postgresql.connections_used_percent", "postgresql.database_bytes",
		"postgresql.cache_hit_ratio", "postgresql.replication_lag_seconds", "postgresql.longest_query_seconds",
		"nginx.active_connections", "nginx.reading", "nginx.writing", "nginx.waiting",
	}
	if len(RuleMetrics) != len(valid) {
		t.Errorf("RuleMetrics lists %d, want %d", len(RuleMetrics), len(valid))
	}
	for _, m := range valid {
		t.Run(m, func(t *testing.T) {
			if !ValidRuleMetric(m) {
				t.Errorf("ValidRuleMetric(%q) = false", m)
			}
		})
	}
	for _, m := range []string{"postgresql.xact_commit", "postgresql.xact_rollback", "nginx.accepted",
		"nginx.handled", "nginx.requests", "postgres.connections_used", ""} {
		t.Run("not "+m, func(t *testing.T) {
			if ValidRuleMetric(m) {
				t.Errorf("ValidRuleMetric(%q) = true", m)
			}
		})
	}
}

func TestRuleMetricError(t *testing.T) {
	tests := []struct {
		metric string
		want   string
	}{
		{"cpu_percent", ""},
		{"postgresql.connections_used_percent", ""},
		{"postgresql.xact_commit", "postgresql.xact_commit is a counter and a counter only rises"},
		{"nginx.requests", "nginx.requests is a counter and a counter only rises"},
		{"postgres.connections_used", `unknown metric "postgres.connections_used"`},
		{"", `unknown metric ""`},
	}
	for _, tt := range tests {
		t.Run(tt.metric, func(t *testing.T) {
			err := RuleMetricError(tt.metric)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("RuleMetricError = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidRuleMetric) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("RuleMetricError = %v, want ErrInvalidRuleMetric containing %q", err, tt.want)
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

func TestMonitorOnlyAndUnknownKindSentences(t *testing.T) {
	if !IsMonitorOnlyRefusal(ErrTextMonitorOnly) || IsMonitorOnlyRefusal("something else") {
		t.Error("IsMonitorOnlyRefusal does not tell the monitor-only sentence from another")
	}
	if !IsUnknownKindRefusal(UnknownKindText(ConfigureEngines)) || IsUnknownKindRefusal("unit not found") {
		t.Error("IsUnknownKindRefusal does not tell an unknown-kind sentence from another")
	}
}
