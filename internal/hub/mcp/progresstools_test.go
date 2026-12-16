package mcpserver_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/hub/cloud"
	mcpserver "github.com/blagojsk/machinator/internal/hub/mcp"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// progressLog collects the progress notifications a client was sent.
type progressLog struct {
	mu  sync.Mutex
	got []*mcp.ProgressNotificationParams
}

func (l *progressLog) add(p *mcp.ProgressNotificationParams) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, p)
}

func (l *progressLog) all() []*mcp.ProgressNotificationParams {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*mcp.ProgressNotificationParams(nil), l.got...)
}

func (l *progressLog) messages() []string {
	var out []string
	for _, p := range l.all() {
		out = append(out, p.Message)
	}
	return out
}

// connectProgress is connect with a client that records progress notifications.
func connectProgress(t *testing.T, server *mcp.Server) (*mcp.ClientSession, *progressLog) {
	t.Helper()
	log := &progressLog{}
	cs := connectWith(t, server, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			log.add(req.Params)
		},
	})
	return cs, log
}

// callWithToken is callTool for a call that carries a progress token. token nil
// is a call that does not. It pings afterwards, so every notification the
// server sent has been handled before the caller reads the log.
func callWithToken(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, token any) *mcp.CallToolResult {
	t.Helper()
	params := &mcp.CallToolParams{Name: name, Arguments: args}
	if token != nil {
		params.SetProgressToken(token)
	}
	res, err := cs.CallTool(context.Background(), params)
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	if err := cs.Ping(context.Background(), nil); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	return res
}

// onlineHost adds a host and reports it once, which is what every command to
// it requires.
func (f *fixture) onlineHost(t *testing.T, name string) model.Host {
	t.Helper()
	host, _, err := f.org.AddHost(context.Background(), name)
	if err != nil {
		t.Fatalf("AddHost(%q): %v", name, err)
	}
	report := model.Report{Host: model.HostInfo{Hostname: name}, Sample: model.Sample{At: time.Now()}}
	if _, err := f.svc.Ingest(context.Background(), host, report); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	return host
}

// onlineDeployApp is deployApp on hosts that are reporting.
func (f *fixture) onlineDeployApp(t *testing.T, actor model.Principal, names ...string) model.Application {
	t.Helper()
	ids := make([]string, 0, len(names))
	for _, name := range names {
		ids = append(ids, f.onlineHost(t, name).ID)
	}
	return f.addApplication(t, actor, f.addProject(t, actor, "shop").ID, ids)
}

func okAgent(cmd model.Command) model.CommandResult {
	return model.CommandResult{ID: cmd.ID, OK: true, Output: "ok\n"}
}

func failingAgent(cmd model.Command) model.CommandResult {
	return model.CommandResult{ID: cmd.ID, Error: "no space left on device", Output: "boom\n"}
}

// expectProgress fails unless log holds exactly want's messages, in order
// per prefix, with a rising progress, the token and the total on each.
func expectProgress(t *testing.T, log *progressLog, token any, total float64, want ...string) {
	t.Helper()
	got := log.all()
	if len(got) != len(want) {
		t.Fatalf("%d notifications %v, want %d %v", len(got), log.messages(), len(want), want)
	}
	for i, p := range got {
		if p.ProgressToken != token || p.Progress != float64(i+1) || p.Total != total {
			t.Errorf("notification %d = token %v progress %v total %v, want %v, %d, %v",
				i, p.ProgressToken, p.Progress, p.Total, token, i+1, total)
		}
		if want[i] != "" && p.Message != want[i] {
			t.Errorf("notification %d message = %q, want %q", i, p.Message, want[i])
		}
	}
}

// settledDeployments waits until n deployments of app are terminal.
func (f *fixture) settledDeployments(t *testing.T, actor model.Principal, app model.Application, n int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := f.svc.Deployments(context.Background(), actor, app.ID, 0)
		if err != nil {
			t.Fatalf("Deployments: %v", err)
		}
		done := 0
		for _, d := range rows {
			if d.Status.Done() {
				done++
			}
		}
		if done >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d finished deployments", n)
}

