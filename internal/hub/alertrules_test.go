package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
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

// TestEvaluateEngineMetricRules drives a rule on an engine metric against engine targets' latest samples: the
// worst present target decides and is named, a host with no target or only absent ones is not evaluated and a
// firing rule is not cleared by that, a zero connection maximum is skipped, and a rule clears once no target
// breaches.
func TestEvaluateEngineMetricRules(t *testing.T) {
	ctx := context.Background()
	pg := func(used, max int64) *model.PostgreSQLSample {
		return &model.PostgreSQLSample{ConnectionsUsed: used, ConnectionsMax: max}
	}
	type reading struct {
		target  string
		present bool
		pg      *model.PostgreSQLSample
	}
	tests := []struct {
		name      string
		metric    string
		op        string
		threshold float64
		targets   []string
		readings  []reading
		want      []string // message fragments of the events, in order; nil is no event
	}{
		{"percent computed on read", model.MetricPostgreSQLConnectionsUsedPercent, model.OpGreaterThan, 80,
			[]string{"main"}, []reading{{"main", true, pg(90, 100)}}, []string{"postgresql.connections_used_percent on db-1 (main) is 90.00"}},
		{"under the threshold", model.MetricPostgreSQLConnectionsUsedPercent, model.OpGreaterThan, 80,
			[]string{"main"}, []reading{{"main", true, pg(70, 100)}}, nil},
		{"zero maximum is skipped", model.MetricPostgreSQLConnectionsUsedPercent, model.OpGreaterThan, 0,
			[]string{"main"}, []reading{{"main", true, pg(5, 0)}}, nil},
		{"a ratio the collector could not measure is not evaluated", model.MetricPostgreSQLCacheHitRatio, model.OpLessThan, 0.5,
			[]string{"main"}, []reading{{"main", true, pg(5, 100)}}, nil},
		{"no target of the kind", model.MetricPostgreSQLConnectionsUsed, model.OpGreaterThan, 0, nil, nil, nil},
		{"absent sample is skipped", model.MetricPostgreSQLConnectionsUsed, model.OpGreaterThan, 0,
			[]string{"main"}, []reading{{"main", false, nil}}, nil},
		{"two targets, the worse one is named", model.MetricPostgreSQLConnectionsUsed, model.OpGreaterThan, 50,
			[]string{"a", "b"}, []reading{{"a", true, pg(60, 100)}, {"b", true, pg(95, 100)}},
			[]string{"on db-1 (b) is 95.00"}},
		{"two targets with lt, the lower one is named", model.MetricPostgreSQLConnectionsUsed, model.OpLessThan, 50,
			[]string{"a", "b"}, []reading{{"a", true, pg(40, 100)}, {"b", true, pg(10, 100)}},
			[]string{"on db-1 (b) is 10.00"}},
		{"an absent target does not hide a breaching one", model.MetricPostgreSQLConnectionsUsed, model.OpGreaterThan, 50,
			[]string{"a", "b"}, []reading{{"a", false, nil}, {"b", true, pg(95, 100)}},
			[]string{"on db-1 (b) is 95.00"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			for _, name := range tt.targets {
				f.set(t, EngineInput{Kind: model.EngineKindPostgreSQL, Name: name, URL: engineURL})
			}
			ids := map[string]string{}
			for _, name := range tt.targets {
				target, err := f.org.EngineTargetByName(ctx, f.host.ID, name)
				if err != nil {
					t.Fatal(err)
				}
				ids[name] = target.ID
			}
			for _, r := range tt.readings {
				sample := model.EngineSample{TargetID: ids[r.target], Kind: model.EngineKindPostgreSQL,
					At: f.clock.Now(), Present: r.present, PostgreSQL: r.pg}
				if _, err := f.org.AddEngineSamples(ctx, f.host.ID, []model.EngineSample{sample}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
				Name: "pg", Metric: tt.metric, Op: tt.op, Threshold: tt.threshold,
				Severity: model.Warning, Enabled: true}, f.host.Name); err != nil {
				t.Fatalf("CreateAlertRule: %v", err)
			}
			f.events.take()
			f.evaluateAlertRules(ctx)
			f.evaluateAlertRules(ctx)
			var got []string
			for _, e := range f.events.take() {
				if e.Kind != model.EventRuleFired {
					t.Errorf("unexpected %s event %q", e.Kind, e.Message)
				}
				got = append(got, e.Message)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("events = %q, want %d containing %q", got, len(tt.want), tt.want)
			}
			for i, w := range tt.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("event %d = %q, want it to contain %q", i, got[i], w)
				}
			}
		})
	}
}

