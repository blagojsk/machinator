package model

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// EngineKind names a program on a host whose own metrics an agent of an earlier release read: postgresql or nginx.
type EngineKind string

// EngineSample is one reading of an engine target. Exactly the object Kind names is set when Present is true and
// neither is when it is false: an engine that is not there is reported, never an error.
type EngineSample struct {
	TargetID   string            `json:"target_id"`
	Kind       EngineKind        `json:"kind"`
	At         time.Time         `json:"at"`
	Present    bool              `json:"present"`
	PostgreSQL *PostgreSQLSample `json:"postgresql,omitempty"`
	Nginx      *NginxSample      `json:"nginx,omitempty"`
}

// PostgreSQLSample is what the PostgreSQL collector reads. XactCommit and XactRollback are cumulative counters, as
// Sample.NetRx is; CacheHitRatio is over the interval since the previous sample and nil when there is no interval
// to measure: the first sample of a run, an interval with no block traffic or one where the counters went back.
// The Min and Max fields are set by a rollup tier only, and are nil where no sample in the bucket had a ratio.
type PostgreSQLSample struct {
	ConnectionsUsed       int64    `json:"connections_used"`
	ConnectionsMax        int64    `json:"connections_max"`
	DatabaseBytes         int64    `json:"database_bytes"`
	XactCommit            int64    `json:"xact_commit"`
	XactRollback          int64    `json:"xact_rollback"`
	CacheHitRatio         *float64 `json:"cache_hit_ratio,omitempty"`
	IsReplica             bool     `json:"is_replica"`
	ReplicationLagSeconds float64  `json:"replication_lag_seconds"`
	LongestQuerySeconds   float64  `json:"longest_query_seconds"`

	MinConnectionsUsed int64    `json:"min_connections_used,omitempty"`
	MaxConnectionsUsed int64    `json:"max_connections_used,omitempty"`
	MinCacheHitRatio   *float64 `json:"min_cache_hit_ratio,omitempty"`
	MaxCacheHitRatio   *float64 `json:"max_cache_hit_ratio,omitempty"`
}

// NginxSample is what nginx's stub_status says. Accepted, Handled and Requests are cumulative counters. The Min and
// Max fields are set by a rollup tier only.
type NginxSample struct {
	ActiveConnections int64 `json:"active_connections"`
	Accepted          int64 `json:"accepted"`
	Handled           int64 `json:"handled"`
	Requests          int64 `json:"requests"`
	Reading           int64 `json:"reading"`
	Writing           int64 `json:"writing"`
	Waiting           int64 `json:"waiting"`

	MinActiveConnections int64 `json:"min_active_connections,omitempty"`
	MaxActiveConnections int64 `json:"max_active_connections,omitempty"`
}

// EnginesSpec is configure_engines' payload: the whole of a host's engine configuration, never a change to it.
// Revision names the targets it was rendered from.
type EnginesSpec struct {
	Revision string             `json:"revision"`
	Targets  []EngineTargetSpec `json:"targets"`
}

// EngineTargetSpec is one target as the agent is told it. Container and User are set for a managed database, which
// the agent reaches through its container with no credential; URL is set for every other target and is opened
// from the store for this command alone.
type EngineTargetSpec struct {
	ID        string     `json:"id"`
	Kind      EngineKind `json:"kind"`
	Name      string     `json:"name"`
	Container string     `json:"container,omitempty"`
	User      string     `json:"user,omitempty"`
	URL       string     `json:"url,omitempty"`
}

// RuleMetrics is every metric a threshold alert rule may name. A rule an earlier release stored may name an engine's,
// which nothing samples any more: it stays listed and never fires.
var RuleMetrics = []string{MetricCPUPercent, MetricMemoryPercent, MetricDiskMaxPercent, MetricLoad1}

// ValidRuleMetric reports whether name is a metric a rule may watch.
func ValidRuleMetric(name string) bool { return slices.Contains(RuleMetrics, name) }

// RuleMetricError is nil for a metric a rule may watch and otherwise the sentence every door and the store refuse it
// with.
func RuleMetricError(name string) error {
	if ValidRuleMetric(name) {
		return nil
	}
	return Refused(fmt.Errorf("%w: unknown metric %q", ErrInvalidRuleMetric, name))
}

// ErrInvalidRuleMetric is what a refused rule metric wraps.
var ErrInvalidRuleMetric = errors.New("invalid rule metric")
