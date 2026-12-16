package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrInsecureRole is what [Store.CheckRoleSecurity] returns when the role the
// hub connects as sits outside row-level security: a superuser, or a role
// carrying BYPASSRLS. Either one has only the first of the two layers
// "Organizations" promises -- the WHERE clause every scoped query carries --
// because PostgreSQL exempts both from every policy 002_organizations.sql
// created, by its own rules and not this package's.
var ErrInsecureRole = errors.New("database role is outside row-level security")

// CheckRoleSecurity queries pg_roles for the role this connection authenticated
// as and refuses one that is a superuser or carries BYPASSRLS. It is meant to
// run once, at startup, before the hub serves a single request: a role that
// fails this check has already made every policy in the schema decorative,
// and the failure is worth knowing about before the first tenant boundary it
// quietly skips.
func (s *Store) CheckRoleSecurity(ctx context.Context) error {
	const q = `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`
	var superuser, bypass bool
	if err := s.pool.QueryRow(ctx, q).Scan(&superuser, &bypass); err != nil {
		return fmt.Errorf("store: check role security: %w", err)
	}
	return checkRoleSecurity(superuser, bypass)
}

// checkRoleSecurity is CheckRoleSecurity's decision, pulled out of the query
// that feeds it so a test can hand it both rolsuper and rolbypassrls directly
// rather than provisioning a role with each combination to prove the two
// branches.
func checkRoleSecurity(superuser, bypassRLS bool) error {
	switch {
	case superuser:
		return fmt.Errorf("%w: superuser", ErrInsecureRole)
	case bypassRLS:
		return fmt.Errorf("%w: BYPASSRLS", ErrInsecureRole)
	default:
		return nil
	}
}
