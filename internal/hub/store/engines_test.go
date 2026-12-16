package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/internal/model"
)

const (
	pgURL    = "postgres://monitor:s3cretpass@db.internal:5432/app?sslmode=prefer"
	nginxURL = "http://10.0.0.5/nginx_status"
)

var ratio09 = 0.9

func pgSample(target string, at time.Time, used int64) model.EngineSample {
	return model.EngineSample{
		TargetID: target, Kind: model.EngineKindPostgreSQL, At: at, Present: true,
		PostgreSQL: &model.PostgreSQLSample{ConnectionsUsed: used, ConnectionsMax: 100, CacheHitRatio: &ratio09,
			DatabaseBytes: 1000, XactCommit: 10 * used},
	}
}

func nginxSample(target string, at time.Time, active int64) model.EngineSample {
	return model.EngineSample{
		TargetID: target, Kind: model.EngineKindNginx, At: at, Present: true,
		Nginx: &model.NginxSample{ActiveConnections: active, Requests: 100 * active, Reading: 1, Writing: 2, Waiting: 3},
	}
}

func absent(target string, kind model.EngineKind, at time.Time) model.EngineSample {
	return model.EngineSample{TargetID: target, Kind: kind, At: at}
}

func TestEngineTablesConstraints(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	db := f.addDatabase(t, "orders", "")
	insert := `INSERT INTO engine_targets (id, org_id, host_id, kind, name, database_id, url_ciphertext, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())`
	cipher := []byte("sealed")
	nilBytes := []byte(nil)
	tests := []struct {
		name    string
		kind    string
		db      any
		cipher  []byte
		refused bool
	}{
		{"postgresql with a database", "postgresql", db.ID, nilBytes, false},
		{"postgresql with a URL", "postgresql", nil, cipher, false},
		{"postgresql with both", "postgresql", db.ID, cipher, true},
		{"postgresql with neither", "postgresql", nil, nilBytes, true},
		{"nginx naming a database", "nginx", db.ID, nilBytes, true},
		{"nginx with a URL", "nginx", nil, cipher, false},
		{"nginx with neither", "nginx", nil, nilBytes, false},
		{"a kind of mysql", "mysql", nil, cipher, true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := string(rune('a'+i)) + "0000000"
			err := f.st.Exec(ctx, insert, id, f.orgID, f.hostID, tt.kind, "t"+id, tt.db, tt.cipher)
			if tt.refused && err == nil {
				t.Error("the database accepted the row")
			}
			if !tt.refused && err != nil {
				t.Errorf("the database refused the row: %v", err)
			}
		})
	}
}

func TestEngineTablesCascade(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	db := f.addDatabase(t, "orders", "")
	managed, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "orders", DatabaseID: db.ID})
	if err != nil {
		t.Fatal(err)
	}
	web, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []model.EngineSample{pgSample(managed.ID, base, 1), nginxSample(web.ID, base, 1)} {
		if dropped, err := f.org.AddEngineSamples(ctx, f.hostID, []model.EngineSample{s}); err != nil || dropped != 0 {
			t.Fatalf("AddEngineSamples: dropped %d, %v", dropped, err)
		}
	}
	if err := f.org.DeleteDatabase(ctx, db.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.st, `SELECT COUNT(*) FROM engine_targets WHERE id = $1`, managed.ID); n != 0 {
		t.Errorf("deleting the database left %d of its targets", n)
	}
	if n := count(t, f.st, `SELECT COUNT(*) FROM postgresql_samples`); n != 0 {
		t.Errorf("deleting the target left %d samples", n)
	}
	if err := f.org.RemoveHost(ctx, f.hostID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"engine_targets", "nginx_samples"} {
		if n := count(t, f.st, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("deleting the host left %d rows in %s", n, table)
		}
	}
}

func TestEngineMigrationRunsTwice(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	body, err := store.MigrationBody("032_engine_metrics.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"}); err != nil {
		t.Fatal(err)
	}
	policies := func() int {
		return count(t, f.st, `SELECT COUNT(*) FROM pg_policies WHERE tablename IN ('engine_targets',
			'postgresql_samples', 'nginx_samples', 'postgresql_samples_5m', 'postgresql_samples_1h',
			'nginx_samples_5m', 'nginx_samples_1h')`)
	}
	before := policies()
	if before != 7 {
		t.Fatalf("the migration wrote %d policies, want 7", before)
	}
	if err := f.st.Exec(ctx, body); err != nil {
		t.Fatalf("the file run a second time: %v", err)
	}
	if after := policies(); after != before {
		t.Errorf("a second run changed the policies from %d to %d", before, after)
	}
	if n := count(t, f.st, `SELECT COUNT(*) FROM engine_targets`); n != 1 {
		t.Errorf("a second run changed the rows: %d targets", n)
	}
}

