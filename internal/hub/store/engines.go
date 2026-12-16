package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/blagojsk/machinator/internal/model"
)

const countEngineTarget = `SELECT COUNT(*) FROM engine_targets WHERE id = $1`

// ErrEngineKindChange is what setting a target under a name that holds a target of another kind answers: the two
// kinds' series live in different tables, so the kind of a target is fixed for its life.
var ErrEngineKindChange = errors.New("engine kind change")

// EngineKindChangeError says which target holds the name and what it is. It is both ErrEngineKindChange and
// model.ErrInvalidEngine, and its text is the whole sentence a door shows.
type EngineKindChangeError struct {
	Name string
	Kind model.EngineKind
}

func (e *EngineKindChangeError) Error() string {
	return fmt.Sprintf("engine %s is a %s target; remove it to change its kind", e.Name, e.Kind)
}

// Is makes the error match both sentinels.
func (e *EngineKindChangeError) Is(target error) bool {
	return target == ErrEngineKindChange || target == model.ErrInvalidEngine
}

// EngineTargetInput is what SetEngineTarget takes: a postgresql target names exactly one of DatabaseID and URL, an
// nginx target no DatabaseID and an optional URL, and every URL is already normalised by model.NormalizeEngineURL.
type EngineTargetInput struct {
	HostID     string
	Kind       model.EngineKind
	Name       string
	DatabaseID string
	URL        string
}

const engineTargetColumns = `id, host_id, kind, name, COALESCE(database_id, ''), created_at`

func scanEngineTarget(sc scanner) (model.EngineTarget, error) {
	var t model.EngineTarget
	var kind string
	if err := sc.Scan(&t.ID, &t.HostID, &kind, &t.Name, &t.DatabaseID, &t.CreatedAt); err != nil {
		return model.EngineTarget{}, err
	}
	t.Kind = model.EngineKind(kind)
	return t, nil
}

// SetEngineTarget writes a target by name: it creates one the host does not have and reports created true, or
// replaces how a same-kind target is reached, keeping its id and its series. A different kind is
// ErrEngineKindChange. A URL is sealed here with the organization's key and is the one way it is ever stored.
func (o *OrgStore) SetEngineTarget(ctx context.Context, in EngineTargetInput) (model.EngineTarget, bool, error) {
	if !in.Kind.Valid() {
		return model.EngineTarget{}, false, model.NewEngineRefusal(fmt.Sprintf("%s is not an engine kind", in.Kind))
	}
	if !model.ValidName(in.Name) {
		return model.EngineTarget{}, false, fmt.Errorf("engine %q: %w", in.Name, model.ErrInvalidName)
	}
	var sealed []byte
	if in.URL != "" {
		var err error
		if sealed, err = sealValue(o.st.secretsKey, o.orgID, in.URL); err != nil {
			return model.EngineTarget{}, false, err
		}
	}
	id, err := o.freeID(ctx, countEngineTarget)
	if err != nil {
		return model.EngineTarget{}, false, err
	}
	var database any
	if in.DatabaseID != "" {
		database = in.DatabaseID
	}
	var out model.EngineTarget
	var created bool
	err = o.within(ctx, func(tx pgx.Tx) error {
		var owned int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM hosts WHERE org_id = $1 AND id = $2`,
			o.orgID, in.HostID).Scan(&owned); err != nil {
			return err
		}
		if owned == 0 {
			return fmt.Errorf("host %q: %w", in.HostID, ErrNotFound)
		}
		if in.DatabaseID != "" {
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM databases WHERE org_id = $1 AND id = $2`,
				o.orgID, in.DatabaseID).Scan(&owned); err != nil {
				return err
			}
			if owned == 0 {
				return fmt.Errorf("database %q: %w", in.DatabaseID, ErrNotFound)
			}
		}
		var existing, kind string
		err := tx.QueryRow(ctx, `SELECT id, kind FROM engine_targets WHERE org_id = $1 AND host_id = $2 AND name = $3`,
			o.orgID, in.HostID, in.Name).Scan(&existing, &kind)
		switch {
		case err == nil:
			if model.EngineKind(kind) != in.Kind {
				return &EngineKindChangeError{Name: in.Name, Kind: model.EngineKind(kind)}
			}
			const update = `UPDATE engine_targets SET database_id = $1, url_ciphertext = $2
				WHERE org_id = $3 AND id = $4 RETURNING ` + engineTargetColumns
			out, err = scanEngineTarget(tx.QueryRow(ctx, update, database, sealed, o.orgID, existing))
			return err
		case notFound(err):
			const insert = `INSERT INTO engine_targets (id, org_id, host_id, kind, name, database_id, url_ciphertext,
				created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING ` + engineTargetColumns
			created = true
			out, err = scanEngineTarget(tx.QueryRow(ctx, insert, id, o.orgID, in.HostID, string(in.Kind), in.Name,
				database, sealed, stored(o.st.now())))
			return err
		default:
			return err
		}
	})
	if err != nil {
		var kindChange *EngineKindChangeError
		if errors.As(err, &kindChange) || errors.Is(err, ErrNotFound) {
			return model.EngineTarget{}, false, err
		}
		return model.EngineTarget{}, false, fmt.Errorf("store: set engine target %q: %w", in.Name, err)
	}
	return out, created, nil
}

