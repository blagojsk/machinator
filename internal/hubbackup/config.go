package hubbackup

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// The sixteen settings, by the environment variable that carries each.
const (
	VarSource          = "MACHINATOR_HUB_BACKUP_SOURCE"
	VarComposeFile     = "MACHINATOR_HUB_BACKUP_COMPOSE_FILE"
	VarDatabase        = "MACHINATOR_HUB_BACKUP_DATABASE"
	VarDatabaseUser    = "MACHINATOR_HUB_BACKUP_DATABASE_USER"
	VarS3Endpoint      = "MACHINATOR_HUB_BACKUP_S3_ENDPOINT"
	VarS3Region        = "MACHINATOR_HUB_BACKUP_S3_REGION"
	VarS3Bucket        = "MACHINATOR_HUB_BACKUP_S3_BUCKET"
	VarS3PathStyle     = "MACHINATOR_HUB_BACKUP_S3_PATH_STYLE"
	VarS3AccessKeyID   = "MACHINATOR_HUB_BACKUP_S3_ACCESS_KEY_ID"
	VarS3SecretKey     = "MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY"
	VarPrefix          = "MACHINATOR_HUB_BACKUP_PREFIX"
	VarKeyFile         = "MACHINATOR_HUB_BACKUP_KEY_FILE"
	VarFiles           = "MACHINATOR_HUB_BACKUP_FILES"
	VarKeep            = "MACHINATOR_HUB_BACKUP_KEEP"
	VarDir             = "MACHINATOR_HUB_BACKUP_DIR"
	VarMaxAge          = "MACHINATOR_HUB_BACKUP_MAX_AGE"
	sourceCompose      = "compose"
	sourceLocal        = "local"
	scratchDatabase    = "machinator_drill"
	minKeep            = 24 * time.Hour
	maxFileSize        = 1 << 20
	defaultPrefix      = "machinator-hub/"
	composeServiceName = "db"
)

// Default values of the settings that have one. An empty value is never a default: it is refused.
const (
	DefaultComposeFile  = "/opt/machinator/compose.yml"
	DefaultDatabase     = "machinator"
	DefaultDatabaseUser = "machinator"
	DefaultRegion       = "us-east-1"
	DefaultPrefix       = defaultPrefix
	DefaultKeyFile      = "/etc/machinator/hub-backup.key"
	DefaultKeep         = "744h"
	DefaultDir          = "/var/lib/machinator/hub-backup"
	DefaultMaxAge       = "48h"
)

var (
	identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	baseName   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Config is the hub backup settings as the operator wrote them: every value is the raw string, so a refusal can
// name the variable. Validate checks them; nothing else reads a Config that has not passed it.
type Config struct {
	Source          string
	ComposeFile     string
	Database        string
	DatabaseUser    string
	S3Endpoint      string
	S3Region        string
	S3Bucket        string
	S3PathStyle     string
	S3AccessKeyID   string
	S3SecretKey     string
	Prefix          string
	KeyFile         string
	Files           string
	Keep            string
	Dir             string
	MaxAge          string
	execPrefixTests []string // replaces the source's own prefix, so a test can reach a container it started
}

func required(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s is not set", name)
	}
	return nil
}

// Validate refuses the first setting that is unset, unknown or malformed, naming its variable, and never echoing a
// credential. It touches no file and runs no program.
func (c Config) Validate() error {
	if err := required(VarSource, c.Source); err != nil {
		return err
	}
	if c.Source != sourceCompose && c.Source != sourceLocal {
		return fmt.Errorf("%s must be %s or %s", VarSource, sourceCompose, sourceLocal)
	}
	if c.Source == sourceCompose {
		if !filepath.IsAbs(c.ComposeFile) {
			return fmt.Errorf("%s must be an absolute path", VarComposeFile)
		}
		if !identifier.MatchString(c.DatabaseUser) {
			return fmt.Errorf("%s must match %s", VarDatabaseUser, identifier)
		}
	}
	if !identifier.MatchString(c.Database) {
		return fmt.Errorf("%s must match %s", VarDatabase, identifier)
	}
	if c.Database == scratchDatabase {
		return fmt.Errorf("%s must not be %s, the drill's scratch database", VarDatabase, scratchDatabase)
	}
	if err := c.validateStore(); err != nil {
		return err
	}
	if err := c.validatePrefix(); err != nil {
		return err
	}
	if err := required(VarKeyFile, c.KeyFile); err != nil {
		return err
	}
	if _, err := c.fileList(); err != nil {
		return err
	}
	keep, err := time.ParseDuration(c.Keep)
	if err != nil {
		return fmt.Errorf("%s: %q is not a duration", VarKeep, c.Keep)
	}
	if keep < minKeep {
		return fmt.Errorf("%s must be at least %s", VarKeep, minKeep)
	}
	if !filepath.IsAbs(c.Dir) {
		return fmt.Errorf("%s must be an absolute path", VarDir)
	}
	if age, err := time.ParseDuration(c.MaxAge); err != nil || age <= 0 {
		return fmt.Errorf("%s: %q is not a positive duration", VarMaxAge, c.MaxAge)
	}
	return nil
}

func (c Config) validateStore() error {
	if err := required(VarS3Endpoint, c.S3Endpoint); err != nil {
		return err
	}
	u, err := url.Parse(c.S3Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be an http or https URL", VarS3Endpoint)
	}
	if err := required(VarS3Region, c.S3Region); err != nil {
		return err
	}
	if err := required(VarS3Bucket, c.S3Bucket); err != nil {
		return err
	}
	if c.S3PathStyle != "" && c.S3PathStyle != "0" && c.S3PathStyle != "1" {
		return fmt.Errorf("%s must be 1, 0 or empty", VarS3PathStyle)
	}
	if err := required(VarS3AccessKeyID, c.S3AccessKeyID); err != nil {
		return err
	}
	return required(VarS3SecretKey, c.S3SecretKey)
}