func TestDeployToolsReportProgress(t *testing.T) {
	const token = "deploy-token"
	tests := []struct {
		name  string
		token any
		reply func(model.Command) model.CommandResult
		want  string // the terminal state every row ends in
	}{
		{"without a token the queued rows come back and nothing is sent", nil, okAgent, ""},
		{"with a token each state change is sent and the rows come back finished", token, okAgent, "succeeded"},
		{"a failed deploy says failed", token, failingAgent, "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newDeployFixture(t)
			actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
			app := f.onlineDeployApp(t, actor, "web-1", "web-2")
			for _, id := range app.Hosts {
				fakeAgent(t, f.svc, id, tt.reply)
			}
			cs, log := connectProgress(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))

			res := callWithToken(t, cs, "deploy_application", deployArgs(app), tt.token)
			if res.IsError {
				t.Fatalf("IsError, content = %v", res.Content)
			}
			var rows []model.Deployment
			decode(t, res, &rows)
			if len(rows) != 2 {
				t.Fatalf("%d rows, want one per host", len(rows))
			}

			if tt.token == nil {
				for _, d := range rows {
					if d.Status != model.DeploymentQueued {
						t.Errorf("status = %q, want the queued row", d.Status)
					}
				}
				f.settledDeployments(t, actor, app, 2)
				if n := len(log.all()); n != 0 {
					t.Errorf("%d notifications without a progress token", n)
				}
				return
			}

			for _, d := range rows {
				if string(d.Status) != tt.want {
					t.Errorf("answered a row that is %q, want %q", d.Status, tt.want)
				}
				if d.Log != "" {
					t.Errorf("the answer carries a build log")
				}
			}
			expectProgress(t, log, tt.token, 4, "", "", "", "")
			last := map[string]string{}
			for _, m := range log.messages() {
				host := strings.Fields(m)[3]
				if !strings.HasPrefix(m, "deployment ") || !strings.Contains(m, " on web-") {
					t.Errorf("message %q does not name its deployment and host", m)
				}
				state := m[strings.LastIndex(m, ": ")+2:]
				if prev := last[host]; prev == "" && state != "running" {
					t.Errorf("%s was reported %q before running", host, state)
				}
				last[host] = state
			}
			for host, state := range last {
				if state != tt.want {
					t.Errorf("last message for %s says %q, want %q", host, state, tt.want)
				}
			}
		})
	}

	t.Run("rollback_application reports too", func(t *testing.T) {
		f := newDeployFixture(t)
		actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
		app := f.onlineDeployApp(t, actor, "web-1")
		fakeAgent(t, f.svc, app.Hosts[0], func(cmd model.Command) model.CommandResult {
			res := okAgent(cmd)
			res.ImageSet = map[string]string{"web": "nginx@sha256:aa"}
			return res
		})
		cs, log := connectProgress(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
		for range 2 {
			callWithToken(t, cs, "deploy_application", deployArgs(app), nil)
			f.settledDeployments(t, actor, app, 1)
		}
		f.settledDeployments(t, actor, app, 2)

		res := callWithToken(t, cs, "rollback_application", deployArgs(app), token)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var rows []model.Deployment
		decode(t, res, &rows)
		if len(rows) != 1 || rows[0].Status != model.DeploymentSucceeded {
			t.Fatalf("rows = %+v, want one finished rollback", rows)
		}
		expectProgress(t, log, token, 2, "", "")
	})
}

