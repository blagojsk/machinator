package store_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

func intPtr(n int) *int { return &n }

func TestContainerHealthRoundTrip(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")

	with := func(name, health string, exit *int) model.Container {
		c := container(name+"-id", name, "running")
		c.Health, c.ExitCode = health, exit
		return c
	}
	first := []model.Container{
		with("a", "healthy", nil), with("b", "unhealthy", nil), with("c", "starting", nil),
		with("d", "none", nil), with("e", "", nil),
		with("f", "", intPtr(0)), with("g", "", intPtr(1)),
	}
	if _, err := org.ReplaceContainers(ctx, id, first); err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}
	got, err := org.Containers(ctx, id, "")
	if err != nil {
		t.Fatalf("Containers: %v", err)
	}
	want := []struct {
		name   string
		health string
		exit   *int
	}{
		{"a", "healthy", nil}, {"b", "unhealthy", nil}, {"c", "starting", nil}, {"d", "none", nil},
		{"e", "", nil}, {"f", "", intPtr(0)}, {"g", "", intPtr(1)},
	}
	if len(got) != len(want) {
		t.Fatalf("Containers = %d rows, want %d", len(got), len(want))
	}
	for i, w := range want {
		t.Run(w.name, func(t *testing.T) {
			if got[i].Name != w.name || got[i].Health != w.health || !reflect.DeepEqual(got[i].ExitCode, w.exit) {
				t.Errorf("row = %s %q %v, want %s %q %v", got[i].Name, got[i].Health, got[i].ExitCode,
					w.name, w.health, w.exit)
			}
		})
	}

	t.Run("replace returns the previous healths", func(t *testing.T) {
		previous, err := org.ReplaceContainers(ctx, id, nil)
		if err != nil {
			t.Fatalf("ReplaceContainers: %v", err)
		}
		if len(previous) != len(want) || previous[1].Health != "unhealthy" || *previous[5].ExitCode != 0 {
			t.Errorf("previous = %+v, want the first snapshot with its healths and exit codes", previous)
		}
	})
}

func TestContainerRestartPolicyRoundTrip(t *testing.T) {
	_, org := newStore(t)
	ctx := context.Background()
	id := addHost(t, org, "web-1")
	policies := []string{"", "no", "always", "unless-stopped", "on-failure"}
	var in []model.Container
	for i, policy := range policies {
		c := container(fmt.Sprintf("c%d-id", i), fmt.Sprintf("c%d", i), "exited")
		c.ExitCode, c.RestartPolicy = intPtr(0), policy
		in = append(in, c)
	}
	if _, err := org.ReplaceContainers(ctx, id, in); err != nil {
		t.Fatalf("ReplaceContainers: %v", err)
	}
	got, err := org.Containers(ctx, id, "")
	if err != nil || len(got) != len(policies) {
		t.Fatalf("Containers = %d rows, %v, want %d", len(got), err, len(policies))
	}
	for i, policy := range policies {
		t.Run("policy "+policy, func(t *testing.T) {
			if got[i].RestartPolicy != policy {
				t.Errorf("Containers policy = %q, want %q", got[i].RestartPolicy, policy)
			}
		})
	}
	byHost, err := org.ContainersOnHosts(ctx, []string{id})
	if err != nil || len(byHost[id]) != len(policies) {
		t.Fatalf("ContainersOnHosts = %v, %v", byHost, err)
	}
	for i, policy := range policies {
		if byHost[id][i].RestartPolicy != policy {
			t.Errorf("ContainersOnHosts policy = %q, want %q", byHost[id][i].RestartPolicy, policy)
		}
	}
}

