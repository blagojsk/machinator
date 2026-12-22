package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

const cloudCredentialColumns = `id, org_id, provider, name, created_at`

const cloudServerColumns = `id, org_id, credential_id, provider, provider_id, name, region, size, image,
	ipv4, status, host_id, project_id, environment_id, created_at, deleted_at`

// The COUNT queries freeID rolls against, in the same shape projects.go
// keeps for its own tables.
const (
	countCloudCredential = `SELECT COUNT(*) FROM cloud_credentials WHERE id = $1`
	countCloudServer     = `SELECT COUNT(*) FROM cloud_servers WHERE id = $1`
)

// AddCloudCredential stores one provider account's token, encrypted under
// this organization's key exactly as a variable's value is
// (internal/hub/store/secrets.go). The token is never returned by any read
// after this: [OrgStore.CloudCredentialToken] is the one method in this
// package that decrypts it back, and only the service layer calls it.
func (o *OrgStore) AddCloudCredential(ctx context.Context, provider model.CloudProvider, name, token string) (model.CloudCredential, error) {
	name, err := requiredName(name, "credential name")
	if err != nil {
		return model.CloudCredential{}, err
	}
	if !provider.Valid() {
		return model.CloudCredential{}, model.Refused(fmt.Errorf("store: %q is not a cloud provider", provider))
	}
	if token == "" {
		return model.CloudCredential{}, model.Refused(fmt.Errorf("store: credential token is required"))
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, token)
	if err != nil {
		return model.CloudCredential{}, err
	}
	id, err := o.freeID(ctx, countCloudCredential)
	if err != nil {
		return model.CloudCredential{}, err
	}
	c := model.CloudCredential{ID: id, OrgID: o.orgID, Provider: provider, Name: name, CreatedAt: o.st.now()}
	err = o.within(ctx, func(tx pgx.Tx) error {
		var taken int
		const count = `SELECT COUNT(*) FROM cloud_credentials WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("credential %q already exists", name))
		}
		const q = `INSERT INTO cloud_credentials (id, org_id, provider, name, token_ciphertext, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)`
		_, err := tx.Exec(ctx, q, c.ID, c.OrgID, string(c.Provider), c.Name, sealed, c.CreatedAt)
		return err
	})
	if err != nil {
		return model.CloudCredential{}, fmt.Errorf("store: add cloud credential %q: %w", name, err)
	}
	return c, nil
}

// ListCloudCredentials returns the organization's credentials, sorted by
// name, never with a token.
func (o *OrgStore) ListCloudCredentials(ctx context.Context) ([]model.CloudCredential, error) {
	creds := make([]model.CloudCredential, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cloudCredentialColumns + ` FROM cloud_credentials WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCloudCredential(rows)
			if err != nil {
				return err
			}
			creds = append(creds, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list cloud credentials: %w", err)
	}
	return creds, nil
}

// CloudCredentialByID returns one credential, never with a token.
func (o *OrgStore) CloudCredentialByID(ctx context.Context, id string) (model.CloudCredential, error) {
	const q = `SELECT ` + cloudCredentialColumns + ` FROM cloud_credentials WHERE org_id = $1 AND id = $2`
	var c model.CloudCredential
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		c, err = scanCloudCredential(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.CloudCredential{}, fmt.Errorf("store: cloud credential %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CloudCredential{}, fmt.Errorf("store: cloud credential %q: %w", id, err)
	}
	return c, nil
}

// CloudCredentialByName returns the credential registered under this name.
func (o *OrgStore) CloudCredentialByName(ctx context.Context, name string) (model.CloudCredential, error) {
	const q = `SELECT ` + cloudCredentialColumns + ` FROM cloud_credentials WHERE org_id = $1 AND name = $2`
	var c model.CloudCredential
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		c, err = scanCloudCredential(tx.QueryRow(ctx, q, o.orgID, name))
		return err
	})
	if notFound(err) {
		return model.CloudCredential{}, fmt.Errorf("store: cloud credential %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.CloudCredential{}, fmt.Errorf("store: cloud credential %q: %w", name, err)
	}
	return c, nil
}

// CloudCredentialToken returns one credential together with its decrypted
// token. **This is the only method in this package that returns a cloud
// credential's token in clear.** It exists for
// [hub.Service.ProvisionServer], which needs it to reach the provider, and
// nothing that answers a request calls it directly.
func (o *OrgStore) CloudCredentialToken(ctx context.Context, id string) (model.CloudCredential, string, error) {
	const q = `SELECT ` + cloudCredentialColumns + `, token_ciphertext FROM cloud_credentials WHERE org_id = $1 AND id = $2`
	var c model.CloudCredential
	var token string
	err := o.within(ctx, func(tx pgx.Tx) error {
		var provider string
		var sealed []byte
		err := tx.QueryRow(ctx, q, o.orgID, id).Scan(&c.ID, &c.OrgID, &provider, &c.Name, &c.CreatedAt, &sealed)
		if err != nil {
			return err
		}
		c.Provider = model.CloudProvider(provider)
		token, err = openValue(o.st.secretsKey, o.orgID, sealed)
		return err
	})
	if notFound(err) {
		return model.CloudCredential{}, "", fmt.Errorf("store: cloud credential %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CloudCredential{}, "", fmt.Errorf("store: cloud credential %q: %w", id, err)
	}
	return c, token, nil
}

// ErrCloudCredentialInUse is returned by DeleteCloudCredential when a server
// provisioned on it is still live: deleting the credential would leave
// deleteAtProvider with no token to ask the provider to delete that server,
// orphaning a billed machine neither the ticker nor a later delete could ever
// reach again.
var ErrCloudCredentialInUse = errors.New("store: cloud credential is provisioning or has a live server")

// DeleteCloudCredential removes one credential by id, refusing while it has
// a server that is not yet deleted -- see ErrCloudCredentialInUse. A server
// it once provisioned keeps its own row after that -- credential_id is set
// NULL by the migration's ON DELETE SET NULL, never cascaded -- so removing
// a credential never erases the history of what it created.
func (o *OrgStore) DeleteCloudCredential(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete cloud credential %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		var inUse int
		const check = `SELECT COUNT(*) FROM cloud_servers
			WHERE org_id = $1 AND credential_id = $2 AND status <> 'deleted'`
		if err := tx.QueryRow(ctx, check, o.orgID, id).Scan(&inUse); err != nil {
			return 0, err
		}
		if inUse > 0 {
			return 0, ErrCloudCredentialInUse
		}
		tag, err := tx.Exec(ctx, `DELETE FROM cloud_credentials WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// scanCloudCredential reads one row of cloudCredentialColumns.
func scanCloudCredential(sc scanner) (model.CloudCredential, error) {
	var c model.CloudCredential
	var provider string
	if err := sc.Scan(&c.ID, &c.OrgID, &provider, &c.Name, &c.CreatedAt); err != nil {
		return model.CloudCredential{}, err
	}
	c.Provider = model.CloudProvider(provider)
	return c, nil
}

// AddCloudServer records a server the hub is about to provision, before the
// provider has answered: Service creates this row -- status "creating" --
// in the same call that creates the host whose token the cloud-init handed
// to the provider carries.
//
// ProjectID and EnvironmentID are stored only when this organization holds
// the project and the environment is in it; otherwise ErrNotFound is
// returned and no row is written. An environment with no project is the same
// refusal. The foreign keys alone would accept another organization's id.
func (o *OrgStore) AddCloudServer(ctx context.Context, s model.CloudServer) (model.CloudServer, error) {
	name, err := requiredName(s.Name, "server name")
	if err != nil {
		return model.CloudServer{}, err
	}
	s.Name = name
	if !s.Provider.Valid() {
		return model.CloudServer{}, fmt.Errorf("store: %q is not a cloud provider", s.Provider)
	}
	if s.ProjectID == "" && s.EnvironmentID != "" {
		return model.CloudServer{}, fmt.Errorf("store: add cloud server %q: an environment needs its project: %w",
			name, ErrNotFound)
	}
	id, err := o.freeID(ctx, countCloudServer)
	if err != nil {
		return model.CloudServer{}, err
	}
	s.ID, s.OrgID = id, o.orgID
	s.Status = model.CloudServerCreating
	s.CreatedAt = o.st.now()
	err = o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO cloud_servers
			(id, org_id, credential_id, provider, provider_id, name, region, size, image, ipv4, status, host_id,
			 project_id, environment_id, created_at)
			VALUES ($1, $2, $3, $4, '', $5, $6, $7, $8, '', $9, $10,
				(SELECT id FROM projects WHERE org_id = $2 AND id = $11::text),
				(SELECT id FROM environments WHERE org_id = $2 AND project_id = $11::text AND id = $12::text),
				$13)
			RETURNING project_id, environment_id`
		var projectID, environmentID *string
		err := tx.QueryRow(ctx, q, s.ID, s.OrgID, nullString(s.CredentialID), string(s.Provider),
			s.Name, s.Region, s.Size, s.Image, string(s.Status), nullString(s.HostID),
			nullString(s.ProjectID), nullString(s.EnvironmentID), s.CreatedAt).Scan(&projectID, &environmentID)
		if err != nil {
			return err
		}
		if stringOf(projectID) != s.ProjectID || stringOf(environmentID) != s.EnvironmentID {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return model.CloudServer{}, fmt.Errorf("store: add cloud server %q: %w", name, err)
	}
	return s, nil
}

// ListCloudServers returns the organization's servers, sorted by name,
// deleted ones included -- a delete is a status, not a disappearance, the
// same choice a revoked token's row makes.
func (o *OrgStore) ListCloudServers(ctx context.Context) ([]model.CloudServer, error) {
	servers := make([]model.CloudServer, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cloudServerColumns + ` FROM cloud_servers WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanCloudServer(rows)
			if err != nil {
				return err
			}
			servers = append(servers, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list cloud servers: %w", err)
	}
	return servers, nil
}

// CloudServerByID returns one server.
func (o *OrgStore) CloudServerByID(ctx context.Context, id string) (model.CloudServer, error) {
	const q = `SELECT ` + cloudServerColumns + ` FROM cloud_servers WHERE org_id = $1 AND id = $2`
	var s model.CloudServer
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		s, err = scanCloudServer(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.CloudServer{}, fmt.Errorf("store: cloud server %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.CloudServer{}, fmt.Errorf("store: cloud server %q: %w", id, err)
	}
	return s, nil
}

// CloudServerByName returns the server registered under this name. A name is
// not unique the way a credential's is: provisioning "web-1" again after
// deleting the first keeps both rows, so this prefers whichever one is still
// live, and among live or among deleted alike the most recently created --
// never an arbitrary one of several rows a plain WHERE with no ORDER BY would
// hand back.
func (o *OrgStore) CloudServerByName(ctx context.Context, name string) (model.CloudServer, error) {
	const q = `SELECT ` + cloudServerColumns + ` FROM cloud_servers WHERE org_id = $1 AND name = $2
		ORDER BY (deleted_at IS NULL) DESC, created_at DESC LIMIT 1`
	var s model.CloudServer
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		s, err = scanCloudServer(tx.QueryRow(ctx, q, o.orgID, name))
		return err
	})
	if notFound(err) {
		return model.CloudServer{}, fmt.Errorf("store: cloud server %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.CloudServer{}, fmt.Errorf("store: cloud server %q: %w", name, err)
	}
	return s, nil
}

// SetCloudServerProviderID records the id the provider assigned, once its
// create call has answered. It is set exactly once, the moment after
// AddCloudServer's row was written with none.
func (o *OrgStore) SetCloudServerProviderID(ctx context.Context, id, providerID string) error {
	subject := fmt.Sprintf("store: set cloud server %q provider id", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE cloud_servers SET provider_id = $3 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, providerID)
		return tag.RowsAffected(), err
	})
}

// SetCloudServerStatus updates a server's status and, once the provider has
// assigned one, its IPv4 address -- the ticker's own write, every time it
// polls a server still creating or deleting.
func (o *OrgStore) SetCloudServerStatus(ctx context.Context, id string, status model.CloudServerStatus, ipv4 string) error {
	subject := fmt.Sprintf("store: set cloud server %q status", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE cloud_servers SET status = $3, ipv4 = $4 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, string(status), ipv4)
		return tag.RowsAffected(), err
	})
}

// SetCloudServerStatusIfCreating is SetCloudServerStatus, conditional on the
// row still being "creating": pollCreating reads a server, calls a provider
// that can take a while to answer, and only then writes what it learned, so
// a concurrent DeleteServer may have already moved the row to "deleting" by
// the time this runs. Without the condition that write would clobber
// "deleting" back to "running" or "failed", and the ticker would never
// retry a delete interrupted right after it -- see pollCloud. ErrNotFound
// means exactly that race, not a missing row, and the caller treats it the
// same way: nothing to do this tick.
func (o *OrgStore) SetCloudServerStatusIfCreating(ctx context.Context, id string, status model.CloudServerStatus, ipv4 string) error {
	subject := fmt.Sprintf("store: set cloud server %q status", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE cloud_servers SET status = $3, ipv4 = $4
			WHERE org_id = $1 AND id = $2 AND status = 'creating'`
		tag, err := tx.Exec(ctx, q, o.orgID, id, string(status), ipv4)
		return tag.RowsAffected(), err
	})
}

// MarkCloudServerDeleted marks a server deleted, once the provider has
// deleted it and its host has been removed. The row stays -- a delete is a
// status and an instant, not a disappearance.
func (o *OrgStore) MarkCloudServerDeleted(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: mark cloud server %q deleted", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE cloud_servers SET status = $3, deleted_at = $4 WHERE org_id = $1 AND id = $2`
		tag, err := tx.Exec(ctx, q, o.orgID, id, string(model.CloudServerDeleted), o.st.now())
		return tag.RowsAffected(), err
	})
}

// CloudServersInFlightAcrossOrganizations returns every server of every
// organization still creating or deleting -- the ticker's own read, across
// every organization because the ticker itself belongs to none, exactly as
// HostsAcrossOrganizations serves the rollup ticker.
func (a *AcrossStore) CloudServersInFlightAcrossOrganizations(ctx context.Context) ([]model.CloudServer, error) {
	servers := make([]model.CloudServer, 0)
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + cloudServerColumns + ` FROM cloud_servers
			WHERE status IN ('creating', 'deleting') ORDER BY created_at`
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanCloudServer(rows)
			if err != nil {
				return err
			}
			servers = append(servers, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: cloud servers in flight: %w", err)
	}
	return servers, nil
}

// scanCloudServer reads one row of cloudServerColumns.
func scanCloudServer(sc scanner) (model.CloudServer, error) {
	var s model.CloudServer
	var provider, status string
	var credentialID, hostID, projectID, environmentID *string
	var deletedAt *time.Time
	if err := sc.Scan(&s.ID, &s.OrgID, &credentialID, &provider, &s.ProviderID, &s.Name, &s.Region, &s.Size,
		&s.Image, &s.IPv4, &status, &hostID, &projectID, &environmentID, &s.CreatedAt, &deletedAt); err != nil {
		return model.CloudServer{}, err
	}
	s.Provider = model.CloudProvider(provider)
	s.Status = model.CloudServerStatus(status)
	s.CredentialID = stringOf(credentialID)
	s.HostID = stringOf(hostID)
	s.ProjectID = stringOf(projectID)
	s.EnvironmentID = stringOf(environmentID)
	s.DeletedAt = timeOf(deletedAt)
	return s, nil
}

// CountCloudCredentialsAcrossOrganizations counts every cloud credential on
// the hub. It is useSecretsKey's own counterpart to
// CountVariablesAcrossOrganizations: a database holding a provider token and
// no configured key is refused at the door the same way one holding a
// variable is.
func (a *AcrossStore) CountCloudCredentialsAcrossOrganizations(ctx context.Context) (int, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM cloud_credentials`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count cloud credentials: %w", err)
	}
	return n, nil
}