func TestSetEngineTarget(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	db := f.addDatabase(t, "orders", "")

	created, isNew, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	if err != nil || !isNew {
		t.Fatalf("create: created=%v, %v", isNew, err)
	}
	if _, err := f.org.AddEngineSamples(ctx, f.hostID, []model.EngineSample{pgSample(created.ID, base, 4)}); err != nil {
		t.Fatal(err)
	}

	t.Run("a replace keeps the id and the series", func(t *testing.T) {
		replaced, isNew, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
			HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", DatabaseID: db.ID})
		if err != nil || isNew {
			t.Fatalf("replace: created=%v, %v", isNew, err)
		}
		if replaced.ID != created.ID || replaced.DatabaseID != db.ID {
			t.Errorf("replace answered %+v, want id %s and database %s", replaced, created.ID, db.ID)
		}
		if n := count(t, f.st, `SELECT COUNT(*) FROM postgresql_samples WHERE target_id = $1`, created.ID); n != 1 {
			t.Errorf("a replace left %d samples, want 1", n)
		}
	})

	t.Run("a kind change is refused", func(t *testing.T) {
		_, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
			HostID: f.hostID, Kind: model.EngineKindNginx, Name: "primary"})
		want := "engine primary is a postgresql target; remove it to change its kind"
		if !errors.Is(err, store.ErrEngineKindChange) || !errors.Is(err, model.ErrInvalidEngine) ||
			err == nil || err.Error() != want {
			t.Errorf("kind change error = %v, want %q", err, want)
		}
	})
}

func TestEngineURLIsSealed(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	target, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("the ciphertext holds none of the URL and opens to it", func(t *testing.T) {
		sealed, err := f.st.Bytes(ctx, `SELECT url_ciphertext FROM engine_targets WHERE id = $1`, target.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"s3cretpass", "monitor", "db.internal"} {
			if bytes.Contains(sealed, []byte(secret)) {
				t.Errorf("the stored value contains %q", secret)
			}
		}
		spec, err := f.org.EngineTargetSpecs(ctx, f.hostID)
		if err != nil {
			t.Fatal(err)
		}
		if len(spec.Targets) != 1 || spec.Targets[0].URL != pgURL || spec.Targets[0].Container != "" {
			t.Errorf("EngineTargetSpecs = %+v, want the opened URL", spec)
		}
	})

	t.Run("no read returns the URL", func(t *testing.T) {
		list, err := f.org.EngineTargets(ctx, f.hostID)
		if err != nil {
			t.Fatal(err)
		}
		byName, err := f.org.EngineTargetByName(ctx, f.hostID, "primary")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(mustJSON(t, list))+string(mustJSON(t, byName)), "s3cretpass") {
			t.Error("a read returned the URL")
		}
	})

	t.Run("another organization sees no target and cannot open the ciphertext", func(t *testing.T) {
		other, err := f.st.AddOrganization(ctx, "other")
		if err != nil {
			t.Fatal(err)
		}
		theirs := f.st.Org(other.ID)
		host, _, err := theirs.AddHost(ctx, "web-9")
		if err != nil {
			t.Fatal(err)
		}
		if list, err := theirs.EngineTargets(ctx, f.hostID); err != nil || len(list) != 0 {
			t.Errorf("the other organization lists %v, %v for the first one's host", list, err)
		}
		if _, err := theirs.EngineTargetByName(ctx, f.hostID, "primary"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("EngineTargetByName across organizations = %v, want ErrNotFound", err)
		}
		own, _, err := theirs.SetEngineTarget(ctx, store.EngineTargetInput{
			HostID: host.ID, Kind: model.EngineKindNginx, Name: "web", URL: nginxURL})
		if err != nil {
			t.Fatal(err)
		}
		err = f.st.Exec(ctx, `UPDATE engine_targets SET url_ciphertext =
			(SELECT url_ciphertext FROM engine_targets WHERE id = $1) WHERE id = $2`, target.ID, own.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := theirs.EngineTargetSpecs(ctx, host.ID); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("opening the first organization's ciphertext = %v, want ErrDecrypt", err)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEngineTargetSpecsManagedDatabase(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	db := f.addDatabase(t, "orders", "")
	if _, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "orders", DatabaseID: db.ID}); err != nil {
		t.Fatal(err)
	}
	spec, err := f.org.EngineTargetSpecs(ctx, f.hostID)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Targets) != 1 {
		t.Fatalf("spec = %+v", spec)
	}
	got := spec.Targets[0]
	if got.Container != model.DatabaseContainer(db.ID) || got.User != "orders" || got.URL != "" ||
		got.Kind != model.EngineKindPostgreSQL || got.Name != "orders" {
		t.Errorf("a managed database renders %+v", got)
	}
	if len(spec.Revision) != 16 {
		t.Errorf("revision %q is not 16 hex characters", spec.Revision)
	}
}