func TestContainersOnHosts(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	one := addHost(t, org, "web-1")
	two := addHost(t, org, "web-2")
	three := addHost(t, org, "web-3")
	for host, names := range map[string][]string{one: {"b", "a"}, two: {"c"}, three: {"z"}} {
		var cs []model.Container
		for _, n := range names {
			c := container(host+n, n, "running")
			c.Health = "healthy"
			cs = append(cs, c)
		}
		if _, err := org.ReplaceContainers(ctx, host, cs); err != nil {
			t.Fatalf("ReplaceContainers: %v", err)
		}
	}

	t.Run("each host under its own id, sorted by name", func(t *testing.T) {
		got, err := org.ContainersOnHosts(ctx, []string{one, two})
		if err != nil {
			t.Fatalf("ContainersOnHosts: %v", err)
		}
		if len(got) != 2 || len(got[one]) != 2 || got[one][0].Name != "a" || len(got[two]) != 1 {
			t.Errorf("ContainersOnHosts = %+v, want two hosts, host one sorted", got)
		}
		if got[one][0].Health != "healthy" || got[one][0].Labels == nil {
			t.Errorf("container = %+v, want health and labels", got[one][0])
		}
		if _, ok := got[three]; ok {
			t.Error("a host that was not asked for is present")
		}
	})
	t.Run("no hosts", func(t *testing.T) {
		got, err := org.ContainersOnHosts(ctx, nil)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("ContainersOnHosts(nil) = %v, %v, want an empty map", got, err)
		}
	})
	t.Run("another organization's handle sees none", func(t *testing.T) {
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		got, err := s.Org(other.ID).ContainersOnHosts(ctx, []string{one, two, three})
		if err != nil || len(got) != 0 {
			t.Errorf("ContainersOnHosts = %v, %v, want nothing", got, err)
		}
	})
}

func appOn(
	t *testing.T, org *store.OrgStore, project model.Project, env model.Environment, name string,
) model.Application {
	t.Helper()
	app, err := org.AddApplication(context.Background(), model.Application{
		ProjectID: project.ID, EnvironmentID: env.ID, Name: name, Kind: model.KindCompose,
	})
	if err != nil {
		t.Fatalf("AddApplication(%s): %v", name, err)
	}
	return app
}

