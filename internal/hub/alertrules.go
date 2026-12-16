package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// ruleEvalInterval is how often the evaluator compares every enabled alert
// rule against the latest sample of each host it covers.
const ruleEvalInterval = 30 * time.Second

// ListAlertRules returns the organization's alert rules.
func (s *Service) ListAlertRules(ctx context.Context, p model.Principal) ([]model.AlertRule, error) {
	return s.org(p).ListAlertRules(ctx)
}

// AlertRuleByID returns one alert rule.
func (s *Service) AlertRuleByID(ctx context.Context, p model.Principal, id string) (model.AlertRule, error) {
	r, err := s.org(p).AlertRuleByID(ctx, id)
	if err != nil {
		return model.AlertRule{}, fmt.Errorf("alert rule %q: %w", id, err)
	}
	return r, nil
}

// CreateAlertRule creates a threshold alert rule and records who created it.
// When host is not "", it is resolved the same way every other host-scoped
// call resolves one -- by id or by name -- so a caller of the API, MCP or the
// CLI never has to know which the rule ends up storing.
func (s *Service) CreateAlertRule(ctx context.Context, p model.Principal, r model.AlertRule, host string) (model.AlertRule, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.AlertRule{}, err
	}
	if err := model.RuleMetricError(r.Metric); err != nil {
		return model.AlertRule{}, err
	}
	if host != "" {
		resolved, err := s.ResolveHost(ctx, p, host)
		if err != nil {
			return model.AlertRule{}, err
		}
		r.HostID = resolved.ID
	}
	created, err := s.org(p).AddAlertRule(ctx, r)
	if err != nil {
		return model.AlertRule{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  created.Name,
		Message:  fmt.Sprintf("alert rule %s (%s %s %g) added by %s", created.Name, created.Metric, created.Op, created.Threshold, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// DeleteAlertRule removes an alert rule and records who removed it. The rule
// is read first so the event can name it: after the delete there is nothing
// left to ask.
//
// A rule that is currently firing is cleared on every host it fired on
// before the delete: the delete cascades alert_rule_state away with the
// rule, and with it the evaluator's only way to ever emit the rule_cleared
// that resolves the open alert -- deleting a firing rule is otherwise the
// one way an alert this package opens never closes.
func (s *Service) DeleteAlertRule(ctx context.Context, p model.Principal, id string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	r, err := org.AlertRuleByID(ctx, id)
	if err != nil {
		return fmt.Errorf("alert rule %q: %w", id, err)
	}
	firedHosts, err := org.FiredAlertRuleHosts(ctx, id)
	if err != nil {
		return fmt.Errorf("alert rule %q: %w", id, err)
	}
	if err := org.DeleteAlertRule(ctx, id); err != nil {
		return err
	}
	now := s.now()
	for _, hostID := range firedHosts {
		s.emit(ctx, p.OrgID, model.Event{
			At:       now,
			HostID:   hostID,
			Kind:     model.EventRuleCleared,
			Subject:  r.Name,
			Message:  fmt.Sprintf("%s: cleared because the rule was removed", r.Name),
			Severity: model.Info,
		})
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  r.Name,
		Message:  fmt.Sprintf("alert rule %s removed by %s", r.Name, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}

// evaluateAlertRules compares every enabled rule against the latest sample
// of each host it covers, in every organization. Like the uptime checker, it
// reloads the rule list across organizations on every tick and then acts
// through each rule's own organization handle: the tickers themselves belong
// to none, and every read or write after the reload does.
//
// A failure on one rule or one host is logged and does not stop the sweep,
// the same trade the rollup ticker makes: the next tick tries it again, and
// the other rules are not held hostage to one that is failing.
func (s *Service) evaluateAlertRules(ctx context.Context) {
	rules, err := s.st.Across().AlertRulesAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list alert rules", "error", err)
		return
	}
	now := s.now()
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		org := s.st.Org(rule.OrgID)
		hosts, err := s.alertRuleHosts(ctx, org, rule)
		if err != nil {
			s.log.Error("hub: list hosts for alert rule", "rule", rule.Name, "error", err)
			continue
		}
		for _, h := range hosts {
			s.evaluateAlertRuleOnHost(ctx, org, rule, h, now)
		}
	}
}

// alertRuleHosts is the set of hosts a rule covers: the one it names, or
// every host in its organization when it names none. A host a rule once
// named that has since been removed covers nothing rather than failing the
// whole sweep -- the same "gone means nothing to evaluate" ResolveHost's
// callers already get from store.ErrNotFound elsewhere.
func (s *Service) alertRuleHosts(ctx context.Context, org *store.OrgStore, rule model.AlertRule) ([]model.Host, error) {
	if rule.HostID == "" {
		return org.ListHosts(ctx)
	}
	h, err := org.HostByID(ctx, rule.HostID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return []model.Host{h}, nil
}

// evaluateAlertRuleOnHost compares one rule against one host's latest
// sample and advances the breach state the store keeps for the pair,
// firing or clearing the rule at most once per transition.
//
// Every transition emits before it persists the state that transition
// implies: emitting is what a restart cannot undo, so a state write that
// fails after it leaves the transition retryable on the next tick, at the
// cost of at most one duplicate event -- the alternative, persisting first,
// can lose a rule_fired or rule_cleared for good if the emit that was
// supposed to follow it never reaches the store.
func (s *Service) evaluateAlertRuleOnHost(ctx context.Context, org *store.OrgStore, rule model.AlertRule, h model.Host, now time.Time) {
	value, target, ok, err := s.ruleValue(ctx, org, rule, h)
	if err != nil {
		s.log.Error("hub: read engine samples for alert rule", "rule", rule.Name, "host", h.Name, "error", err)
		return
	}
	if !ok {
		return
	}
	breached := compareThreshold(rule.Op, value, rule.Threshold)
	state, found, err := org.AlertRuleState(ctx, rule.ID, h.ID)
	if err != nil {
		s.log.Error("hub: read alert rule state", "rule", rule.Name, "host", h.Name, "error", err)
		return
	}

	switch {
	case !breached:
		if !found {
			return
		}
		if state.Fired {
			if err := s.emitRuleEvent(ctx, rule, h, value, model.EventRuleCleared, model.Info, now, target); err != nil {
				s.log.Error("hub: emit rule_cleared", "rule", rule.Name, "host", h.Name, "error", err)
				return
			}
		}
		if err := org.ClearAlertRuleState(ctx, rule.ID, h.ID); err != nil {
			s.log.Error("hub: clear alert rule state", "rule", rule.Name, "host", h.Name, "error", err)
		}
	case found && state.Fired:
		// Already firing: the alert this opened stays open until it clears.
	case found && now.Sub(state.BreachedSince) >= time.Duration(rule.ForSeconds)*time.Second:
		if err := s.emitRuleEvent(ctx, rule, h, value, model.EventRuleFired, rule.Severity, now, target); err != nil {
			s.log.Error("hub: emit rule_fired", "rule", rule.Name, "host", h.Name, "error", err)
			return
		}
		if err := org.SetAlertRuleState(ctx, rule.ID, h.ID, state.BreachedSince, true); err != nil {
			s.log.Error("hub: set alert rule state", "rule", rule.Name, "host", h.Name, "error", err)
		}
	case found:
		// Still within for_seconds; nothing to do until it either clears or
		// crosses the threshold above.
	default:
		fired := rule.ForSeconds <= 0
		if fired {
			if err := s.emitRuleEvent(ctx, rule, h, value, model.EventRuleFired, rule.Severity, now, target); err != nil {
				s.log.Error("hub: emit rule_fired", "rule", rule.Name, "host", h.Name, "error", err)
				return
			}
		}
		if err := org.SetAlertRuleState(ctx, rule.ID, h.ID, now, fired); err != nil {
			s.log.Error("hub: set alert rule state", "rule", rule.Name, "host", h.Name, "error", err)
		}
	}
}

// emitRuleEvent writes the event a rule's firing or clearing raises, through
// Emit rather than emit: the caller needs to know whether it reached the
// store, since that is what decides whether the state transition beside it
// is safe to persist. kind and severity are the caller's, since a fired
// event carries the rule's own severity and a cleared one is always
// informational. target names the engine target an engine metric was read
// from, and is "" for a host metric.
func (s *Service) emitRuleEvent(ctx context.Context, rule model.AlertRule, h model.Host, value float64, kind string, severity model.Severity, now time.Time, target string) error {
	on := h.Name
	if target != "" {
		on = fmt.Sprintf("%s (%s)", h.Name, target)
	}
	return s.Emit(ctx, rule.OrgID, model.Event{
		At:       now,
		HostID:   h.ID,
		Kind:     kind,
		Subject:  rule.Name,
		Message:  fmt.Sprintf("%s: %s on %s is %.2f, %s %.2f", rule.Name, rule.Metric, on, value, opWord(rule.Op), rule.Threshold),
		Severity: severity,
	})
}

// opWord renders a rule's comparison for its event message.
func opWord(op string) string {
	if op == model.OpLessThan {
		return "below"
	}
	return "above"
}

// compareThreshold applies a rule's op.
func compareThreshold(op string, value, threshold float64) bool {
	if op == model.OpLessThan {
		return value < threshold
	}
	return value > threshold
}

// metricFromSample reads one of aiopsMetrics off a host's latest sample --
// the same vocabulary and the same derivation Anomalies and IncidentSummary
// use, so a rule watching disk_max_percent is scored the same way a query
// about it would answer.
func metricFromSample(sm model.Sample, metric string) (float64, bool) {
	if metric == model.MetricDiskMaxPercent {
		return diskMaxPercent(sm), true
	}
	return sampleMetric(sm, metric)
}

// ruleValue is the value a rule is compared against on one host and, for an
// engine metric, the name of the target it came from. A host metric comes
// from the host's latest sample. An engine metric comes from the worst
// present target of its kind -- the largest value for gt, the smallest for
// lt -- so a host is judged on the one target that breaches furthest. ok is
// false when there is nothing to compare: no latest sample, no target of the
// kind, every latest sample absent or older than the host's own latest sample by more than offlineAfter (the
// silence that makes a host offline; both are stamped by the agent's clock, so a skewed clock does not matter, and
// a target that stopped being sampled is not judged on its last reading), a host with no sample at all, or a connection percentage over a zero
// maximum. That is "not evaluated", never "cleared".
func (s *Service) ruleValue(ctx context.Context, org *store.OrgStore, rule model.AlertRule, h model.Host) (value float64, target string, ok bool, err error) {
	kind, engine := engineMetricKind(rule.Metric)
	if !engine {
		if h.Latest == nil {
			return 0, "", false, nil
		}
		value, ok = metricFromSample(*h.Latest, rule.Metric)
		return value, "", ok, nil
	}
	targets, err := org.EngineTargets(ctx, h.ID)
	if err != nil {
		return 0, "", false, err
	}
	if h.Latest == nil {
		return 0, "", false, nil
	}
	for _, t := range targets {
		if t.Kind != kind || t.Latest == nil || !t.Latest.Present || h.Latest.At.Sub(t.Latest.At) > s.offlineAfter {
			continue
		}
		v, has := engineMetricValue(*t.Latest, rule.Metric)
		if !has {
			continue
		}
		worse := v > value
		if rule.Op == model.OpLessThan {
			worse = v < value
		}
		if !ok || worse {
			value, target, ok = v, t.Name, true
		}
	}
	return value, target, ok, nil
}

// engineMetricKind reports which engine a rule metric belongs to.
func engineMetricKind(metric string) (model.EngineKind, bool) {
	switch {
	case strings.HasPrefix(metric, string(model.EngineKindPostgreSQL)+"."):
		return model.EngineKindPostgreSQL, true
	case strings.HasPrefix(metric, string(model.EngineKindNginx)+"."):
		return model.EngineKindNginx, true
	}
	return "", false
}

// engineMetricValue reads one engine metric off a present sample.
// connections_used_percent is computed here, since only the used count and
// the maximum are stored; over a zero maximum it has no value, and neither does a cache hit ratio the collector
// could not measure.
func engineMetricValue(sm model.EngineSample, metric string) (float64, bool) {
	if pg := sm.PostgreSQL; pg != nil {
		switch metric {
		case model.MetricPostgreSQLConnectionsUsed:
			return float64(pg.ConnectionsUsed), true
		case model.MetricPostgreSQLConnectionsUsedPercent:
			if pg.ConnectionsMax <= 0 {
				return 0, false
			}
			return float64(pg.ConnectionsUsed) / float64(pg.ConnectionsMax) * 100, true
		case model.MetricPostgreSQLDatabaseBytes:
			return float64(pg.DatabaseBytes), true
		case model.MetricPostgreSQLCacheHitRatio:
			if pg.CacheHitRatio == nil {
				return 0, false
			}
			return *pg.CacheHitRatio, true
		case model.MetricPostgreSQLReplicationLag:
			return pg.ReplicationLagSeconds, true
		case model.MetricPostgreSQLLongestQuery:
			return pg.LongestQuerySeconds, true
		}
	}
	if ng := sm.Nginx; ng != nil {
		switch metric {
		case model.MetricNginxActiveConnections:
			return float64(ng.ActiveConnections), true
		case model.MetricNginxReading:
			return float64(ng.Reading), true
		case model.MetricNginxWriting:
			return float64(ng.Writing), true
		case model.MetricNginxWaiting:
			return float64(ng.Waiting), true
		}
	}
	return 0, false
}