// EngineTargets returns a host's targets, sorted by name, each with its newest sample; an empty hostID is every
// host's. The list is never nil and never carries a URL.
func (o *OrgStore) EngineTargets(ctx context.Context, hostID string) ([]model.EngineTarget, error) {
	const q = `SELECT ` + engineTargetColumns + ` FROM engine_targets
		WHERE org_id = $1 AND ($2 = '' OR host_id = $2) ORDER BY host_id, name`
	out := make([]model.EngineTarget, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanEngineTarget(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return o.attachLatest(ctx, tx, out)
	})
	if err != nil {
		return nil, fmt.Errorf("store: engine targets for host %q: %w", hostID, err)
	}
	return out, nil
}

// attachLatest sets each target's Latest to its newest sample.
func (o *OrgStore) attachLatest(ctx context.Context, tx pgx.Tx, targets []model.EngineTarget) error {
	if len(targets) == 0 {
		return nil
	}
	ids := make([]string, len(targets))
	at := make(map[string]int, len(targets))
	for i, t := range targets {
		ids[i] = t.ID
		at[t.ID] = i
	}
	for _, kind := range model.EngineKinds {
		table, columns := engineSelect(kind, model.TierRaw)
		q := `SELECT DISTINCT ON (target_id) ` + columns + ` FROM ` + table +
			` WHERE org_id = $1 AND target_id = ANY($2) ORDER BY target_id, at DESC`
		rows, err := tx.Query(ctx, q, o.orgID, ids)
		if err != nil {
			return err
		}
		for rows.Next() {
			sample, err := scanEngineSample(rows, kind)
			if err != nil {
				rows.Close()
				return err
			}
			s := sample
			targets[at[sample.TargetID]].Latest = &s
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// EngineTargetByName returns one target of a host by its name, or ErrNotFound.
func (o *OrgStore) EngineTargetByName(ctx context.Context, hostID, name string) (model.EngineTarget, error) {
	const q = `SELECT ` + engineTargetColumns + ` FROM engine_targets WHERE org_id = $1 AND host_id = $2 AND name = $3`
	var t model.EngineTarget
	err := o.within(ctx, func(tx pgx.Tx) error {
		var err error
		if t, err = scanEngineTarget(tx.QueryRow(ctx, q, o.orgID, hostID, name)); err != nil {
			return err
		}
		list := []model.EngineTarget{t}
		if err := o.attachLatest(ctx, tx, list); err != nil {
			return err
		}
		t = list[0]
		return nil
	})
	if notFound(err) {
		return model.EngineTarget{}, fmt.Errorf("store: engine %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return model.EngineTarget{}, fmt.Errorf("store: engine %q: %w", name, err)
	}
	return t, nil
}

// DeleteEngineTarget removes a target by name and, by cascade, its series.
func (o *OrgStore) DeleteEngineTarget(ctx context.Context, hostID, name string) error {
	return o.affecting(ctx, fmt.Sprintf("store: delete engine %q", name), func(tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM engine_targets WHERE org_id = $1 AND host_id = $2 AND name = $3`,
			o.orgID, hostID, name)
		return tag.RowsAffected(), err
	})
}

// engineRow is a target as the configuration reads it, its ciphertext still sealed.
type engineRow struct {
	id, kind, name, databaseID, databaseName string
	ciphertext                               []byte
}

func (o *OrgStore) engineRows(ctx context.Context, hostID string) ([]engineRow, error) {
	const q = `SELECT t.id, t.kind, t.name, COALESCE(t.database_id, ''), COALESCE(d.name, ''), t.url_ciphertext
		FROM engine_targets t LEFT JOIN databases d ON d.id = t.database_id
		WHERE t.org_id = $1 AND t.host_id = $2 ORDER BY t.id`
	var out []engineRow
	err := o.within(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, o.orgID, hostID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r engineRow
			if err := rows.Scan(&r.id, &r.kind, &r.name, &r.databaseID, &r.databaseName, &r.ciphertext); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("store: engine configuration for host %q: %w", hostID, err)
	}
	return out, nil
}

// revisionOf is the head of a SHA-256 over each target's id, kind, name, database id and stored ciphertext, in id
// order: 16 hex characters, and "" for a host with no targets. A ciphertext is sealed with a fresh nonce, so the
// revision changes whenever a URL is set again and reveals nothing a secret can be recovered from.
func revisionOf(rows []engineRow) string {
	if len(rows) == 0 {
		return ""
	}
	h := sha256.New()
	for _, r := range rows {
		for _, part := range [][]byte{[]byte(r.id), []byte(r.kind), []byte(r.name), []byte(r.databaseID), r.ciphertext} {
			h.Write(part)
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// EnginesRevision is the revision of a host's targets as they are stored, "" when it has none.
func (o *OrgStore) EnginesRevision(ctx context.Context, hostID string) (string, error) {
	rows, err := o.engineRows(ctx, hostID)
	if err != nil {
		return "", err
	}
	return revisionOf(rows), nil
}

// EngineTargetSpecs renders a host's whole engine configuration for the command that carries it. It is the one
// read that opens a URL, and what it returns is for that command alone.
func (o *OrgStore) EngineTargetSpecs(ctx context.Context, hostID string) (model.EnginesSpec, error) {
	rows, err := o.engineRows(ctx, hostID)
	if err != nil {
		return model.EnginesSpec{}, err
	}
	spec := model.EnginesSpec{Revision: revisionOf(rows), Targets: make([]model.EngineTargetSpec, 0, len(rows))}
	for _, r := range rows {
		t := model.EngineTargetSpec{ID: r.id, Kind: model.EngineKind(r.kind), Name: r.name}
		switch {
		case r.databaseID != "":
			t.Container, t.User = model.DatabaseContainer(r.databaseID), r.databaseName
		case r.ciphertext != nil:
			if t.URL, err = openValue(o.st.secretsKey, o.orgID, r.ciphertext); err != nil {
				return model.EnginesSpec{}, err
			}
		case t.Kind == model.EngineKindNginx:
			t.URL = model.DefaultNginxStatusURL
		}
		spec.Targets = append(spec.Targets, t)
	}
	return spec, nil
}

const insertPostgreSQLSamples = `INSERT INTO postgresql_samples (org_id, host_id, target_id, at, present,
		connections_used, connections_max, database_bytes, xact_commit, xact_rollback, cache_hit_ratio, is_replica,
		replication_lag_seconds, longest_query_seconds)
	SELECT $1, $2, * FROM unnest($3::text[], $4::timestamptz[], $5::bool[], $6::bigint[], $7::bigint[],
		$8::bigint[], $9::bigint[], $10::bigint[], $11::double precision[], $12::bool[], $13::double precision[],
		$14::double precision[])`

const insertNginxSamples = `INSERT INTO nginx_samples (org_id, host_id, target_id, at, present, active_connections,
		accepted, handled, requests, reading, writing, waiting)
	SELECT $1, $2, * FROM unnest($3::text[], $4::timestamptz[], $5::bool[], $6::bigint[], $7::bigint[],
		$8::bigint[], $9::bigint[], $10::bigint[], $11::bigint[], $12::bigint[])`

// AddEngineSamples appends the samples a report carried and returns how many it dropped. It writes only a sample
// whose target is this host's, in this organization and of the sample's own kind, and whose present object is the
// one its kind names: a report is not trusted to name its own rows.
func (o *OrgStore) AddEngineSamples(ctx context.Context, hostID string, samples []model.EngineSample) (int, error) {
	if len(samples) == 0 {
		return 0, nil
	}
	now := o.st.now()
	dropped := 0
	err := o.within(ctx, func(tx pgx.Tx) error {
		kinds := make(map[string]model.EngineKind)
		rows, err := tx.Query(ctx, `SELECT id, kind FROM engine_targets WHERE org_id = $1 AND host_id = $2`,
			o.orgID, hostID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, kind string
			if err := rows.Scan(&id, &kind); err != nil {
				rows.Close()
				return err
			}
			kinds[id] = model.EngineKind(kind)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var pg pgColumns
		var ng nginxColumns
		for _, s := range samples {
			kind, ok := kinds[s.TargetID]
			if !ok || kind != s.Kind {
				dropped++
				continue
			}
			at := s.At
			if at.IsZero() {
				at = now
			}
			switch {
			case kind == model.EngineKindPostgreSQL && (!s.Present || s.PostgreSQL != nil):
				pg.add(s.TargetID, stored(at), s.Present, s.PostgreSQL)
			case kind == model.EngineKindNginx && (!s.Present || s.Nginx != nil):
				ng.add(s.TargetID, stored(at), s.Present, s.Nginx)
			default:
				dropped++
			}
		}
		if len(pg.ids) > 0 {
			if _, err := tx.Exec(ctx, insertPostgreSQLSamples, o.orgID, hostID, pg.ids, pg.ats, pg.present, pg.used,
				pg.max, pg.bytes, pg.commit, pg.rollback, pg.ratio, pg.replica, pg.lag, pg.longest); err != nil {
				return err
			}
		}
		if len(ng.ids) > 0 {
			if _, err := tx.Exec(ctx, insertNginxSamples, o.orgID, hostID, ng.ids, ng.ats, ng.present, ng.active,
				ng.accepted, ng.handled, ng.requests, ng.reading, ng.writing, ng.waiting); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("store: add engine samples for host %q: %w", hostID, err)
	}
	return dropped, nil
}

type pgColumns struct {
	ids                                []string
	ats                                []time.Time
	present, replica                   []bool
	used, max, bytes, commit, rollback []int64
	lag, longest                       []float64
	ratio                              []*float64
}

func (c *pgColumns) add(id string, at time.Time, present bool, s *model.PostgreSQLSample) {
	if s == nil || !present {
		s = &model.PostgreSQLSample{}
	}
	c.ids, c.ats, c.present = append(c.ids, id), append(c.ats, at), append(c.present, present)
	c.used, c.max = append(c.used, s.ConnectionsUsed), append(c.max, s.ConnectionsMax)
	c.bytes, c.commit = append(c.bytes, s.DatabaseBytes), append(c.commit, s.XactCommit)
	c.rollback, c.ratio = append(c.rollback, s.XactRollback), append(c.ratio, s.CacheHitRatio)
	c.replica, c.lag = append(c.replica, s.IsReplica), append(c.lag, s.ReplicationLagSeconds)
	c.longest = append(c.longest, s.LongestQuerySeconds)
}

type nginxColumns struct {
	ids                                                            []string
	ats                                                            []time.Time
	present                                                        []bool
	active, accepted, handled, requests, reading, writing, waiting []int64
}

func (c *nginxColumns) add(id string, at time.Time, present bool, s *model.NginxSample) {
	if s == nil || !present {
		s = &model.NginxSample{}
	}
	c.ids, c.ats, c.present = append(c.ids, id), append(c.ats, at), append(c.present, present)
	c.active, c.accepted = append(c.active, s.ActiveConnections), append(c.accepted, s.Accepted)
	c.handled, c.requests = append(c.handled, s.Handled), append(c.requests, s.Requests)
	c.reading, c.writing = append(c.reading, s.Reading), append(c.writing, s.Writing)
	c.waiting = append(c.waiting, s.Waiting)
}

// engineTable is the table of one kind's samples at one tier, and that tier's native bucket width.
func engineTable(kind model.EngineKind, tier model.Tier) (table string, native time.Duration) {
	suffix, native := "", time.Duration(0)
	switch tier {
	case model.Tier5m:
		suffix, native = "_5m", 5*time.Minute
	case model.Tier1h:
		suffix, native = "_1h", time.Hour
	}
	return string(kind) + "_samples" + suffix, native
}

// engineSelect is the table and the projection a plain read of one kind at one tier uses, every number as a
// double so the raw tier's integers and the rollups' averages scan alike.
func engineSelect(kind model.EngineKind, tier model.Tier) (table, columns string) {
	table, _ = engineTable(kind, tier)
	if kind == model.EngineKindNginx {
		columns = `target_id, at, present, active_connections::float8, accepted::float8, handled::float8,
			requests::float8, reading::float8, writing::float8, waiting::float8,`
		if tier == model.TierRaw {
			return table, columns + ` 0::float8, 0::float8`
		}
		return table, columns + ` min_active_connections, max_active_connections`
	}
	columns = `target_id, at, present, connections_used::float8, connections_max::float8, database_bytes::float8,
		xact_commit::float8, xact_rollback::float8, cache_hit_ratio, is_replica, replication_lag_seconds,
		longest_query_seconds,`
	if tier == model.TierRaw {
		return table, columns + ` 0::float8, 0::float8, NULL::float8, NULL::float8`
	}
	return table, columns + ` min_connections_used, max_connections_used, min_cache_hit_ratio, max_cache_hit_ratio`
}

func whole(v float64) int64 {
	if math.IsNaN(v) {
		return 0
	}
	return int64(math.Round(v))
}

// scanEngineSample reads one row of engineSelect's projection.
func scanEngineSample(sc scanner, kind model.EngineKind) (model.EngineSample, error) {
	s := model.EngineSample{Kind: kind}
	if kind == model.EngineKindNginx {
		var n [9]float64
		if err := sc.Scan(&s.TargetID, &s.At, &s.Present, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &n[6],
			&n[7], &n[8]); err != nil {
			return model.EngineSample{}, err
		}
		if s.Present {
			s.Nginx = &model.NginxSample{
				ActiveConnections: whole(n[0]), Accepted: whole(n[1]), Handled: whole(n[2]), Requests: whole(n[3]),
				Reading: whole(n[4]), Writing: whole(n[5]), Waiting: whole(n[6]),
				MinActiveConnections: whole(n[7]), MaxActiveConnections: whole(n[8]),
			}
		}
		return s, nil
	}
	var n [5]float64
	var lag, longest, minUsed, maxUsed float64
	var ratio, minRatio, maxRatio *float64
	var replica bool
	if err := sc.Scan(&s.TargetID, &s.At, &s.Present, &n[0], &n[1], &n[2], &n[3], &n[4], &ratio, &replica, &lag,
		&longest, &minUsed, &maxUsed, &minRatio, &maxRatio); err != nil {
		return model.EngineSample{}, err
	}
	if s.Present {
		s.PostgreSQL = &model.PostgreSQLSample{
			ConnectionsUsed: whole(n[0]), ConnectionsMax: whole(n[1]), DatabaseBytes: whole(n[2]),
			XactCommit: whole(n[3]), XactRollback: whole(n[4]), CacheHitRatio: ratio, IsReplica: replica,
			ReplicationLagSeconds: lag, LongestQuerySeconds: longest,
			MinConnectionsUsed: whole(minUsed), MaxConnectionsUsed: whole(maxUsed),
			MinCacheHitRatio: minRatio, MaxCacheHitRatio: maxRatio,
		}
	}
	return s, nil
}

// EngineSamples returns one target's series from since onwards, oldest first, out of the tier the caller chose and
// averaged into buckets of step, floored at the tier's own width. A bucket's present is true when any sample in it
// was, and its numbers are over the present ones only, so an outage shorter than a bucket does not drag an average
// toward zero. The target must be the organization's: another's is ErrNotFound.
func (o *OrgStore) EngineSamples(ctx context.Context, targetID string, since time.Time, step time.Duration,
	tier model.Tier) ([]model.EngineSample, error) {
	out := make([]model.EngineSample, 0)
	err := o.within(ctx, func(tx pgx.Tx) error {
		var kindText string
		if err := tx.QueryRow(ctx, `SELECT kind FROM engine_targets WHERE org_id = $1 AND id = $2`,
			o.orgID, targetID).Scan(&kindText); err != nil {
			return err
		}
		kind := model.EngineKind(kindText)
		_, native := engineTable(kind, tier)
		if step < native {
			step = native
		}
		var q string
		args := []any{o.orgID, targetID, nullTime(since)}
		if step > 0 {
			q = bucketedEngineQuery(kind, tier)
			args = append(args, step.Seconds())
		} else {
			table, columns := engineSelect(kind, tier)
			q = `SELECT ` + columns + ` FROM ` + table +
				` WHERE org_id = $1 AND target_id = $2 AND ($3::timestamptz IS NULL OR at >= $3) ORDER BY at`
		}
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanEngineSample(rows, kind)
			if err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if notFound(err) {
		return nil, fmt.Errorf("store: engine target %q: %w", targetID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: engine series for target %q: %w", targetID, err)
	}
	return out, nil
}

// bucketedEngineQuery averages a kind's columns over buckets of $4 seconds, over the present samples only. It
// projects the same columns engineSelect does, so one scan serves both.
func bucketedEngineQuery(kind model.EngineKind, tier model.Tier) string {
	table, _ := engineTable(kind, tier)
	avg := func(column string) string { return `COALESCE(AVG(` + column + `) FILTER (WHERE present), 0)` }
	least := func(column string) string { return `COALESCE(MIN(` + column + `) FILTER (WHERE present), 0)` }
	most := func(column string) string { return `COALESCE(MAX(` + column + `) FILTER (WHERE present), 0)` }
	// The ratio is the one nullable column: a bucket with no ratio in it has none, not a zero.
	avgRatio := func(column string) string { return `AVG(` + column + `) FILTER (WHERE present)` }
	leastRatio := func(column string) string { return `MIN(` + column + `) FILTER (WHERE present)` }
	mostRatio := func(column string) string { return `MAX(` + column + `) FILTER (WHERE present)` }
	head := `SELECT target_id, date_bin(make_interval(secs => $4), at, TIMESTAMPTZ 'epoch') AS bucket, bool_or(present), `
	tail := ` FROM ` + table + ` WHERE org_id = $1 AND target_id = $2 AND ($3::timestamptz IS NULL OR at >= $3)
		GROUP BY target_id, bucket ORDER BY bucket`
	if kind == model.EngineKindNginx {
		lo, hi := `active_connections`, `active_connections`
		if tier != model.TierRaw {
			lo, hi = `min_active_connections`, `max_active_connections`
		}
		return head + avg("active_connections") + `, ` + avg("accepted") + `, ` + avg("handled") + `, ` +
			avg("requests") + `, ` + avg("reading") + `, ` + avg("writing") + `, ` + avg("waiting") + `, ` +
			least(lo) + `, ` + most(hi) + tail
	}
	loUsed, hiUsed, loRatio, hiRatio := `connections_used`, `connections_used`, `cache_hit_ratio`, `cache_hit_ratio`
	if tier != model.TierRaw {
		loUsed, hiUsed, loRatio, hiRatio = `min_connections_used`, `max_connections_used`,
			`min_cache_hit_ratio`, `max_cache_hit_ratio`
	}
	return head + avg("connections_used") + `, ` + avg("connections_max") + `, ` + avg("database_bytes") + `, ` +
		avg("xact_commit") + `, ` + avg("xact_rollback") + `, ` + avgRatio("cache_hit_ratio") + `, ` +
		`COALESCE(bool_or(is_replica) FILTER (WHERE present), false), ` + avg("replication_lag_seconds") + `, ` +
		avg("longest_query_seconds") + `, ` + least(loUsed) + `, ` + most(hiUsed) + `, ` + leastRatio(loRatio) + `, ` +
		mostRatio(hiRatio) + tail
}
