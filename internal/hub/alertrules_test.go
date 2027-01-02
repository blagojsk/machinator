package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// TestAlertRuleLifecycleEmitsActions checks the Service layer's own
// bookkeeping around the store: CreateAlertRule resolves a host by name,
// both it and DeleteAlertRule write the action event CLAUDE.md requires of
// every act call, and deleting twice is the same store.ErrNotFound every
// other resource gives.
func TestAlertRuleLifecycleEmitsActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	created, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 60, Severity: model.Warning, Enabled: true,
	}, host.Name)
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	if created.HostID != host.ID {
		t.Errorf("HostID = %q, want %q (resolved from the name)", created.HostID, host.ID)
	}

	rules, err := f.ListAlertRules(ctx, f.principal(""))
	if err != nil {
		t.Fatalf("ListAlertRules: %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "high-cpu" {
		t.Fatalf("ListAlertRules = %+v, want the one that was created", rules)
	}

	if err := f.DeleteAlertRule(ctx, f.principal("blagoj"), created.ID); err != nil {
		t.Fatalf("DeleteAlertRule: %v", err)
	}
	events := f.events.take()
	if len(events) != 2 {
		t.Fatalf("emitted %d events, want 2", len(events))
	}
	for i, want := range []string{"claude", "blagoj"} {
		if events[i].Kind != model.EventAction || events[i].Actor != want || events[i].Subject != "high-cpu" {
			t.Errorf("event %d = %+v, want an action on high-cpu by %s", i, events[i], want)
		}
	}

	if err := f.DeleteAlertRule(ctx, f.principal("blagoj"), created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want store.ErrNotFound", err)
	}
}

// TestDeleteAlertRuleClearsFiredHosts checks the one way a rule_fired could
// otherwise never resolve: deleting a rule while it is firing on a host
// emits rule_cleared for exactly that host, since the delete cascades the
// evaluator's own alert_rule_state away with it -- its only other way to
// ever emit one. A host whose breach has not yet crossed for_seconds, and
// one that never breached at all, get nothing: there was nothing open to
// clear for either.
func TestDeleteAlertRuleClearsFiredHosts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	fired := f.addHost(t, "web-1")
	breaching := f.addHost(t, "web-2")
	idle := f.addHost(t, "web-3")

	rule, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 60, Severity: model.Critical, Enabled: true,
	}, "")
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, fired, 95)
	f.evalHost(t, idle, 10)
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Fatalf("first tick over threshold emitted %v, want nothing (for_seconds not yet held)", got)
	}

	f.clock.advance(61 * time.Second)
	f.evaluateAlertRules(ctx)
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRuleFired || events[0].HostID != fired.ID {
		t.Fatalf("emitted %+v, want one rule_fired on %s", events, fired.Name)
	}

	// breaching starts its own breach only now -- too recently to have fired
	// by the time the rule is deleted below.
	f.evalHost(t, breaching, 95)
	f.evaluateAlertRules(ctx)
	f.events.take()

	if err := f.DeleteAlertRule(ctx, f.principal("blagoj"), rule.ID); err != nil {
		t.Fatalf("DeleteAlertRule: %v", err)
	}
	var cleared, actions []model.Event
	for _, e := range f.events.take() {
		switch e.Kind {
		case model.EventRuleCleared:
			cleared = append(cleared, e)
		case model.EventAction:
			actions = append(actions, e)
		}
	}
	if len(cleared) != 1 || cleared[0].HostID != fired.ID || cleared[0].Subject != rule.Name {
		t.Fatalf("cleared = %+v, want exactly one rule_cleared on %s", cleared, fired.Name)
	}
	if len(actions) != 1 {
		t.Fatalf("actions = %+v, want exactly one action event for the delete", actions)
	}
}

// TestCreateAlertRuleUnknownHost checks that naming a host that does not
// exist refuses the same way every other host-scoped call does, before
// anything is written.
func TestCreateAlertRuleUnknownHost(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan, Threshold: 90, Severity: model.Warning,
	}, "no-such-host")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want store.ErrNotFound", err)
	}
	if rules, err := f.ListAlertRules(ctx, f.principal("")); err != nil || len(rules) != 0 {
		t.Errorf("ListAlertRules = %+v, err = %v, want none stored", rules, err)
	}
}

