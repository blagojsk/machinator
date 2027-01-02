package hub

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// earlier stores the rows of an earlier release, with the two projects on host and the rest on a new host relay-1.
func (f *fixture) earlier(t *testing.T, host model.Host) storetest.Earlier {
	t.Helper()
	relay := f.addHost(t, "relay-1")
	if f.dsn == "" {
		return storetest.EarlierRelease(t, f.st, f.orgID, host.ID, relay.ID)
	}
	if err := f.st.UseSecretsKey(storetest.EarlierSecretsKey); err != nil {
		t.Fatal(err)
	}
	return storetest.EarlierReleaseAt(t, f.dsn, f.orgID, host.ID, relay.ID)
}

// member is an operator of the organization with a grant on one project, as the dashboard would see them.
func (f *fixture) member(t *testing.T, project string, role model.Role) model.Principal {
	t.Helper()
	ctx := context.Background()
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: string(role) + "@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.org.SetGrant(ctx, project, user.ID, role); err != nil {
		t.Fatal(err)
	}
	secret, err := f.st.CreateSession(ctx, user.ID, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.Viewer(ctx, secret, f.orgID)
	if err != nil {
		t.Fatal(err)
	}
	return v.Principal()
}

// restrictedToken is a token restricted to one project, as AuthenticateToken resolves it.
func (f *fixture) restrictedToken(t *testing.T, project string) model.Principal {
	t.Helper()
	ctx := context.Background()
	_, secret, err := f.org.CreateToken(ctx, "restricted", []model.Scope{model.ScopeRead}, time.Time{}, project)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.AuthenticateToken(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
