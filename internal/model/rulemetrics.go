package model

import (
	"errors"
	"fmt"
	"slices"
)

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