func TestDatabaseToolsReportProgress(t *testing.T) {
	const token = 7
	ctx := context.Background()
	var failRestore atomic.Bool
	reply := func(cmd model.Command) model.CommandResult {
		if cmd.Kind == model.RestoreDatabase && failRestore.Load() {
			return failingAgent(cmd)
		}
		return okAgent(cmd)
	}
	f := newFixture(t, func(c *hub.Config) { c.CommandTimeout, c.DeployTimeout = 5*time.Second, 5*time.Second })
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, env := f.databaseEnv(t, actor, "shop")
	host := f.onlineHost(t, "db-1")
	fakeAgent(t, f.svc, host.ID, reply)
	f.addStorageTarget(t, actor, "s3")
	cs, log := connectProgress(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))

	t.Run("create_database reports it leaving creating and never carries the connection url", func(t *testing.T) {
		res := callWithToken(t, cs, "create_database", map[string]any{
			"project": project.ID, "environment": env.ID, "name": "app", "engine": "postgresql", "host": host.ID,
		}, token)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		var db model.Database
		decode(t, res, &db)
		if db.Status != model.DatabaseRunning {
			t.Errorf("status = %q, want the row as it finally stands", db.Status)
		}
		expectProgress(t, log, float64(token), 1, "database app: running")
		password, err := f.org.DatabasePassword(ctx, db.ID)
		if err != nil {
			t.Fatalf("DatabasePassword: %v", err)
		}
		raw, _ := json.Marshal(log.all())
		for _, secret := range []string{password, "postgres://", "postgresql://"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("a notification carries %q", secret)
			}
		}
		absentFrom(t, res, password, "postgres://", "postgresql://")
	})

	var backup model.Backup
	t.Run("backup_database reports its end", func(t *testing.T) {
		before := len(log.all())
		res := callWithToken(t, cs, "backup_database", map[string]any{
			"project": project.ID, "environment": env.ID, "database": "app",
		}, token)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		decode(t, res, &backup)
		if backup.Status != model.BackupSucceeded {
			t.Errorf("status = %q, want succeeded", backup.Status)
		}
		if got := log.messages()[before:]; len(got) != 1 || got[0] != "backup "+backup.ID+": succeeded" {
			t.Errorf("messages = %v, want the one backup says", got)
		}
	})

	t.Run("restore_backup reports succeeded or failed and answers the backup unchanged", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			fail bool
			want string
		}{{"succeeded", false, "succeeded"}, {"failed", true, "failed"}} {
			failRestore.Store(tc.fail)
			before := len(log.all())
			res := callWithToken(t, cs, "restore_backup", map[string]any{"backup": backup.ID}, token)
			if res.IsError {
				t.Fatalf("%s: IsError, content = %v", tc.name, res.Content)
			}
			var got model.Backup
			decode(t, res, &got)
			if got.ID != backup.ID || got.Status != backup.Status {
				t.Errorf("%s: answered %+v, want the backup unchanged", tc.name, got)
			}
			msgs := log.messages()[before:]
			if want := "restore of backup " + backup.ID + ": " + tc.want; len(msgs) != 1 || msgs[0] != want {
				t.Errorf("%s: messages = %v, want %q", tc.name, msgs, want)
			}
		}
	})

	t.Run("verify_backup with a token sends none", func(t *testing.T) {
		failRestore.Store(false)
		before := len(log.all())
		res := callWithToken(t, cs, "verify_backup", map[string]any{"backup": backup.ID}, token)
		if res.IsError {
			t.Fatalf("IsError, content = %v", res.Content)
		}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			b, err := f.svc.Backup(ctx, actor, backup.ID)
			if err == nil && b.Status == model.BackupVerified {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := len(log.all()) - before; got != 0 {
			t.Errorf("verify_backup sent %d notifications", got)
		}
	})
}

