package store_test

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestFailUnfinishedWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, orgID, _, rows := earlierStore(t)
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	st.Clock = func() time.Time { return now }
	before := storetest.Rows(t, st)

	got, err := st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, "the hub stopped")
	if err != nil {
		t.Fatalf("FailUnfinishedWorkAcrossOrganizations: %v", err)
	}
	slices.SortFunc(got, func(a, b store.UnfinishedServer) int { return cmp.Compare(a.Name, b.Name) })
	if want := []store.UnfinishedServer{
		{OrgID: orgID, Name: "web-10", Status: "creating", Provider: "hetzner"},
		{OrgID: orgID, Name: "web-11", Status: "deleting", Provider: "hetzner"},
	}; !slices.Equal(got, want) {
		t.Errorf("servers = %+v, want %+v", got, want)
	}

	for _, tc := range []struct {
		name, query string
		args        []any
		want        int
	}{
		{"both deployments", `SELECT count(*) FROM deployments WHERE id = ANY ($1) AND status = 'failed'
			AND finished_at = $2 AND log LIKE '%the hub stopped%'`,
			[]any{[]string{rows.RunningDeployment, rows.QueuedDeployment}, now}, 2},
		{"the running backup", `SELECT count(*) FROM backups WHERE status = 'failed' AND finished_at = $1
			AND log LIKE '%the hub stopped%'`, []any{now}, 1},
		{"the three runs", `SELECT count(*) FROM runbook_runs WHERE id = ANY ($1) AND status = 'failed'
			AND finished_at = $2`, []any{[]string{rows.RunningRun, rows.ApprovedRun, rows.PendingRun}, now}, 3},
		{"the alert of the run that waited", `SELECT count(*) FROM alerts WHERE key = $1 AND resolved_at = $2`,
			[]any{rows.PendingAlertKey, now}, 1},
		{"both servers", `SELECT count(*) FROM cloud_servers WHERE id = ANY ($1) AND status = 'failed'`,
			[]any{[]string{rows.CreatingServer, rows.DeletingServer}}, 2},
		{"nothing is under way", `SELECT (SELECT count(*) FROM deployments WHERE status IN ('queued', 'running'))
			+ (SELECT count(*) FROM backups WHERE status = 'running')
			+ (SELECT count(*) FROM runbook_runs WHERE status IN ('pending_approval', 'running'))
			+ (SELECT count(*) FROM cloud_servers WHERE status IN ('creating', 'deleting'))`, nil, 0},
		{"four deployments and a server that had ended are as they were", `SELECT
			(SELECT count(*) FROM deployments WHERE status = 'succeeded' AND finished_at < $1) * 10
			+ (SELECT count(*) FROM cloud_servers WHERE status = 'running')`,
			[]any{now}, 41},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if n := count(t, st, tc.query, tc.args...); n != tc.want {
				t.Errorf("%d rows, want %d", n, tc.want)
			}
		})
	}

	after := storetest.Rows(t, st)
	t.Run("no other table changes", func(t *testing.T) {
		var changed []string
		for table, digest := range after {
			if before[table] != digest {
				changed = append(changed, table)
			}
		}
		slices.Sort(changed)
		want := []string{"alerts", "backups", "cloud_servers", "deployments", "runbook_runs"}
		if !slices.Equal(changed, want) {
			t.Errorf("changed %v, want %v", changed, want)
		}
	})
	t.Run("a second call writes nothing", func(t *testing.T) {
		now = now.Add(time.Hour)
		again, err := st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, "the hub stopped")
		if err != nil || len(again) != 0 {
			t.Errorf("second call = %+v, %v, want no server", again, err)
		}
		if !maps.Equal(storetest.Rows(t, st), after) {
			t.Error("the second call changed a row")
		}
	})
}
