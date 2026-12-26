package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

// hostColumns is the projection every host read shares, in the order scanHost
// expects. Writing it once is what keeps the two in step.
const hostColumns = `id, org_id, name, mode, hostname, os, kernel, arch, cpus, mem_total,
	boot_time, agent_version, first_seen, last_seen, online, proxy_enabled, proxy_email, wildcard_domain,
	tunnel_id, tunnel_hostname, tunnel_provider_id,
	ssh_address, ssh_user, ssh_port, ssh_key_path, ssh_host_key`

// sampleColumns is the same idea for samples.
const sampleColumns = `at, cpu_percent, mem_used, mem_total, swap_used, swap_total,
	disk_used, disk_total, load1, load5, load15, net_rx, net_tx`

// defaultSSHPort is what an SSH host with no port of its own is reached on.
// It matches 009_ssh_hosts.sql's own column default, so a row written by
// either of them looks the same.
const defaultSSHPort = 22

// insertDiskSamples is disk_samples' bulk insert, in the shape AddSample's
// mount arrays feed it: org_id, host_id and at are one sample's worth, and
// unnest fans them out over one row per mount.
const insertDiskSamples = `INSERT INTO disk_samples (org_id, host_id, at, path, fstype, total, used)
	SELECT $1, $2, $3, * FROM unnest($4::text[], $5::text[], $6::bigint[], $7::bigint[])`

// AddHost registers a machine under name and returns it together with the
// token its agent will present. The token is returned exactly once: the
// database keeps only its SHA-256, so a lost token is replaced, never recovered.
func (o *OrgStore) AddHost(ctx context.Context, name string) (model.Host, string, error) {
	name, err := requiredName(name, "host name")
	if err != nil {
		return model.Host{}, "", err
	}
	// 16 random bytes, 32 hex characters: long enough that guessing is not a
	// strategy, short enough to paste into a systemd environment file.
	secret, err := randomHex(16)
	if err != nil {
		return model.Host{}, "", err
	}
	id, err := o.freeHostID(ctx)
	if err != nil {
		return model.Host{}, "", err
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		if err := o.hostRoom(ctx, tx, name); err != nil {
			return err
		}
		const q = `INSERT INTO hosts (id, org_id, name, mode, token_hash) VALUES ($1, $2, $3, 'agent', $4)`
		_, err := tx.Exec(ctx, q, id, o.orgID, name, hashSecret(secret))
		return err
	})
	if err != nil {
		return model.Host{}, "", fmt.Errorf("store: add host %q: %w", name, err)
	}
	// Everything else about the host arrives with its first report.
	return model.Host{ID: id, OrgID: o.orgID, Name: name, Mode: model.ModeAgent}, secret, nil
}

// hostRoom refuses a host this organization cannot take under name: the name is held, or the plan is full.
func (o *OrgStore) hostRoom(ctx context.Context, tx pgx.Tx, name string) error {
	// The unique constraint on (org_id, name) is the guarantee. This read
	// exists only so that the common mistake reads as a sentence instead
	// of as a constraint.
	var taken int
	const count = `SELECT COUNT(*) FROM hosts WHERE org_id = $1 AND name = $2`
	if err := tx.QueryRow(ctx, count, o.orgID, name).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return model.Refused(fmt.Errorf("host %q already exists", name))
	}
	return o.withinPlanLimit(ctx, tx)
}

// CheckHost returns name as AddHost would store it, or the error AddHost would answer with, and adds nothing.
func (o *OrgStore) CheckHost(ctx context.Context, name string) (string, error) {
	name, err := requiredName(name, "host name")
	if err != nil {
		return "", err
	}
	if err := o.within(ctx, func(tx pgx.Tx) error { return o.hostRoom(ctx, tx, name) }); err != nil {
		return "", fmt.Errorf("store: add host %q: %w", name, err)
	}
	return name, nil
}