// evalHost is one host's row on the latest sample the evaluator reads: the
// clock is frozen, so a report with no explicit At is stamped with it, and
// the evaluator reads whatever Ingest just wrote.
func (f *fixture) evalHost(t *testing.T, host model.Host, cpu float64) {
	t.Helper()
	r := report()
	r.Sample.CPUPercent = cpu
	f.ingest(t, host, r)
	f.events.take()
}

// TestEvaluateAlertRulesFiresAndClears drives the whole state machine a
// for_seconds > 0 rule goes through: no event while a breach has not held
// long enough, exactly one rule_fired once it has, silence on every later
// tick while it is still breaching, and exactly one rule_cleared once the
// metric recovers.
func TestEvaluateAlertRulesFiresAndClears(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	rule, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 60, Severity: model.Critical, Enabled: true,
	}, host.Name)
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, host, 95)
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Fatalf("first tick over threshold emitted %v, want nothing (for_seconds not yet held)", got)
	}

	f.clock.advance(30 * time.Second)
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Fatalf("30s into the breach emitted %v, want nothing (still under for_seconds)", got)
	}

	f.clock.advance(31 * time.Second)
	f.evaluateAlertRules(ctx)
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRuleFired || events[0].Subject != rule.Name || events[0].Severity != model.Critical {
		t.Fatalf("emitted %+v, want one critical rule_fired named %s", events, rule.Name)
	}

	// Still breaching: the second and third tick after firing say nothing.
	f.evaluateAlertRules(ctx)
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Errorf("still breaching emitted %v, want nothing (already fired)", got)
	}

	f.evalHost(t, host, 10)
	f.evaluateAlertRules(ctx)
	events = f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRuleCleared || events[0].Subject != rule.Name || events[0].Severity != model.Info {
		t.Fatalf("emitted %+v, want one informational rule_cleared named %s", events, rule.Name)
	}

	// A second pass with nothing breaching says nothing further.
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Errorf("a second clear pass emitted %v, want nothing", got)
	}
}

// TestEvaluateAlertRulesForSecondsZeroFiresImmediately checks the one
// exception to holding for for_seconds: 0 fires on the very first breach.
func TestEvaluateAlertRulesForSecondsZeroFiresImmediately(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 0, ForSeconds: 0, Severity: model.Warning, Enabled: true,
	}, host.Name); err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, host, 1)
	f.evaluateAlertRules(ctx)
	events := f.events.take()
	if len(events) != 1 || events[0].Kind != model.EventRuleFired {
		t.Fatalf("emitted %+v, want one rule_fired on the first tick", events)
	}
}

// TestEvaluateAlertRulesHostless checks that a rule with no HostID covers
// every host in its organization, and fires independently on each.
func TestEvaluateAlertRulesHostless(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.addHost(t, "web-1")
	b := f.addHost(t, "web-2")

	if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 0, Severity: model.Warning, Enabled: true,
	}, ""); err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, a, 95)
	f.evalHost(t, b, 95)
	f.evaluateAlertRules(ctx)
	events := f.events.take()
	if len(events) != 2 {
		t.Fatalf("emitted %d events, want one rule_fired per host", len(events))
	}
	seen := map[string]bool{}
	for _, e := range events {
		if e.Kind != model.EventRuleFired {
			t.Errorf("event %+v, want rule_fired", e)
		}
		seen[e.HostID] = true
	}
	if !seen[a.ID] || !seen[b.ID] {
		t.Errorf("events = %+v, want one naming each of %s and %s", events, a.ID, b.ID)
	}
}

// TestEvaluateAlertRulesDisabledIsSkipped checks that a disabled rule
// evaluates nothing at all, even while its metric is breaching.
func TestEvaluateAlertRulesDisabledIsSkipped(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 0, ForSeconds: 0, Severity: model.Warning, Enabled: false,
	}, host.Name); err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, host, 95)
	f.evaluateAlertRules(ctx)
	if got := f.events.takeKinds(); len(got) != 0 {
		t.Errorf("a disabled rule emitted %v, want nothing", got)
	}
}

