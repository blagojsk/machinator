package store

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestNameTaken: of two writes of one name at once the second meets the constraint, and only one on a name is the
// caller's to fix.
func TestNameTaken(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string // "" when the error is passed on as it is
	}{
		{"a name", &pgconn.PgError{Code: "23505", ConstraintName: "channels_org_id_name_key"}, `channel "ops" exists`},
		{"a slug, wrapped", fmt.Errorf("insert: %w",
			&pgconn.PgError{Code: "23505", ConstraintName: "status_pages_slug_key"}), `channel "ops" exists`},
		{"another unique constraint", &pgconn.PgError{Code: "23505", ConstraintName: "channels_pkey"}, ""},
		{"another refusal", &pgconn.PgError{Code: "23514", ConstraintName: "channels_name_key"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nameTaken(tc.err, "channel %q exists", "ops")
			if tc.want == "" {
				if got != tc.err || errors.Is(got, ErrNameTaken) {
					t.Errorf("nameTaken = %v, want the error itself", got)
				}
				return
			}
			if !errors.Is(got, ErrNameTaken) || got.Error() != tc.want {
				t.Errorf("nameTaken = %v, want ErrNameTaken saying %q", got, tc.want)
			}
		})
	}
}
