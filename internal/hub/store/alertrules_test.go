package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func rule(name string) model.AlertRule {
	return model.AlertRule{
		Name: name, Metric: model.MetricCPUPercent, Op: model.OpGreaterThan,
		Threshold: 90, ForSeconds: 300, Severity: model.Warning, Enabled: true,
	}
}

func TestAddAlertRuleValidation(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")

	valid := rule("high-cpu")
	valid.HostID = hostID
	created, err := org.AddAlertRule(ctx, valid)
	if err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}
	if created.ID == "" {
		t.Error("AddAlertRule returned no id")
	}
	if created.OrgID != org.OrgID() {
		t.Errorf("AddAlertRule org = %q, want %q", created.OrgID, org.OrgID())
	}
	if created.CreatedAt.IsZero() {
		t.Error("AddAlertRule did not stamp created_at")
	}

	tests := []struct {
		name  string
		spoil func(r *model.AlertRule)
	}{
		{"no name", func(r *model.AlertRule) { r.Name = "" }},
		{"a name already taken", func(r *model.AlertRule) { r.Name = "high-cpu" }},
		{"an unknown metric", func(r *model.AlertRule) { r.Metric = "cpu" }},
		{"an unknown op", func(r *model.AlertRule) { r.Op = "eq" }},
		{"an unknown severity", func(r *model.AlertRule) { r.Severity = "fatal" }},
		{"a negative for_seconds", func(r *model.AlertRule) { r.ForSeconds = -1 }},
		{"a host in no organization at all", func(r *model.AlertRule) { r.HostID = "deadbeef" }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			r := rule("other")
			tt.spoil(&r)
			if _, err := org.AddAlertRule(ctx, r); err == nil {
				t.Errorf("AddAlertRule(%+v) succeeded, want an error", r)
			}
		})
	}
}

// TestAddAlertRuleHostInAnotherOrganization checks that a host belonging to
// a different organization is refused exactly like one that does not exist
// at all -- a rule must never be able to name a host it cannot see.
func TestAddAlertRuleHostInAnotherOrganization(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	otherHostID := addHost(t, s.Org(other.ID), "web-2")

	r := rule("high-cpu")
	r.HostID = otherHostID
	if _, err := org.AddAlertRule(ctx, r); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("AddAlertRule with another organization's host: err = %v, want store.ErrNotFound", err)
	}
}