// RotateHostToken replaces an agent host's token and writes e, both or neither, and returns the new token, once; the
// old one is refused from then on. A host reached over SSH has none and is not found.
func (o *OrgStore) RotateHostToken(ctx context.Context, id string, e model.Event) (string, model.Event, error) {
	secret, err := randomHex(16)
	if err != nil {
		return "", model.Event{}, err
	}
	e = o.prepareEvent(e)
	err = o.within(ctx, func(tx pgx.Tx) error {
		const q = `UPDATE hosts SET token_hash = $1 WHERE org_id = $2 AND id = $3 AND mode = 'agent'`
		tag, err := tx.Exec(ctx, q, hashSecret(secret), o.orgID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return o.insertEvent(ctx, tx, &e)
	})
	if err != nil {
		return "", model.Event{}, fmt.Errorf("store: rotate the token of host %q: %w", id, err)
	}
	return secret, e, nil
}

// AddSSHHost registers a machine the hub reaches over SSH. It returns no
// secret because there is none to return: the host presents nothing, the hub
// presents the key at keyPath, and the host's own public key is pinned by
// the poller on first contact rather than by whoever ran this.
func (o *OrgStore) AddSSHHost(ctx context.Context, name, user, address string, port int, keyPath string) (model.Host, error) {
	name, err := requiredName(name, "host name")
	if err != nil {
		return model.Host{}, err
	}
	if user == "" || address == "" {
		return model.Host{}, fmt.Errorf("store: add ssh host %q: user and address are required", name)
	}
	if port <= 0 {
		port = defaultSSHPort
	}
	id, err := o.freeHostID(ctx)
	if err != nil {
		return model.Host{}, err
	}
	err = o.within(ctx, func(tx pgx.Tx) error {
		if err := o.hostRoom(ctx, tx, name); err != nil {
			return err
		}
		const q = `INSERT INTO hosts (id, org_id, name, mode, ssh_user, ssh_address, ssh_port, ssh_key_path)
			VALUES ($1, $2, $3, 'ssh', $4, $5, $6, $7)`
		_, err := tx.Exec(ctx, q, id, o.orgID, name, user, address, port, keyPath)
		return err
	})
	if err != nil {
		return model.Host{}, fmt.Errorf("store: add ssh host %q: %w", name, err)
	}
	return model.Host{
		ID: id, OrgID: o.orgID, Name: name, Mode: model.ModeSSH,
		SSHUser: user, SSHAddress: address, SSHPort: port, SSHKeyPath: keyPath,
	}, nil
}

// SetHostKey pins the public key an SSH host presented, or clears the pin
// when key is empty -- which is the whole of `host ssh-trust`: the next
// connection accepts whatever the host offers and pins that instead.
func (o *OrgStore) SetHostKey(ctx context.Context, id, key string) error {
	subject := fmt.Sprintf("store: set host key for %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET ssh_host_key = $1 WHERE org_id = $2 AND id = $3 AND mode = 'ssh'`
		tag, err := tx.Exec(ctx, q, key, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetHostWildcard records the domain whose DNS wildcard this host answers
// instant addresses under, or clears it when domain is empty.
func (o *OrgStore) SetHostWildcard(ctx context.Context, hostID, domain string) error {
	subject := fmt.Sprintf("store: set wildcard domain for host %q", hostID)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET wildcard_domain = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, nullString(domain), o.orgID, hostID)
		return tag.RowsAffected(), err
	})
}

// SSHHostsAcrossOrganizations returns every SSH host of every organization
// whose subscription has not lapsed, sorted by name and without their
// samples. It crosses organizations for the same reason the offline ticker
// does: there is one poller in the hub process, and each host carries the
// organization its report is written into.
//
// An agent's report is refused at authentication once its organization is
// disabled -- see [Service.requireOpenOrganization] in package hub -- but the
// SSH poller presents no token and reaches this straight from the reload
// loop, so the same gate has to be here instead: a disabled organization's
// SSH hosts are excluded rather than connected and then discarded. The join
// costs nothing on a self-hosted hub, where disabled_at is never set.
func (a *AcrossStore) SSHHostsAcrossOrganizations(ctx context.Context) ([]model.Host, error) {
	var hosts []model.Host
	err := a.within(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + columnsOf("h", hostColumns) + ` FROM hosts h
			JOIN organizations o ON o.id = h.org_id
			WHERE h.mode = 'ssh' AND o.disabled_at IS NULL ORDER BY h.name`
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		hosts, err = scanHosts(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list ssh hosts: %w", err)
	}
	return hosts, nil
}

// withinPlanLimit refuses the host about to be inserted when this
// organization is already at its plan's limit. AddHost and AddSSHHost both
// call it, and both count towards the same limit: the plan bounds how many
// hosts an organization holds, not how each one is reached.
//
// It runs inside the caller's own transaction and takes the organization's
// row with FOR UPDATE before it counts anything. The transaction alone is not
// enough: PostgreSQL's default isolation is read committed, so two `host add`s
// arriving together at the limit would each read the same count, each find
// room, and each insert. The row lock is what makes the second one wait for
// the first, count again and be refused.
//
// A hub that is not hosted never gets here -- see [Store.EnforcePlanLimits] --
// and neither does a plan whose host_limit is 0, which is what unlimited is.
func (o *OrgStore) withinPlanLimit(ctx context.Context, tx pgx.Tx) error {
	if !o.st.EnforcePlanLimits {
		return nil
	}
	var planID string
	var limit int
	// FOR UPDATE OF o locks the organization and not the price list: plans are
	// read by every organization at once and are nobody's to serialise.
	const plan = `SELECT p.id, p.host_limit FROM organizations o JOIN plans p ON p.id = o.plan_id
		WHERE o.id = $1 FOR UPDATE OF o`
	if err := tx.QueryRow(ctx, plan, o.orgID).Scan(&planID, &limit); err != nil {
		return err
	}
	if limit <= 0 {
		return nil
	}
	var hosts int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM hosts WHERE org_id = $1`, o.orgID).Scan(&hosts); err != nil {
		return err
	}
	if hosts >= limit {
		return &model.PlanLimitError{Plan: planID, HostLimit: limit}
	}
	return nil
}

// freeHostID rolls an id until it finds one no organization holds. Four
// random bytes are ample for a fleet of tens; the loop is what makes "ample"
// into "certain". The uniqueness is checked across organizations because
// hosts.id is the whole table's primary key: an id this organization cannot
// see is still an id it cannot have.
func (o *OrgStore) freeHostID(ctx context.Context) (string, error) {
	var id string
	err := o.st.Across().within(ctx, func(tx pgx.Tx) error {
		for range 8 {
			candidate, err := randomHex(4)
			if err != nil {
				return err
			}
			var taken int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM hosts WHERE id = $1`, candidate).Scan(&taken); err != nil {
				return err
			}
			if taken == 0 {
				id = candidate
				return nil
			}
		}
		return errors.New("no free host id")
	})
	if err != nil {
		return "", fmt.Errorf("store: allocate host id: %w", err)
	}
	return id, nil
}

