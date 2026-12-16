package hub

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// collectWork reads ch until n work notices have arrived, ignoring every
// other kind of update.
func collectWork(t *testing.T, ch <-chan Update, n int) []WorkNotice {
	t.Helper()
	var got []WorkNotice
	timeout := time.After(15 * time.Second)
	for len(got) < n {
		select {
		case u := <-ch:
			if u.Work != nil {
				got = append(got, *u.Work)
			}
		case <-timeout:
			t.Fatalf("timed out after %d of %d work notices: %+v", len(got), n, got)
		}
	}
	return got
}

// moreWork reports every work notice still waiting on ch.
func moreWork(ch <-chan Update) []WorkNotice {
	var out []WorkNotice
	for {
		select {
		case u := <-ch:
			if u.Work != nil {
				out = append(out, *u.Work)
			}
		default:
			return out
		}
	}
}

func TestWorkNoticeStaysInItsOrganization(t *testing.T) {
	kinds := []string{WorkDeployment, WorkBackup, WorkRestore, WorkDatabase, WorkCloudServer, WorkRunbookRun}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			other, err := f.st.AddOrganization(context.Background(), "other")
			if err != nil {
				t.Fatalf("AddOrganization: %v", err)
			}
			mine, release := f.Subscribe(f.orgID)
			defer release()
			theirs, releaseTheirs := f.Subscribe(other.ID)
			defer releaseTheirs()

			f.publishWork(f.orgID, kind, "abc", "running", false)

			got := collectWork(t, mine, 1)
			want := WorkNotice{Kind: kind, ID: "abc", State: "running"}
			if got[0] != want {
				t.Errorf("notice = %+v, want %+v", got[0], want)
			}
			if n := moreWork(theirs); len(n) != 0 {
				t.Errorf("the other organization received %+v", n)
			}
		})
	}
}

