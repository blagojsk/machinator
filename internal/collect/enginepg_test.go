package collect

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// hostileEnv is every PG* variable pgconn reads, each set to something that would change the connection.
var hostileEnv = []string{
	"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGPASSFILE", "PGSERVICE", "PGSERVICEFILE",
	"PGSSLMODE", "PGSSLCERT", "PGSSLKEY", "PGSSLROOTCERT", "PGSSLPASSWORD", "PGOPTIONS", "PGAPPNAME",
	"PGCONNECT_TIMEOUT", "PGTARGETSESSIONATTRS", "PGTZ", "PGMINPROTOCOLVERSION", "PGMAXPROTOCOLVERSION",
}

func noDial(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }

func TestParseURL(t *testing.T) {
	mk := func(user, password, host, query string) string {
		u := url.URL{Scheme: "postgres", User: url.UserPassword(user, password), Host: host, Path: "/" + user}
		u.RawQuery = query
		return u.String()
	}
	tests := []struct {
		name                 string
		raw                  string
		user, password, host string
		port                 uint16
		database             string
		tls, fallback        bool
	}{
		{"plain with sslmode disable", mk("app", "pw", "db.internal:5433", "sslmode=disable"),
			"app", "pw", "db.internal", 5433, "app", false, false},
		{"require has tls and no fallback", mk("app", "pw", "db.internal:5432", "sslmode=require"),
			"app", "pw", "db.internal", 5432, "app", true, false},
		{"prefer has tls and a plain fallback", mk("app", "pw", "10.0.0.5:5432", "sslmode=prefer"),
			"app", "pw", "10.0.0.5", 5432, "app", true, true},
		{"a password with a space and a service key stays a password",
			mk("app", "p w service=x host=evil.example", "db.internal:5432", "sslmode=disable"),
			"app", "p w service=x host=evil.example", "db.internal", 5432, "app", false, false},
		{"a password with quotes and backslashes", mk("app", `a'b\c' dbname=other`, "db.internal:5432", "sslmode=disable"),
			"app", `a'b\c' dbname=other`, "db.internal", 5432, "app", false, false},
		{"an ipv6 host", mk("app", "pw", "[::1]:5432", "sslmode=disable"),
			"app", "pw", "::1", 5432, "app", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parseURL(tt.raw, noDial)
			if err != nil {
				t.Fatalf("parseURL: %v", err)
			}
			if cfg.User != tt.user || cfg.Password != tt.password || cfg.Host != tt.host || cfg.Port != tt.port ||
				cfg.Database != tt.database {
				t.Errorf("config = %q %q %q %d %q", cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)
			}
			if (cfg.TLSConfig != nil) != tt.tls || (len(cfg.Fallbacks) > 0) != tt.fallback {
				t.Errorf("tls %v fallbacks %d, want tls %v fallback %v", cfg.TLSConfig != nil, len(cfg.Fallbacks), tt.tls,
					tt.fallback)
			}
			if cfg.RuntimeParams["default_transaction_read_only"] != "on" {
				t.Errorf("runtime params = %v, want a read-only session", cfg.RuntimeParams)
			}
			if cfg.DialFunc == nil || cfg.LookupFunc == nil {
				t.Fatal("dial or lookup is not injected")
			}
			addrs, err := cfg.LookupFunc(context.Background(), cfg.Host)
			if err != nil || !slices.Equal(addrs, []string{cfg.Host}) {
				t.Errorf("lookup = %v, %v; want the host unchanged", addrs, err)
			}
			if len(cfg.RuntimeParams) != 2 {
				t.Errorf("runtime params = %v, want only the two the collector sets", cfg.RuntimeParams)
			}
		})
	}

	t.Run("nothing the environment or the home directory holds reaches the config", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".postgresql"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{".pgpass", ".pg_service.conf", ".postgresql/postgresql.crt",
			".postgresql/postgresql.key", ".postgresql/root.crt"} {
			if err := os.WriteFile(filepath.Join(home, f), []byte("garbage"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("HOME", home)
		before := map[string]string{}
		for _, name := range hostileEnv {
			t.Setenv(name, "hostile-"+strings.ToLower(name))
			before[name] = "hostile-" + strings.ToLower(name)
		}
		t.Setenv("PGPORT", "1")
		before["PGPORT"] = "1"
		cfg, err := parseURL(mk("app", "pw", "db.internal:5432", "sslmode=require"), noDial)
		if err != nil {
			t.Fatalf("parseURL: %v", err)
		}
		if cfg.Host != "db.internal" || cfg.Port != 5432 || cfg.User != "app" || cfg.Password != "pw" ||
			cfg.Database != "app" {
			t.Errorf("config = %q %d %q %q %q, the environment leaked in", cfg.Host, cfg.Port, cfg.User, cfg.Password,
				cfg.Database)
		}
		if cfg.TLSConfig == nil || len(cfg.TLSConfig.Certificates) != 0 || cfg.TLSConfig.RootCAs != nil {
			t.Errorf("tls = %+v, a certificate or root from the home directory leaked in", cfg.TLSConfig)
		}
		if len(cfg.RuntimeParams) != 2 {
			t.Errorf("runtime params = %v", cfg.RuntimeParams)
		}
		for name, want := range before {
			if got := os.Getenv(name); got != want {
				t.Errorf("%s = %q after the call, want it restored to %q", name, got, want)
			}
		}
	})

	t.Run("a refusal never carries the URL", func(t *testing.T) {
		for _, raw := range []string{"", "postgres://", "::::", "postgres://app:secret-pw@/x"} {
			_, err := parseURL(raw, noDial)
			if err == nil {
				t.Errorf("parseURL(%q) succeeded", raw)
				continue
			}
			if strings.Contains(err.Error(), "secret-pw") {
				t.Errorf("error %q carries the password", err)
			}
		}
	})

	t.Run("no dial is an error", func(t *testing.T) {
		if _, err := parseURL(mk("app", "pw", "db:5432", "sslmode=disable"), nil); err == nil {
			t.Error("a nil dial was accepted")
		}
	})

	t.Run("concurrent parses leave the environment as they found it", func(t *testing.T) {
		t.Setenv("PGHOST", "evil.example")
		done := make(chan struct{})
		for range 8 {
			go func() {
				defer func() { done <- struct{}{} }()
				for range 20 {
					cfg, err := parseURL(mk("app", "pw", "db:5432", "sslmode=disable"), noDial)
					if err != nil || cfg.Host != "db" {
						t.Errorf("parse = %v, %v", cfg, err)
					}
				}
			}()
		}
		for range 8 {
			<-done
		}
		if got := os.Getenv("PGHOST"); got != "evil.example" {
			t.Errorf("PGHOST = %q after, want it restored", got)
		}
	})
}

// TestPgxQueryerAgainstServer runs the collector's statement against a real server when the store tests' database
// is available, and holds the session to read-only.
func TestPgxQueryerAgainstServer(t *testing.T) {
	raw := os.Getenv("MACHINATOR_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("MACHINATOR_TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	target := url.URL{Scheme: "postgres", User: u.User, Host: u.Host, Path: u.Path, RawQuery: "sslmode=disable"}
	var d net.Dialer
	q, err := newPgxQueryer(target.String(), d.DialContext)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := q.Query(context.Background(), postgreSQLQuery)
	if err != nil || len(rows) != 1 || len(rows[0]) != 10 {
		t.Fatalf("collector statement: rows %v, err %v", rows, err)
	}
	sample, _, err := collectPostgreSQL(context.Background(), q, nil)
	if err != nil || sample.ConnectionsMax == 0 || sample.DatabaseBytes == 0 {
		t.Errorf("sample = %+v, %v", sample, err)
	}
	// One statement reads one snapshot of pg_stat_activity, so other tests' sessions coming and going on the shared
	// server cannot move the counts between them.
	snapshot := "WITH c(used, a, b, d, e, f, g, h, i, j) AS (" + postgreSQLQuery + ") SELECT used, " +
		"(SELECT count(*) FROM pg_stat_activity), " +
		"(SELECT count(*) FROM pg_stat_activity WHERE backend_type <> 'client backend') FROM c"
	out, err := q.Query(context.Background(), snapshot)
	if err != nil || len(out) != 1 || len(out[0]) != 3 {
		t.Fatalf("snapshot: %v, %v", out, err)
	}
	var n [3]int64
	for i := range n {
		if n[i], err = strconv.ParseInt(out[0][i], 10, 64); err != nil {
			t.Fatal(err)
		}
	}
	if used, total, background := n[0], n[1], n[2]; background == 0 || used != total-background {
		t.Errorf("connections_used = %d with %d sessions of which %d background: a background process holds no "+
			"max_connections slot and is not a connection", used, total, background)
	}
	if _, err := q.Query(context.Background(), "CREATE TABLE engine_readonly_probe (a int)"); err == nil {
		t.Error("a write succeeded on a session that should be read-only")
	}
}
