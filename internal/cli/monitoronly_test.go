package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func TestTheCommandsThatActByThemselvesRefuse(t *testing.T) {
	dsn, key := storetest.DSN(t), randomKey(t)
	st, org := openOrgStore(t, dsn, "default")
	ctx := context.Background()
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	relay, _, err := org.AddHost(ctx, "edge-1")
	if err != nil {
		t.Fatal(err)
	}
	a := storetest.ActTargets(t, st, org, host, relay)
	var asked atomic.Int64
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer hub.Close()
	db, remote := []string{"--database-url", dsn}, []string{"--hub", hub.URL, "--token", "t", "--version", "v9.9.9"}
	place := []string{"--project", a.Project.ID, "--env", a.Env.ID}
	before := storetest.RowsAt(t, dsn)
	fake := &fakeProvider{}

	tests := []struct {
		name string
		args [][]string
	}{
		{"app deploy", [][]string{{"app", "deploy", a.App.ID}, place, db}},
		{"app rollback", [][]string{{"app", "rollback", a.App.ID}, place, db}},
		{"app task add", [][]string{{"app", "task", "add"}, place, db, {"--app", a.App.ID, "--schedule", "every 1h", "nightly",
			"--", "true"}}},
		{"app hook", [][]string{{"app", "hook", a.App.ID, "--secrets-key", key}, place, db}},
		{"runbook add", [][]string{{"runbook", "add", "--file", "/nowhere/runbook.json"}, db}},
		{"runbook run", [][]string{{"runbook", "run", a.Runbook.ID}, db}},
		{"runbook approve", [][]string{{"runbook", "approve", a.Run.ID}, db}},
		{"cloud server add", [][]string{{"cloud", "server", "add", "--credential", "prod", "--name", "web-9", "--region", "fsn1",
			"--size", "cx22", "--image", "ubuntu-24.04", "--public-url", "https://hub.example.com", "--secrets-key", key}, db}},
		{"cloud server remove", [][]string{{"cloud", "server", "remove", a.Server.ID, "--secrets-key", key}, db}},
		{"host update", [][]string{{"host", "update", host.ID}, remote}},
		{"fleet update", [][]string{{"fleet", "update"}, remote}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args []string
			for _, part := range tt.args {
				args = append(args, part...)
			}
			code, stdout, stderr := runFake(t, fake, args...)
			if code != exitError || stdout != "" || !strings.Contains(stderr, "refused: machinator only monitors") {
				t.Errorf("exit %d, %q, %q; want exit 1 and the refusal", code, stdout, stderr)
			}
		})
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the hub was asked %d times", n)
	}
	if len(fake.created)+len(fake.deleted) != 0 {
		t.Errorf("the provider was asked: %+v", fake)
	}
	for table, was := range storetest.RowsAt(t, dsn) {
		if before[table] != was {
			t.Errorf("a refused command changed %s", table)
		}
	}
	if code, _, stderr := runCLI(t, append([]string{"runbook", "reject", a.Run.ID}, db...)...); code != exitOK {
		t.Errorf("runbook reject: exit %d, %s; want it to work", code, stderr)
	}
	if run, err := org.RunbookRunByID(ctx, a.Run.ID); err != nil || run.Status != model.RunRejected {
		t.Errorf("run = %+v, %v; want it rejected", run, err)
	}
}

// TestARemovalSaysWhatItLeaves removes what an earlier release deployed, live previews included.
func TestARemovalSaysWhatItLeaves(t *testing.T) {
	db := earlierDSN(t)
	for _, args := range [][]string{
		{"app", "remove", "storefront-pr-7", "--project", "shop", "--env", "preview"},
		{"app", "remove", "storefront", "--project", "shop", "--env", "production"},
		{"env", "remove", "preview", "--project", "shop"},
		{"env", "remove", "production", "--project", "shop"},
		{"project", "remove", "shop"},
		{"project", "remove", "ledger"},
	} {
		code, stdout, stderr := runCLI(t, append(args, "--database-url", db)...)
		if code != exitOK || !strings.Contains(stdout, leftRunning) {
			t.Errorf("%v: exit %d, %q, %s; want it to say what stays", args, code, stdout, stderr)
		}
	}
	if code, stdout, stderr := runCLI(t, "project", "list", "--database-url", db); code != exitOK ||
		strings.Contains(stdout, "shop") || strings.Contains(stdout, "ledger") {
		t.Errorf("project list: exit %d, %q, %s; want no project left", code, stdout, stderr)
	}
}

// earlierDSN is a database whose default organization holds the rows of an earlier release, on web-1 and relay-1.
func earlierDSN(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, org := openOrgStore(t, dsn, "default")
	var ids []string
	for _, name := range []string{"web-1", "relay-1"} {
		host, _, err := org.AddHost(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, host.ID)
	}
	o, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	storetest.EarlierReleaseAt(t, dsn, o.ID, ids[0], ids[1])
	return dsn
}
