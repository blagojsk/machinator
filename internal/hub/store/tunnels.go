package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// Tunnels: how a host with no public address of its own is still reached.
// One table of credentials and two columns on hosts, and everything that
// changes either recomputes what the host -- or the relay in front of it --
// should be doing and sends it.
//
// The configuration is sealed, not hashed, for the reason a git source's is:
// a host cannot hold a connection open with a digest of a token or of a
// private key. [OrgStore.TunnelCredentialConfig] is therefore the fourth read
// in this package that returns a secret in clear, beside ResolveVariables,
// HookSecret and GitSourceConfig, and nothing above the service calls it.

// tunnelCredentialColumns is the projection every credential read shares. The
// ciphertext is deliberately not in it: a caller that wants the token or the
// private key asks for it by name.
const tunnelCredentialColumns = `id, org_id, provider, name, public_key, relay_host_id, created_at`

const countTunnelCredential = `SELECT COUNT(*) FROM tunnel_credentials WHERE id = $1`

// AddTunnelCredential stores one way of reaching hosts without a public
// address. config is sealed under the organization's own key; publicKey is a
// relay key's public half, which is not a secret and is stored in clear so
// the relay's own authorized_keys can be composed without opening anything.
//
// relayHostID is a relay credential's own and is stored as NULL for a
// Cloudflare one.
func (o *OrgStore) AddTunnelCredential(ctx context.Context, provider model.TunnelProvider, name string,
	config model.TunnelCredentialConfig, publicKey, relayHostID string) (model.TunnelCredential, error) {
	name, err := requiredName(name, "tunnel credential name")
	if err != nil {
		return model.TunnelCredential{}, err
	}
	if !provider.Valid() {
		return model.TunnelCredential{}, model.Refused(fmt.Errorf("store: %q is not a tunnel provider", provider))
	}
	body, err := json.Marshal(config)
	if err != nil {
		return model.TunnelCredential{}, fmt.Errorf("store: encode tunnel credential config: %w", err)
	}
	sealed, err := sealValue(o.st.secretsKey, o.orgID, string(body))
	if err != nil {
		return model.TunnelCredential{}, err
	}
	id, err := o.freeID(ctx, countTunnelCredential)
	if err != nil {
		return model.TunnelCredential{}, err
	}
	cred := model.TunnelCredential{
		ID: id, OrgID: o.orgID, Provider: provider, Name: name, PublicKey: publicKey,
		RelayHostID: relayHostID, CreatedAt: o.st.now(),
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		// The unique constraint on (org_id, name) is the guarantee; this read
		// exists only so the common mistake reads as a sentence.
		var taken int
		const count = `SELECT COUNT(*) FROM tunnel_credentials WHERE org_id = $1 AND name = $2`
		if err := tx.QueryRow(ctx, count, o.orgID, cred.Name).Scan(&taken); err != nil {
			return err
		}
		if taken > 0 {
			return model.Refused(fmt.Errorf("tunnel credential %q already exists", cred.Name))
		}
		const q = `INSERT INTO tunnel_credentials
				(id, org_id, provider, name, config_ciphertext, public_key, relay_host_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
		_, err := tx.Exec(ctx, q, cred.ID, cred.OrgID, string(cred.Provider), cred.Name, sealed,
			cred.PublicKey, nullString(cred.RelayHostID), cred.CreatedAt)
		return err
	})
	if err != nil {
		return model.TunnelCredential{}, fmt.Errorf("store: add tunnel credential %q: %w", name, err)
	}
	return cred, nil
}

// ListTunnelCredentials returns the organization's credentials, sorted by
// name, never with a token or a private key.
func (o *OrgStore) ListTunnelCredentials(ctx context.Context) ([]model.TunnelCredential, error) {
	creds := make([]model.TunnelCredential, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + tunnelCredentialColumns + ` FROM tunnel_credentials WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cred, err := scanTunnelCredential(rows)
			if err != nil {
				return err
			}
			creds = append(creds, cred)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list tunnel credentials: %w", err)
	}
	return creds, nil
}

// TunnelCredentialByID returns one credential.
func (o *OrgStore) TunnelCredentialByID(ctx context.Context, id string) (model.TunnelCredential, error) {
	return o.oneTunnelCredential(ctx, `id`, id)
}

