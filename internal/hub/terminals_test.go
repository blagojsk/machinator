package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/internal/model"
)

// person is a signed-in principal in the fixture's own organization. A
// terminal is the one capability that reads the principal's kind and not only
// its organization, so a test of it cannot use fixture.principal, which is a
// token.
func (f *fixture) person(role model.Role) model.Principal {
	user := model.User{ID: "u1", Email: "operator@example.test"}
	return model.Principal{OrgID: f.orgID, User: &user, Role: role, Reach: model.ReachAll()}
}

// TestOpenTerminalIsAPersons covers the gate that makes the whole capability
// what it is: a token is refused whatever its scopes, because there is no
// scope that would grant a shell, and a signed-in person who may only read is
// refused the same way the dashboard's other writes refuse them.
func TestOpenTerminalIsAPersons(t *testing.T) {
	tests := []struct {
		name string
		who  func(f *fixture) model.Principal
		want error
	}{
		{
			name: "a read token",
			who:  func(f *fixture) model.Principal { return f.principal("claude") },
			want: ErrTerminalIsAPersons,
		},
		{
			name: "a token with every scope",
			who: func(f *fixture) model.Principal {
				return model.Principal{OrgID: f.orgID, Token: &model.Token{
					Name: "claude", Scopes: []model.Scope{model.ScopeRead, model.ScopeAct},
				}, Reach: model.ReachAll()}
			},
			want: ErrTerminalIsAPersons,
		},
		{
			name: "a person who may only read",
			who:  func(f *fixture) model.Principal { return f.person(model.RoleViewer) },
			want: ErrTerminalNeedsOperator,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			host := f.onlineHost(t, "web-1")

			if _, err := f.OpenTerminal(context.Background(), tt.who(f), host, ""); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			// Both refusals wrap ErrForbidden, which is what lets a caller
			// answer either with 403 without a second list to keep in step.
			if _, err := f.OpenTerminal(context.Background(), tt.who(f), host, ""); !errors.Is(err, ErrForbidden) {
				t.Errorf("err = %v, want it to wrap ErrForbidden", err)
			}
			if cmds, _ := f.WaitCommands(context.Background(), host.ID, 0); len(cmds) != 0 {
				t.Errorf("queued %d commands for a refused terminal, want 0", len(cmds))
			}
			if kinds := f.events.takeKinds(); len(kinds) != 0 {
				t.Errorf("events = %v, want none: nothing was opened", kinds)
			}
		})
	}
}