// HostByToken resolves the token an agent presents, and with it the
// organization the agent belongs to.
//
// It stays on Store, and crosses organizations, because it is one of the two
// lookups that discover an organization: there is nothing to scope by until
// the secret has resolved. It reads the hosts table and nothing else, so an
// API token offered here finds no row, which is what keeps the two credentials
// apart. The returned host carries no latest sample -- this is the ingest
// path, and it does not need one.
func (s *Store) HostByToken(ctx context.Context, secret string) (model.Host, error) {
	// The lookup is by hash, so the secret is never compared against a stored
	// copy and there is no stored copy to leak.
	var h model.Host
	err := s.Across().within(ctx, func(tx pgx.Tx) error {
		// mode is in the WHERE clause as well as in 009's CHECK constraint:
		// an SSH host's token_hash is NULL and could never match a hash, but
		// the door an agent comes through should say which hosts it opens
		// for rather than rely on that.
		q := `SELECT ` + hostColumns + ` FROM hosts WHERE token_hash = $1 AND mode = 'agent'`
		var err error
		h, err = scanHost(tx.QueryRow(ctx, q, hashSecret(secret)))
		return err
	})
	if notFound(err) {
		return model.Host{}, fmt.Errorf("store: host token: %w", ErrNotFound)
	}
	if err != nil {
		return model.Host{}, fmt.Errorf("store: host by token: %w", err)
	}
	return h, nil
}

// HostByID returns the host with this id, with its latest sample attached. An
// id another organization holds is not found, which is the one answer a
// foreign resource ever gets.
func (o *OrgStore) HostByID(ctx context.Context, id string) (model.Host, error) {
	q := `SELECT ` + hostColumns + ` FROM hosts WHERE org_id = $1 AND id = $2`
	return o.hostBy(ctx, q, id, fmt.Sprintf("host %q", id))
}

