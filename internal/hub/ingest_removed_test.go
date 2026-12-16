package hub

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/collect"
	"github.com/blagojsk/machinator/internal/deploy"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// removedFixture is a counted fixture with one online host and the helpers the removed-on-purpose cases share.
type removedFixture struct {
	*fixture
	counter *sqlCounter
	host    model.Host
}

func newRemovedFixture(t *testing.T) *removedFixture {
	t.Helper()
	f, counter := newCountedFixture(t)
	return &removedFixture{fixture: f, counter: counter, host: f.online(t, "db-1")}
}

func labelled(name, state, project string) model.Container {
	c := container(name, state)
	c.ID = name + "-id"
	c.Labels = map[string]string{composeProjectLabel: project}
	return c
}

func (f *removedFixture) send(t *testing.T, containers ...model.Container) {
	t.Helper()
	r := report()
	r.Containers = containers
	f.ingest(t, f.host, r)
}

func (f *removedFixture) kinds(t *testing.T) map[string]int {
	t.Helper()
	events, err := f.org.Events(context.Background(), store.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range events {
		out[e.Kind]++
	}
	return out
}

func (f *removedFixture) openKinds(t *testing.T) map[string]int {
	t.Helper()
	alerts, err := f.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, a := range alerts {
		out[a.Kind]++
	}
	return out
}

// addDatabaseRow records a database, so the rule has a record to find for its container's name.
func (f *removedFixture) addDatabaseRow(t *testing.T) model.Database {
	t.Helper()
	ctx := context.Background()
	project, err := f.org.AddProject(ctx, "shop", "")
	if err != nil {
		t.Fatal(err)
	}
	env, err := f.org.EnvironmentByName(ctx, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.UseSecretsKey(testSecretsKey(t)); err != nil {
		t.Fatal(err)
	}
	db, err := f.org.AddDatabase(ctx, model.Database{ProjectID: project.ID, EnvironmentID: env.ID,
		HostID: f.host.ID, Name: "cache", Engine: model.EngineRedis, Version: "7-alpine"}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// finishDestroy ends a destroy of the database as DestroyDatabase does: the row deleted and the finish recorded.
func (f *removedFixture) finishDestroy(t *testing.T, id string) {
	t.Helper()
	db := model.Database{ID: id, OrgID: f.host.OrgID, HostID: f.host.ID}
	if err := f.deleteDestroyed(context.Background(), db); err != nil {
		t.Fatal(err)
	}
}

func TestRemovedOnPurposeInIngest(t *testing.T) {
	const id = "0a1b2c3d"
	name := model.DatabaseContainer(id)
	project := "shop-production-db-" + id

	t.Run("a destroy ended ok and the container leaves: no event and no open alert", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled(name, "running", project))
		f.finishDestroy(t, id)
		f.send(t)
		got := f.kinds(t)
		if got[model.EventContainerExited] != 0 || got[model.EventStackDegraded] != 0 {
			t.Errorf("events = %v, want neither", got)
		}
		if open := f.openKinds(t); len(open) != 0 {
			t.Errorf("open alerts = %v", open)
		}
	})

	t.Run("a destroy that ended ok", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			ago       time.Duration
			otherHost bool
			kind      finishedKind
			record    bool
			want      int
		}{
			{"a record-only removal: the row went and no destroy ended", 0, false, finishedDatabase, false, 1},
			{"the report comes inside the window", finishedRemovalWindow - time.Second, false, finishedDatabase, true, 0},
			{"the report comes past the window", finishedRemovalWindow, false, finishedDatabase, true, 1},
			{"the destroy was on another host", 0, true, finishedDatabase, true, 1},
			{"a preview's record with the same id", 0, false, finishedPreview, true, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newRemovedFixture(t)
				clk := &clock{now: base}
				f.now = clk.Now
				f.send(t, labelled(name, "running", project))
				if tc.record {
					host := f.host.ID
					if tc.otherHost {
						host = "another-host"
					}
					f.removalEndMu.Lock()
					f.recordFinishedRemoval(finishedKey{kind: tc.kind, org: f.host.OrgID, host: host, subject: id})
					f.removalEndMu.Unlock()
					clk.advance(tc.ago)
				}
				f.send(t)
				got := f.kinds(t)
				if got[model.EventContainerExited] != tc.want || got[model.EventStackDegraded] != tc.want {
					t.Errorf("events = %v, want %d of each", got, tc.want)
				}
			})
		}
	})

	t.Run("a database record does not silence a preview's container with the same id", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.removalEndMu.Lock()
		f.recordFinishedRemoval(finishedKey{kind: finishedDatabase, org: f.host.OrgID, host: f.host.ID, subject: id})
		f.removalEndMu.Unlock()
		f.send(t, labelled("shop-1", "running", "shop-preview-web-"+id))
		f.send(t)
		if got := f.kinds(t)[model.EventContainerExited]; got != 1 {
			t.Errorf("%d container_exited events, want 1", got)
		}
	})

	t.Run("the row is gone and the container is reported exited: container_exited as before", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled(name, "running", project))
		f.send(t, labelled(name, "exited", project))
		if got := f.kinds(t)[model.EventContainerExited]; got != 1 {
			t.Errorf("%d container_exited events, want 1", got)
		}
	})

	for _, destroying := range []bool{false, true} {
		label := "without a destroy in flight"
		if destroying {
			label = "with a destroy in flight"
		}
		t.Run("the row exists and the container leaves, "+label+": both events", func(t *testing.T) {
			f := newRemovedFixture(t)
			db := f.addDatabaseRow(t)
			own, ownProject := model.DatabaseContainer(db.ID), "shop-production-db-"+db.ID
			if destroying {
				if err := f.beginRemoval(db.ID); err != nil {
					t.Fatal(err)
				}
			}
			f.send(t, labelled(own, "running", ownProject))
			f.send(t)
			got := f.kinds(t)
			if got[model.EventContainerExited] != 1 || got[model.EventStackDegraded] != 1 {
				t.Errorf("events = %v, want both", got)
			}
		})
	}

	t.Run("a container that had exited and is then removed recovers, and the alert resolves", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled(name, "running", project))
		f.send(t, labelled(name, "exited", project))
		if f.openKinds(t)[model.EventContainerExited] != 1 {
			t.Fatal("no alert opened")
		}
		f.send(t)
		if got := f.kinds(t)[model.EventContainerRecovered]; got != 1 {
			t.Errorf("%d container_recovered events, want 1", got)
		}
		if f.openKinds(t)[model.EventContainerExited] != 0 {
			t.Error("the alert is still open")
		}
	})

	t.Run("a container named machinator-db-x is not a database's: both events", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled("machinator-db-x", "running", "p"))
		f.send(t)
		got := f.kinds(t)
		if got[model.EventContainerExited] != 1 || got[model.EventStackDegraded] != 1 {
			t.Errorf("events = %v, want both", got)
		}
	})

	t.Run("a stack of two containers, one answered yes and one no, raises stack_degraded once", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled(name, "running", "mixed"), labelled("web", "running", "mixed"))
		f.finishDestroy(t, id)
		f.send(t)
		got := f.kinds(t)
		if got[model.EventStackDegraded] != 1 {
			t.Errorf("%d stack_degraded events, want 1", got[model.EventStackDegraded])
		}
		if got[model.EventContainerExited] != 1 {
			t.Errorf("%d container_exited events, want 1 (web)", got[model.EventContainerExited])
		}
	})

	t.Run("a rule matching the compose project alone writes neither event for a container whose name matches nothing", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.removalRules = []removalRule{func(_ context.Context, _ model.Host, c model.Container) bool {
			return strings.HasPrefix(c.Labels[composeProjectLabel], "preview-")
		}}
		f.send(t, labelled("api-1", "running", "preview-7"))
		f.send(t)
		got := f.kinds(t)
		if got[model.EventContainerExited] != 0 || got[model.EventStackDegraded] != 0 {
			t.Errorf("events = %v, want neither", got)
		}
	})

	t.Run("a report in which nothing left reads no database record", func(t *testing.T) {
		f := newRemovedFixture(t)
		f.send(t, labelled(name, "running", project))
		before := f.counter.count("FROM databases")
		f.send(t, labelled(name, "running", project))
		if got := f.counter.count("FROM databases"); got != before {
			t.Errorf("a quiet report ran %d database queries", got-before)
		}
	})
}