// TunnelCredentialByName returns the credential registered under this name.
// The API, MCP and the CLI all accept either, which is why both lookups
// exist.
func (o *OrgStore) TunnelCredentialByName(ctx context.Context, name string) (model.TunnelCredential, error) {
	return o.oneTunnelCredential(ctx, `name`, name)
}

// oneTunnelCredential reads a credential by whichever unique column names it.
// column is a literal from the two callers above and never anything a caller
// supplied.
func (o *OrgStore) oneTunnelCredential(ctx context.Context, column, value string) (model.TunnelCredential, error) {
	var cred model.TunnelCredential
	q := `SELECT ` + tunnelCredentialColumns + ` FROM tunnel_credentials WHERE org_id = $1 AND ` + column + ` = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		cred, err = scanTunnelCredential(tx.QueryRow(ctx, q, o.orgID, value))
		return err
	})
	if notFound(err) {
		return model.TunnelCredential{}, fmt.Errorf("store: tunnel credential %q: %w", value, ErrNotFound)
	}
	if err != nil {
		return model.TunnelCredential{}, fmt.Errorf("store: tunnel credential %q: %w", value, err)
	}
	return cred, nil
}

// TunnelCredentialConfig opens one credential's sealed configuration. It is
// the fourth read in this package that returns a secret in clear: creating a
// tunnel needs the account token itself, and a host holding one open needs
// the connector token or the private key.
func (o *OrgStore) TunnelCredentialConfig(ctx context.Context, id string) (model.TunnelCredentialConfig, error) {
	var sealed []byte
	const q = `SELECT config_ciphertext FROM tunnel_credentials WHERE org_id = $1 AND id = $2`
	err := o.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, q, o.orgID, id).Scan(&sealed)
	})
	if notFound(err) {
		return model.TunnelCredentialConfig{}, fmt.Errorf("store: tunnel credential %q config: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.TunnelCredentialConfig{}, fmt.Errorf("store: tunnel credential %q config: %w", id, err)
	}
	body, err := openValue(o.st.secretsKey, o.orgID, sealed)
	if err != nil {
		return model.TunnelCredentialConfig{}, fmt.Errorf("store: tunnel credential %q config: %w", id, err)
	}
	var config model.TunnelCredentialConfig
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		return model.TunnelCredentialConfig{}, fmt.Errorf("store: tunnel credential %q config: %w", id, err)
	}
	return config, nil
}

// DeleteTunnelCredential removes a credential, refusing while a host is still
// reached through it. The hosts column would be set to NULL by the foreign
// key and the host would silently stop being reachable; this is what turns
// that into a sentence naming the hosts to detach first.
func (o *OrgStore) DeleteTunnelCredential(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete tunnel credential %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const named = `SELECT name FROM hosts WHERE org_id = $1 AND tunnel_id = $2 ORDER BY name`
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
			return 0, model.Refused(fmt.Errorf("it still reaches %s", strings.Join(users, ", ")))
		}
		tag, err := tx.Exec(ctx, `DELETE FROM tunnel_credentials WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetHostTunnel records which credential a host is reached through, the
// public name that tunnel serves, and the provider's own id for it. An empty
// credentialID detaches the host.
func (o *OrgStore) SetHostTunnel(ctx context.Context, hostID, credentialID, hostname, providerID string) error {
	subject := fmt.Sprintf("store: set tunnel on host %q", hostID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET tunnel_id = $1, tunnel_hostname = $2, tunnel_provider_id = $3,
			tunnel_stack_revision = CASE WHEN $1::text IS NULL THEN 1 ELSE tunnel_stack_revision END
			WHERE org_id = $4 AND id = $5`
		tag, err := tx.Exec(ctx, q, nullString(credentialID), hostname, providerID, o.orgID, hostID)
		return tag.RowsAffected(), err
	})
}

// TunnelledHosts returns every host in the organization that is reached
// through a tunnel, sorted by name. It is what a listing reads, and what the
// relay path re-reads when a relay's own key set has to be composed.
func (o *OrgStore) TunnelledHosts(ctx context.Context) ([]model.Host, error) {
	var hosts []model.Host
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + hostColumns + ` FROM hosts
			WHERE org_id = $1 AND tunnel_id IS NOT NULL ORDER BY name`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		hosts, err = scanHosts(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: tunnelled hosts: %w", err)
	}
	return hosts, nil
}

// RelayKeys returns every public key one relay host should accept, sorted, so
// the same set is always the same authorized_keys file. It is the whole of
// what a configure_relay command carries.
func (o *OrgStore) RelayKeys(ctx context.Context, relayHostID string) ([]string, error) {
	keys := make([]string, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT c.public_key FROM tunnel_credentials c
			JOIN hosts h ON h.tunnel_id = c.id
			WHERE c.org_id = $1 AND c.provider = 'relay' AND c.relay_host_id = $2 AND c.public_key <> ''
			ORDER BY c.public_key`
		rows, err := tx.Query(ctx, q, o.orgID, relayHostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				return err
			}
			keys = append(keys, key)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: relay keys for %q: %w", relayHostID, err)
	}
	return keys, nil
}

// RelayedRoutes is every route one relay host answers on behalf of the hosts
// behind NAT that forward to it: their domains, sent to the Unix socket each
// host's reverse tunnel listens on rather than to a compose service the relay
// does not run.
//
// A redirect is relayed too, and rendered by the other host's own proxy: the
// relay is the only machine a request reaches, so a domain it did not answer
// for would answer nothing. A dangling redirect -- neither a service nor a
// target, which is what ON DELETE SET NULL leaves -- is left out here exactly
// as HostRoutes leaves it out.
func (o *OrgStore) RelayedRoutes(ctx context.Context, relayHostID string) ([]model.ProxyRoute, error) {
	routes := make([]model.ProxyRoute, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT d.domain, d.tls, h.id
			FROM tunnel_credentials c
			JOIN hosts h ON h.tunnel_id = c.id
			JOIN domains d ON d.host_id = h.id
			WHERE c.org_id = $1 AND c.provider = 'relay' AND c.relay_host_id = $2
				AND (d.service <> '' OR d.redirect_to IS NOT NULL)
			ORDER BY d.domain`
		rows, err := tx.Query(ctx, q, o.orgID, relayHostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r model.ProxyRoute
			var hostID string
			if err := rows.Scan(&r.Domain, &r.TLS, &hostID); err != nil {
				return err
			}
			r.Upstream = model.RelayUpstream(hostID)
			routes = append(routes, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: relayed routes on %q: %w", relayHostID, err)
	}
	return routes, nil
}

// CountTunnelCredentialsAcrossOrganizations counts every tunnel credential on
// the hub. It is useSecretsKey's own counterpart to
// CountCloudCredentialsAcrossOrganizations: a database holding a sealed
// account token or relay key and no configured key is refused at the door the
// same way one holding a variable is.
func (a *AcrossStore) CountTunnelCredentialsAcrossOrganizations(ctx context.Context) (int, error) {
	var n int
	err := a.within(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM tunnel_credentials`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count tunnel credentials: %w", err)
	}
	return n, nil
}

// scanTunnelCredential reads one row of tunnelCredentialColumns.
func scanTunnelCredential(sc scanner) (model.TunnelCredential, error) {
	var cred model.TunnelCredential
	var provider string
	var relayHost *string
	if err := sc.Scan(&cred.ID, &cred.OrgID, &provider, &cred.Name, &cred.PublicKey,
		&relayHost, &cred.CreatedAt); err != nil {
		return model.TunnelCredential{}, err
	}
	cred.Provider = model.TunnelProvider(provider)
	cred.RelayHostID = stringOf(relayHost)
	return cred, nil
}

// SetHostTunnelStackRevision records how the connector on the host was started: what its agent reported, or
// model.StackRevisionCommandLine when it reported nothing.
func (o *OrgStore) SetHostTunnelStackRevision(ctx context.Context, hostID string, revision int) error {
	subject := fmt.Sprintf("store: set tunnel stack revision on host %q", hostID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET tunnel_stack_revision = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, revision, o.orgID, hostID)
		return tag.RowsAffected(), err
	})
}

// HostTunnelStackRevision is how the host's connector was started; it means something only while the host has a
// tunnel.
func (o *OrgStore) HostTunnelStackRevision(ctx context.Context, hostID string) (int, error) {
	var revision int
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT tunnel_stack_revision FROM hosts WHERE org_id = $1 AND id = $2`
		return tx.QueryRow(ctx, q, o.orgID, hostID).Scan(&revision)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("store: host %q: %w", hostID, ErrNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("store: host %q tunnel stack revision: %w", hostID, err)
	}
	return revision, nil
}