func TestEnginesRevision(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	empty, err := f.org.EnginesRevision(ctx, f.hostID)
	if err != nil || empty != "" {
		t.Fatalf("a host with no targets has revision %q, %v; want \"\"", empty, err)
	}
	in := store.EngineTargetInput{HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL}
	if _, _, err := f.org.SetEngineTarget(ctx, in); err != nil {
		t.Fatal(err)
	}
	first, _ := f.org.EnginesRevision(ctx, f.hostID)
	again, _ := f.org.EnginesRevision(ctx, f.hostID)
	if len(first) != 16 || first != again {
		t.Fatalf("revision %q then %q, want one stable 16 hex characters", first, again)
	}
	spec, _ := f.org.EngineTargetSpecs(ctx, f.hostID)
	if spec.Revision != first {
		t.Errorf("the command's revision %q differs from the stored one %q", spec.Revision, first)
	}
	if _, _, err := f.org.SetEngineTarget(ctx, in); err != nil {
		t.Fatal(err)
	}
	if second, _ := f.org.EnginesRevision(ctx, f.hostID); second == first {
		t.Error("setting the same URL again left the revision unchanged")
	}
	if err := f.org.DeleteEngineTarget(ctx, f.hostID, "primary"); err != nil {
		t.Fatal(err)
	}
	if last, _ := f.org.EnginesRevision(ctx, f.hostID); last != "" {
		t.Errorf("after the last target is removed the revision is %q", last)
	}
	if err := f.org.DeleteEngineTarget(ctx, f.hostID, "primary"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removing a target twice = %v, want ErrNotFound", err)
	}
}

func TestEngineSecretsKey(t *testing.T) {
	st, _, org := storetest.OrgFixture(t)
	_ = st
	ctx := context.Background()
	host, _, err := org.AddHost(ctx, "web-1")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   store.EngineTargetInput
		want error
	}{
		{"an nginx target with no URL needs no key", store.EngineTargetInput{
			HostID: host.ID, Kind: model.EngineKindNginx, Name: "web"}, nil},
		{"an nginx target with a URL needs one", store.EngineTargetInput{
			HostID: host.ID, Kind: model.EngineKindNginx, Name: "web2", URL: nginxURL}, store.ErrNoSecretsKey},
		{"a postgresql URL needs one", store.EngineTargetInput{
			HostID: host.ID, Kind: model.EngineKindPostgreSQL, Name: "pg", URL: pgURL}, store.ErrNoSecretsKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := org.SetEngineTarget(ctx, tt.in)
			if !errors.Is(err, tt.want) && !(tt.want == nil && err == nil) {
				t.Errorf("SetEngineTarget error = %v, want %v", err, tt.want)
			}
		})
	}
	spec, err := org.EngineTargetSpecs(ctx, host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Targets) != 1 || spec.Targets[0].URL != model.DefaultNginxStatusURL {
		t.Errorf("an nginx target with no URL renders %+v, want the default", spec.Targets)
	}
}

