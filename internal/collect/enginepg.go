package collect

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// envMu serialises the one place this package touches the process environment: pgconn reads every PG* variable
// while it parses, and a variable the operator set for another purpose must not steer a customer's connection.
var envMu sync.Mutex

// quoteKeyword renders one value for a keyword/value connection string. Every value is quoted and escaped, so a
// space or a keyword inside a password stays inside the password.
func quoteKeyword(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// parseURL turns a normalised postgres URL into a connection configuration that reads nothing from the machine: no
// PG* variable, no password file, no service file, no client certificate. It dials through dial and resolves no
// name itself, so the host is resolved wherever the connection is opened, and every session it opens is read-only.
func parseURL(raw string, dial func(ctx context.Context, network, address string) (net.Conn, error)) (*pgconn.Config, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.Hostname() == "" {
		return nil, errors.New("invalid url")
	}
	password, _ := u.User.Password()
	sslmode := u.Query().Get("sslmode")
	if sslmode == "" {
		sslmode = "prefer"
	}
	pairs := [][2]string{
		{"host", u.Hostname()}, {"port", u.Port()}, {"user", u.User.Username()}, {"password", password},
		{"dbname", strings.TrimPrefix(u.Path, "/")}, {"sslmode", sslmode},
		{"passfile", ""}, {"sslcert", ""}, {"sslkey", ""}, {"sslrootcert", ""},
	}
	var conninfo strings.Builder
	for i, p := range pairs {
		if i > 0 {
			conninfo.WriteByte(' ')
		}
		conninfo.WriteString(p[0] + "=" + quoteKeyword(p[1]))
	}

	envMu.Lock()
	saved := scrubPGEnv()
	cfg, err := pgconn.ParseConfig(conninfo.String())
	restoreEnv(saved)
	envMu.Unlock()
	if err != nil {
		return nil, errors.New("invalid url")
	}

	if dial == nil {
		return nil, errors.New("no network")
	}
	cfg.DialFunc = dial
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.ConnectTimeout = 0
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["application_name"] = "machinator"
	return cfg, nil
}

// scrubPGEnv unsets every PG* variable and returns what it removed. The caller holds envMu.
func scrubPGEnv() []string {
	var saved []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PG") {
			saved = append(saved, kv)
			_ = os.Unsetenv(name)
		}
	}
	return saved
}

func restoreEnv(saved []string) {
	for _, kv := range saved {
		name, value, _ := strings.Cut(kv, "=")
		_ = os.Setenv(name, value)
	}
}

// pgxQueryer reads a PostgreSQL server the operator named by URL, one connection per query.
type pgxQueryer struct {
	cfg *pgconn.Config
}

// newPgxQueryer parses raw once. Its errors say nothing of the URL.
func newPgxQueryer(raw string, dial func(ctx context.Context, network, address string) (net.Conn, error)) (Queryer, error) {
	cfg, err := parseURL(raw, dial)
	if err != nil {
		return nil, err
	}
	return pgxQueryer{cfg: cfg}, nil
}

// Query connects, runs sql once as a simple query and closes. Whatever goes wrong comes back as one fixed
// sentence: a driver's error can quote the connection string.
func (p pgxQueryer) Query(ctx context.Context, sql string) ([][]string, error) {
	conn, err := pgconn.ConnectConfig(ctx, p.cfg.Copy())
	if err != nil {
		return nil, errors.New("connect failed")
	}
	defer func() {
		closing, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(closing)
	}()
	results, err := conn.Exec(ctx, sql).ReadAll()
	if err != nil || len(results) != 1 {
		return nil, errors.New("query failed")
	}
	rows := make([][]string, 0, len(results[0].Rows))
	for _, row := range results[0].Rows {
		fields := make([]string, len(row))
		for i, v := range row {
			fields[i] = string(v)
		}
		rows = append(rows, fields)
	}
	return rows, nil
}