func (c Config) validatePrefix() error {
	p := c.Prefix
	if p == "" || !strings.HasSuffix(p, "/") || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return fmt.Errorf("%s must end in / and must not start with / or contain a double dot", VarPrefix)
	}
	return nil
}

// fileList splits the named files and refuses the ones whose key would be refused after the dump has run.
func (c Config) fileList() ([]string, error) {
	if c.Files == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var files []string
	for _, p := range strings.Split(c.Files, ",") {
		base := filepath.Base(p)
		switch {
		case !filepath.IsAbs(p):
			return nil, fmt.Errorf("%s: %q is not an absolute path", VarFiles, p)
		case !baseName.MatchString(base) || strings.Contains(base, "..") || strings.HasSuffix(base, "."):
			return nil, fmt.Errorf("%s: the base name of %q is not usable in an object key", VarFiles, p)
		case seen[base]:
			return nil, fmt.Errorf("%s: two files are named %s", VarFiles, base)
		}
		seen[base] = true
		files = append(files, p)
	}
	return files, nil
}

// FileList is the named files, in order. It is empty for an unvalidated list that is invalid.
func (c Config) FileList() []string {
	files, _ := c.fileList()
	return files
}

// KeepFor is how long a dump is kept before it is pruned.
func (c Config) KeepFor() time.Duration {
	d, _ := time.ParseDuration(c.Keep)
	return d
}

// MaxAgeFor is how old the newest dump may be at a drill.
func (c Config) MaxAgeFor() time.Duration {
	d, _ := time.ParseDuration(c.MaxAge)
	return d
}

// Storage describes the bucket to the object store client.
func (c Config) Storage() model.BackupStorage {
	return model.BackupStorage{
		Endpoint: c.S3Endpoint, Region: c.S3Region, Bucket: c.S3Bucket,
		AccessKeyID: c.S3AccessKeyID, SecretAccessKey: c.S3SecretKey, PathStyle: c.S3PathStyle == "1",
	}
}

// Passphrase reads the first line of the key file, without its line break, which is what openssl's -pass file:
// reads. A file that is missing, empty or open to group or others is refused with a message naming the path.
func (c Config) Passphrase() ([]byte, error) {
	f, err := os.Open(c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("the key file %s cannot be read: %w", c.KeyFile, errors.Unwrap(err))
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("the key file %s cannot be read: %w", c.KeyFile, errors.Unwrap(err))
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must not be readable by group or others", c.KeyFile)
	}
	raw := make([]byte, 4096)
	n, _ := f.Read(raw)
	line, _, _ := strings.Cut(string(raw[:n]), "\n")
	if line == "" {
		return nil, fmt.Errorf("the key file %s is empty", c.KeyFile)
	}
	return []byte(line), nil
}

// prefixArgv is what goes in front of PostgreSQL's own tools for the source, and whether the tool is told its role.
func (c Config) prefixArgv() []string {
	if c.execPrefixTests != nil {
		return c.execPrefixTests
	}
	if c.Source == sourceCompose {
		return []string{"docker", "compose", "-f", c.ComposeFile, "exec", "-T", composeServiceName}
	}
	return []string{"runuser", "-u", "postgres", "--"}
}

// tool builds one command: the source's prefix, the program, the role under Compose, then the rest.
func (c Config) tool(program string, role bool, rest ...string) []string {
	argv := append([]string{}, c.prefixArgv()...)
	argv = append(argv, program)
	if role && c.Source == sourceCompose {
		argv = append(argv, "-U", c.DatabaseUser)
	}
	return append(argv, rest...)
}

// countQuery is the fixed query the drill counts the restored tables with.
const countQuery = "SELECT count(*) FROM information_schema.tables " +
	"WHERE table_schema NOT IN ('pg_catalog', 'information_schema') AND table_type = 'BASE TABLE'"

// DumpArgv is the command that writes the custom-format dump of the hub's database to standard output.
func (c Config) DumpArgv() []string {
	if c.Source == sourceCompose {
		return c.tool("pg_dump", false, "-Fc", "-U", c.DatabaseUser, c.Database)
	}
	return c.tool("pg_dump", false, "-Fc", c.Database)
}

// CheckArgv is the command that lists a dump on standard input; it reads no database, so it carries no role.
func (c Config) CheckArgv() []string {
	if c.execPrefixTests != nil || c.Source == sourceCompose {
		return c.tool("pg_restore", false, "--list")
	}
	return []string{"pg_restore", "--list"}
}

// DropdbArgv drops the drill's scratch database if it is there.
func (c Config) DropdbArgv() []string {
	return c.tool("dropdb", true, "--if-exists", scratchDatabase)
}

// CreatedbArgv creates the drill's scratch database.
func (c Config) CreatedbArgv() []string {
	return c.tool("createdb", true, scratchDatabase)
}

// RestoreArgv restores a dump on standard input into the scratch database.
func (c Config) RestoreArgv() []string {
	return c.tool("pg_restore", true, "--no-owner", "--no-privileges", "-d", scratchDatabase)
}

// CountArgv counts the tables of the restored scratch database and prints the number.
func (c Config) CountArgv() []string {
	return c.tool("psql", true, "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-d", scratchDatabase, "-c", countQuery)
}
