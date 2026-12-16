package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// domainColumns is the projection every domain read shares. redirect_to is
// NULL for a proxied domain and scans through a pointer; is_primary is the
// column, Primary the field -- PRIMARY is a reserved word and a quoted
// column at every call site is the mistake waiting to happen.
const domainColumns = `id, org_id, application_id, host_id, domain, service, port,
	is_primary, redirect_to, tls, instant, created_at`

const countDomain = `SELECT COUNT(*) FROM domains WHERE id = $1`

// SetDomain writes one domain, replacing whatever that host already served
// under that name. It is an upsert on (host_id, domain) and keeps the id, so
// `domain add` run twice is one row and an import re-runs cleanly -- exactly
// as setting a variable twice does.
func (o *OrgStore) SetDomain(ctx context.Context, d model.Domain) (model.Domain, error) {
	id, err := o.freeID(ctx, countDomain)
	if err != nil {
		return model.Domain{}, err
	}
	d.OrgID = o.orgID
	if d.CreatedAt.IsZero() {
		d.CreatedAt = o.st.now()
	}
	var stored model.Domain
	err = o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO domains (id, org_id, application_id, host_id, domain, service, port,
				is_primary, redirect_to, tls, instant, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (host_id, domain) DO UPDATE SET
				application_id = EXCLUDED.application_id,
				service = EXCLUDED.service,
				port = EXCLUDED.port,
				is_primary = EXCLUDED.is_primary,
				redirect_to = EXCLUDED.redirect_to,
				tls = EXCLUDED.tls,
				instant = EXCLUDED.instant
			RETURNING ` + domainColumns
		stored, err = scanDomain(tx.QueryRow(ctx, q, id, d.OrgID, d.ApplicationID, d.HostID, d.Domain,
			d.Service, d.Port, d.Primary, nullString(d.RedirectTo), d.TLS, d.Instant, d.CreatedAt))
		return err
	})
	if err != nil {
		return model.Domain{}, fmt.Errorf("store: set domain %q: %w", d.Domain, err)
	}
	return stored, nil
}

// Domains returns an application's domains, sorted by name.
func (o *OrgStore) Domains(ctx context.Context, applicationID string) ([]model.Domain, error) {
	const q = `SELECT ` + domainColumns + ` FROM domains
		WHERE org_id = $1 AND application_id = $2 ORDER BY domain`
	return o.domainsBy(ctx, fmt.Sprintf("store: domains of %q", applicationID), q, applicationID)
}

// ListDomains returns every domain in the organization, sorted by name. It
// is the one read the projects page makes for a whole fleet, instead of
// asking each application in turn.
func (o *OrgStore) ListDomains(ctx context.Context) ([]model.Domain, error) {
	domains := make([]model.Domain, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + domainColumns + ` FROM domains WHERE org_id = $1 ORDER BY domain`
		rows, err := tx.Query(ctx, q, o.orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDomain(rows)
			if err != nil {
				return err
			}
			domains = append(domains, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: list domains: %w", err)
	}
	return domains, nil
}

// DomainsOnHost returns every domain a host serves, sorted by name.
func (o *OrgStore) DomainsOnHost(ctx context.Context, hostID string) ([]model.Domain, error) {
	const q = `SELECT ` + domainColumns + ` FROM domains
		WHERE org_id = $1 AND host_id = $2 ORDER BY domain`
	return o.domainsBy(ctx, fmt.Sprintf("store: domains on %q", hostID), q, hostID)
}

// domainsBy runs one listing query and drains it.
func (o *OrgStore) domainsBy(ctx context.Context, subject, query string, arg any) ([]model.Domain, error) {
	domains := make([]model.Domain, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, o.orgID, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDomain(rows)
			if err != nil {
				return err
			}
			domains = append(domains, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", subject, err)
	}
	return domains, nil
}

// DomainByID returns one domain. One held by another organization is not
// found, which is the one answer a foreign resource ever gets.
func (o *OrgStore) DomainByID(ctx context.Context, id string) (model.Domain, error) {
	var d model.Domain
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + domainColumns + ` FROM domains WHERE org_id = $1 AND id = $2`
		var err error
		d, err = scanDomain(tx.QueryRow(ctx, q, o.orgID, id))
		return err
	})
	if notFound(err) {
		return model.Domain{}, fmt.Errorf("store: domain %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return model.Domain{}, fmt.Errorf("store: domain %q: %w", id, err)
	}
	return d, nil
}

// DeleteDomain removes one domain. A domain redirecting to it keeps its own
// row with redirect_to NULL -- which the schema does, not this -- and reads
// back as a domain that is proxied nowhere, visible rather than silently
// gone.
func (o *OrgStore) DeleteDomain(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: delete domain %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM domains WHERE org_id = $1 AND id = $2`, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetDomainPrimary sets or clears one domain's is_primary column on its own,
// without touching any of its other fields -- the demotion an application's
// first custom domain gives whatever instant address stood in for it.
func (o *OrgStore) SetDomainPrimary(ctx context.Context, id string, primary bool) error {
	subject := fmt.Sprintf("store: set domain %q primary", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE domains SET is_primary = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, primary, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// RemoveInstantDomains deletes every instant domain a host serves -- what
// clearing or changing its wildcard domain does, since the rows it already
// created were built under the wildcard now gone. Zero matches is not an
// error: a host with no wildcard set yet has none to remove.
func (o *OrgStore) RemoveInstantDomains(ctx context.Context, hostID string) error {
	const q = `DELETE FROM domains WHERE org_id = $1 AND host_id = $2 AND instant`
	err := o.within(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, o.orgID, hostID)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: remove instant domains on host %q: %w", hostID, err)
	}
	return nil
}

// HostRoutes is the whole of what a configure_proxy command carries: every
// domain the host serves, each with the compose service behind it, the
// compose project whose network reaches that service, and, for a redirect,
// the name of the domain it points at rather than its id -- the agent knows
// nothing about ids.
//
// One query and not one per domain: a host serves a handful of domains and
// this runs on every deploy that lands on it.
func (o *OrgStore) HostRoutes(ctx context.Context, hostID string) ([]model.ProxyRoute, error) {
	routes := make([]model.ProxyRoute, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT d.domain, d.service, d.port, d.tls,
				COALESCE(t.domain, ''), t.tls, p.name, e.name, a.name, a.id
			FROM domains d
			JOIN applications a ON a.id = d.application_id
			JOIN projects p ON p.id = a.project_id
			JOIN environments e ON e.id = a.environment_id
			LEFT JOIN domains t ON t.id = d.redirect_to
			WHERE d.org_id = $1 AND d.host_id = $2
			ORDER BY d.domain`
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r model.ProxyRoute
			var project, environment, application, applicationID string
			var targetTLS *bool
			if err := rows.Scan(&r.Domain, &r.Service, &r.Port, &r.TLS,
				&r.RedirectTo, &targetTLS, &project, &environment, &application, &applicationID); err != nil {
				return err
			}
			// targetTLS is NULL when this domain is not a redirect at all --
			// the LEFT JOIN found no target row. ServeTLS over the target's
			// own domain and tls column is what an agent cannot compute
			// itself for a target that is not on its own route set.
			if r.RedirectTo != "" && targetTLS != nil {
				r.RedirectTLS = model.ServeTLS(r.RedirectTo, *targetTLS)
			}
			// redirect_to going NULL when its target is deleted (ON DELETE
			// SET NULL, see 020_domains.sql) can land here as a row with
			// neither a redirect nor a service: SetDomain never stores a
			// plain domain with an empty service, so this combination means
			// only one thing, a dangling redirect. It stays a visible row in
			// the domain listing -- the point of SET NULL over CASCADE --
			// but it answers nothing until it is repointed or removed, so it
			// is left out of what a host is actually sent.
			if r.RedirectTo == "" && r.Service == "" {
				continue
			}
			// A compose project name a deploy could not have written is not
			// a reason to serve nothing: the route still redirects or still
			// names a service, and the network simply cannot be joined --
			// which the agent already reports as a note rather than a
			// failure.
			r.Project, _ = model.ComposeProject(project, environment, application, applicationID)
			routes = append(routes, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: routes on %q: %w", hostID, err)
	}
	return routes, nil
}

// SetHostProxy records whether the hub drives a proxy on this host and the
// address a certificate authority is given for the account.
func (o *OrgStore) SetHostProxy(ctx context.Context, hostID string, enabled bool, email string) error {
	subject := fmt.Sprintf("store: set proxy on host %q", hostID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET proxy_enabled = $1, proxy_email = $2 WHERE org_id = $3 AND id = $4`
		tag, err := tx.Exec(ctx, q, enabled, nullString(email), o.orgID, hostID)
		return tag.RowsAffected(), err
	})
}

// scanDomain reads one row of domainColumns.
func scanDomain(sc scanner) (model.Domain, error) {
	var d model.Domain
	var redirect *string
	err := sc.Scan(&d.ID, &d.OrgID, &d.ApplicationID, &d.HostID, &d.Domain, &d.Service,
		&d.Port, &d.Primary, &redirect, &d.TLS, &d.Instant, &d.CreatedAt)
	if err != nil {
		return model.Domain{}, err
	}
	d.RedirectTo = stringOf(redirect)
	return d, nil
}
