package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

func TestStatus(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()

	t.Run("an empty fleet counts zero", func(t *testing.T) {
		got, err := org.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if got != (model.Status{}) {
			t.Errorf("Status = %+v, want every count at zero", got)
		}
	})

	web := addHost(t, org, "web-1")
	addHost(t, org, "app-1")
	// web-1 reported and is online; app-1 never has.
	if err := org.RecordReport(ctx, web, info("web"), base); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	if _, err := org.ReplaceUnits(ctx, web, []model.Unit{
		unit("nginx.service", "failed"),
		unit("cron.service", "active"),
		unit("ssh.service", "failed"),
	}); err != nil {
		t.Fatalf("ReplaceUnits: %v", err)
	}
	if _, err := org.ReplaceContainers(ctx, web, []model.Container{
		container("aaa", "web", "running"),
		container("bbb", "db", "exited"),
		container("ccc", "cache", "paused"),
	}); err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}

	// Three checks: one whose latest result failed, one whose latest result
	// recovered, one that is disabled and failing, and one that never ran.
	down, err := org.AddCheck(ctx, check("down"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	up, err := org.AddCheck(ctx, check("up"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	paused := check("paused")
	paused.Enabled = false
	off, err := org.AddCheck(ctx, paused)
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	if _, err := org.AddCheck(ctx, check("untried")); err != nil {
		t.Fatalf("AddCheck: %v", err)
	}
	results := []model.CheckResult{
		{CheckID: down.ID, At: base, OK: true, Status: 200},
		{CheckID: down.ID, At: base.Add(time.Minute), OK: false, Error: "connection refused"},
		{CheckID: up.ID, At: base, OK: false, Error: "connection refused"},
		{CheckID: up.ID, At: base.Add(time.Minute), OK: true, Status: 200},
		{CheckID: off.ID, At: base.Add(time.Minute), OK: false, Error: "connection refused"},
	}
	for _, r := range results {
		if err := org.AddCheckResult(ctx, r); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
	}

	if _, err := org.OpenAlert(ctx, store.Alert{Key: "check_down||down", Kind: model.EventCheckDown, Subject: "down"}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	if _, err := org.OpenAlert(ctx, store.Alert{Key: "unit_failed|" + web + "|nginx.service", Kind: model.EventUnitFailed, HostID: web}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	if _, err := org.ResolveAlert(ctx, "check_down||down", base.Add(time.Hour)); err != nil {
		t.Fatalf("ResolveAlert: %v", err)
	}

	got, err := org.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	want := model.Status{
		Hosts:            2,
		HostsOnline:      1,
		UnitsFailed:      2,
		ContainersExited: 2, // exited and paused: anything that is not running
		ChecksDown:       1, // the recovered one is up, the disabled one and the untried one do not count
		OpenAlerts:       1, // the resolved one is closed
	}
	if got != want {
		t.Errorf("Status = %+v, want %+v", got, want)
	}
}

func TestPrune(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")
	api, err := org.AddCheck(ctx, check("api"))
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	old := base.Add(-8 * 24 * time.Hour)
	cutoff := base.Add(-7 * 24 * time.Hour)
	for _, at := range []time.Time{old, base} {
		if err := org.AddSample(ctx, id, sample(at, 10)); err != nil {
			t.Fatalf("AddSample: %v", err)
		}
		if err := org.AddCheckResult(ctx, model.CheckResult{CheckID: api.ID, At: at, OK: true, Status: 200}); err != nil {
			t.Fatalf("AddCheckResult: %v", err)
		}
		if _, err := org.AddEvent(ctx, model.Event{HostID: id, Kind: model.EventUnitFailed, At: at}); err != nil {
			t.Fatalf("AddEvent: %v", err)
		}
	}

	deleted, err := s.Across().PruneAcrossOrganizations(ctx, cutoff, cutoff, cutoff)
	if err != nil {
		t.Fatalf("PruneAcrossOrganizations: %v", err)
	}
	if deleted != 3 {
		t.Errorf("PruneAcrossOrganizations deleted %d rows, want 3", deleted)
	}

	tests := []struct {
		name  string
		query string
	}{
		{"samples", `SELECT COUNT(*) FROM samples`},
		{"check results", `SELECT COUNT(*) FROM check_results`},
		{"events", `SELECT COUNT(*) FROM events`},
	}
	for _, tt := range tests {
		t.Run("only the old "+tt.name+" went", func(t *testing.T) {
			if got := count(t, s, tt.query); got != 1 {
				t.Errorf("%d rows left, want 1", got)
			}
		})
	}

	t.Run("what is not history stays", func(t *testing.T) {
		if got := count(t, s, `SELECT COUNT(*) FROM hosts`); got != 1 {
			t.Errorf("hosts: %d rows, want 1", got)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM checks`); got != 1 {
			t.Errorf("checks: %d rows, want 1", got)
		}
	})

	t.Run("a second run with the same cutoff deletes nothing", func(t *testing.T) {
		deleted, err := s.Across().PruneAcrossOrganizations(ctx, cutoff, cutoff, cutoff)
		if err != nil {
			t.Fatalf("PruneAcrossOrganizations: %v", err)
		}
		if deleted != 0 {
			t.Errorf("PruneAcrossOrganizations deleted %d rows, want 0", deleted)
		}
	})
}

func TestPruneEngineSamples(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	pg, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	ng, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"})
	rawCut, fiveCut, hourCut := base, base.Add(-time.Hour), base.Add(-2*time.Hour)
	for _, at := range []time.Time{rawCut.Add(-time.Minute), rawCut.Add(time.Minute)} {
		if _, err := f.org.AddEngineSamples(ctx, f.hostID, []model.EngineSample{
			pgSample(pg.ID, at, 1), nginxSample(ng.ID, at, 1)}); err != nil {
			t.Fatal(err)
		}
	}
	rollups := []struct {
		table  string
		target string
		cut    time.Time
	}{
		{"postgresql_samples_5m", pg.ID, fiveCut}, {"nginx_samples_5m", ng.ID, fiveCut},
		{"postgresql_samples_1h", pg.ID, hourCut}, {"nginx_samples_1h", ng.ID, hourCut},
	}
	for _, r := range rollups {
		for _, at := range []time.Time{r.cut.Add(-time.Minute), r.cut.Add(time.Minute)} {
			err := f.st.Exec(ctx, `INSERT INTO `+r.table+` (org_id, host_id, target_id, at) VALUES ($1, $2, $3, $4)`,
				f.orgID, f.hostID, r.target, at)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	deleted, err := f.st.Across().PruneAcrossOrganizations(ctx, rawCut, fiveCut, hourCut)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 6 {
		t.Errorf("PruneAcrossOrganizations deleted %d rows, want 6", deleted)
	}
	for _, table := range []string{"postgresql_samples", "nginx_samples", "postgresql_samples_5m",
		"nginx_samples_5m", "postgresql_samples_1h", "nginx_samples_1h"} {
		if n := count(t, f.st, `SELECT COUNT(*) FROM `+table); n != 1 {
			t.Errorf("%s holds %d rows after the prune, want the one newer than its window", table, n)
		}
	}
}