func TestWorkNoticesAtEveryPlace(t *testing.T) {
	ctx := context.Background()
	// each drive runs one real path and returns what it published, the
	// events it is allowed to have written, and the subscriber's channel.
	type outcome struct {
		ch         <-chan Update
		want       func() []WorkNotice
		eventKinds []string
	}
	tests := []struct {
		name  string
		drive func(t *testing.T) (outcome, *recorder)
	}{
		{"a deployment is claimed and succeeds", func(t *testing.T) (outcome, *recorder) {
			f := newDeployFixture(t)
			startDeployAgent(t, f, &deployAgent{}, f.app.Hosts...)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			rows, err := f.Deploy(ctx, f.actor, f.app, "", "")
			if err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{
					{Kind: WorkDeployment, ID: rows[0].ID, State: "running"},
					{Kind: WorkDeployment, ID: rows[0].ID, State: "succeeded", Done: true},
				}
			}, []string{model.EventAction, model.EventDeploySucceeded}}, f.events
		}},
		{"a deployment fails", func(t *testing.T) (outcome, *recorder) {
			f := newDeployFixture(t)
			startDeployAgent(t, f, &deployAgent{fail: "no space left on device"}, f.app.Hosts...)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			rows, err := f.Deploy(ctx, f.actor, f.app, "", "")
			if err != nil {
				t.Fatalf("Deploy: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{
					{Kind: WorkDeployment, ID: rows[0].ID, State: "running"},
					{Kind: WorkDeployment, ID: rows[0].ID, State: "failed", Done: true},
				}
			}, []string{model.EventAction, model.EventDeployFailed}}, f.events
		}},
		{"a database leaves creating for running", func(t *testing.T) (outcome, *recorder) {
			f := newDBFixture(t)
			fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{}).reply)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkDatabase, ID: db.ID, State: "running", Done: true}}
			}, []string{model.EventAction}}, f.events
		}},
		{"a database leaves creating for failed", func(t *testing.T) (outcome, *recorder) {
			f := newDBFixture(t)
			fakeAgent(t, f.fixture, f.host.ID, (&dbAgent{fail: "no space left on device"}).reply)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkDatabase, ID: db.ID, State: "failed", Done: true}}
			}, []string{model.EventAction}}, f.events
		}},
		{"a backup finishes", func(t *testing.T) (outcome, *recorder) {
			f := newDBFixture(t)
			agent := &dbAgent{}
			fakeAgent(t, f.fixture, f.host.ID, agent.reply)
			db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			f.settledDatabase(t, db.ID)
			target := f.addStorageTarget(t, "s3")
			f.waitForEvent(t, "app", "is running")
			f.events.take()
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
			if err != nil {
				t.Fatalf("BackupDatabase: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkBackup, ID: row.ID, State: "succeeded", Done: true}}
			}, []string{model.EventAction, model.EventBackupSucceeded}}, f.events
		}},
		{"a backup fails", func(t *testing.T) (outcome, *recorder) {
			f := newDBFixture(t)
			agent := &dbAgent{}
			fakeAgent(t, f.fixture, f.host.ID, agent.reply)
			db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
			if err != nil {
				t.Fatalf("CreateDatabase: %v", err)
			}
			f.settledDatabase(t, db.ID)
			target := f.addStorageTarget(t, "s3")
			f.waitForEvent(t, "app", "is running")
			agent.mu.Lock()
			agent.fail, agent.failKind = "no space left on device", model.BackupDatabase
			agent.mu.Unlock()
			f.events.take()
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
			if err != nil {
				t.Fatalf("BackupDatabase: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkBackup, ID: row.ID, State: "failed", Done: true}}
			}, []string{model.EventAction, model.EventBackupFailed}}, f.events
		}},
		{"a restore finishes", func(t *testing.T) (outcome, *recorder) {
			f, row, _ := restorableBackup(t)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			_, accepted, err := f.RestoreBackup(ctx, f.actor, row)
			if err != nil {
				t.Fatalf("RestoreBackup: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkRestore, ID: row.ID, State: "succeeded", Done: true, Accepted: accepted}}
			}, []string{model.EventAction}}, f.events
		}},
		{"a restore fails", func(t *testing.T) (outcome, *recorder) {
			f, row, agent := restorableBackup(t)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			agent.mu.Lock()
			agent.fail, agent.failKind = "no space left on device", model.RestoreDatabase
			agent.mu.Unlock()
			_, accepted, err := f.RestoreBackup(ctx, f.actor, row)
			if err != nil {
				t.Fatalf("RestoreBackup: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkRestore, ID: row.ID, State: "failed", Done: true, Accepted: accepted}}
			}, []string{model.EventAction}}, f.events
		}},
		{"a verification publishes nothing", func(t *testing.T) (outcome, *recorder) {
			f, row, _ := restorableBackup(t)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			if _, err := f.VerifyBackup(ctx, f.actor, row); err != nil {
				t.Fatalf("VerifyBackup: %v", err)
			}
			f.waitForEvent(t, "app", "verification of")
			return outcome{ch, func() []WorkNotice { return nil }, []string{model.EventAction}}, f.events
		}},
		{"a cloud server leaves creating for running", func(t *testing.T) (outcome, *recorder) {
			f, rec := cloudWithRecorder(t)
			server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
				Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
			})
			if err != nil {
				t.Fatalf("ProvisionServer: %v", err)
			}
			rec.take()
			ch, release := f.svc.Subscribe(f.orgID)
			t.Cleanup(release)
			f.provider.setStatus(server.ProviderID, "running", "203.0.113.5")
			f.svc.pollCloud(ctx)
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkCloudServer, ID: server.ID, State: "running", Done: true}}
			}, []string{model.EventServerProvisioned}}, rec
		}},
		{"a cloud server leaves creating for failed", func(t *testing.T) (outcome, *recorder) {
			f, rec := cloudWithRecorder(t)
			server, err := f.svc.ProvisionServer(ctx, f.actor, ProvisionRequest{
				Credential: f.cred.ID, Name: "web-1", Region: "fsn1", Size: "cx22", Image: "ubuntu-24.04",
			})
			if err != nil {
				t.Fatalf("ProvisionServer: %v", err)
			}
			rec.take()
			ch, release := f.svc.Subscribe(f.orgID)
			t.Cleanup(release)
			f.provider.setStatus(server.ProviderID, "error", "")
			f.svc.pollCloud(ctx)
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{{Kind: WorkCloudServer, ID: server.ID, State: "failed", Done: true}}
			}, []string{model.EventServerFailed}}, rec
		}},
		{"a runbook run is claimed, records each step and ends", func(t *testing.T) (outcome, *recorder) {
			f := newRunbookFixture(t)
			a, b := f.restartStep("nginx.service"), f.restartStep("api.service")
			a.NeedsApproval, b.NeedsApproval = false, false
			runbook := f.addRunbook(t, "restart-both", a, b)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
			if err != nil {
				t.Fatalf("StartRunbook: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{
					{Kind: WorkRunbookRun, ID: run.ID, State: "running"},
					{Kind: WorkRunbookRun, ID: run.ID, State: WorkStepSucceeded},
					{Kind: WorkRunbookRun, ID: run.ID, State: WorkStepSucceeded},
					{Kind: WorkRunbookRun, ID: run.ID, State: "succeeded", Done: true},
				}
			}, []string{model.EventAction, model.EventRunbookSucceeded}}, f.events
		}},
		{"a runbook run stops at its failing step", func(t *testing.T) (outcome, *recorder) {
			f := newRunbookFixture(t)
			f.agent.failOn = "api.service"
			a, b := f.restartStep("nginx.service"), f.restartStep("api.service")
			a.NeedsApproval, b.NeedsApproval = false, false
			runbook := f.addRunbook(t, "restart-both", a, b)
			ch, release := f.Subscribe(f.orgID)
			t.Cleanup(release)
			run, err := f.StartRunbook(ctx, f.principal("claude"), runbook.ID)
			if err != nil {
				t.Fatalf("StartRunbook: %v", err)
			}
			return outcome{ch, func() []WorkNotice {
				return []WorkNotice{
					{Kind: WorkRunbookRun, ID: run.ID, State: "running"},
					{Kind: WorkRunbookRun, ID: run.ID, State: WorkStepSucceeded},
					{Kind: WorkRunbookRun, ID: run.ID, State: WorkStepFailed},
					{Kind: WorkRunbookRun, ID: run.ID, State: "failed", Done: true},
				}
			}, []string{model.EventAction, model.EventRunbookFailed}}, f.events
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, rec := tt.drive(t)
			want := out.want()
			got := collectWork(t, out.ch, len(want))
			if !slices.Equal(got, want) {
				t.Errorf("notices = %+v, want %+v", got, want)
			}
			time.Sleep(50 * time.Millisecond)
			if extra := moreWork(out.ch); len(extra) != 0 {
				t.Errorf("extra notices %+v", extra)
			}
			for _, kind := range rec.takeKinds() {
				if !slices.Contains(out.eventKinds, kind) {
					t.Errorf("an event of kind %q was written; a claim or a step must write none", kind)
				}
			}
		})
	}
}

