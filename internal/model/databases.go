package model

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A managed database is one container on one host, run through the same
// deploy path an application is: the hub writes a one-service compose file,
// the agent brings it up, and what it holds is dumped to S3-compatible
// storage on a schedule. Restoring one is verified first -- the dump is
// restored into a scratch container of the same engine and version and asked
// whether it answers -- so "the backup is good" is something the hub has
// checked rather than something an operator hopes.

// DatabaseEngine names what a managed database runs. The four constants are
// the whole vocabulary: a fifth engine is a new constant here, the next
// migration's check, and an entry in the tables below.
type DatabaseEngine string

const (
	EnginePostgreSQL DatabaseEngine = "postgresql"
	EngineMySQL      DatabaseEngine = "mysql"
	EngineMariaDB    DatabaseEngine = "mariadb"
	EngineRedis      DatabaseEngine = "redis"
)

// DatabaseEngines is every engine, in the order a picker offers them.
var DatabaseEngines = []DatabaseEngine{EnginePostgreSQL, EngineMySQL, EngineMariaDB, EngineRedis}

// engineDefaults is everything that differs between the engines and nothing
// that does not: the repository and tag a database runs, the port it listens
// on, and the user a connection URL names. One table rather than a switch per
// question, so adding an engine is one row and the compiler finds the rest.
var engineDefaults = map[DatabaseEngine]struct {
	repository string
	version    string
	port       int
	user       string // "" for an engine whose credential is a password alone
	dataDir    string
	scheme     string // the connection URL's scheme, which is not always the engine's name
}{
	EnginePostgreSQL: {repository: "postgres", version: "18-alpine", port: 5432,
		dataDir: "/var/lib/postgresql", scheme: "postgresql"},
	EngineMySQL: {repository: "mysql", version: "8", port: 3306, user: "root",
		dataDir: "/var/lib/mysql", scheme: "mysql"},
	EngineMariaDB: {repository: "mariadb", version: "11.8", port: 3306, user: "root",
		dataDir: "/var/lib/mysql", scheme: "mysql"},
	EngineRedis: {repository: "redis", version: "7-alpine", port: 6379,
		dataDir: "/data", scheme: "redis"},
}

// RedisDumpFile is the snapshot Redis loads at start and the file a restore
// puts back. It is the image's own default, named here because two packages
// have to agree on it: the compose file the hub writes and the archive the
// agent copies in.
const RedisDumpFile = "dump.rdb"

// RedisPasswordVariable is the variable of a Redis container's environment that [RedisStartScript] reads the
// password from.
const RedisPasswordVariable = "MACHINATOR_REDIS_PASSWORD"

// RedisStartScript is what a Redis container, managed or scratch, runs with `sh -c`: it writes the password into a
// configuration file and hands over to the image's own entrypoint, which drops to the redis user. The umask is the
// script's because the file has to be readable by that user and a runtime's default may be 077. It holds no value.
func RedisStartScript() string {
	return `umask 022; printf "requirepass \"%s\"\n" "$` + RedisPasswordVariable + `" > /tmp/redis.conf && ` +
		`exec docker-entrypoint.sh redis-server /tmp/redis.conf --dir ` + EngineRedis.DataDir() +
		` --dbfilename ` + RedisDumpFile
}

// ValidRedisPassword reports whether a Redis password can be written to the start script's configuration file
// without changing it.
func ValidRedisPassword(password string) bool {
	return !strings.ContainsAny(password, "\"\\\n\r")
}

// Valid reports whether e is one of the known engines.
func (e DatabaseEngine) Valid() bool {
	_, ok := engineDefaults[e]
	return ok
}

// DefaultVersion is the image tag a database of this engine runs when none
// was asked for.
func (e DatabaseEngine) DefaultVersion() string { return engineDefaults[e].version }

// Port is the port the engine listens on inside its container.
func (e DatabaseEngine) Port() int { return engineDefaults[e].port }

