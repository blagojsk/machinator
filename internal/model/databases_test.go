package model

import (
	"strings"
	"testing"
	"time"
)

func TestDatabaseEngine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		engine  DatabaseEngine
		valid   bool
		image   string
		port    int
		dataDir string
	}{
		{engine: EnginePostgreSQL, valid: true, image: "postgres:18-alpine", port: 5432,
			dataDir: "/var/lib/postgresql"},
		{engine: EngineMySQL, valid: true, image: "mysql:8", port: 3306, dataDir: "/var/lib/mysql"},
		{engine: EngineMariaDB, valid: true, image: "mariadb:11.8", port: 3306, dataDir: "/var/lib/mysql"},
		{engine: EngineRedis, valid: true, image: "redis:7-alpine", port: 6379, dataDir: "/data"},
		{engine: "mongodb", valid: false},
		{engine: "keydb", valid: false},
		{engine: "dragonfly", valid: false},
		{engine: "clickhouse", valid: false},
		{engine: "postgres", valid: false},
		{engine: "", valid: false},
	}
	for _, tc := range tests {
		t.Run(string(tc.engine), func(t *testing.T) {
			t.Parallel()
			if got := tc.engine.Valid(); got != tc.valid {
				t.Fatalf("Valid() = %v, want %v", got, tc.valid)
			}
			if !tc.valid {
				return
			}
			if got := tc.engine.Image(""); got != tc.image {
				t.Errorf("Image(\"\") = %q, want %q", got, tc.image)
			}
			if got := tc.engine.Image("16"); got != strings.Split(tc.image, ":")[0]+":16" {
				t.Errorf("Image(\"16\") = %q", got)
			}
			if got := tc.engine.Port(); got != tc.port {
				t.Errorf("Port() = %d, want %d", got, tc.port)
			}
			if got := tc.engine.DataDir(); got != tc.dataDir {
				t.Errorf("DataDir() = %q, want %q", got, tc.dataDir)
			}
		})
	}
}

