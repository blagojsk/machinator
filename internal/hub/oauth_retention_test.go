package hub

import (
	"context"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestPruneDeletesExpiredOAuthCodesAndUnusedClients(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	user, _, err := f.st.CreateUser(ctx, store.NewUser{Email: "ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddMembership(ctx, f.orgID, user.ID, model.RoleOperator); err != nil {
		t.Fatal(err)
	}
	keep, err := f.st.CreateOAuthClient(ctx, "kept", []string{"https://a.example/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.org.CreateOAuthCode(ctx, model.OAuthCode{ClientID: keep.ID, UserID: user.ID,
		Scopes: []model.Scope{model.ScopeRead}, RedirectURI: "x", CodeChallenge: "c", Resource: "r"}); err != nil {
		t.Fatal(err)
	}
	f.clock.advance(31 * 24 * time.Hour)
	young, err := f.st.CreateOAuthClient(ctx, "young", []string{"https://a.example/cb"})
	if err != nil {
		t.Fatal(err)
	}
	f.prune(ctx)
	if n, err := f.st.Across().DeleteExpiredOAuthCodesAcrossOrganizations(ctx, f.clock.Now()); err != nil || n != 0 {
		t.Errorf("the prune left %d expired codes behind, %v", n, err)
	}
	if _, err := f.st.OAuthClient(ctx, keep.ID); err == nil {
		t.Error("a 31-day-old client with no token is still there")
	}
	if _, err := f.st.OAuthClient(ctx, young.ID); err != nil {
		t.Errorf("a new client was deleted: %v", err)
	}
}