// DataDir is where the engine keeps its data inside its container: the volume
// a database is given, and the directory a Redis snapshot is copied back into.
//
// PostgreSQL's is the parent of PGDATA and not PGDATA itself. The official
// image from 18 on puts the cluster in a version-named subdirectory so that
// `pg_upgrade --link` can see both across one mount, and refuses to start on a
// volume mounted at the old `/var/lib/postgresql/data`.
func (e DatabaseEngine) DataDir() string { return engineDefaults[e].dataDir }

// Image is the image reference a database of this engine and version runs.
func (e DatabaseEngine) Image(version string) string {
	if version == "" {
		version = e.DefaultVersion()
	}
	return engineDefaults[e].repository + ":" + version
}

// DatabaseStatus is where a managed database has got to. Creating until the
// host has brought it up, running once it has, failed when it could not be,
// and stopped for one an operator has taken down.
type DatabaseStatus string

const (
	DatabaseCreating DatabaseStatus = "creating"
	DatabaseRunning  DatabaseStatus = "running"
	DatabaseStopped  DatabaseStatus = "stopped"
	DatabaseFailed   DatabaseStatus = "failed"
)

// Valid reports whether s is one of the four statuses.
func (s DatabaseStatus) Valid() bool {
	switch s {
	case DatabaseCreating, DatabaseRunning, DatabaseStopped, DatabaseFailed:
		return true
	}
	return false
}