func TestValidDatabaseName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		want bool
	}{
		{name: "orders", want: true},
		{name: "orders_2", want: true},
		{name: "a", want: true},
		{name: "Orders", want: false},    // upper case would not survive a compose project name
		{name: "orders-eu", want: false}, // a hyphen would make DATABASE_URL_ORDERS-EU
		{name: "2orders", want: false},   // an identifier does not start with a digit
		{name: "", want: false},
		{name: "orders;drop", want: false},
		{name: strings.Repeat("a", 32), want: false},
		{name: strings.Repeat("a", 31), want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ValidDatabaseName(tc.name); got != tc.want {
				t.Errorf("ValidDatabaseName(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestValidDatabaseVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		version string
		want    bool
	}{
		{version: "18-alpine", want: true},
		{version: "8", want: true},
		{version: "16.2", want: true},
		{version: "-latest", want: false}, // would be read as a flag
		{version: "16 --rm", want: false},
		{version: "postgres:16", want: false}, // a tag, not a reference
		{version: "", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			if got := ValidDatabaseVersion(tc.version); got != tc.want {
				t.Errorf("ValidDatabaseVersion(%q) = %v, want %v", tc.version, got, tc.want)
			}
		})
	}
}

func TestDatabaseURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		engine DatabaseEngine
		port   int
		want   string
	}{
		{
			name:   "postgresql on its own port",
			engine: EnginePostgreSQL,
			want:   "postgresql://orders:pw@db-1:5432/orders?sslmode=disable",
		},
		{
			name:   "postgresql published elsewhere",
			engine: EnginePostgreSQL,
			port:   5433,
			want:   "postgresql://orders:pw@db-1:5433/orders?sslmode=disable",
		},
		{
			name:   "mysql connects as root",
			engine: EngineMySQL,
			want:   "mysql://root:pw@db-1:3306/orders",
		},
		{
			name:   "mariadb answers as mysql",
			engine: EngineMariaDB,
			want:   "mysql://root:pw@db-1:3306/orders",
		},
		{
			name:   "mariadb published elsewhere",
			engine: EngineMariaDB,
			port:   3307,
			want:   "mysql://root:pw@db-1:3307/orders",
		},
		{
			name:   "redis has no user",
			engine: EngineRedis,
			want:   "redis://:pw@db-1:6379",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DatabaseURL(tc.engine, "orders", "pw", "db-1", tc.port); got != tc.want {
				t.Errorf("DatabaseURL = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDatabaseURLEscapesThePassword covers the case the hub does not produce
// today -- it generates hex -- and would be a silently broken URL the day
// anything else set a password.
func TestDatabaseURLEscapesThePassword(t *testing.T) {
	t.Parallel()
	got := DatabaseURL(EnginePostgreSQL, "orders", "p@ss:w/rd", "db-1", 0)
	if strings.Contains(got, "p@ss") {
		t.Errorf("the password reached the URL unescaped: %s", got)
	}
	if !strings.Contains(got, "p%40ss%3Aw%2Frd") {
		t.Errorf("the password is not escaped as expected: %s", got)
	}
}

func TestDatabaseNames(t *testing.T) {
	t.Parallel()
	if got := DatabaseContainer("0a1b2c3d"); got != "machinator-db-0a1b2c3d" {
		t.Errorf("DatabaseContainer = %q", got)
	}
	if !ValidName(DatabaseContainer("0a1b2c3d")) {
		t.Error("a container name has to pass ValidName: it is a command's target")
	}
	if got := DatabaseVolume("0a1b2c3d"); got != "machinator-db-0a1b2c3d-data" {
		t.Errorf("DatabaseVolume = %q", got)
	}
	if got := DatabaseVariable("orders_eu"); got != "DATABASE_URL_ORDERS_EU" {
		t.Errorf("DatabaseVariable = %q", got)
	}
	if !ValidVariableName(DatabaseVariable("orders_eu")) {
		t.Error("a database's variable has to be a variable name")
	}
}

func TestBackupKey(t *testing.T) {
	t.Parallel()
	at := time.Date(2025, 1, 2, 3, 4, 5, 0, time.FixedZone("CET", 3600))
	const want = "machinator/00000000/0a1b2c3d/20250102T020405Z.dump.gz"
	if got := BackupKey("00000000", "0a1b2c3d", at); got != want {
		t.Errorf("BackupKey = %q, want %q", got, want)
	}
}

func TestBackupScheduleDue(t *testing.T) {
	t.Parallel()
	now := time.Date(2025, 1, 2, 3, 30, 0, 0, time.UTC)
	tests := []struct {
		name     string
		schedule BackupSchedule
		want     bool
	}{
		{
			name:     "never run",
			schedule: BackupSchedule{EveryHours: 24, AtMinute: 30},
			want:     true,
		},
		{
			name:     "not yet time",
			schedule: BackupSchedule{EveryHours: 24, AtMinute: 30, LastRun: now.Add(-2 * time.Hour)},
			want:     false,
		},
		{
			name:     "due and on the minute",
			schedule: BackupSchedule{EveryHours: 24, AtMinute: 30, LastRun: now.Add(-24 * time.Hour)},
			want:     true,
		},
		{
			name:     "due but the wrong minute",
			schedule: BackupSchedule{EveryHours: 24, AtMinute: 0, LastRun: now.Add(-24 * time.Hour)},
			want:     false,
		},
		{
			name:     "the minute was missed by more than an hour",
			schedule: BackupSchedule{EveryHours: 24, AtMinute: 0, LastRun: now.Add(-26 * time.Hour)},
			want:     true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.schedule.Due(now); got != tc.want {
				t.Errorf("Due(%s) = %v, want %v", now.Format(time.RFC3339), got, tc.want)
			}
		})
	}
}

func TestBackupStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status     BackupStatus
		valid      bool
		restorable bool
	}{
		{status: BackupRunning, valid: true},
		{status: BackupSucceeded, valid: true, restorable: true},
		{status: BackupVerified, valid: true, restorable: true},
		{status: BackupFailed, valid: true},
		{status: "done", valid: false},
	}
	for _, tc := range tests {
		t.Run(string(tc.status), func(t *testing.T) {
			t.Parallel()
			if got := tc.status.Valid(); got != tc.valid {
				t.Errorf("Valid() = %v, want %v", got, tc.valid)
			}
			if got := tc.status.Restorable(); got != tc.restorable {
				t.Errorf("Restorable() = %v, want %v", got, tc.restorable)
			}
		})
	}
}

func TestDatabaseStatusValid(t *testing.T) {
	t.Parallel()
	for _, status := range []DatabaseStatus{DatabaseCreating, DatabaseRunning, DatabaseStopped, DatabaseFailed} {
		if !status.Valid() {
			t.Errorf("%q should be a status", status)
		}
	}
	if DatabaseStatus("gone").Valid() {
		t.Error(`"gone" should not be a status`)
	}
}

func TestBackupCommandKinds(t *testing.T) {
	t.Parallel()
	for _, kind := range []CommandKind{BackupDatabase, RestoreDatabase, SaveDatabase, RemoveDatabase} {
		if !kind.Valid() {
			t.Errorf("%q should be a command kind", kind)
		}
	}
}

func TestDatabaseIDFromContainer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		wantID string
		ok     bool
	}{
		{name: DatabaseContainer("0a1b2c3d"), wantID: "0a1b2c3d", ok: true},
		{name: "nginx"},
		{name: "machinator-db-"},
		{name: "machinator-db-0a1b2c3d-data"},
		{name: "machinator-db-0A1B2C3D"},
		{name: "machinator-db-../../etc"},
		{name: "machinator-verify-0a1b2c3d"},
		{name: "machinator-db-0a1b2c3d4"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id, ok := DatabaseIDFromContainer(tc.name)
			if id != tc.wantID || ok != tc.ok {
				t.Errorf("DatabaseIDFromContainer(%q) = %q, %v", tc.name, id, ok)
			}
		})
	}
}