// TestAlertRuleStateSurvivesRestart stands the evaluator's state in for a
// hub restart the same way TestRollupMarkSurvivesRestart does for the
// rollup ticker: a second Service, built fresh over the same store, must not
// re-fire a rule whose breach already fired before the restart.
func TestAlertRuleStateSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.addHost(t, "web-1")

	if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "high-cpu", Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 0, ForSeconds: 0, Severity: model.Warning, Enabled: true,
	}, host.Name); err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	f.events.take()

	f.evalHost(t, host, 95)
	f.evaluateAlertRules(ctx)
	if events := f.events.take(); len(events) != 1 || events[0].Kind != model.EventRuleFired {
		t.Fatalf("emitted %+v, want one rule_fired", events)
	}

	// The restart: a Service with no memory of the one above, over the same
	// store and the same (frozen) clock, watched by its own recorder.
	events2 := &recorder{}
	second := New(f.st, Config{Clock: f.clock.Now}, events2)
	second.evaluateAlertRules(ctx)
	if got := events2.takeKinds(); len(got) != 0 {
		t.Errorf("the restarted service emitted %v, want nothing (the breach had already fired)", got)
	}
}

// TestCreateAlertRuleRefusesMetrics checks Service refuses an engine metric as it refuses an unknown one, before it
// resolves a host or writes anything, with the sentence a door shows.
func TestCreateAlertRuleRefusesMetrics(t *testing.T) {
	f := newFixture(t)
	for _, metric := range []string{"nginx.active_connections", "postgresql.connections_used_percent", "bogus"} {
		t.Run(metric, func(t *testing.T) {
			_, err := f.CreateAlertRule(context.Background(), f.principal("operator"), model.AlertRule{
				Name: "r", Metric: metric, Op: model.OpGreaterThan, Severity: model.Warning}, "no-such-host")
			if !errors.Is(err, model.ErrInvalidRuleMetric) || !strings.Contains(err.Error(), "unknown metric") {
				t.Errorf("err = %v, want ErrInvalidRuleMetric saying the metric is unknown (and no host lookup first)", err)
			}
		})
	}
}

// TestEngineRuleOfAnEarlierRelease: a rule on an engine metric that an earlier release stored is listed, neither fires
// nor stops the rule after it, and can be removed.
func TestEngineRuleOfAnEarlierRelease(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	host := f.online(t, "web-1")
	engine := f.earlier(t, host).EngineRule
	storetest.Exec(t, f.st, `UPDATE alert_rules SET threshold = 0, for_seconds = 0, enabled = true WHERE id = $1`, engine)
	// Rules are read by name, so this one comes after the engine's.
	beside, err := f.CreateAlertRule(ctx, f.principal("operator"), model.AlertRule{Name: "zz-disk",
		Metric: model.MetricDiskMaxPercent, Op: model.OpGreaterThan, Threshold: 50, Severity: model.Warning,
		Enabled: true}, host.Name)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := f.ListAlertRules(ctx, f.principal(""))
	if err != nil || len(rules) != 2 || rules[0].ID != engine || rules[1].ID != beside.ID {
		t.Fatalf("ListAlertRules = %+v, %v; want the engine's rule and then the other", rules, err)
	}
	f.clock.advance(time.Minute)
	f.ingest(t, host, withDisk(report(), 90))
	f.events.take()
	f.evaluateAlertRules(ctx)
	if got := f.events.take(); len(got) != 1 || got[0].Kind != model.EventRuleFired || got[0].Subject != beside.Name {
		t.Errorf("events = %+v, want %s fired and nothing else", got, beside.Name)
	}
	if err := f.DeleteAlertRule(ctx, f.principal("operator"), engine); err != nil {
		t.Errorf("DeleteAlertRule: %v", err)
	}
	if rules, err = f.ListAlertRules(ctx, f.principal("")); err != nil || len(rules) != 1 {
		t.Errorf("ListAlertRules after the removal = %+v, %v; want one rule", rules, err)
	}
}
