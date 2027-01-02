package cli

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/backup"
	"github.com/blagojsk/machinator/v2/internal/collect"
	"github.com/blagojsk/machinator/v2/internal/hubbackup"
)

// hubBackupRunner starts PostgreSQL's own tools for the three hub backup commands; a test replaces it.
var hubBackupRunner backup.Runner = collect.ExecRunner{}

// hubBackupFlags registers the settings of the hub backup commands over their environment variables. The two
// credentials are read from the environment alone, so neither is ever on a command line.
func hubBackupFlags(fs *flag.FlagSet) *hubbackup.Config {
	c := &hubbackup.Config{
		S3AccessKeyID: envOr(hubbackup.VarS3AccessKeyID, ""),
		S3SecretKey:   envOr(hubbackup.VarS3SecretKey, ""),
	}
	str := func(p *string, name, variable, def, usage string) {
		fs.StringVar(p, name, envOr(variable, def), usage+" ("+variable+")")
	}
	str(&c.Source, "source", hubbackup.VarSource, "", "where PostgreSQL runs: compose or local")
	str(&c.ComposeFile, "compose-file", hubbackup.VarComposeFile, hubbackup.DefaultComposeFile,
		"the hub's compose file, for source compose")
	str(&c.Database, "database", hubbackup.VarDatabase, hubbackup.DefaultDatabase, "the hub's database")
	str(&c.DatabaseUser, "database-user", hubbackup.VarDatabaseUser, hubbackup.DefaultDatabaseUser,
		"the role pg_dump connects as, for source compose")
	str(&c.S3Endpoint, "s3-endpoint", hubbackup.VarS3Endpoint, "", "the object store's URL")
	str(&c.S3Region, "s3-region", hubbackup.VarS3Region, hubbackup.DefaultRegion, "the region requests are signed for")
	str(&c.S3Bucket, "s3-bucket", hubbackup.VarS3Bucket, "", "the bucket")
	str(&c.S3PathStyle, "s3-path-style", hubbackup.VarS3PathStyle, "", "1 to address the bucket in the path")
	str(&c.Prefix, "prefix", hubbackup.VarPrefix, hubbackup.DefaultPrefix, "the prefix every object is under")
	str(&c.KeyFile, "key-file", hubbackup.VarKeyFile, hubbackup.DefaultKeyFile, "the file holding the passphrase")
	str(&c.Files, "files", hubbackup.VarFiles, "", "comma-separated absolute paths uploaded beside each dump")
	str(&c.Keep, "keep", hubbackup.VarKeep, hubbackup.DefaultKeep, "how long objects are kept before they are pruned")
	str(&c.Dir, "dir", hubbackup.VarDir, hubbackup.DefaultDir, "where the encrypted dump is spooled")
	str(&c.MaxAge, "max-age", hubbackup.VarMaxAge, hubbackup.DefaultMaxAge,
		"restore-drill: how old the newest dump may be")
	return c
}

// hubCommands parses the flags every hub backup command shares and builds what it runs with. extra registers the
// command's own flags before parsing.
func hubCommands(e env, name string, args []string, extra func(*flag.FlagSet)) (*hubbackup.Commands, error) {
	fs := newFlagSet(e.stderr, name, "[flags]")
	cfg := hubBackupFlags(fs)
	if extra != nil {
		extra(fs)
	}
	rest, err := parseArgs(fs, args)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, usagef(fs.Usage, "%s takes flags only", name)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &hubbackup.Commands{
		Config: *cfg, Runner: hubBackupRunner, Client: backup.NewClient(nil, nil), Now: time.Now,
		Version: version, Random: rand.Reader, Stdout: e.stdout, Stderr: e.stderr,
	}, nil
}

// runHubBackup is `machinator hub backup`: dump, encrypt, check, upload and prune, on the hub's own host.
func runHubBackup(ctx context.Context, e env, args []string) error {
	c, err := hubCommands(e, "hub backup", args, nil)
	if err != nil {
		return err
	}
	if err := c.Backup(ctx); err != nil {
		return fmt.Errorf("hub backup: %w", err)
	}
	return nil
}

// runHubRestore is `machinator hub restore`: one dump, or one file, decrypted onto standard output.
func runHubRestore(ctx context.Context, e env, args []string) error {
	var key, file string
	c, err := hubCommands(e, "hub restore", args, func(fs *flag.FlagSet) {
		fs.StringVar(&key, "key", "", "the object key of the dump; empty means the newest")
		fs.StringVar(&file, "file", "", "the base name of a backed up file to write instead of the dump")
	})
	if err != nil {
		return err
	}
	if err := c.Restore(ctx, key, file, e.stdout); err != nil {
		return fmt.Errorf("hub restore: %w", err)
	}
	return nil
}

// runHubRestoreDrill is `machinator hub restore-drill`: the newest dump restored into a scratch database.
func runHubRestoreDrill(ctx context.Context, e env, args []string) error {
	c, err := hubCommands(e, "hub restore-drill", args, nil)
	if err != nil {
		return err
	}
	if err := c.Drill(ctx); err != nil {
		return fmt.Errorf("hub restore-drill: %w", err)
	}
	return nil
}