// restorableBackup is a database with one succeeded backup, on an agent that
// answers every command, and the fixture and agent it lives in.
func restorableBackup(t *testing.T) (*dbFixture, model.Backup, *dbAgent) {
	t.Helper()
	ctx := context.Background()
	f := newDBFixture(t)
	agent := &dbAgent{}
	fakeAgent(t, f.fixture, f.host.ID, agent.reply)
	db, _, err := f.CreateDatabase(ctx, f.actor, f.newDatabase(model.EnginePostgreSQL, "app"))
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}
	f.settledDatabase(t, db.ID)
	target := f.addStorageTarget(t, "s3")
	row, err := f.BackupDatabase(ctx, f.actor, db, target.ID, "")
	if err != nil {
		t.Fatalf("BackupDatabase: %v", err)
	}
	row = f.settledBackup(t, row.ID)
	f.waitForEventKind(t, model.EventBackupSucceeded)
	f.events.take()
	return f, row, agent
}

// cloudWithRecorder is newCloudFixture with the events its service writes
// captured.
func cloudWithRecorder(t *testing.T) (*cloudFixture, *recorder) {
	t.Helper()
	rec := &recorder{}
	return newCloudFixtureWith(t, Config{PublicURL: "https://hub.example.com"}, rec), rec
}
