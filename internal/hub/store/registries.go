package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// Registries: the credentials the hub holds for an image registry, so a kind
// image can name a private image and a build host has somewhere to push what
// it built.
//
// The password is sealed, not hashed, for the same reason a git source's
// configuration is: `docker login` takes the password itself, and a digest of
// it logs in nowhere. [OrgStore.RegistryCredential] is therefore the fourth
// read in this package that returns a secret in clear, beside ResolveVariables,
// HookSecret and GitSourceConfig, and nothing above the service calls it.

// registryColumns is the projection every registry read shares. The
// ciphertext is deliberately not in it: a caller that wants the password asks
// for it by name, and nothing above [Service] ever does.
const registryColumns = `id, org_id, name, server, username, created_at`

const countRegistry = `SELECT COUNT(*) FROM registries WHERE id = $1`

// AddRegistry stores one registry credential and returns the record every
// reader sees. The password is sealed under the organization's own key; the
// server and the username are stored in clear, because a listing prints both
// and neither is a secret.
func (o *OrgStore) AddRegistry(ctx context.Context, name string, cred model.RegistryCredential) (model.Registry, error) {
	name, err := requiredName(name, "registry name")
	if err != nil {
		return model.Registry{}, err
	}
	if !cred.Valid() {
		return model.Registry{}, model.Refused(
			fmt.Errorf("store: %q is not a registry server, username and password", cred.Server))
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, cred.Password)
	if err != nil {
		return model.Registry{}, err
	}
	id, err := o.freeID(ctx, countRegistry)
	if err != nil {
		return model.Registry{}, err
	}
	reg := model.Registry{
		ID: id, OrgID: o.orgID, Name: name,
		Server: cred.Server, Username: cred.Username, CreatedAt: o.st.now(),
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee; this read
		// exists only so the common mistake reads as a sentence.
		var taken int
		const count = `SELECT COUNT(*) FROM registries WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, reg.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("registry %q already exists", reg.Name))
		}
		const q = `INSERT INTO registries (id, org_id, name, server, username, secret_ciphertext, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`
		_, err := tx.Exec(ctx, q, reg.ID, reg.OrgID, reg.Name, reg.Server, reg.Username, sealed, reg.CreatedAt)
		return err
	})
	if err != nil {
		return model.Registry{}, fmt.Errorf("store: add registry %q: %w", name, err)
	}
	return reg, nil
}

// ListRegistries returns the organization's registries, sorted by name.
func (o *OrgStore) ListRegistries(ctx context.Context) ([]model.Registry, error) {
	registries := make([]model.Registry, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + registryColumns + ` FROM registries WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			reg, err := scanRegistry(rows)
			if err != nil {
				return err
			}
			registries = append(registries, reg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list registries: %w", err)
	}
	return registries, nil
}

// RegistryByID returns one registry.
func (o *OrgStore) RegistryByID(ctx context.Context, id string) (model.Registry, error) {
	return o.oneRegistry(ctx, `id`, id)
}

// RegistryByName returns the registry registered under this name. The API,
// MCP and the CLI all accept either, which is why both lookups exist.
func (o *OrgStore) RegistryByName(ctx context.Context, name string) (model.Registry, error) {
	return o.oneRegistry(ctx, `name`, name)
}

// oneRegistry reads a registry by whichever unique column names it. column is
// a literal from the two callers above and never anything a caller supplied.
func (o *OrgStore) oneRegistry(ctx context.Context, column, value string) (model.Registry, error) {
	var reg model.Registry
	q := `SELECT ` + registryColumns + ` FROM registries WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		reg, err = scanRegistry(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.Registry{}, fmt.Errorf("store: registry %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.Registry{}, fmt.Errorf("store: registry %q: %w", value, err)
	}
	return reg, nil
}

// CountRegistriesAcrossOrganizations counts every registry on the hub. It is
// useSecretsKey's own counterpart to CountVariablesAcrossOrganizations and the
// two beside it: a database holding a sealed registry password and no
// configured key is refused at the door the same way one holding a variable
// is.
func (a *AcrossStore) CountRegistriesAcrossOrganizations(ctx context.Context) (int, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM registries`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count registries: %w", err)
	}
	return n, nil
}

// RegistryCredential opens one registry's sealed password and returns the
// whole credential. It, ResolveVariables, HookSecret and GitSourceConfig are
// the only reads in this package that return a secret in clear; a deploy has
// to hand `docker login` the password itself.
func (o *OrgStore) RegistryCredential(ctx context.Context, id string) (model.RegistryCredential, error) {
	var cred model.RegistryCredential
	var sealed []byte
	const q = `SELECT server, username, secret_ciphertext FROM registries WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&cred.Server, &cred.Username, &sealed)
	})
	if notFound(err) {
		return model.RegistryCredential{}, fmt.Errorf("store: registry %q credential: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.RegistryCredential{}, fmt.Errorf("store: registry %q credential: %w", id, err)
	}
	password, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return model.RegistryCredential{}, fmt.Errorf("store: registry %q credential: %w", id, err)
	}
	cred.Password = password
	return cred, nil
}

// DeleteRegistry removes a registry, refusing while an application still
// reaches an image with it. The foreign key would refuse it too; this is what
// turns that into a sentence naming the applications that have to be changed
// first.
func (o *OrgStore) DeleteRegistry(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete registry %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const named = `SELECT name FROM applications WHERE org_id = $1 AND registry_id = $2 ORDER BY name`
		rows, err := tx.Query(ctx, named, o.orgID, id)
		if err != nil {
			return 0, err
		}
		var users []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return 0, err
			}
			users = append(users, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		if len(users) > 0 {
			return 0, model.Refused(fmt.Errorf("it is still used by %s", strings.Join(users, ", ")))
		}
		tag, err := tx.Exec(ctx, `DELETE FROM registries WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// scanRegistry reads one row of registryColumns.
func scanRegistry(sc scanner) (model.Registry, error) {
	var reg model.Registry
	if err := sc.Scan(&reg.ID, &reg.OrgID, &reg.Name, &reg.Server, &reg.Username, &reg.CreatedAt); err != nil {
		return model.Registry{}, err
	}
	return reg, nil
}
