package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/blagojsk/machinator/internal/hub/store"
)

// secretsKeyLen is the length of every key the hub is given, once decoded.
const secretsKeyLen = 32

// secretsKeyArgs is the two settings a command takes its secrets key from, and where its warnings go.
type secretsKeyArgs struct {
	env, file *string
	warn      io.Writer
}

// secretsKeyFlag registers the two ways a command is given its secrets key. Both are flags with an environment
// variable like every other setting, so the hub and the CLI read the same ones.
func secretsKeyFlag(fs *flag.FlagSet) *secretsKeyArgs {
	return &secretsKeyArgs{
		env: fs.String("secrets-key", envOr("MACHINATOR_SECRETS_KEY", ""),
			"base64 of 32 bytes; values are encrypted under it in direct mode (MACHINATOR_SECRETS_KEY)"),
		file: fs.String("secrets-key-file", envOr("MACHINATOR_SECRETS_KEY_FILE", ""),
			"file holding base64 of 32 bytes: the key itself in direct mode, the key that wraps the hub's data keys "+
				"in wrapped mode (MACHINATOR_SECRETS_KEY_FILE)"),
		warn: fs.Output(),
	}
}

// secretsKeys is what the settings resolved to: the environment variable's value as given, and the key file's
// decoded key.
type secretsKeys struct {
	env  string
	file []byte
}

// resolve reads the key file once and returns both settings.
func (a *secretsKeyArgs) resolve() (secretsKeys, error) {
	keys := secretsKeys{env: *a.env}
	if *a.file == "" {
		return keys, nil
	}
	logger, err := newLogger(a.warn, "info")
	if err != nil {
		return keys, err
	}
	keys.file, err = readSecretsKeyFile(*a.file, logger)
	return keys, err
}

// openToOthers says whether somebody else can get at a key file. systemd gives a credential the mode 0440 and lets the
// service's user in through an access list, which the group bit then stands for: no group can read it. Only exactly
// that is let through, a link or any other mode is not.
func openToOthers(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return false
	}
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	entry, err := os.Lstat(path)
	credential := err == nil && entry.Mode() == 0o440 && filepath.IsAbs(dir) && filepath.Dir(path) == filepath.Clean(dir)
	return !credential
}

// readSecretsKeyFile reads a key file: base64 of 32 bytes with white space around it. An error names the path and
// the rule and never any part of the content.
func readSecretsKeyFile(path string, logger *slog.Logger) ([]byte, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return nil, fmt.Errorf("secrets key file %s: %w", path, err)
	}
	if logger != nil && openToOthers(path) {
		logger.Warn(fmt.Sprintf("secrets key file %s is readable by others", path))
	}
	key, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(body)))
	if err != nil {
		return nil, fmt.Errorf("secrets key file %s: not base64", path)
	}
	if len(key) != secretsKeyLen {
		return nil, fmt.Errorf("secrets key file %s: %d bytes, want %d", path, len(key), secretsKeyLen)
	}
	return key, nil
}

// useKeys puts a store a command opened in the mode its database is in: wrapped, where the key file unwraps the
// hub's data keys, or direct, where the environment variable's key, or failing that the file's, is the key.
func useKeys(ctx context.Context, st *store.Store, k secretsKeys, usage func()) error {
	wrapped, err := st.Wrapped(ctx)
	if err != nil {
		return err
	}
	if wrapped {
		if k.file == nil {
			return store.ErrNoKeyFile
		}
		return st.UseKeyFiles(ctx, k.file)
	}
	switch {
	case k.env != "":
		return st.UseSecretsKey(k.env)
	case k.file != nil:
		return st.UseSecretsKey(base64.StdEncoding.EncodeToString(k.file))
	}
	return usagef(usage, "--secrets-key or --secrets-key-file is required (or MACHINATOR_SECRETS_KEY, "+
		"MACHINATOR_SECRETS_KEY_FILE)")
}
