package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// Git sources: the credentials the hub holds so a private repository can be
// cloned without a key having been put on every host first.
//
// The configuration is sealed, not hashed, for the same reason a webhook
// secret is: a deploy hands the private key to a host and a GitHub App's JWT
// is signed with the key itself, and a digest of either would be useless.
// [OrgStore.GitSourceConfig] is therefore the third read in this package that
// returns a secret in clear, beside ResolveVariables and HookSecret, and
// nothing above the service calls it.

// gitSourceColumns is the projection every git source read shares. The
// ciphertext is deliberately not in it: a caller that wants the private half
// asks for it by name.
const gitSourceColumns = `id, org_id, kind, name, public_key, created_at`

const countGitSource = `SELECT COUNT(*) FROM git_sources WHERE id = $1`

// AddGitSource stores one credential and returns the record every reader
// sees. config is sealed under the organization's own key; publicKey is the
// deploy key's public half, which is not a secret and is stored in clear so
// it can be read back and pasted into a repository.
func (o *OrgStore) AddGitSource(ctx context.Context, kind model.GitSourceKind, name string,
	config model.GitSourceConfig, publicKey string) (model.GitSource, error) {
	name, err := requiredName(name, "git source name")
	if err != nil {
		return model.GitSource{}, err
	}
	if !kind.Valid() {
		return model.GitSource{}, fmt.Errorf("store: %q is not a git source kind", kind)
	}
	body, err := json.Marshal(config)
	if err != nil {
		return model.GitSource{}, fmt.Errorf("store: encode git source config: %w", err)
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, string(body))
	if err != nil {
		return model.GitSource{}, err
	}
	id, err := o.freeID(ctx, countGitSource)
	if err != nil {
		return model.GitSource{}, err
	}
	src := model.GitSource{
		ID: id, OrgID: o.orgID, Kind: kind, Name: name,
		PublicKey: publicKey, CreatedAt: o.st.now(),
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee; this read
		// exists only so the common mistake reads as a sentence.
		var taken int
		const count = `SELECT COUNT(*) FROM git_sources WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, src.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("git source %q already exists", src.Name))
		}
		const q = `INSERT INTO git_sources (id, org_id, kind, name, config_ciphertext, public_key, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`
		_, err := tx.Exec(ctx, q, src.ID, src.OrgID, string(src.Kind), src.Name, sealed, src.PublicKey, src.CreatedAt)
		return err
	})
	if err != nil {
		return model.GitSource{}, fmt.Errorf("store: add git source %q: %w", name, err)
	}
	return src, nil
}

// ListGitSources returns the organization's git sources, sorted by name.
func (o *OrgStore) ListGitSources(ctx context.Context) ([]model.GitSource, error) {
	sources := make([]model.GitSource, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + gitSourceColumns + ` FROM git_sources WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			src, err := scanGitSource(rows)
			if err != nil {
				return err
			}
			sources = append(sources, src)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list git sources: %w", err)
	}
	return sources, nil
}

// GitSourceByID returns one git source.
func (o *OrgStore) GitSourceByID(ctx context.Context, id string) (model.GitSource, error) {
	return o.oneGitSource(ctx, `id`, id)
}

// GitSourceByName returns the git source registered under this name. The API,
// MCP and the CLI all accept either, which is why both lookups exist.
func (o *OrgStore) GitSourceByName(ctx context.Context, name string) (model.GitSource, error) {
	return o.oneGitSource(ctx, `name`, name)
}

// oneGitSource reads a source by whichever unique column names it. column is a
// literal from the two callers above and never anything a caller supplied.
func (o *OrgStore) oneGitSource(ctx context.Context, column, value string) (model.GitSource, error) {
	var src model.GitSource
	q := `SELECT ` + gitSourceColumns + ` FROM git_sources WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		src, err = scanGitSource(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.GitSource{}, fmt.Errorf("store: git source %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.GitSource{}, fmt.Errorf("store: git source %q: %w", value, err)
	}
	return src, nil
}

// GitSourceAcrossOrganizations returns one git source by id, whatever
// organization holds it. A push webhook's path carries the source id and no
// organization at all, so this is how it discovers which one to verify a
// signature in; everything after it is scoped again.
func (a *AcrossStore) GitSourceAcrossOrganizations(ctx context.Context, id string) (model.GitSource, error) {
	var src model.GitSource
	const q = `SELECT ` + gitSourceColumns + ` FROM git_sources WHERE id = $1`
	err := a.within(ctx, func(tx pgx.Tx) error {
		var err error
		src, err = scanGitSource(tx.QueryRow(ctx, q, id))
		return err
	})
	if notFound(err) {
		return model.GitSource{}, fmt.Errorf("store: git source %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.GitSource{}, fmt.Errorf("store: git source %q: %w", id, err)
	}
	return src, nil
}

// CountGitSourcesAcrossOrganizations counts every git source on the hub. It
// is useSecretsKey's own counterpart to CountVariablesAcrossOrganizations
// and CountCloudCredentialsAcrossOrganizations: a database holding a sealed
// deploy key or App private key and no configured key is refused at the door
// the same way one holding a variable is.
func (a *AcrossStore) CountGitSourcesAcrossOrganizations(ctx context.Context) (int, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM git_sources`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count git sources: %w", err)
	}
	return n, nil
}

// GitSourceConfig opens one source's sealed configuration. It and
// ResolveVariables and HookSecret are the only reads in this package that
// return a secret in clear; a deploy needs the key itself and so does the
// signature check on a push.
func (o *OrgStore) GitSourceConfig(ctx context.Context, id string) (model.GitSourceConfig, error) {
	var sealed []byte
	const q = `SELECT config_ciphertext FROM git_sources WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&sealed)
	})
	if notFound(err) {
		return model.GitSourceConfig{}, fmt.Errorf("store: git source %q config: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.GitSourceConfig{}, fmt.Errorf("store: git source %q config: %w", id, err)
	}
	body, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return model.GitSourceConfig{}, fmt.Errorf("store: git source %q config: %w", id, err)
	}
	var config model.GitSourceConfig
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		return model.GitSourceConfig{}, fmt.Errorf("store: git source %q config: %w", id, err)
	}
	return config, nil
}

// DeleteGitSource removes a git source, refusing while an application still
// clones with it. The foreign key would refuse it too; this is what turns
// that into a sentence naming the applications that have to be changed first.
func (o *OrgStore) DeleteGitSource(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete git source %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const named = `SELECT name FROM applications WHERE org_id = $1 AND source_id = $2 ORDER BY name`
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
		tag, err := tx.Exec(ctx, `DELETE FROM git_sources WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// scanGitSource reads one row of gitSourceColumns.
func scanGitSource(sc scanner) (model.GitSource, error) {
	var src model.GitSource
	var kind string
	if err := sc.Scan(&src.ID, &src.OrgID, &kind, &src.Name, &src.PublicKey, &src.CreatedAt); err != nil {
		return model.GitSource{}, err
	}
	src.Kind = model.GitSourceKind(kind)
	return src, nil
}
