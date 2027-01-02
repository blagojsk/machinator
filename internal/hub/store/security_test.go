package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

// TestCheckRoleSecurityDecision is the pure decision behind
// [store.Store.CheckRoleSecurity], exercised with a fake row rather than a
// role provisioned for each combination: both flags a real superuser and a
// real BYPASSRLS role would set, given directly.
func TestCheckRoleSecurityDecision(t *testing.T) {
	tests := []struct {
		name      string
		superuser bool
		bypassRLS bool
		wantErr   bool
	}{
		{"an ordinary role", false, false, false},
		{"a superuser", true, false, true},
		{"a role with BYPASSRLS", false, true, true},
		{"a superuser that also carries BYPASSRLS", true, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := store.CheckRoleSecurity(tt.superuser, tt.bypassRLS)
			if tt.wantErr && !errors.Is(err, store.ErrInsecureRole) {
				t.Errorf("checkRoleSecurity(%v, %v) = %v, want store.ErrInsecureRole", tt.superuser, tt.bypassRLS, err)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("checkRoleSecurity(%v, %v) = %v, want nil", tt.superuser, tt.bypassRLS, err)
			}
		})
	}
}

// TestCheckRoleSecurityAgainstFixture is the query half: the fixture's own
// PostgreSQL role is postgres, a superuser, so a hub pointed at it without
// MACHINATOR_HUB_ALLOW_BYPASSRLS is exactly the case this check exists to
// catch -- which is why the manual run in CLAUDE.md sets that variable before
// starting one against a scratch database, and why cli's own startHub test
// helper sets it before starting a hub against this same fixture.
func TestCheckRoleSecurityAgainstFixture(t *testing.T) {
	s, _ := newStore(t)
	if err := s.CheckRoleSecurity(context.Background()); !errors.Is(err, store.ErrInsecureRole) {
		t.Errorf("CheckRoleSecurity against the fixture's postgres role = %v, want store.ErrInsecureRole", err)
	}
}