func TestRestoreEndsOnTheReReadWhenTheNoticeIsDropped(t *testing.T) {
	const token = 7
	ctx := context.Background()
	var failRestore atomic.Bool
	reply := func(cmd model.Command) model.CommandResult {
		if cmd.Kind == model.RestoreDatabase && failRestore.Load() {
			return failingAgent(cmd)
		}
		return okAgent(cmd)
	}
	f := newFixture(t, func(c *hub.Config) { c.CommandTimeout, c.DeployTimeout = 5*time.Second, 5*time.Second })
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, env := f.databaseEnv(t, actor, "shop")
	host := f.onlineHost(t, "db-1")
	fakeAgent(t, f.svc, host.ID, reply)
	f.addStorageTarget(t, actor, "s3")

	plain := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
	res := callTool(t, plain, "create_database", map[string]any{
		"project": project.ID, "environment": env.ID, "name": "app", "engine": "postgresql", "host": host.ID,
	})
	if res.IsError {
		t.Fatalf("create_database: %v", res.Content)
	}
	res = callTool(t, plain, "backup_database", map[string]any{
		"project": project.ID, "environment": env.ID, "database": "app",
	})
	if res.IsError {
		t.Fatalf("backup_database: %v", res.Content)
	}
	var backup model.Backup
	decode(t, res, &backup)

	clock := newFakeClock()
	cs, log := connectProgress(t, mcpserver.NewServerWithOptions(f.svc, actor, "v-test", nil,
		mcpserver.Options{Clock: clock, Feed: newFakeFeed()}))

	outcomes := func() int {
		events, err := f.svc.Events(ctx, actor, store.EventFilter{Kind: model.EventAction, Limit: 1000})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		n := 0
		for _, e := range events {
			if strings.HasPrefix(e.Message, "restore of app from backup "+backup.ID+" ") {
				n++
			}
		}
		return n
	}

	for _, tc := range []struct {
		name       string
		fail       bool
		unreadable bool // the backup is deleted while the restore runs, so every re-read fails
		want       string
	}{
		{"succeeded", false, false, "succeeded"},
		{"failed after an earlier success", true, false, "failed"},
		{"a re-read that errors does not end the call", false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failRestore.Store(tc.fail)
			before := len(log.all())
			base := outcomes()
			clock.mu.Lock()
			armed := len(clock.timers)
			clock.mu.Unlock()
			call, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan *mcp.CallToolResult, 1)
			go func() {
				r, err := cs.CallTool(call, &mcp.CallToolParams{
					Name: "restore_backup", Arguments: map[string]any{"backup": backup.ID},
					Meta: mcp.Meta{"progressToken": token},
				})
				if err != nil && call.Err() == nil {
					t.Errorf("CallTool: %v", err)
				}
				done <- r
			}()
			clock.WaitTimers(t, armed+2)
			if tc.unreadable {
				if err := f.st.Org(actor.OrgID).DeleteBackup(ctx, backup.ID); err != nil {
					t.Fatalf("DeleteBackup: %v", err)
				}
			}
			deadline := time.Now().Add(10 * time.Second)
			for outcomes() == base {
				if time.Now().After(deadline) {
					t.Fatal("the restore never recorded its outcome")
				}
				time.Sleep(10 * time.Millisecond)
			}
			select {
			case <-done:
				t.Fatal("the call ended before the re-read")
			default:
			}
			clock.Advance(mcpserver.ProgressReread)
			if tc.unreadable {
				select {
				case <-done:
					t.Fatal("a failed re-read ended the call")
				case <-time.After(200 * time.Millisecond):
				}
				clock.Advance(mcpserver.ProgressWindow)
			}
			select {
			case r := <-done:
				if r == nil || r.IsError {
					t.Fatalf("result = %+v, want the backup", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the call is still held after the re-read")
			}
			if err := cs.Ping(ctx, nil); err != nil {
				t.Fatalf("Ping: %v", err)
			}
			msgs := log.messages()[before:]
			if tc.unreadable {
				if len(msgs) != 0 {
					t.Errorf("messages = %v, want none: an unread outcome is not an outcome", msgs)
				}
				return
			}
			if want := "restore of backup " + backup.ID + ": " + tc.want; len(msgs) != 1 || msgs[0] != want {
				t.Errorf("messages = %v, want %q", msgs, want)
			}
		})
	}
}