func TestAlertRuleLookups(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	a, err := org.AddAlertRule(ctx, rule("high-cpu"))
	if err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}
	if _, err := org.AddAlertRule(ctx, rule("low-cpu")); err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}

	t.Run("the list is sorted by name", func(t *testing.T) {
		got, err := org.ListAlertRules(ctx)
		if err != nil {
			t.Fatalf("ListAlertRules: %v", err)
		}
		if len(got) != 2 || got[0].Name != "high-cpu" || got[1].Name != "low-cpu" {
			t.Fatalf("ListAlertRules = %+v, want high-cpu then low-cpu", got)
		}
	})

	t.Run("by id finds the rule", func(t *testing.T) {
		got, err := org.AlertRuleByID(ctx, a.ID)
		if err != nil {
			t.Fatalf("AlertRuleByID: %v", err)
		}
		if got != a {
			t.Errorf("AlertRuleByID = %+v, want %+v", got, a)
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		if _, err := org.AlertRuleByID(ctx, "deadbeef"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("delete removes it", func(t *testing.T) {
		if err := org.DeleteAlertRule(ctx, a.ID); err != nil {
			t.Fatalf("DeleteAlertRule: %v", err)
		}
		if _, err := org.AlertRuleByID(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("AlertRuleByID after delete: err = %v, want store.ErrNotFound", err)
		}
	})

	t.Run("deleting an unknown id is not found", func(t *testing.T) {
		if err := org.DeleteAlertRule(ctx, "deadbeef"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})
}

// TestAlertRulesAcrossOrganizations checks the one bypass this table has,
// the same shape ChecksAcrossOrganizations gives the uptime scheduler: every
// organization's rules, in one read, each carrying its own OrgID.
func TestAlertRulesAcrossOrganizations(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	if _, err := org.AddAlertRule(ctx, rule("high-cpu")); err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if _, err := s.Org(other.ID).AddAlertRule(ctx, rule("low-mem")); err != nil {
		t.Fatalf("AddAlertRule (other org): %v", err)
	}

	got, err := s.Across().AlertRulesAcrossOrganizations(ctx)
	if err != nil {
		t.Fatalf("AlertRulesAcrossOrganizations: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("AlertRulesAcrossOrganizations = %+v, want 2 rules", got)
	}

	found, err := s.Across().AlertRuleAcrossOrganizations(ctx, got[0].ID)
	if err != nil {
		t.Fatalf("AlertRuleAcrossOrganizations: %v", err)
	}
	if found.ID != got[0].ID {
		t.Errorf("AlertRuleAcrossOrganizations returned %+v, want %+v", found, got[0])
	}
	if _, err := s.Across().AlertRuleAcrossOrganizations(ctx, "deadbeef"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("AlertRuleAcrossOrganizations(unknown): err = %v, want store.ErrNotFound", err)
	}
}

// TestAlertRuleState covers the bookkeeping the evaluator keeps per rule and
// host: no row until a breach starts, SetAlertRuleState records it and
// whether it has fired, and ClearAlertRuleState removes it entirely, which is
// what makes the next breach start fresh.
func TestAlertRuleState(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	hostID := addHost(t, org, "web-1")
	r, err := org.AddAlertRule(ctx, rule("high-cpu"))
	if err != nil {
		t.Fatalf("AddAlertRule: %v", err)
	}

	if _, found, err := org.AlertRuleState(ctx, r.ID, hostID); err != nil {
		t.Fatalf("AlertRuleState: %v", err)
	} else if found {
		t.Fatal("AlertRuleState found a row before any breach was recorded")
	}

	since := base.Add(-time.Minute)
	if err := org.SetAlertRuleState(ctx, r.ID, hostID, since, false); err != nil {
		t.Fatalf("SetAlertRuleState: %v", err)
	}
	got, found, err := org.AlertRuleState(ctx, r.ID, hostID)
	if err != nil {
		t.Fatalf("AlertRuleState: %v", err)
	}
	if !found || !got.BreachedSince.Equal(since) || got.Fired {
		t.Fatalf("AlertRuleState = %+v, found=%v, want since=%v fired=false", got, found, since)
	}

	// The breach has now held long enough: the evaluator sets fired without
	// moving breached_since.
	if err := org.SetAlertRuleState(ctx, r.ID, hostID, since, true); err != nil {
		t.Fatalf("SetAlertRuleState (fired): %v", err)
	}
	got, found, err = org.AlertRuleState(ctx, r.ID, hostID)
	if err != nil {
		t.Fatalf("AlertRuleState: %v", err)
	}
	if !found || !got.BreachedSince.Equal(since) || !got.Fired {
		t.Fatalf("AlertRuleState after firing = %+v, found=%v, want since=%v fired=true", got, found, since)
	}

	if err := org.ClearAlertRuleState(ctx, r.ID, hostID); err != nil {
		t.Fatalf("ClearAlertRuleState: %v", err)
	}
	if _, found, err := org.AlertRuleState(ctx, r.ID, hostID); err != nil {
		t.Fatalf("AlertRuleState: %v", err)
	} else if found {
		t.Fatal("AlertRuleState found a row after ClearAlertRuleState")
	}

	// Clearing a row that is not there, and deleting the rule out from under
	// its own state, are both the ordinary cases they read as elsewhere in
	// this package: no error either way.
	if err := org.ClearAlertRuleState(ctx, r.ID, hostID); err != nil {
		t.Errorf("ClearAlertRuleState on an absent row: %v", err)
	}
	if err := org.SetAlertRuleState(ctx, r.ID, hostID, since, false); err != nil {
		t.Fatalf("SetAlertRuleState: %v", err)
	}
	if err := org.DeleteAlertRule(ctx, r.ID); err != nil {
		t.Fatalf("DeleteAlertRule: %v", err)
	}
	if _, found, err := org.AlertRuleState(ctx, r.ID, hostID); err != nil {
		t.Fatalf("AlertRuleState after the rule was deleted: %v", err)
	} else if found {
		t.Error("AlertRuleState still finds a row for a deleted rule; ON DELETE CASCADE did not run")
	}
}

// TestAlertRuleEngineMetrics: a new rule takes a host metric alone, and one on an engine metric, which an earlier
// release could make, is refused as an unknown metric is. One that is stored stays listed and can be deleted. The
// constraint of 032 still takes what that release wrote, and refuses what it refused: it was replaced once, not
// stacked, and running the file again leaves one.
func TestAlertRuleEngineMetrics(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()

	for _, metric := range model.RuleMetrics {
		t.Run("stores "+metric, func(t *testing.T) {
			r := rule("r-" + metric)
			r.Metric = metric
			created, err := org.AddAlertRule(ctx, r)
			if err != nil {
				t.Fatalf("AddAlertRule: %v", err)
			}
			got, err := org.AlertRuleByID(ctx, created.ID)
			if err != nil || got.Metric != metric {
				t.Errorf("AlertRuleByID = %+v, %v; want metric %q", got, err, metric)
			}
		})
	}

	for _, metric := range []string{
		"postgresql.connections_used_percent", "nginx.active_connections", "postgresql.xact_commit", "load_average",
	} {
		t.Run("refuses "+metric, func(t *testing.T) {
			r := rule("refused")
			r.Metric = metric
			_, err := org.AddAlertRule(ctx, r)
			if !errors.Is(err, model.ErrInvalidRuleMetric) || !strings.Contains(err.Error(), "unknown metric") {
				t.Errorf("AddAlertRule(%q) = %v, want ErrInvalidRuleMetric saying the metric is unknown", metric, err)
			}
		})
	}
	for _, metric := range []string{"postgresql.xact_commit", "nginx.requests", "postgres.connections_used"} {
		t.Run("refuses "+metric+" in the constraint", func(t *testing.T) {
			err := s.Exec(ctx, `INSERT INTO alert_rules (id, org_id, name, metric, op, threshold, severity, created_at)
				VALUES ('raw00001', $1, 'raw', $2, 'gt', 1, 'info', now())`, org.OrgID(), metric)
			if err == nil || !strings.Contains(err.Error(), "alert_rules_metric_check") {
				t.Errorf("raw insert of %q = %v, want alert_rules_metric_check to refuse it", metric, err)
			}
		})
	}

	t.Run("one an earlier release stored is listed and deleted", func(t *testing.T) {
		_, _, org, rows := earlierStore(t)
		rules, err := org.ListAlertRules(ctx)
		if err != nil || len(rules) != 1 || rules[0].ID != rows.EngineRule ||
			rules[0].Metric != "postgresql.connections_used_percent" {
			t.Fatalf("ListAlertRules = %+v, %v, want the stored rule", rules, err)
		}
		if err := org.DeleteAlertRule(ctx, rows.EngineRule); err != nil {
			t.Errorf("DeleteAlertRule: %v", err)
		}
		if rules, err := org.ListAlertRules(ctx); err != nil || len(rules) != 0 {
			t.Errorf("ListAlertRules after the delete = %+v, %v", rules, err)
		}
	})

	t.Run("a second run leaves one check", func(t *testing.T) {
		body, err := store.MigrationBody("032_engine_metrics.sql")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Exec(ctx, body); err != nil {
			t.Fatalf("the file run a second time: %v", err)
		}
		const q = `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND contype = 'c'
			AND pg_get_constraintdef(oid) LIKE '%cpu_percent%'`
		if n := count(t, s, q); n != 1 {
			t.Errorf("%d checks name the metrics, want 1", n)
		}
	})
}