// TestDestroyAgainstRealContainers brings a Redis database stack up from databaseCompose as the agent lays it out,
// removes it with the agent's own executor, and feeds the hub the two reports around it with the row deleted between
// them, as DestroyDatabase does.
func TestDestroyAgainstRealContainers(t *testing.T) {
	f := newRemovedFixture(t)
	db := f.addDatabaseRow(t)
	container, volume := model.DatabaseContainer(db.ID), model.DatabaseVolume(db.ID)
	project := "shop-production-db-" + db.ID
	root := t.TempDir()
	dir := filepath.Join(root, project)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	composeFile := filepath.Join(dir, model.DefaultComposePath)
	if err := os.WriteFile(composeFile, []byte(mustCompose(t, db)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(passwordVariable+"=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-fv", container).Run()
		_ = exec.Command("docker", "volume", "rm", "--force", volume).Run()
		_ = exec.Command("docker", "network", "rm", project+"_default").Run()
	})
	dockerOutput(t, "compose", "-p", project, "-f", composeFile, "up", "-d")
	listed := func(args ...string) string { return strings.TrimSpace(dockerOutput(t, args...)) }
	if listed("ps", "--filter", "name=^"+container+"$", "--format", "{{.Names}}") != container {
		t.Fatal("the stack did not come up")
	}

	f.send(t, labelled(container, "running", project))
	if res, err := deploy.New(collect.ExecRunner{}, root).RemoveDatabase(context.Background(), db.ID); err != nil {
		t.Fatalf("RemoveDatabase: %v\n%s", err, res.Log)
	}
	f.finishDestroy(t, db.ID)
	f.send(t)

	if listed("ps", "--all", "--filter", "name=^"+container+"$", "--format", "{{.Names}}") != "" ||
		listed("volume", "ls", "--filter", "name=^"+volume+"$", "--format", "{{.Name}}") != "" {
		t.Error("the container or the volume is still on the host")
	}
	got := f.kinds(t)
	if got[model.EventContainerExited] != 0 || got[model.EventStackDegraded] != 0 {
		t.Errorf("events = %v, want neither exited nor degraded", got)
	}
}