func TestRestoreIgnoresAnotherRestoresNotice(t *testing.T) {
	const token = 7
	ctx := context.Background()
	var restores atomic.Int32
	var failSecond atomic.Bool
	var hold atomic.Pointer[chan struct{}]
	reply := func(cmd model.Command) model.CommandResult {
		if cmd.Kind != model.RestoreDatabase {
			return okAgent(cmd)
		}
		if restores.Add(1) == 1 {
			return okAgent(cmd)
		}
		<-*hold.Load()
		if failSecond.Load() {
			return failingAgent(cmd)
		}
		return okAgent(cmd)
	}
	f := newFixture(t, func(c *hub.Config) { c.CommandTimeout, c.DeployTimeout = 20*time.Second, 20*time.Second })
	installSecretsKey(t, f.st)
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	project, env := f.databaseEnv(t, actor, "shop")
	host := f.onlineHost(t, "db-1")
	fakeAgent(t, f.svc, host.ID, reply)
	f.addStorageTarget(t, actor, "s3")

	plain := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
	res := callTool(t, plain, "create_database", map[string]any{
		"project": project.ID, "environment": env.ID, "name": "app", "engine": "postgresql", "host": host.ID,
	})
	if res.IsError {
		t.Fatalf("create_database: %v", res.Content)
	}
	res = callTool(t, plain, "backup_database", map[string]any{
		"project": project.ID, "environment": env.ID, "database": "app",
	})
	if res.IsError {
		t.Fatalf("backup_database: %v", res.Content)
	}
	var backup model.Backup
	decode(t, res, &backup)

	outcomes := func() int {
		events, err := f.svc.Events(ctx, actor, store.EventFilter{Kind: model.EventAction, Limit: 1000})
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		n := 0
		for _, e := range events {
			if strings.HasPrefix(e.Message, "restore of app from backup "+backup.ID+" ") {
				n++
			}
		}
		return n
	}
	waitOutcomes := func(t *testing.T, want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for outcomes() < want {
			if time.Now().After(deadline) {
				t.Fatalf("the restores recorded %d outcomes, want %d", outcomes(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	clock := newFakeClock()
	feed := newFakeFeed()
	cs, log := connectProgress(t, mcpserver.NewServerWithOptions(f.svc, actor, "v-test", nil,
		mcpserver.Options{Clock: clock, Feed: feed}))

	for _, tc := range []struct {
		name       string
		staleState string // what the first restore's notice says
		failSecond bool
		want       string
	}{
		{"a stale succeeded notice, then a restore that succeeds", "succeeded", false, "succeeded"},
		{"a stale succeeded notice, then a restore that fails", "succeeded", true, "failed"},
		{"a stale failed notice, then a restore that succeeds", "failed", false, "succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			hold.Store(&gate)
			var open sync.Once
			release := func() { open.Do(func() { close(gate) }) }
			t.Cleanup(release)
			restores.Store(0)
			failSecond.Store(tc.failSecond)
			base := outcomes()
			first := callTool(t, plain, "restore_backup", map[string]any{"backup": backup.ID})
			if first.IsError {
				t.Fatalf("first restore_backup: %v", first.Content)
			}
			waitOutcomes(t, base+1)

			before := len(log.all())
			clock.mu.Lock()
			armed := len(clock.timers)
			clock.mu.Unlock()
			done := make(chan *mcp.CallToolResult, 1)
			go func() {
				r, err := cs.CallTool(ctx, &mcp.CallToolParams{
					Name: "restore_backup", Arguments: map[string]any{"backup": backup.ID},
					Meta: mcp.Meta{"progressToken": token},
				})
				if err != nil {
					t.Errorf("CallTool: %v", err)
				}
				done <- r
			}()
			clock.WaitTimers(t, armed+2)

			feed.ch <- work(hub.WorkRestore, backup.ID, tc.staleState)
			select {
			case <-done:
				t.Fatal("the call ended on another restore's notice")
			case <-time.After(300 * time.Millisecond):
			}
			if got := log.messages()[before:]; len(got) != 0 {
				t.Fatalf("messages = %v, want none while this restore runs", got)
			}

			release()
			waitOutcomes(t, base+2)
			feed.ch <- work(hub.WorkRestore, backup.ID, tc.want)
			select {
			case r := <-done:
				if r == nil || r.IsError {
					t.Fatalf("result = %+v, want the backup", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the call is still held after its own outcome")
			}
			want := "restore of backup " + backup.ID + ": " + tc.want
			if got := log.messages()[before:]; len(got) != 1 || got[0] != want {
				t.Errorf("messages = %v, want %q", got, want)
			}
		})
	}
}

func TestRestoreEndsOnItsOwnNoticeWhenTheEventWriteFailed(t *testing.T) {
	const token = 7
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		error string // what the agent reports; the hub keeps it out of the event
		want  string
	}{
		{"the end event could not be written", "no space left on device", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := func(cmd model.Command) model.CommandResult {
				if cmd.Kind == model.RestoreDatabase {
					return model.CommandResult{ID: cmd.ID, Error: tc.error}
				}
				return okAgent(cmd)
			}
			dsn := storetest.DSN(t)
			st, err := store.Open(ctx, dsn)
			if err != nil {
				t.Fatalf("store.Open: %v", err)
			}
			t.Cleanup(func() { st.Close() })
			org, err := st.AddOrganization(ctx, "fixture")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatalf("pgx.Connect: %v", err)
			}
			t.Cleanup(func() { conn.Close(ctx) })
			// An event the hub cannot write: the end of a restore, which says only that it failed.
			if _, err := conn.Exec(ctx, `CREATE FUNCTION refuse_end() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN RAISE EXCEPTION 'event refused'; END $$;
				CREATE TRIGGER refuse_end BEFORE INSERT ON events FOR EACH ROW
				WHEN (NEW.message LIKE 'restore of % failed') EXECUTE FUNCTION refuse_end()`); err != nil {
				t.Fatalf("trigger: %v", err)
			}
			f := &fixture{svc: hub.New(st, hub.Config{CommandTimeout: 5 * time.Second, DeployTimeout: 5 * time.Second}, nil),
				st: st, org: st.Org(org.ID), orgID: org.ID}
			installSecretsKey(t, f.st)
			actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
			project, env := f.databaseEnv(t, actor, "shop")
			host := f.onlineHost(t, "db-1")
			fakeAgent(t, f.svc, host.ID, reply)
			f.addStorageTarget(t, actor, "s3")

			plain := connect(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
			res := callTool(t, plain, "create_database", map[string]any{
				"project": project.ID, "environment": env.ID, "name": "app", "engine": "postgresql", "host": host.ID,
			})
			if res.IsError {
				t.Fatalf("create_database: %v", res.Content)
			}
			res = callTool(t, plain, "backup_database", map[string]any{
				"project": project.ID, "environment": env.ID, "database": "app",
			})
			if res.IsError {
				t.Fatalf("backup_database: %v", res.Content)
			}
			var backup model.Backup
			decode(t, res, &backup)

			clock := newFakeClock()
			cs, log := connectProgress(t, mcpserver.NewServerWithOptions(f.svc, actor, "v-test", nil,
				mcpserver.Options{Clock: clock}))
			held, release := context.WithTimeout(ctx, 5*time.Second)
			defer release()
			call, err := cs.CallTool(held, &mcp.CallToolParams{
				Name: "restore_backup", Arguments: map[string]any{"backup": backup.ID},
				Meta: mcp.Meta{"progressToken": token},
			})
			if err != nil || call.IsError {
				t.Fatalf("restore_backup = %+v, %v, want the backup, ended by its own notice", call, err)
			}
			if err := cs.Ping(ctx, nil); err != nil {
				t.Fatalf("Ping: %v", err)
			}
			events, err := f.svc.Events(ctx, actor, store.EventFilter{Kind: model.EventAction, Limit: 1000})
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			for _, e := range events {
				if strings.HasPrefix(e.Message, "restore of app from backup "+backup.ID+" ") &&
					!strings.Contains(e.Message, "requested") {
					t.Fatalf("event %q was written, so the end event's write did not fail", e.Message)
				}
			}
			if want := "restore of backup " + backup.ID + ": " + tc.want; len(log.messages()) != 1 || log.messages()[0] != want {
				t.Errorf("messages = %v, want %q", log.messages(), want)
			}
		})
	}
}

// lockedProvider is a cloud provider the hub's ticker and a tool call may both
// use: the package's fake keeps a bare map.
type lockedProvider struct {
	mu    sync.Mutex
	inner *fakeCloudProvider
}

func (p *lockedProvider) CreateServer(ctx context.Context, r cloud.CreateRequest) (cloud.Server, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, err := p.inner.CreateServer(ctx, r)
	s.Status = "initializing"
	p.inner.servers[s.ID] = s
	return s, err
}

func (p *lockedProvider) GetServer(ctx context.Context, id string) (cloud.Server, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, err := p.inner.GetServer(ctx, id)
	s.Status = "running"
	return s, err
}

func (p *lockedProvider) DeleteServer(ctx context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inner.DeleteServer(ctx, id)
}

func (p *lockedProvider) RebootServer(ctx context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inner.RebootServer(ctx, id)
}

func (p *lockedProvider) Options(ctx context.Context) ([]cloud.Option, []cloud.Option, []cloud.Option, error) {
	return p.inner.Options(ctx)
}

func TestProvisionServerReportsProgress(t *testing.T) {
	const token = "server-token"
	provider := &lockedProvider{inner: newFakeCloudProvider()}
	f := newFixture(t, func(cfg *hub.Config) {
		cfg.PublicURL = "https://hub.example.com"
		cfg.CloudPollInterval = 20 * time.Millisecond
		cfg.CloudProviders = func(model.CloudProvider, string) (cloud.Provider, error) { return provider, nil }
	})
	installSecretsKey(t, f.st)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.svc.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	cred, err := f.svc.AddCloudCredential(ctx, actor, model.Hetzner, "prod", "sk-secret")
	if err != nil {
		t.Fatalf("AddCloudCredential: %v", err)
	}
	cs, log := connectProgress(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))
	args := func(name string) map[string]any {
		return map[string]any{
			"credential": cred.ID, "name": name, "region": "fsn1", "size": "cx22", "image": "ubuntu-24.04",
		}
	}

	res := callWithToken(t, cs, "provision_server", args("web-9"), token)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	var server model.CloudServer
	decode(t, res, &server)
	if server.Status != model.CloudServerRunning || server.IPv4 == "" {
		t.Errorf("answered %+v, want the server as it then stands: running with an address", server)
	}
	expectProgress(t, log, token, 1, "cloud server web-9: running")

	res = callWithToken(t, cs, "provision_server", args("web-10"), nil)
	if res.IsError {
		t.Fatalf("IsError, content = %v", res.Content)
	}
	decode(t, res, &server)
	if server.Status != model.CloudServerCreating {
		t.Errorf("without a token the answer is %q, want the row still creating", server.Status)
	}
	if n := len(log.all()); n != 1 {
		t.Errorf("%d notifications after a call with no token, want the earlier one only", n)
	}
}

func TestStartRunbookReportsProgress(t *testing.T) {
	const token = "run-token"
	var failUnit atomic.Value
	failUnit.Store("")
	f := newFixture(t, func(c *hub.Config) { c.CommandTimeout = 5 * time.Second })
	ctx := context.Background()
	actor := f.principal("actor", model.ScopeRead, model.ScopeAct)
	host := f.onlineHost(t, "web-1")
	fakeAgent(t, f.svc, host.ID, func(cmd model.Command) model.CommandResult {
		if cmd.Target == failUnit.Load().(string) {
			return model.CommandResult{ID: cmd.ID, Error: "unit not found"}
		}
		return okAgent(cmd)
	})
	step := func(unit string, approval bool) model.RunbookStep {
		return model.RunbookStep{Kind: model.StepRestartUnit, Host: "web-1", Unit: unit, NeedsApproval: approval}
	}
	addRunbook := func(name string, steps ...model.RunbookStep) {
		if _, err := f.svc.CreateRunbook(ctx, actor, model.Runbook{Name: name, Steps: steps}); err != nil {
			t.Fatalf("CreateRunbook(%q): %v", name, err)
		}
	}
	addRunbook("needs-a-person", step("a.service", true))
	addRunbook("three-steps", step("a.service", false), step("b.service", false), step("c.service", false))
	addRunbook("breaks-at-two", step("a.service", false), step("b.service", false), step("c.service", false))
	cs, log := connectProgress(t, mcpserver.NewServer(f.svc, actor, "v-test", nil))

	t.Run("a runbook that needs approval is answered at once and sends nothing", func(t *testing.T) {
		res := callWithToken(t, cs, "start_runbook", map[string]any{"runbook": "needs-a-person"}, token)
		var run model.RunbookRun
		decode(t, res, &run)
		if run.Status != model.RunPendingApproval || run.ApprovedBy != "" {
			t.Errorf("run = %+v, want pending_approval with nobody's approval", run)
		}
		if n := len(log.all()); n != 0 {
			t.Errorf("%d notifications for a run that waits for a person", n)
		}
	})

	t.Run("a runbook that needs no one is followed to its end", func(t *testing.T) {
		res := callWithToken(t, cs, "start_runbook", map[string]any{"runbook": "three-steps"}, token)
		var run model.RunbookRun
		decode(t, res, &run)
		if run.Status != model.RunSucceeded || len(run.Results) != 3 {
			t.Fatalf("run = %+v, want a finished run with three results", run)
		}
		expectProgress(t, log, token, 5,
			"run "+run.ID+": running",
			"run "+run.ID+" step 1 of 3: restart_unit a.service on web-1 succeeded",
			"run "+run.ID+" step 2 of 3: restart_unit b.service on web-1 succeeded",
			"run "+run.ID+" step 3 of 3: restart_unit c.service on web-1 succeeded",
			"run "+run.ID+": succeeded")
	})

	t.Run("a run that fails at its second step ends below the total, naming the step", func(t *testing.T) {
		failUnit.Store("b.service")
		before := len(log.all())
		res := callWithToken(t, cs, "start_runbook", map[string]any{"runbook": "breaks-at-two"}, token)
		var run model.RunbookRun
		decode(t, res, &run)
		if run.Status != model.RunFailed {
			t.Fatalf("run = %+v, want failed", run)
		}
		got := log.all()[before:]
		if len(got) != 4 {
			t.Fatalf("%d notifications %v, want 4", len(got), log.messages()[before:])
		}
		last := got[len(got)-1]
		if last.Progress != 4 || last.Total != 5 || last.Progress >= last.Total {
			t.Errorf("last = progress %v total %v, want 4 of 5", last.Progress, last.Total)
		}
		if want := "run " + run.ID + ": failed at restart_unit b.service on web-1"; last.Message != want {
			t.Errorf("last message = %q, want %q", last.Message, want)
		}
	})
}

func TestToolDescriptionsSayWhatAProgressTokenDoes(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, mcpserver.NewServer(f.svc, f.principal("actor", model.ScopeRead, model.ScopeAct), "v-test", nil))
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	byName := map[string]string{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool.Description
	}
	for _, name := range []string{"deploy_application", "rollback_application", "create_database", "backup_database",
		"restore_backup", "provision_server", "start_runbook"} {
		d := byName[name]
		if !strings.Contains(d, "progress token") || !strings.Contains(d, "10 minutes") {
			t.Errorf("%s: description does not say what a progress token does: %q", name, d)
		}
	}
	for _, name := range []string{"verify_backup", "get_deployment"} {
		if strings.Contains(byName[name], "progress token") {
			t.Errorf("%s mentions a progress token", name)
		}
	}
	// The outcome is still read afterwards.
	for name, phrase := range map[string]string{
		"deploy_application": "get_deployment", "backup_database": "list_backups", "start_runbook": "get_runbook_run",
	} {
		if !strings.Contains(byName[name], phrase) {
			t.Errorf("%s no longer says to read %s afterwards", name, phrase)
		}
	}
	res := cs.InitializeResult()
	if !strings.Contains(res.Instructions, "progress token") || !strings.Contains(res.Instructions, "get_deployment") {
		t.Errorf("instructions %q must still say the outcome is read afterwards and what a progress token does", res.Instructions)
	}
}