func TestAddEngineSamples(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	otherHost, _, err := f.org.AddHost(ctx, "db-2")
	if err != nil {
		t.Fatal(err)
	}
	pg, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	ng, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"})
	foreign, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: otherHost.ID, Kind: model.EngineKindNginx, Name: "web"})

	tests := []struct {
		name    string
		samples []model.EngineSample
		stored  int
		dropped int
	}{
		{"present samples of both kinds", []model.EngineSample{
			pgSample(pg.ID, base, 3), nginxSample(ng.ID, base, 7)}, 2, 0},
		{"a sample for another host's target", []model.EngineSample{nginxSample(foreign.ID, base, 1)}, 0, 1},
		{"a sample of the wrong kind", []model.EngineSample{nginxSample(pg.ID, base, 1)}, 0, 1},
		{"an unknown id", []model.EngineSample{pgSample("ffffffff", base, 1)}, 0, 1},
		{"a present sample with no object", []model.EngineSample{
			{TargetID: pg.ID, Kind: model.EngineKindPostgreSQL, At: base, Present: true}}, 0, 1},
		{"an absent sample is stored", []model.EngineSample{absent(pg.ID, model.EngineKindPostgreSQL, base)}, 1, 0},
		{"some kept and some dropped", []model.EngineSample{
			pgSample(pg.ID, base, 3), nginxSample(foreign.ID, base, 1)}, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := f.st.Exec(ctx, `DELETE FROM postgresql_samples`); err != nil {
				t.Fatal(err)
			}
			if err := f.st.Exec(ctx, `DELETE FROM nginx_samples`); err != nil {
				t.Fatal(err)
			}
			dropped, err := f.org.AddEngineSamples(ctx, f.hostID, tt.samples)
			if err != nil {
				t.Fatal(err)
			}
			stored := count(t, f.st, `SELECT COUNT(*) FROM postgresql_samples`) +
				count(t, f.st, `SELECT COUNT(*) FROM nginx_samples`)
			if dropped != tt.dropped || stored != tt.stored {
				t.Errorf("dropped %d and stored %d, want %d and %d", dropped, stored, tt.dropped, tt.stored)
			}
		})
	}
}

func TestEngineTargetsLatest(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	empty, err := f.org.EngineTargets(ctx, f.hostID)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("a host with no targets lists %#v, %v; want an empty, non-nil slice", empty, err)
	}
	pg, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	ng, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindNginx, Name: "web"})

	list, _ := f.org.EngineTargets(ctx, f.hostID)
	for _, tg := range list {
		if tg.Latest != nil {
			t.Errorf("%s has latest %+v before any sample", tg.Name, tg.Latest)
		}
	}
	samples := []model.EngineSample{
		pgSample(pg.ID, base, 3), pgSample(pg.ID, base.Add(time.Minute), 5),
		absent(ng.ID, model.EngineKindNginx, base),
	}
	if _, err := f.org.AddEngineSamples(ctx, f.hostID, samples); err != nil {
		t.Fatal(err)
	}
	list, _ = f.org.EngineTargets(ctx, f.hostID)
	if len(list) != 2 || list[0].Name != "primary" || list[1].Name != "web" {
		t.Fatalf("list = %+v, want primary then web", list)
	}
	if got := list[0].Latest; got == nil || got.PostgreSQL == nil || got.PostgreSQL.ConnectionsUsed != 5 {
		t.Errorf("primary's latest = %+v, want the newer sample", got)
	}
	if got := list[1].Latest; got == nil || got.Present || got.Nginx != nil {
		t.Errorf("web's latest = %+v, want an absent sample", got)
	}
	all, err := f.org.EngineTargets(ctx, "")
	if err != nil || len(all) != 2 {
		t.Errorf("EngineTargets with no host = %d, %v; want every host's", len(all), err)
	}
}

func TestEngineSamplesSeries(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	pg, _, _ := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	at := base.Truncate(5 * time.Minute)
	samples := []model.EngineSample{
		pgSample(pg.ID, at, 2), pgSample(pg.ID, at.Add(time.Minute), 4),
		absent(pg.ID, model.EngineKindPostgreSQL, at.Add(2*time.Minute)),
	}
	if _, err := f.org.AddEngineSamples(ctx, f.hostID, samples); err != nil {
		t.Fatal(err)
	}

	t.Run("raw with no step returns each sample oldest first", func(t *testing.T) {
		got, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, 0, model.TierRaw)
		if err != nil || len(got) != 3 {
			t.Fatalf("EngineSamples = %d, %v", len(got), err)
		}
		if got[0].PostgreSQL.ConnectionsUsed != 2 || got[2].Present || got[2].PostgreSQL != nil {
			t.Errorf("series = %+v", got)
		}
	})

	t.Run("a step averages the present samples only", func(t *testing.T) {
		got, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, 5*time.Minute, model.TierRaw)
		if err != nil || len(got) != 1 {
			t.Fatalf("EngineSamples = %d, %v", len(got), err)
		}
		pgv := got[0].PostgreSQL
		if !got[0].Present || pgv == nil || pgv.ConnectionsUsed != 3 || pgv.MinConnectionsUsed != 2 ||
			pgv.MaxConnectionsUsed != 4 || pgv.ConnectionsMax != 100 {
			t.Errorf("bucket = %+v", got[0])
		}
	})

	t.Run("since bounds the series", func(t *testing.T) {
		got, _ := f.org.EngineSamples(ctx, pg.ID, at.Add(90*time.Second), 0, model.TierRaw)
		if len(got) != 1 {
			t.Errorf("since cut to %d samples, want 1", len(got))
		}
	})

	t.Run("a target of nobody's gives an empty series", func(t *testing.T) {
		got, err := f.org.EngineSamples(ctx, "ffffffff", time.Time{}, 0, model.TierRaw)
		if !errors.Is(err, store.ErrNotFound) || got != nil {
			t.Errorf("EngineSamples = %v, %v; want ErrNotFound", got, err)
		}
	})
}

