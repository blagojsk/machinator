package hub

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

// containerHost is a host an earlier release deployed two projects to. Its snapshot holds the containers of the
// application and of the managed database of each, and one that machinator did not deploy.
type containerHost struct {
	*fixture
	host                       model.Host
	one, two                   storetest.EarlierProject
	a, aDB, b, db, loose       string // container names
	owner, operator, viewerGrt model.Principal
	consented, restricted      model.Principal
	free                       model.Principal
}

func newContainerHost(t *testing.T, withAgent bool) *containerHost {
	t.Helper()
	return newContainerHostOn(t, newFixture(t), withAgent)
}

func newContainerHostOn(t *testing.T, f *fixture, withAgent bool) *containerHost {
	t.Helper()
	ctx := context.Background()
	c := &containerHost{fixture: f, host: f.online(t, "web-1")}
	earlier := f.earlier(t, c.host)
	c.one, c.two = earlier.One, earlier.Two
	c.a, c.aDB, c.b, c.db, c.loose = "a-web", "a-db", "b-web", "b-db", "plain"
	deployed := func(id, name, stack string) model.Container {
		return model.Container{ID: id, Name: name, State: "running", Labels: map[string]string{composeProjectLabel: stack}}
	}
	snapshot := []model.Container{
		deployed("id-a", c.a, c.one.ApplicationStack),
		deployed("id-e", c.aDB, c.one.DatabaseStack),
		deployed("id-b", c.b, c.two.ApplicationStack),
		deployed("id-d", c.db, c.two.DatabaseStack),
		{ID: "id-p", Name: c.loose, State: "running", Labels: map[string]string{}},
	}
	if _, err := f.org.ReplaceContainers(ctx, c.host.ID, snapshot); err != nil {
		t.Fatal(err)
	}
	user := func(email string) *model.User { return &model.User{ID: email, Email: email} }
	token := func(name, project string) *model.Token {
		return &model.Token{Name: name, Scopes: []model.Scope{model.ScopeRead, model.ScopeAct}, ProjectID: project}
	}
	grant := func(role model.Role) model.Reach {
		return model.ReachProjects(map[string]model.Role{c.one.Project: role})
	}
	c.owner = model.Principal{OrgID: f.orgID, User: user("o"), Role: model.RoleOwner, Reach: model.ReachAll()}
	c.operator = model.Principal{OrgID: f.orgID, User: user("p"), Role: model.RoleOperator, Reach: grant(model.RoleOperator)}
	c.viewerGrt = model.Principal{OrgID: f.orgID, User: user("v"), Role: model.RoleOperator, Reach: grant(model.RoleViewer)}
	c.consented = model.Principal{OrgID: f.orgID, Token: token("c", ""), Reach: grant(model.RoleOperator)}
	c.restricted = model.Principal{OrgID: f.orgID, Token: token("r", c.one.Project), Reach: grant(model.RoleAdmin)}
	c.free = model.Principal{OrgID: f.orgID, Token: token("u", ""), Reach: model.ReachAll()}
	if withAgent {
		fakeAgent(t, f, c.host.ID, func(cmd model.Command) model.CommandResult {
			return model.CommandResult{ID: cmd.ID, OK: true, Output: "line"}
		})
	}
	return c
}

