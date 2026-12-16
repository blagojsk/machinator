package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// envDirPrefix names the directories an env-file lives in, so that the ones a killed run left behind can be found.
const envDirPrefix = "env-"

// writeEnvFile writes lines (NAME=value) to a 0600 file in a 0700 directory made under root and returns the file's
// path and the function that removes the directory. Docker reads such a file literally, so a value holding a
// newline is refused.
func writeEnvFile(root string, lines []string) (string, func(), error) {
	for _, line := range lines {
		if strings.ContainsAny(line, "\n\r") {
			return "", nil, fmt.Errorf("backup: a value for the environment file holds a line break")
		}
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, fmt.Errorf("backup: create %s: %w", root, err)
	}
	dir, err := os.MkdirTemp(root, envDirPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("backup: create an environment directory under %s: %w", root, err)
	}
	remove := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "env")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		remove()
		return "", nil, fmt.Errorf("backup: write the environment file: %w", err)
	}
	return path, remove, nil
}

// clearEnvFiles removes the env-file directories a killed run left under root.
func clearEnvFiles(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), envDirPrefix) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// withEnvFile runs fn with the path of an env-file holding lines, removed when fn returns. With no lines fn is given
// an empty path and no file is written.
func (b *Backuper) withEnvFile(lines []string, fn func(path string) error) error {
	if len(lines) == 0 {
		return fn("")
	}
	path, remove, err := writeEnvFile(b.root, lines)
	if err != nil {
		return err
	}
	defer remove()
	return fn(path)
}
