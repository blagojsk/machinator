package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// keyFile writes content to a key file of the given mode in a temporary directory and returns its path.
func keyFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secrets.key")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod key file: %v", err)
	}
	return path
}

// rotateWith is `secrets rotate` on a direct hub, the command that opens every sealed value under the key it is given.
func rotateWith(t *testing.T, dsn string, key ...string) (int, string, string) {
	t.Helper()
	args := append([]string{"secrets", "rotate", "--new-key", randomKey(t), "--database-url", dsn}, key...)
	return runCLI(t, args...)
}

func TestSecretsKeyFile(t *testing.T) {
	t.Setenv("MACHINATOR_SECRETS_KEY", "")
	t.Setenv("MACHINATOR_SECRETS_KEY_FILE", "")
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))

	t.Run("a direct hub's rotation takes the old key", func(t *testing.T) {
		code, _, stderr := rotateWith(t, storetest.DSN(t))
		if code != exitUsage || !strings.Contains(stderr, "--secrets-key or --secrets-key-file is required") {
			t.Errorf("secrets rotate with no key: exit %d, %q", code, stderr)
		}
	})

	t.Run("a good file with a trailing newline opens what is sealed", func(t *testing.T) {
		path := keyFile(t, storetest.EarlierSecretsKey+"\n", 0o600)
		code, stdout, stderr := rotateWith(t, earlierDSN(t), "--secrets-key-file", path)
		if code != exitOK || !strings.Contains(stdout, earlierRotated) {
			t.Errorf("secrets rotate: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		if strings.Contains(stderr, "readable by others") {
			t.Errorf("a 0600 file was warned about: %s", stderr)
		}
	})

	t.Run("a file that is not a key names the path and none of its content", func(t *testing.T) {
		tests := []struct {
			name    string
			content string
			missing bool
			reason  string
		}{
			{"missing", "", true, "no such file"},
			{"not base64", "this-is-not-base64-content!!", false, "not base64"},
			{"sixteen bytes", short, false, "16 bytes, want 32"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "absent.key")
				if !tt.missing {
					path = keyFile(t, tt.content, 0o600)
				}
				code, stdout, stderr := rotateWith(t, storetest.DSN(t), "--secrets-key-file", path)
				if code != exitError {
					t.Fatalf("exit %d, want %d", code, exitError)
				}
				if !strings.Contains(stderr, "secrets key file "+path+": ") || !strings.Contains(stderr, tt.reason) {
					t.Errorf("stderr does not name the path and %q: %s", tt.reason, stderr)
				}
				if tt.content != "" && (strings.Contains(stderr+stdout, tt.content)) {
					t.Error("the message holds the file's content")
				}
			})
		}
	})

	t.Run("a file others can read works and is warned about", func(t *testing.T) {
		path := keyFile(t, randomKey(t), 0o644)
		code, _, stderr := rotateWith(t, storetest.DSN(t), "--secrets-key-file", path)
		if code != exitOK {
			t.Fatalf("secrets rotate: exit %d, stderr: %s", code, stderr)
		}
		if want := "secrets key file " + path + " is readable by others"; !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q: %s", want, stderr)
		}
	})

	t.Run("a systemd credential is not warned about, and nothing else is let through", func(t *testing.T) {
		dsn := storetest.DSN(t)
		tests := []struct {
			name        string
			mode        os.FileMode
			credentials func(path string) string
			warned      bool
		}{
			{"the mode systemd gives it", 0o440, filepath.Dir, false},
			{"readable by everybody", 0o444, filepath.Dir, true},
			{"readable by a group and writable by its owner", 0o640, filepath.Dir, true},
			{"writable by a group", 0o460, filepath.Dir, true},
			{"the same mode with no credentials", 0o440, func(string) string { return "" }, true},
			{"the same mode in another directory", 0o440, func(string) string { return t.TempDir() }, true},
			{"below the credentials directory", 0o440, func(path string) string {
				return filepath.Dir(filepath.Dir(path))
			}, true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				path := keyFile(t, randomKey(t), tt.mode)
				t.Setenv("CREDENTIALS_DIRECTORY", tt.credentials(path))
				code, _, stderr := rotateWith(t, dsn, "--secrets-key-file", path)
				if code != exitOK {
					t.Fatalf("secrets rotate: exit %d, stderr: %s", code, stderr)
				}
				if got := strings.Contains(stderr, "is readable by others"); got != tt.warned {
					t.Errorf("warned %v, want %v: %s", got, tt.warned, stderr)
				}
			})
		}
	})

	t.Run("a link or a relative name in the credentials directory is warned about", func(t *testing.T) {
		dsn := storetest.DSN(t)
		target, dir := keyFile(t, randomKey(t), 0o440), t.TempDir()
		link := filepath.Join(dir, "secrets-key")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		tests := []struct{ name, workDir, credentials, path string }{
			{"a link to a file elsewhere", dir, dir, link},
			{"a relative directory", filepath.Dir(target), ".", filepath.Base(target)},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Chdir(tt.workDir)
				t.Setenv("CREDENTIALS_DIRECTORY", tt.credentials)
				code, _, stderr := rotateWith(t, dsn, "--secrets-key-file", tt.path)
				if code != exitOK || !strings.Contains(stderr, "is readable by others") {
					t.Errorf("exit %d and no warning: %s", code, stderr)
				}
			})
		}
	})

	t.Run("in direct mode the variable's key wins over the file's", func(t *testing.T) {
		dsn := earlierDSN(t)
		other := keyFile(t, randomKey(t), 0o600)
		if code, _, stderr := rotateWith(t, dsn, "--secrets-key-file", other); code != exitError {
			t.Fatalf("the file's key opened what is sealed under another: exit %d, %s", code, stderr)
		}
		code, stdout, stderr := rotateWith(t, dsn, "--secrets-key", storetest.EarlierSecretsKey,
			"--secrets-key-file", other)
		if code != exitOK || !strings.Contains(stdout, earlierRotated) {
			t.Errorf("the variable's key did not win: exit %d, %q, %s", code, stdout, stderr)
		}
	})
}