func TestContainerDoorsFollowTheContainersProject(t *testing.T) {
	ctx := context.Background()
	c := newContainerHost(t, true)
	people := []struct {
		name string
		p    model.Principal
	}{{"owner", c.owner}, {"operator", c.operator}, {"viewer grant", c.viewerGrt}, {"consented token", c.consented},
		{"restricted token", c.restricted}, {"unrestricted token", c.free}}
	const role = "forbidden: your role in this project does not allow it"
	const project, every = "forbidden: this needs access to the container's project", "forbidden: this needs access to every project"
	// want: "" is allowed, "refused" is the product's refusal, which comes after everything about who is asking,
	// "persons" is ErrTerminalIsAPersons, and anything else is the sentence.
	terminal := func(container string) map[string]string {
		switch container {
		case c.a, c.aDB:
			return map[string]string{"owner": "refused", "operator": "refused", "viewer grant": role, "consented token": "persons",
				"restricted token": "persons", "unrestricted token": "persons"}
		case "":
			return map[string]string{"owner": "refused", "operator": every, "viewer grant": every, "consented token": "persons",
				"restricted token": "persons", "unrestricted token": "persons"}
		}
		w := map[string]string{"owner": "refused", "operator": project, "viewer grant": project, "consented token": "persons",
			"restricted token": "persons", "unrestricted token": "persons"}
		if container == c.loose {
			w["operator"], w["viewer grant"] = every, every
		}
		return w
	}
	logs := func(container string) map[string]string {
		if container == c.a || container == c.aDB {
			return map[string]string{}
		}
		msg := project
		if container == c.loose {
			msg = every
		}
		return map[string]string{"operator": msg, "viewer grant": msg, "consented token": msg, "restricted token": msg}
	}
	check := func(t *testing.T, err error, want string) {
		t.Helper()
		switch {
		case want == "refused" && !errors.Is(err, ErrMonitorOnly):
			t.Errorf("err = %v, want ErrMonitorOnly", err)
		case want == "" && err != nil:
			t.Errorf("refused: %v", err)
		case want == "persons" && !errors.Is(err, ErrTerminalIsAPersons):
			t.Errorf("err = %v, want ErrTerminalIsAPersons", err)
		case want != "" && want != "persons" && want != "refused" && (err == nil || err.Error() != want):
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	for _, container := range []string{c.a, c.aDB, c.b, c.db, c.loose, ""} {
		for _, who := range people {
			t.Run("terminal/"+container+"/"+who.name, func(t *testing.T) {
				_, err := c.OpenTerminal(ctx, who.p, c.host, container)
				check(t, err, terminal(container)[who.name])
			})
			if container == "" {
				continue
			}
			t.Run("logs/"+container+"/"+who.name, func(t *testing.T) {
				_, err := c.ContainerLogs(ctx, who.p, c.host, container, LogQuery{})
				check(t, err, logs(container)[who.name])
			})
			t.Run("tail/"+container+"/"+who.name, func(t *testing.T) {
				_, err := c.TailContainerLogs(ctx, who.p, c.host, container, LogQuery{})
				check(t, err, logs(container)[who.name])
			})
		}
	}
	t.Run("a refused open writes no terminal opened event", func(t *testing.T) {
		before := len(c.events.take())
		_, _ = c.OpenTerminal(ctx, c.operator, c.host, c.b)
		for _, e := range c.events.take() {
			if e.Kind == model.EventTerminalOpened {
				t.Errorf("event %q written for a refusal (%d before)", e.Message, before)
			}
		}
	})
}

// TestProjectAccessReadsTheProjectsOwnContainers asks as a person and as a token the hub itself authenticated, over
// rows an earlier release stored.
func TestProjectAccessReadsTheProjectsOwnContainers(t *testing.T) {
	ctx := context.Background()
	c := newContainerHost(t, true)
	all, err := c.Containers(ctx, c.owner, c.host.ID, "")
	if err != nil || len(all) != 5 {
		t.Fatalf("Containers = %d, %v, want 5", len(all), err)
	}
	for _, who := range []struct {
		name string
		p    model.Principal
	}{
		{"a member with a grant", c.member(t, c.one.Project, model.RoleOperator)},
		{"a member with a viewer grant", c.member(t, c.one.Project, model.RoleViewer)},
		{"a restricted token", c.restrictedToken(t, c.one.Project)},
	} {
		t.Run(who.name, func(t *testing.T) {
			for _, container := range []string{c.a, c.aDB} {
				if _, err := c.ContainerLogs(ctx, who.p, c.host, container, LogQuery{}); err != nil {
					t.Errorf("logs of %s: %v", container, err)
				}
				id, err := c.TailContainerLogs(ctx, who.p, c.host, container, LogQuery{})
				if err != nil {
					t.Errorf("tail of %s: %v", container, err)
					continue
				}
				if _, err := c.WatchStream(who.p, id); err != nil {
					t.Errorf("watch of %s: %v", container, err)
				}
			}
			for _, container := range []string{c.b, c.db} {
				if _, err := c.ContainerLogs(ctx, who.p, c.host, container, LogQuery{}); !errors.Is(err, ErrNeedsContainerProject) {
					t.Errorf("logs of %s: %v, want ErrNeedsContainerProject", container, err)
				}
				_, err := c.TailContainerLogs(ctx, who.p, c.host, container, LogQuery{})
				if !errors.Is(err, ErrNeedsContainerProject) {
					t.Errorf("tail of %s: %v, want ErrNeedsContainerProject", container, err)
				}
				id, err := c.TailContainerLogs(ctx, c.owner, c.host, container, LogQuery{})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := c.WatchStream(who.p, id); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("watch of %s: %v, want ErrNotFound", container, err)
				}
			}
			if got, err := c.Containers(ctx, who.p, c.host.ID, ""); err != nil || !reflect.DeepEqual(got, all) {
				t.Errorf("Containers = %+v, %v, want what the owner gets", got, err)
			}
		})
	}
}

func TestStreamsAreAskedForTheirReachByID(t *testing.T) {
	ctx := context.Background()
	c := newContainerHost(t, false)
	tail := func(container string) string {
		id, err := c.TailContainerLogs(ctx, c.owner, c.host, container, LogQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	bTail, looseTail, aTail := tail(c.b), tail(c.loose), tail(c.a)
	unitTail, err := c.TailUnitLogs(ctx, c.owner, c.host, "nginx.service", LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("the record is read from the registry", func(t *testing.T) {
		c.streamMu.Lock()
		defer c.streamMu.Unlock()
		for id, want := range map[string]string{
			bTail: c.two.Project, looseTail: everyProject, aTail: c.one.Project, unitTail: "",
		} {
			if got := c.streams[id].scope; got != want {
				t.Errorf("stream %s scope = %q, want %q", id, got, want)
			}
		}
	})
	denied := []struct {
		name string
		id   string
	}{{"b tail", bTail}, {"loose tail", looseTail}}
	for _, who := range []struct {
		name string
		p    model.Principal
	}{{"operator", c.operator}, {"consented", c.consented}, {"restricted", c.restricted}} {
		for _, d := range denied {
			t.Run("watch/"+who.name+"/"+d.name, func(t *testing.T) {
				if _, err := c.WatchStream(who.p, d.id); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("WatchStream = %v, want ErrNotFound", err)
				}
			})
		}
		t.Run("watch/"+who.name+"/a tail and a unit tail", func(t *testing.T) {
			for _, id := range []string{aTail, unitTail} {
				_, err := c.WatchStream(who.p, id)
				if err != nil {
					t.Fatalf("WatchStream(%s) = %v", id, err)
				}
			}
		})
	}
	t.Run("the owner watches all of them", func(t *testing.T) {
		for _, id := range []string{bTail, looseTail, aTail, unitTail} {
			_, err := c.WatchStream(c.owner, id)
			if err != nil {
				t.Fatalf("WatchStream(%s) = %v", id, err)
			}
		}
	})
	t.Run("a viewer grant watches a tail of its project", func(t *testing.T) {
		if _, err := c.WatchStream(c.viewerGrt, aTail); err != nil {
			t.Errorf("WatchStream = %v", err)
		}
	})
}

func TestIncidentLogsLeaveOutContainersTheCallerMayNotRead(t *testing.T) {
	ctx := context.Background()
	c := newContainerHost(t, true)
	down := []model.Container{{Name: c.b}, {Name: c.loose}, {Name: c.a}}
	for _, tc := range []struct {
		name string
		p    model.Principal
		want []string
	}{
		{"owner", c.owner, []string{c.b, c.loose, c.a}},
		{"operator", c.operator, []string{c.a}},
		{"restricted token", c.restricted, []string{c.a}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs, available, err := c.incidentLogs(ctx, tc.p, c.host, nil, down)
			if err != nil || !available {
				t.Fatalf("incidentLogs = %v, %v", available, err)
			}
			var got []string
			for _, l := range logs {
				got = append(got, l.Container)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("logs for %v, want %v", got, tc.want)
			}
		})
	}
}

func TestContainerAccessResolvesTheHostOncePerPage(t *testing.T) {
	ctx := context.Background()
	f, counter := newCountedFixture(t)
	c := newContainerHostOn(t, f, false)
	listed, err := c.Containers(ctx, c.owner, c.host.ID, "")
	if err != nil || len(listed) != 5 {
		t.Fatalf("Containers = %d, %v", len(listed), err)
	}
	people := []struct {
		name string
		p    model.Principal
	}{{"owner", c.owner}, {"operator", c.operator}, {"viewer grant", c.viewerGrt}, {"consented token", c.consented},
		{"restricted token", c.restricted}, {"unrestricted token", c.free}}
	t.Run("the counter sees one door per container read the applications each time", func(t *testing.T) {
		before := counter.count("FROM applications")
		for _, ct := range listed {
			_, _ = c.containerReach(ctx, c.owner, c.host, ct.Name, false)
		}
		if n := counter.count("FROM applications") - before; n <= 1 {
			t.Errorf("%d reads of the applications for %d containers; the counter proves nothing", n, len(listed))
		}
	})
	for _, who := range people {
		t.Run(who.name, func(t *testing.T) {
			apps, databases, containers := counter.count("FROM applications"), counter.count("FROM databases"),
				counter.count("FROM containers")
			got, err := c.ContainerAccess(ctx, who.p, c.host, listed)
			if err != nil {
				t.Fatal(err)
			}
			if n := counter.count("FROM applications") - apps; n > 1 {
				t.Errorf("%d reads of the applications for %d containers, want one", n, len(listed))
			}
			if n := counter.count("FROM databases") - databases; n > 1 {
				t.Errorf("%d reads of the databases for %d containers, want at most one", n, len(listed))
			}
			if n := counter.count("FROM containers") - containers; n != 0 {
				t.Errorf("%d reads of the containers the page already holds", n)
			}
			person := who.p.User != nil
			for _, ct := range listed {
				_, readErr := c.containerReach(ctx, who.p, c.host, ct.Name, false)
				_, shellErr := c.containerReach(ctx, who.p, c.host, ct.Name, true)
				want := ContainerRights{Read: readErr == nil, Shell: shellErr == nil && person}
				if got[ct.Name] != want {
					t.Errorf("%s: rights = %+v, want %+v", ct.Name, got[ct.Name], want)
				}
			}
		})
	}
}

func TestIncidentLogsResolveTheHostOnce(t *testing.T) {
	ctx := context.Background()
	f, counter := newCountedFixture(t)
	c := newContainerHostOn(t, f, true)
	// The operator reaches none of these, so no log is fetched and what is counted is the decision.
	down := []model.Container{{Name: c.b}, {Name: c.db}, {Name: c.loose}}
	apps := counter.count("FROM applications")
	logs, available, err := c.incidentLogs(ctx, c.operator, c.host, nil, down)
	if err != nil || !available || len(logs) != 0 {
		t.Fatalf("incidentLogs = %v, %v, %v", logs, available, err)
	}
	if n := counter.count("FROM applications") - apps; n != 1 {
		t.Errorf("%d reads of the applications for %d containers, want one", n, 3)
	}
}

func TestIncidentLogsReadsOfTheSnapshot(t *testing.T) {
	ctx := context.Background()
	t.Run("no container down reads nothing", func(t *testing.T) {
		f, counter := newCountedFixture(t)
		c := newContainerHostOn(t, f, true)
		before := counter.count("FROM containers") + counter.count("FROM applications") + counter.count("FROM databases")
		logs, available, err := c.incidentLogs(ctx, c.operator, c.host, nil, nil)
		if err != nil || !available || len(logs) != 0 {
			t.Fatalf("incidentLogs = %v, %v, %v", logs, available, err)
		}
		after := counter.count("FROM containers") + counter.count("FROM applications") + counter.count("FROM databases")
		if after != before {
			t.Errorf("%d reads with nothing down, want none", after-before)
		}
	})
	t.Run("a full set of unit logs reads no snapshot", func(t *testing.T) {
		f, counter := newCountedFixture(t)
		c := newContainerHostOn(t, f, true)
		var failed []model.Unit
		for i := 0; i < incidentMaxLogSubjects; i++ {
			failed = append(failed, model.Unit{Name: fmt.Sprintf("svc-%d.service", i)})
		}
		before := counter.count("FROM containers")
		logs, available, err := c.incidentLogs(ctx, c.owner, c.host, failed, []model.Container{{Name: c.b}})
		if err != nil || !available || len(logs) != incidentMaxLogSubjects {
			t.Fatalf("incidentLogs = %d logs, %v, %v", len(logs), available, err)
		}
		if n := counter.count("FROM containers") - before; n != 0 {
			t.Errorf("%d reads of the snapshot with the cap already reached", n)
		}
	})
	t.Run("a deadline that runs out in the reads is unavailable, not a failure", func(t *testing.T) {
		c := newContainerHost(t, true)
		c.logsTimeout = time.Nanosecond
		logs, available, err := c.incidentLogs(ctx, c.owner, c.host, nil, []model.Container{{Name: c.b}})
		if err != nil || available || len(logs) != 0 {
			t.Errorf("incidentLogs = %v, %v, %v; want none, unavailable, no error", logs, available, err)
		}
	})
}
