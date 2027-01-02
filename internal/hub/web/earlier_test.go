package web

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// earlier stores the rows of an earlier release, with the two projects on the fixture's host and the rest on a new
// host relay-1. The fixture's operator and its viewer reach the first project through a grant of their own role, and
// not the second.
func (f *fixture) earlier(t *testing.T) storetest.Earlier {
	t.Helper()
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatalf("HostByName(%q): %v", f.hostName, err)
	}
	relay, _, err := f.org.AddHost(ctx, "relay-1")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	rows := storetest.EarlierRelease(t, f.st, f.orgID, host.ID, relay.ID)
	for user, role := range map[string]model.Role{
		f.operator.user.ID: model.RoleOperator, f.member.user.ID: model.RoleViewer,
	} {
		if _, _, err := f.org.SetGrant(ctx, rows.One.Project, user, role); err != nil {
			t.Fatalf("SetGrant: %v", err)
		}
	}
	return rows
}

// reportStacks ingests a report of the fixture's host running the stacks of both projects and a container of none.
func (f *fixture) reportStacks(t *testing.T, rows storetest.Earlier) {
	t.Helper()
	ctx := context.Background()
	host, err := f.org.HostByName(ctx, f.hostName)
	if err != nil {
		t.Fatal(err)
	}
	container := func(name, stack string) model.Container {
		return model.Container{ID: name + "-id", Name: name, State: "running",
			Labels: map[string]string{"com.docker.compose.project": stack}}
	}
	if _, err := f.svc.Ingest(ctx, host, model.Report{
		Host: model.HostInfo{Hostname: "web-1.example.com"}, Docker: true,
		Containers: []model.Container{
			container("one-app", rows.One.ApplicationStack), container("one-db", rows.One.DatabaseStack),
			container("two-app", rows.Two.ApplicationStack), container("two-db", rows.Two.DatabaseStack),
			{ID: "plain-id", Name: "plain", State: "running"},
		},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
}