// TestEngineCacheHitRatioIsAbsentNotZero holds the ratio to what a sample without one means everywhere it is read: a
// NULL in the column, skipped by every average, minimum and maximum, and a gap, not a 0, where nothing in a bucket
// had one.
func TestEngineCacheHitRatioIsAbsentNotZero(t *testing.T) {
	f := newDatabaseFixture(t)
	ctx := context.Background()
	pg, _, err := f.org.SetEngineTarget(ctx, store.EngineTargetInput{
		HostID: f.hostID, Kind: model.EngineKindPostgreSQL, Name: "primary", URL: pgURL})
	if err != nil {
		t.Fatal(err)
	}
	with := func(at time.Time, ratio *float64) model.EngineSample {
		s := pgSample(pg.ID, at, 1)
		s.PostgreSQL.CacheHitRatio = ratio
		return s
	}
	half, high := 0.5, 0.9
	mixed := hourBucket.Add(time.Hour)     // a ratio in two of three samples
	empty := hourBucket.Add(3 * time.Hour) // a ratio in none
	if _, err := f.org.AddEngineSamples(ctx, f.hostID, []model.EngineSample{
		with(mixed, nil), with(mixed.Add(time.Minute), &half), with(mixed.Add(2*time.Minute), &high),
		with(empty, nil), with(empty.Add(time.Minute), nil),
	}); err != nil {
		t.Fatal(err)
	}
	through := empty.Add(time.Hour)
	if _, err := f.org.RollupToFiveMinutes(ctx, f.hostID, through); err != nil {
		t.Fatal(err)
	}
	if _, err := f.org.RollupToHourly(ctx, f.hostID, through); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		tier model.Tier
		step time.Duration
	}{
		{"raw, bucketed", model.TierRaw, time.Hour},
		{"5 minutes", model.Tier5m, time.Hour},
		{"1 hour", model.Tier1h, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, tt.step, tt.tier)
			if err != nil || len(got) != 2 {
				t.Fatalf("EngineSamples = %d, %v; want the mixed hour and the empty one", len(got), err)
			}
			m, e := got[0].PostgreSQL, got[1].PostgreSQL
			if m.CacheHitRatio == nil || *m.CacheHitRatio < 0.69 || *m.CacheHitRatio > 0.71 {
				t.Errorf("mixed ratio = %v, want 0.7: a sample without one is not a 0 in the average", m.CacheHitRatio)
			}
			if tt.tier != model.TierRaw || tt.step > 0 {
				if m.MinCacheHitRatio == nil || *m.MinCacheHitRatio != 0.5 || m.MaxCacheHitRatio == nil ||
					*m.MaxCacheHitRatio != 0.9 {
					t.Errorf("mixed range = %v..%v, want 0.5..0.9", m.MinCacheHitRatio, m.MaxCacheHitRatio)
				}
			}
			if e.CacheHitRatio != nil || e.MinCacheHitRatio != nil || e.MaxCacheHitRatio != nil {
				t.Errorf("empty bucket = %v %v %v, want no ratio at all", e.CacheHitRatio, e.MinCacheHitRatio,
					e.MaxCacheHitRatio)
			}
		})
	}
	t.Run("raw, unbucketed", func(t *testing.T) {
		got, err := f.org.EngineSamples(ctx, pg.ID, time.Time{}, 0, model.TierRaw)
		if err != nil || len(got) != 5 || got[0].PostgreSQL.CacheHitRatio != nil || got[1].PostgreSQL.CacheHitRatio == nil {
			t.Errorf("EngineSamples = %+v, %v; want the first sample without a ratio and the second with", got, err)
		}
	})
}
