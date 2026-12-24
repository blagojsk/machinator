package model

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
)

// EngineKind names a program on a host whose own metrics machinator reads. The two constants are the whole
// vocabulary: a third is a new constant here, the check in the next migration, a collector, a sample table and a
// change that proposed it.
type EngineKind string

// The engines. EngineKindPostgreSQL is spelled as EnginePostgreSQL is, so one engine has one name.
const (
	EngineKindPostgreSQL EngineKind = "postgresql"
	EngineKindNginx      EngineKind = "nginx"
)

// EngineKinds is every engine kind, in the order a picker offers them.
var EngineKinds = []EngineKind{EngineKindPostgreSQL, EngineKindNginx}

// Valid reports whether k is a known engine kind.
func (k EngineKind) Valid() bool { return slices.Contains(EngineKinds, k) }

// EnginesTarget is configure_engines' Target: the command carries a host's whole engine configuration, so what it
// is aimed at is a constant, as configure_proxy's is.
const EnginesTarget = "engines"

// DefaultNginxStatusURL is what an nginx target stored with no URL is probed at.
const DefaultNginxStatusURL = "http://127.0.0.1/nginx_status"

// ErrInvalidEngine is what every refusal of an engine target wraps, so a door answers 400 for the whole family
// with one errors.Is.
var ErrInvalidEngine = errors.New("invalid engine")

// engineRefusal is a refusal whose text is its whole message, so a door shows the sentence and never a prefix.
type engineRefusal string

func (e engineRefusal) Error() string { return string(e) }

func (e engineRefusal) Is(target error) bool { return target == ErrInvalidEngine }

// NewEngineRefusal is a refusal of an engine target carrying exactly message, which matches ErrInvalidEngine.
func NewEngineRefusal(message string) error { return engineRefusal(message) }

// EngineTarget is one engine machinator is asked to read on a host. It has no field for a connection URL: the URL
// is sealed in the store and is never returned by any read.
type EngineTarget struct {
	ID     string     `json:"id"`
	HostID string     `json:"host_id"`
	Kind   EngineKind `json:"kind"`
	Name   string     `json:"name"` // unique per host; the path segment the target is addressed by
	// DatabaseID is the managed database a postgresql target is read through, and "" for a target reached by URL.
	DatabaseID string    `json:"database_id"`
	CreatedAt  time.Time `json:"created_at"`
	// Latest is the newest sample, or nil before the first one.
	Latest *EngineSample `json:"latest"`
}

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

const (
	errEngineURLCredentials = "url must carry a user, a password and a host"
	errEngineURLNotHTTP     = "url must be an http or https URL"
)

// sslModes is the sslmode values a PostgreSQL URL may carry.
var sslModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

// NormalizeEngineURL checks an engine target's URL for its kind and returns the form that is stored. For
// postgresql it requires a postgres or postgresql scheme, a user, a non-empty password and a host, fills port 5432,
// the database (the user's name) and sslmode=prefer where absent and refuses any other query parameter, so nothing
// is left for a password file, a service file or the agent's environment to supply. For nginx it requires http or
// https with a host. A refusal is its own sentence and never quotes the URL, which is a secret.
func NormalizeEngineURL(kind EngineKind, raw string) (string, error) {
	switch kind {
	case EngineKindPostgreSQL:
		return normalizePostgresURL(raw)
	case EngineKindNginx:
		return normalizeNginxURL(raw)
	}
	return "", NewEngineRefusal(fmt.Sprintf("%s is not an engine kind", kind))
}

func normalizePostgresURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", NewEngineRefusal("url is not a valid URL")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return "", NewEngineRefusal("url must be a postgres or postgresql URL")
	}
	password, hasPassword := u.User.Password()
	if u.User == nil || u.User.Username() == "" || !hasPassword || password == "" || u.Hostname() == "" {
		return "", NewEngineRefusal(errEngineURLCredentials)
	}
	user := u.User.Username()
	database := strings.TrimPrefix(u.Path, "/")
	if strings.Contains(database, "/") {
		return "", NewEngineRefusal("url must name one database")
	}
	if database == "" {
		database = user
	}
	sslmode := "prefer"
	for key, values := range u.Query() {
		if key != "sslmode" || len(values) != 1 {
			return "", NewEngineRefusal("url may carry no parameter but sslmode")
		}
		if !slices.Contains(sslModes, values[0]) {
			return "", NewEngineRefusal("url sslmode must be disable, allow, prefer, require, verify-ca or verify-full")
		}
		sslmode = values[0]
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	out := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(u.Hostname(), port),
		Path:     "/" + database,
		RawQuery: "sslmode=" + sslmode,
	}
	return out.String(), nil
}

func normalizeNginxURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", NewEngineRefusal(errEngineURLNotHTTP)
	}
	return u.String(), nil
}

// The metrics a threshold alert rule may watch beyond the four host metrics, each its engine and its field joined
// by a dot. The five cumulative counters are deliberately not here: a threshold on a counter that only rises fires
// once and never clears.
const (
	MetricPostgreSQLConnectionsUsed        = "postgresql.connections_used"
	MetricPostgreSQLConnectionsUsedPercent = "postgresql.connections_used_percent"
	MetricPostgreSQLDatabaseBytes          = "postgresql.database_bytes"
	MetricPostgreSQLCacheHitRatio          = "postgresql.cache_hit_ratio"
	MetricPostgreSQLReplicationLag         = "postgresql.replication_lag_seconds"
	MetricPostgreSQLLongestQuery           = "postgresql.longest_query_seconds"
	MetricNginxActiveConnections           = "nginx.active_connections"
	MetricNginxReading                     = "nginx.reading"
	MetricNginxWriting                     = "nginx.writing"
	MetricNginxWaiting                     = "nginx.waiting"
)

// RuleMetrics is every metric a threshold alert rule may name: the four host metrics and the ten engine metrics.
var RuleMetrics = []string{
	MetricCPUPercent, MetricMemoryPercent, MetricDiskMaxPercent, MetricLoad1,
	MetricPostgreSQLConnectionsUsed, MetricPostgreSQLConnectionsUsedPercent, MetricPostgreSQLDatabaseBytes,
	MetricPostgreSQLCacheHitRatio, MetricPostgreSQLReplicationLag, MetricPostgreSQLLongestQuery,
	MetricNginxActiveConnections, MetricNginxReading, MetricNginxWriting, MetricNginxWaiting,
}

// ValidRuleMetric reports whether name is a metric a rule may watch.
func ValidRuleMetric(name string) bool { return slices.Contains(RuleMetrics, name) }

// RuleMetricError is nil for a metric a rule may watch and otherwise the sentence every door and the store refuse it
// with: one for a cumulative counter, which only rises, and one for a name that is no metric at all.
func RuleMetricError(name string) error {
	if ValidRuleMetric(name) {
		return nil
	}
	if slices.Contains(cumulativeCounters, name) {
		return Refused(fmt.Errorf("%w: %s is a counter and a counter only rises, so a threshold on it would fire once "+
			"and never clear", ErrInvalidRuleMetric, name))
	}
	return Refused(fmt.Errorf("%w: unknown metric %q", ErrInvalidRuleMetric, name))
}

// ErrInvalidRuleMetric is what a refused rule metric wraps.
var ErrInvalidRuleMetric = errors.New("invalid rule metric")

// cumulativeCounters are the engine fields that count since the engine started and so are not nameable by a rule.
var cumulativeCounters = []string{
	"postgresql.xact_commit", "postgresql.xact_rollback", "nginx.accepted", "nginx.handled", "nginx.requests",
}