func TestBoundChecks(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	project, env := projectWithProduction(t, org, "shop")
	app := appOn(t, org, project, env, "storefront")

	add := func(name string, bound, enabled bool, results ...bool) model.Check {
		t.Helper()
		c := check(name)
		c.Enabled = enabled
		if bound {
			c.ApplicationID = app.ID
		}
		created, err := org.AddCheck(ctx, c)
		if err != nil {
			t.Fatalf("AddCheck(%s): %v", name, err)
		}
		for i, ok := range results {
			at := base.Add(time.Duration(i) * time.Minute)
			if err := org.AddCheckResult(ctx, model.CheckResult{CheckID: created.ID, OK: ok, At: at}); err != nil {
				t.Fatalf("AddCheckResult: %v", err)
			}
		}
		return created
	}
	up := add("up", true, true, false, true)
	add("down", true, true, true, false)
	add("fresh", true, true)
	add("off", true, false, false)
	add("unbound", false, true, false)

	t.Run("a bound check round-trips", func(t *testing.T) {
		got, err := org.CheckByID(ctx, up.ID)
		if err != nil || got.ApplicationID != app.ID {
			t.Errorf("CheckByID = %+v, %v, want application_id %q", got, err, app.ID)
		}
		list, err := org.ListChecks(ctx)
		if err != nil {
			t.Fatalf("ListChecks: %v", err)
		}
		bound := 0
		for _, c := range list {
			if c.ApplicationID == app.ID {
				bound++
			}
		}
		if bound != 4 {
			t.Errorf("ListChecks carries %d bound checks, want 4", bound)
		}
	})

	t.Run("states answer the enabled bound checks only", func(t *testing.T) {
		got, err := org.BoundCheckStates(ctx)
		if err != nil {
			t.Fatalf("BoundCheckStates: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("BoundCheckStates = %+v, want 3 rows", got)
		}
		downs, reported := 0, 0
		for _, g := range got {
			if g.Reported {
				reported++
			}
			if g.ApplicationID != app.ID {
				t.Errorf("row = %+v, want application %q", g, app.ID)
			}
			if g.Down {
				downs++
			}
		}
		if downs != 1 {
			t.Errorf("down = %d, want 1", downs)
		}
		if reported != 2 {
			t.Errorf("reported = %d, want 2: the check that never ran has said nothing", reported)
		}
	})

	t.Run("another organization sees none", func(t *testing.T) {
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		got, err := s.Org(other.ID).BoundCheckStates(ctx)
		if err != nil || len(got) != 0 {
			t.Errorf("BoundCheckStates = %v, %v, want none", got, err)
		}
	})
}

func TestMigration031(t *testing.T) {
	ctx := context.Background()
	s, _, org := storetest.OrgFixture(t)
	project, env := projectWithProduction(t, org, "shop")
	app := appOn(t, org, project, env, "storefront")
	c := check("api")
	c.ApplicationID = app.ID
	bound, err := org.AddCheck(ctx, c)
	if err != nil {
		t.Fatalf("AddCheck: %v", err)
	}

	t.Run("running the file again changes and fails nothing", func(t *testing.T) {
		body, err := store.MigrationBody("031_application_health.sql")
		if err != nil {
			t.Fatalf("MigrationBody: %v", err)
		}
		if err := s.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		got, err := org.CheckByID(ctx, bound.ID)
		if err != nil || got.ApplicationID != app.ID {
			t.Errorf("check after the second run = %+v, %v", got, err)
		}
	})

	t.Run("a check cannot name another organization's application", func(t *testing.T) {
		other, err := s.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatalf("AddOrganization: %v", err)
		}
		err = s.Exec(ctx, `INSERT INTO checks (org_id, name, url, interval_seconds, timeout_seconds, expect_status,
			enabled, application_id) VALUES ($1, 'stray', 'https://x.example.com', 60, 5, 200, true, $2)`,
			other.ID, app.ID)
		if err == nil {
			t.Fatal("insert naming another organization's application succeeded, want the foreign key to refuse it")
		}
	})

	t.Run("deleting the application clears the binding and keeps the check", func(t *testing.T) {
		if err := org.DeleteApplication(ctx, app.ID); err != nil {
			t.Fatalf("DeleteApplication: %v", err)
		}
		got, err := org.CheckByID(ctx, bound.ID)
		if err != nil {
			t.Fatalf("CheckByID: %v", err)
		}
		if got.ApplicationID != "" || got.OrgID != org.OrgID() {
			t.Errorf("check = %+v, want application_id empty and org_id intact", got)
		}
	})
}

func TestUnitsOnHosts(t *testing.T) {
	s, org := newStore(t)
	ctx := context.Background()
	one := addHost(t, org, "web-1")
	two := addHost(t, org, "web-2")
	for host, names := range map[string][]string{one: {"b.service", "a.service"}, two: {"c.service"}} {
		var units []model.Unit
		for _, n := range names {
			units = append(units, model.Unit{Name: n, Description: "d", LoadState: "loaded", ActiveState: "active", SubState: "running"})
		}
		if _, err := org.ReplaceUnits(ctx, host, units); err != nil {
			t.Fatalf("ReplaceUnits: %v", err)
		}
	}
	got, err := org.UnitsOnHosts(ctx, []string{one})
	want := model.Unit{Name: "a.service", Description: "d", LoadState: "loaded", ActiveState: "active", SubState: "running"}
	if err != nil || len(got) != 1 || len(got[one]) != 2 || got[one][0] != want {
		t.Errorf("UnitsOnHosts = %+v, %v, want host one alone, sorted", got, err)
	}
	if got, err := org.UnitsOnHosts(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("UnitsOnHosts of none = %+v, %v", got, err)
	}
	other, err := s.AddOrganization(ctx, "other")
	if err != nil {
		t.Fatalf("AddOrganization: %v", err)
	}
	if got, err := s.Org(other.ID).UnitsOnHosts(ctx, []string{one}); err != nil || len(got) != 0 {
		t.Errorf("another organization reads %+v, %v", got, err)
	}
}