// Database is one managed database: an engine on one host, inside one
// environment. Its password is never in this record -- it is sealed in the
// store and comes out only in the connection URL, which is shown once when
// the database is created and again only to an operator who asks for it.
type Database struct {
	ID            string         `json:"id"` // eight hex characters
	OrgID         string         `json:"org_id"`
	ProjectID     string         `json:"project_id"`
	EnvironmentID string         `json:"environment_id"`
	HostID        string         `json:"host_id"`
	Name          string         `json:"name"` // unique inside the environment
	Engine        DatabaseEngine `json:"engine"`
	Version       string         `json:"version"`
	// PublicPort is the port the engine is published on the host, or 0 for a
	// database reachable only from that host -- the same way Check's
	// ExpectStatus 0 means "any 2xx" rather than carrying a pointer to say
	// the field is absent.
	PublicPort int            `json:"public_port,omitempty"`
	Status     DatabaseStatus `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
}

// The shape a database's name has: lower case, because it becomes part of a
// compose project name, and no hyphen, because it also becomes part of the
// DATABASE_URL_<NAME> an application reads. What is left is valid as an
// identifier in every one of the three engines.
var databaseNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// ValidDatabaseName reports whether s can name a managed database. Reject
// before use; do not sanitise.
func ValidDatabaseName(s string) bool { return databaseNamePattern.MatchString(s) }

// An image tag reaches `docker compose` inside a generated compose file and
// a scratch container's `docker run` as an argument of its own. Nothing here
// can be mistaken for a flag or for a second image reference.
var databaseVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidDatabaseVersion reports whether s is an image tag a database may run.
func ValidDatabaseVersion(s string) bool { return databaseVersionPattern.MatchString(s) }

// DatabaseContainer is what the container of one managed database is called
// on its host. It is written into the generated compose file rather than
// left to docker compose's own naming, so the hub can name the container a
// backup execs into without knowing which compose version brought it up.
func DatabaseContainer(id string) string { return databaseContainerPrefix + id }

const databaseContainerPrefix = "machinator-db-"

// DatabaseService is the one service of a managed database's compose file.
const DatabaseService = "db"

var databaseIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// DatabaseIDFromContainer is the inverse of [DatabaseContainer]: the id in `machinator-db-` followed by exactly
// eight lower-case hex characters, and nothing for any other name.
func DatabaseIDFromContainer(name string) (string, bool) {
	id, ok := strings.CutPrefix(name, databaseContainerPrefix)
	if !ok || !databaseIDPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

// verifyContainerPrefix names the scratch container a verified restore brings
// up and takes away again inside one command.
const verifyContainerPrefix = "machinator-verify-"

// VerifyContainer is the scratch container one database's restore is verified
// in: created, restored into, asked whether it answers, and removed, all
// inside one command.
func VerifyContainer(id string) string { return verifyContainerPrefix + id }

// IsVerifyContainer reports whether a container on a host is one of those.
//
// The hub asks because its ingest must not diff one: a container that appears
// and disappears between two reports is `container_exited` and an alert that
// nothing can ever resolve, and a verification would leave one behind every
// time it ran.
func IsVerifyContainer(name string) bool { return strings.HasPrefix(name, verifyContainerPrefix) }

// DatabaseVolume is the named volume one managed database keeps its data in.
// Named explicitly for the same reason the container is: it survives the
// stack being brought down and back up, and an operator can find it.
func DatabaseVolume(id string) string { return "machinator-db-" + id + "-data" }

// DatabaseVariable is the environment variable an application in the same
// environment reads a database's connection URL from.
func DatabaseVariable(name string) string {
	return "DATABASE_URL_" + upperASCII(name)
}

// upperASCII upper-cases a database name. Not strings.ToUpper: a database
// name is ASCII by [ValidDatabaseName], and a locale-aware fold has no
// business deciding what an environment variable is called.
func upperASCII(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

// DatabaseURL is how something connects to a database: the engine's scheme,
// the credential it was created with, and the address it answers on.
//
// The password is escaped rather than concatenated. The hub generates it as
// hex and nothing else ever sets one, so there is nothing to escape today --
// which is exactly when a URL builder is written correctly, and not after a
// password with an "@" in it has been handed to a driver.
func DatabaseURL(engine DatabaseEngine, name, password, host string, port int) string {
	if port <= 0 {
		port = engine.Port()
	}
	user := engineDefaults[engine].user
	if engine == EnginePostgreSQL {
		// PostgreSQL's superuser is the one the database was created for;
		// MySQL's is root, and Redis has no user at all -- for it,
		// UserPassword renders the ":password@" a client expects.
		user = name
	}
	u := url.URL{
		Scheme: engineDefaults[engine].scheme,
		User:   url.UserPassword(user, password),
		Host:   host + ":" + strconv.Itoa(port),
	}
	switch engine {
	case EnginePostgreSQL:
		u.Path = "/" + name
		u.RawQuery = "sslmode=disable"
	case EngineMySQL, EngineMariaDB:
		u.Path = "/" + name
	}
	return u.String()
}

// StorageTarget is an S3-compatible bucket the hub writes backups to. The
// secret access key is not in this record: it is sealed in the store, and
// travels only inside the command that needs it.
type StorageTarget struct {
	ID          string `json:"id"` // eight hex characters
	OrgID       string `json:"org_id"`
	Name        string `json:"name"`     // unique inside the organization
	Endpoint    string `json:"endpoint"` // e.g. https://s3.eu-central-1.amazonaws.com
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	AccessKeyID string `json:"access_key_id"`
	// PathStyle addresses the bucket as a path under the endpoint rather than
	// as a subdomain of it, which is what every self-hosted S3-compatible
	// server wants and what a bucket name with a dot in it needs.
	PathStyle bool      `json:"path_style"`
	CreatedAt time.Time `json:"created_at"`
}

// BackupSchedule is when a database is dumped and how many dumps are kept.
// The hub's own ticker is the only thing that ever deletes one, at the target
// and in the table alike.
type BackupSchedule struct {
	ID         string    `json:"id"`
	OrgID      string    `json:"org_id"`
	DatabaseID string    `json:"database_id"`
	EveryHours int       `json:"every_hours"`
	AtMinute   int       `json:"at_minute"` // the minute of the hour a backup should land on
	Keep       int       `json:"keep"`      // how many succeeded backups survive the prune
	TargetID   string    `json:"target_id"`
	LastRun    time.Time `json:"last_run"` // the zero time if it has never run
}

// Due reports whether a schedule should run now. A schedule that has never
// run is due at once; after that it waits EveryHours and lands on the minute
// it names -- or, if the hub missed that minute, as soon as an hour has gone
// by, rather than waiting a whole day for the minute to come round again.
func (s BackupSchedule) Due(now time.Time) bool {
	if s.LastRun.IsZero() {
		return true
	}
	earliest := s.LastRun.Add(time.Duration(s.EveryHours) * time.Hour)
	if now.Before(earliest) {
		return false
	}
	return now.Minute() == s.AtMinute || !now.Before(earliest.Add(time.Hour))
}

// BackupStatus is where one backup has got to. Running while the host has it,
// then one of the two ends -- and verified, which is succeeded plus the hub
// having restored it into a scratch container and watched it answer.
type BackupStatus string

const (
	BackupRunning   BackupStatus = "running"
	BackupSucceeded BackupStatus = "succeeded"
	BackupFailed    BackupStatus = "failed"
	BackupVerified  BackupStatus = "verified"
)

// Valid reports whether s is one of the four statuses.
func (s BackupStatus) Valid() bool {
	switch s {
	case BackupRunning, BackupSucceeded, BackupFailed, BackupVerified:
		return true
	}
	return false
}

// Restorable reports whether a backup is one there is any point restoring: it
// finished, and the object is at the target.
func (s BackupStatus) Restorable() bool {
	return s == BackupSucceeded || s == BackupVerified
}

// Backup is one dump of one database at one moment: where it was written,
// how big it was, and what the host printed while making it.
type Backup struct {
	ID         string       `json:"id"` // eight hex characters
	OrgID      string       `json:"org_id"`
	DatabaseID string       `json:"database_id"`
	TargetID   string       `json:"target_id"`
	Key        string       `json:"key"` // the object key inside the target's bucket
	SizeBytes  int64        `json:"size_bytes"`
	Status     BackupStatus `json:"status"`
	Log        string       `json:"log"`
	StartedAt  time.Time    `json:"started_at"`
	FinishedAt time.Time    `json:"finished_at"`
	Actor      string       `json:"actor"` // the token, the user, or "schedule"
}

// BackupKey is where one dump is written inside a target's bucket. The
// organization and the database are in the path so one bucket can hold a
// whole hub, and the timestamp is the object's own name so a listing reads
// in order.
func BackupKey(orgID, databaseID string, at time.Time) string {
	return fmt.Sprintf("machinator/%s/%s/%s.dump.gz", orgID, databaseID, at.UTC().Format("20060102T150405Z"))
}

// BackupStorage is a storage target as a command carries it to a host: the
// target's own fields and the secret access key in clear.
//
// In clear because it has to be: the agent signs its own request to the
// object store, and nothing on a host can open a ciphertext the hub sealed --
// exactly as an application's variables travel in clear to become its .env.
// The channel is the agent's own authenticated long-poll to the hub, over the
// TLS the reverse proxy terminates.
type BackupStorage struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	PathStyle       bool   `json:"path_style"`
}

// BackupSpec is what the two backup kinds carry: which container to dump or
// restore, the credential to do it with, and the object to write or read.
type BackupSpec struct {
	DatabaseID string         `json:"database_id"`
	Engine     DatabaseEngine `json:"engine"`
	Version    string         `json:"version"`
	Container  string         `json:"container"` // the running database's container on this host
	Name       string         `json:"name"`      // the database inside the engine
	Password   string         `json:"password"`
	Key        string         `json:"key"`
	// Verify makes a restore stop after the scratch container has answered,
	// leaving the real database untouched. A restore with it false does the
	// same scratch run first and only then puts the dump back.
	Verify  bool          `json:"verify,omitempty"`
	Storage BackupStorage `json:"storage"`
}
