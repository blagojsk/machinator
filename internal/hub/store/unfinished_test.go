package store_test

import (
	"cmp"
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestFailUnfinishedWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, orgID, org, rows := earlierStore(t)
	if err := st.Exec(ctx, `INSERT INTO deployments (id, org_id, application_id, host_id, number, kind, status,
			created_at)
		SELECT d.id, $1, $2, COALESCE(h.id, 'gone'), d.number, d.kind, d.status, now()
		FROM (VALUES ('de000001', 'web-1', 3, 'rollback', 'queued'), ('de000002', 'relay-1', 3, 'rollback', 'running'),
			('de000003', 'gone', 4, 'deploy', 'running')) AS d (id, host, number, kind, status)
		LEFT JOIN hosts h ON h.name = d.host`, orgID, rows.Two.Application); err != nil {
		t.Fatal(err)
	}
	web, err := org.HostByName(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	st.Clock = func() time.Time { return now }
	before := storetest.Rows(t, st)

	t.Run("an event that cannot be stored leaves every row as it was", func(t *testing.T) {
		_, err := st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, "the hub stopped",
			func(store.Unfinished) []store.OrgEvent {
				return []store.OrgEvent{{OrgID: orgID, Event: model.Event{Kind: model.EventDeployFailed, HostID: "no-host"}}}
			})
		if err == nil {
			t.Error("no error")
		}
		if !maps.Equal(storetest.Rows(t, st), before) {
			t.Error("a row changed")
		}
	})

	var got store.Unfinished
	keep := func(left store.Unfinished) []store.OrgEvent {
		got = left
		return nil
	}
	_, err = st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, "the hub stopped", keep)
	if err != nil {
		t.Fatalf("FailUnfinishedWorkAcrossOrganizations: %v", err)
	}
	slices.SortFunc(got.Servers, func(a, b store.UnfinishedServer) int { return cmp.Compare(a.Name, b.Name) })
	if want := (store.Unfinished{
		Servers: []store.UnfinishedServer{
			{OrgID: orgID, Name: "web-10", Status: "creating", Provider: "hetzner"},
			{OrgID: orgID, Name: "web-11", Status: "deleting", Provider: "hetzner"},
		},
		Deployments: []store.UnfinishedDeployment{
			{OrgID: orgID, HostID: web.ID, Application: "api", Kind: "deploy", Number: 2, Status: "queued"},
			{OrgID: orgID, Application: "api", Kind: "rollback", Number: 3, Hosts: []string{"relay-1"}, Status: "running"},
			{OrgID: orgID, Application: "api", Kind: "deploy", Number: 4, Hosts: []string{"the removed host gone"},
				Status: "running"},
			{OrgID: orgID, HostID: web.ID, Application: "storefront", Kind: "deploy", Number: 4, Hosts: []string{"web-1"},
				Status: "running"},
		},
		Backups: []store.UnfinishedBackup{{OrgID: orgID, HostID: web.ID, Database: "cache"}},
		Runs: []store.UnfinishedRun{
			{OrgID: orgID, ID: rows.RunningRun, Runbook: "release", Status: "running"},
			{OrgID: orgID, ID: rows.PendingRun, Runbook: "release", Status: "pending_approval"},
			{OrgID: orgID, ID: rows.ApprovedRun, Runbook: "release", Status: "approved"},
		},
	}); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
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
		_, err := st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, "the hub stopped", keep)
		if err != nil || len(got.Servers)+len(got.Deployments)+len(got.Backups)+len(got.Runs) != 0 {
			t.Errorf("second call = %+v, %v, want nothing", got, err)
		}
		if !maps.Equal(storetest.Rows(t, st), after) {
			t.Error("the second call changed a row")
		}
	})
}