// TestEngineMetricRuleHoldsAndClears covers for_seconds, the clear, and an absent sample leaving a firing rule
// alone, with the nginx kind.
func TestEngineMetricRuleHoldsAndClears(t *testing.T) {
	ctx := context.Background()
	f := newEngineFixture(t)
	f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
	target, err := f.org.EngineTargetByName(ctx, f.host.ID, "web")
	if err != nil {
		t.Fatal(err)
	}
	sample := func(present bool, waiting int64) {
		t.Helper()
		s := model.EngineSample{TargetID: target.ID, Kind: model.EngineKindNginx, At: f.clock.Now(), Present: present}
		if present {
			s.Nginx = &model.NginxSample{Waiting: waiting}
		}
		if _, err := f.org.AddEngineSamples(ctx, f.host.ID, []model.EngineSample{s}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
		Name: "idle", Metric: model.MetricNginxWaiting, Op: model.OpGreaterThan, Threshold: 10, ForSeconds: 60,
		Severity: model.Critical, Enabled: true}, ""); err != nil {
		t.Fatal(err)
	}
	f.events.take()
	steps := []struct {
		name    string
		advance time.Duration
		put     func()
		want    []string
	}{
		{"breach starts", 0, func() { sample(true, 50) }, nil},
		{"held 30s", 30 * time.Second, func() { sample(true, 50) }, nil},
		{"held 61s fires naming the target", 31 * time.Second, func() { sample(true, 50) }, []string{model.EventRuleFired}},
		{"absent sample neither clears nor fires", time.Minute, func() { sample(false, 0) }, nil},
		{"recovery clears", time.Minute, func() { sample(true, 1) }, []string{model.EventRuleCleared}},
		{"nothing further", time.Minute, func() { sample(true, 1) }, nil},
	}
	for _, st := range steps {
		f.clock.advance(st.advance)
		st.put()
		f.evaluateAlertRules(ctx)
		var kinds []string
		for _, e := range f.events.take() {
			kinds = append(kinds, e.Kind)
			if !strings.Contains(e.Message, "db-1 (web)") && e.Kind == model.EventRuleFired {
				t.Errorf("%s: message %q does not name the target", st.name, e.Message)
			}
		}
		if strings.Join(kinds, ",") != strings.Join(st.want, ",") {
			t.Errorf("%s: events %v, want %v", st.name, kinds, st.want)
		}
	}
}

// TestCreateAlertRuleRefusesMetrics checks Service refuses a counter and an unknown metric before it resolves a
// host or writes anything, with the sentence a door shows.
func TestCreateAlertRuleRefusesMetrics(t *testing.T) {
	f := newFixture(t)
	tests := []struct{ metric, want string }{
		{"nginx.requests", "a counter only rises"},
		{"postgresql.xact_rollback", "a counter only rises"},
		{"bogus", "unknown metric"},
	}
	for _, tt := range tests {
		t.Run(tt.metric, func(t *testing.T) {
			_, err := f.CreateAlertRule(context.Background(), f.principal("claude"), model.AlertRule{
				Name: "r", Metric: tt.metric, Op: model.OpGreaterThan, Severity: model.Warning}, "no-such-host")
			if !errors.Is(err, model.ErrInvalidRuleMetric) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want ErrInvalidRuleMetric saying %q (and no host lookup first)", err, tt.want)
			}
		})
	}
}

// TestEngineMetricRuleSkipsStaleSamples holds an engine rule to a target that is still being sampled: an engine
// sample older than the host's own latest sample by more than the silence that makes a host offline is not
// evaluated, so it neither fires nor clears. Both are stamped by the agent's clock, which may be far from the hub's.
func TestEngineMetricRuleSkipsStaleSamples(t *testing.T) {
	ctx := context.Background()
	type step struct {
		age     time.Duration // how far the engine sample is behind the host's latest sample
		waiting int64
		want    []string
	}
	tests := []struct {
		name  string
		skew  time.Duration // how far the agent's clock is behind the hub's
		steps []step
	}{
		{"a stale breaching sample does not fire", 0, []step{{2 * time.Minute, 50, nil}}},
		{"a fresh breaching sample fires", 0, []step{{10 * time.Second, 50, []string{model.EventRuleFired}}}},
		{"an agent clock ten minutes behind is judged on its own clock", 10 * time.Minute,
			[]step{{10 * time.Second, 50, []string{model.EventRuleFired}}}},
		{"a stale breaching sample is stale on a skewed clock too", 10 * time.Minute,
			[]step{{2 * time.Minute, 50, nil}}},
		{"a stale healthy sample does not clear a firing rule", 0,
			[]step{{0, 50, []string{model.EventRuleFired}}, {2 * time.Minute, 1, nil}, {0, 1, []string{model.EventRuleCleared}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineFixture(t)
			f.set(t, EngineInput{Kind: model.EngineKindNginx, Name: "web"})
			target, err := f.org.EngineTargetByName(ctx, f.host.ID, "web")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.CreateAlertRule(ctx, f.principal("claude"), model.AlertRule{
				Name: "idle", Metric: model.MetricNginxWaiting, Op: model.OpGreaterThan, Threshold: 10,
				Severity: model.Critical, Enabled: true}, ""); err != nil {
				t.Fatal(err)
			}
			for i, st := range tt.steps {
				f.clock.advance(5*time.Minute + tt.skew) // past the fixture's own hub-stamped sample
				agentNow := f.clock.Now().Add(-tt.skew)
				if err := f.org.AddSample(ctx, f.host.ID, model.Sample{At: agentNow}); err != nil {
					t.Fatal(err)
				}
				s := model.EngineSample{TargetID: target.ID, Kind: model.EngineKindNginx, At: agentNow.Add(-st.age),
					Present: true, Nginx: &model.NginxSample{Waiting: st.waiting}}
				if _, err := f.org.AddEngineSamples(ctx, f.host.ID, []model.EngineSample{s}); err != nil {
					t.Fatal(err)
				}
				f.events.take()
				f.evaluateAlertRules(ctx)
				var kinds []string
				for _, e := range f.events.take() {
					kinds = append(kinds, e.Kind)
				}
				if strings.Join(kinds, ",") != strings.Join(st.want, ",") {
					t.Errorf("step %d: events %v, want %v", i, kinds, st.want)
				}
			}
		})
	}
}