// HostByName returns the host registered under this name, with its latest
// sample attached.
func (o *OrgStore) HostByName(ctx context.Context, name string) (model.Host, error) {
	q := `SELECT ` + hostColumns + ` FROM hosts WHERE org_id = $1 AND name = $2`
	return o.hostBy(ctx, q, name, fmt.Sprintf("host %q", name))
}

// hostBy runs a single-row host query and attaches the latest sample.
func (o *OrgStore) hostBy(ctx context.Context, query string, arg any, subject string) (model.Host, error) {
	var h model.Host
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		if h, err = scanHost(tx.QueryRow(ctx, query, o.orgID, arg)); err != nil {
			return err
		}
		h.Latest, err = o.latestSample(ctx, tx, h.ID)
		return err
	})
	if notFound(err) {
		return model.Host{}, fmt.Errorf("store: %s: %w", subject, ErrNotFound)
	}
	if err != nil {
		return model.Host{}, fmt.Errorf("store: %s: %w", subject, err)
	}
	return h, nil
}

// ListHosts returns the organization's hosts, sorted by name, each with its
// latest sample.
func (o *OrgStore) ListHosts(ctx context.Context) ([]model.Host, error) {
	var hosts []model.Host
	err := o.within(ctx, func(tx pgx.Tx) error {
		const where = ` FROM hosts WHERE org_id = $1 ORDER BY name`
		rows, err := tx.Query(ctx, `SELECT `+hostColumns+where, o.orgID)
		if err != nil {
			return err
		}
		// Drained and closed by scanHosts before the reads below: one
		// transaction serves one query at a time.
		if hosts, err = scanHosts(rows); err != nil {
			return err
		}
		// One indexed read per host. A fleet is tens of hosts, so this is tens
		// of reads against (host_id, at); a lateral join would carry thirteen
		// nullable sample columns through every host row to save them.
		for i := range hosts {
			latest, err := o.latestSample(ctx, tx, hosts[i].ID)
			if err != nil {
				return err
			}
			hosts[i].Latest = latest
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: list hosts: %w", err)
	}
	return hosts, nil
}

// RemoveHost deletes a host and, through ON DELETE CASCADE, its samples, unit
// and container snapshots, events and alerts. Its own tags go with it:
// tags.target_id has no foreign key, and kind says which table it names.
func (o *OrgStore) RemoveHost(ctx context.Context, id string) error {
	subject := fmt.Sprintf("store: remove host %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const tags = `DELETE FROM tags WHERE org_id = $1 AND kind = 'host' AND target_id = $2`
		if _, err := tx.Exec(ctx, tags, o.orgID, id); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM hosts WHERE org_id = $1 AND id = $2`, o.orgID, id)
		if err == nil && tag.RowsAffected() == 0 {
			// Failing inside the transaction rolls the tag delete back too.
			return 0, ErrNotFound
		}
		return tag.RowsAffected(), err
	})
}

// RecordReport writes what a report says about the host: its description, the
// moment it was seen, and that it is online. The first report is also what sets
// first_seen, which is why the column starts empty rather than at the moment the
// host was added.
func (o *OrgStore) RecordReport(ctx context.Context, id string, info model.HostInfo, seenAt time.Time) error {
	// COALESCE is the whole of "the first report sets first_seen": NULL is what
	// a host that has never reported holds, so the first write is the only one
	// the column takes.
	const q = `UPDATE hosts SET
		hostname = $1, os = $2, kernel = $3, arch = $4, cpus = $5, mem_total = $6,
		boot_time = $7, agent_version = $8, last_seen = $9, online = TRUE,
		first_seen = COALESCE(first_seen, $9)
		WHERE org_id = $10 AND id = $11`
	subject := fmt.Sprintf("store: record report for host %q", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, q,
			info.Hostname, info.OS, info.Kernel, info.Arch, info.CPUs, info.MemTotal,
			nullTime(info.BootTime), info.AgentVersion, nullTime(seenAt), o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SetHostOnline marks a host online or offline. The hub calls it with false
// from the ticker that watches for silence; a report sets it back to true.
func (o *OrgStore) SetHostOnline(ctx context.Context, id string, online bool) error {
	subject := fmt.Sprintf("store: set host %q online", id)
	return o.affecting(ctx, subject, func(tx pgx.Tx) (int64, error) {
		const q = `UPDATE hosts SET online = $1 WHERE org_id = $2 AND id = $3`
		tag, err := tx.Exec(ctx, q, online, o.orgID, id)
		return tag.RowsAffected(), err
	})
}

// SilentHostsAcrossOrganizations returns the hosts of every organization still
// marked online whose last report is older than before -- the ones the hub is
// about to declare offline. Each carries its org_id, which is how the event
// that follows is written into the right organization. They carry no latest
// sample: the caller is about to write an event, not to render a page.
func (a *AcrossStore) SilentHostsAcrossOrganizations(ctx context.Context, before time.Time) ([]model.Host, error) {
	// A host that has never reported has last_seen NULL, and NULL < anything is
	// NULL rather than true, so it is never silent: it was never online to fall
	// out of, and the hub has no host_online to follow with a host_offline.
	const where = ` FROM hosts WHERE online AND last_seen < $1 ORDER BY name`
	var hosts []model.Host
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+hostColumns+where, stored(before))
		if err != nil {
			return err
		}
		hosts, err = scanHosts(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: silent hosts: %w", err)
	}
	return hosts, nil
}

// HostsAcrossOrganizations returns every host of every organization, sorted by
// name and without their samples. It is the management CLI's `host list`: the
// operator reads the database, not a tenant's fleet.
func (a *AcrossStore) HostsAcrossOrganizations(ctx context.Context) ([]model.Host, error) {
	var hosts []model.Host
	err := a.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+hostColumns+` FROM hosts ORDER BY name`)
		if err != nil {
			return err
		}
		hosts, err = scanHosts(rows)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list hosts: %w", err)
	}
	return hosts, nil
}

// HostAcrossOrganizations finds a host by id or by name in whichever
// organization holds it, so the operator's `host remove` can then act through
// that organization's own handle. A name two organizations both use resolves
// to neither: the operator is asked to say which, by id.
func (a *AcrossStore) HostAcrossOrganizations(ctx context.Context, idOrName string) (model.Host, error) {
	var hosts []model.Host
	err := a.within(ctx, func(tx pgx.Tx) error {
		const q = `SELECT ` + hostColumns + ` FROM hosts WHERE id = $1 OR name = $1 ORDER BY name`
		rows, err := tx.Query(ctx, q, idOrName)
		if err != nil {
			return err
		}
		hosts, err = scanHosts(rows)
		return err
	})
	if err != nil {
		return model.Host{}, fmt.Errorf("store: host %q: %w", idOrName, err)
	}
	switch len(hosts) {
	case 0:
		return model.Host{}, fmt.Errorf("store: host %q: %w", idOrName, ErrNotFound)
	case 1:
		return hosts[0], nil
	}
	return model.Host{}, fmt.Errorf("store: host %q: %d organizations have one; name it by id", idOrName, len(hosts))
}

// AddSample appends one measurement to a host's history, together with its
// per-mount disk usage, in one transaction: a reader must never see the
// sample without the mounts that belong beside it.
func (o *OrgStore) AddSample(ctx context.Context, hostID string, sm model.Sample) error {
	at := sm.At
	if at.IsZero() {
		at = o.st.now()
	}
	err := o.within(ctx, func(tx pgx.Tx) error {
		const q = `INSERT INTO samples (org_id, host_id, ` + sampleColumns + `)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`
		if _, err := tx.Exec(ctx, q, o.orgID, hostID, stored(at),
			sm.CPUPercent, sm.MemUsed, sm.MemTotal, sm.SwapUsed, sm.SwapTotal,
			sm.DiskUsed, sm.DiskTotal, sm.Load1, sm.Load5, sm.Load15, sm.NetRx, sm.NetTx); err != nil {
			return err
		}
		if len(sm.Mounts) == 0 {
			return nil
		}
		// unnest, not CopyFrom: COPY FROM is refused outright by PostgreSQL on a
		// table with row-level security, and disk_samples has it. This is the
		// same single-round-trip insert insertUnits and insertContainers use.
		paths := make([]string, len(sm.Mounts))
		fstypes := make([]string, len(sm.Mounts))
		totals := make([]int64, len(sm.Mounts))
		useds := make([]int64, len(sm.Mounts))
		for i, m := range sm.Mounts {
			paths[i] = m.Path
			fstypes[i] = m.FSType
			totals[i] = int64(m.Total)
			useds[i] = int64(m.Used)
		}
		_, err := tx.Exec(ctx, insertDiskSamples, o.orgID, hostID, stored(at), paths, fstypes, totals, useds)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: add sample for host %q: %w", hostID, err)
	}
	return nil
}

// samplesTable and samplesNativeStep say which table Samples reads for tier,
// and the width its own rows are already bucketed to: zero for raw, which
// carries whatever step a caller asks for, and the tier's own width for a
// rollup, which cannot be read any finer than the average it already is.
func samplesTable(tier model.Tier) (table string, nativeStep time.Duration) {
	switch tier {
	case model.Tier5m:
		return "samples_5m", 5 * time.Minute
	case model.Tier1h:
		return "samples_1h", time.Hour
	default:
		return "samples", 0
	}
}

// Samples returns a host's measurements from since onwards, oldest first, out
// of the tier the caller has already chosen -- raw samples, or one of the two
// rollups a background ticker builds from them.
//
// A step of zero or less returns the rows as they were written, for the raw
// tier; a rollup is never returned finer than its own bucket width, since
// that is the coarsest detail it was averaged down to. A positive step
// returns one sample per bucket of that width, every field averaged over the
// rows that fell in it, stamped with the start of the bucket -- which is what
// a chart of a day wants, since a day of ten-second samples is 8640 points
// for a few hundred pixels.
func (o *OrgStore) Samples(ctx context.Context, hostID string, since time.Time, step time.Duration, tier model.Tier) ([]model.Sample, error) {
	table, native := samplesTable(tier)
	if step < native {
		step = native
	}

	// The zero time means "no lower bound", and NULL is how that is said to
	// SQL: a comparison against NULL is never true, so the clause has to be
	// switched off rather than widened. The cast is what tells PostgreSQL the
	// type of a parameter it only ever sees as NULL.
	plain := `SELECT ` + sampleColumns + ` FROM ` + table + `
		WHERE org_id = $1 AND host_id = $2 AND ($3::timestamptz IS NULL OR at >= $3) ORDER BY at`
	// date_bin floors every instant onto the start of its bucket, counting from
	// an origin: the Unix epoch, so a bucket of a minute starts on the minute
	// whatever the window is. Doing it in SQL is what lets the averaging happen
	// where the rows are.
	//
	// AVG of samples' own bigint byte counts is numeric, which would arrive as
	// a decimal to re-parse; the cast makes every column of the row a float64
	// and the byte counts are rounded on the way out. A rollup's own columns
	// are already double precision, so the same cast is a harmless no-op on
	// them -- one query shape serves every tier.
	bucketed := `SELECT date_bin(make_interval(secs => $4), at, TIMESTAMPTZ 'epoch') AS bucket,
		AVG(cpu_percent),
		AVG(mem_used)::double precision, AVG(mem_total)::double precision,
		AVG(swap_used)::double precision, AVG(swap_total)::double precision,
		AVG(disk_used)::double precision, AVG(disk_total)::double precision,
		AVG(load1), AVG(load5), AVG(load15),
		AVG(net_rx)::double precision, AVG(net_tx)::double precision
		FROM ` + table + ` WHERE org_id = $1 AND host_id = $2 AND ($3::timestamptz IS NULL OR at >= $3)
		GROUP BY bucket ORDER BY bucket`

	samples := make([]model.Sample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		scan := scanSample
		query, args := plain, []any{o.orgID, hostID, nullTime(since)}
		if step > 0 {
			scan = scanBucket
			query, args = bucketed, append(args, step.Seconds())
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sm, err := scan(rows)
			if err != nil {
				return err
			}
			samples = append(samples, sm)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: samples for host %q: %w", hostID, err)
	}
	return samples, nil
}

// latestSample returns the newest sample of a host, its mounts attached, or
// nil when it has none. It runs on the transaction its caller already opened,
// so a page that reads a host and its sample and its mounts reads one moment.
func (o *OrgStore) latestSample(ctx context.Context, tx pgx.Tx, hostID string) (*model.Sample, error) {
	const q = `SELECT ` + sampleColumns + ` FROM samples
		WHERE org_id = $1 AND host_id = $2 ORDER BY at DESC LIMIT 1`
	sm, err := scanSample(tx.QueryRow(ctx, q, o.orgID, hostID))
	if notFound(err) {
		// A host that has never reported is not an error; it is a host with no
		// latest sample, and Host.Latest omits itself from the JSON.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	mounts, err := o.mountsAt(ctx, tx, hostID, sm.At)
	if err != nil {
		return nil, err
	}
	sm.Mounts = mounts
	return &sm, nil
}

// scanHost reads one row of hostColumns.
func scanHost(sc scanner) (model.Host, error) {
	var h model.Host
	// The three instants a host may not have yet: it was added but has never
	// reported, so there is no boot time, no first sighting and no last one.
	var boot, first, last *time.Time
	// A host whose proxy has never been turned on has no address to give a
	// certificate authority, which is NULL rather than an empty string. A
	// host with no wildcard domain is NULL the same way, and so is one
	// reached directly rather than through a tunnel -- that column is a
	// foreign key.
	var proxyEmail, wildcard, tunnelID *string
	err := sc.Scan(&h.ID, &h.OrgID, &h.Name, &h.Mode, &h.Info.Hostname, &h.Info.OS, &h.Info.Kernel,
		&h.Info.Arch, &h.Info.CPUs, &h.Info.MemTotal, &boot, &h.Info.AgentVersion,
		&first, &last, &h.Online, &h.ProxyEnabled, &proxyEmail, &wildcard,
		&tunnelID, &h.TunnelHostname, &h.TunnelProviderID,
		&h.SSHAddress, &h.SSHUser, &h.SSHPort, &h.SSHKeyPath, &h.SSHHostKey)
	if err != nil {
		return model.Host{}, err
	}
	h.Info.BootTime = timeOf(boot)
	h.FirstSeen = timeOf(first)
	h.LastSeen = timeOf(last)
	h.ProxyEmail = stringOf(proxyEmail)
	h.WildcardDomain = stringOf(wildcard)
	h.TunnelID = stringOf(tunnelID)
	return h, nil
}

// scanHosts drains rows into a slice and closes them.
func scanHosts(rows pgx.Rows) ([]model.Host, error) {
	defer rows.Close()
	hosts := make([]model.Host, 0)
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

// scanSample reads one row of sampleColumns.
func scanSample(sc scanner) (model.Sample, error) {
	var sm model.Sample
	err := sc.Scan(&sm.At, &sm.CPUPercent, &sm.MemUsed, &sm.MemTotal, &sm.SwapUsed,
		&sm.SwapTotal, &sm.DiskUsed, &sm.DiskTotal, &sm.Load1, &sm.Load5,
		&sm.Load15, &sm.NetRx, &sm.NetTx)
	if err != nil {
		return model.Sample{}, err
	}
	return sm, nil
}

// scanBucket reads one averaged row, where every byte count arrives as the
// float an average of one is.
func scanBucket(sc scanner) (model.Sample, error) {
	var bucket time.Time
	var cpu, memUsed, memTotal, swapUsed, swapTotal float64
	var diskUsed, diskTotal, load1, load5, load15, netRx, netTx float64
	if err := sc.Scan(&bucket, &cpu, &memUsed, &memTotal, &swapUsed, &swapTotal,
		&diskUsed, &diskTotal, &load1, &load5, &load15, &netRx, &netTx); err != nil {
		return model.Sample{}, err
	}
	return model.Sample{
		At:         bucket,
		CPUPercent: cpu,
		MemUsed:    rounded(memUsed),
		MemTotal:   rounded(memTotal),
		SwapUsed:   rounded(swapUsed),
		SwapTotal:  rounded(swapTotal),
		DiskUsed:   rounded(diskUsed),
		DiskTotal:  rounded(diskTotal),
		Load1:      load1,
		Load5:      load5,
		Load15:     load15,
		NetRx:      rounded(netRx),
		NetTx:      rounded(netTx),
	}, nil
}

// rounded turns an average back into the byte count it is an average of.
func rounded(v float64) uint64 {
	if v <= 0 || math.IsNaN(v) {
		return 0
	}
	return uint64(math.Round(v))
}
