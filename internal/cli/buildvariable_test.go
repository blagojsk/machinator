package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestVariableCommandsRefuseBuildTimeNamesDockerReads(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		dockerHost string
		imported   string // the body of the file a var import reads
		wantCode   int
		wantStderr string
		wantStored []string
	}{
		{name: "set DOCKER_HOST build-time", args: []string{"var", "set", "DOCKER_HOST=x", "--build-time"},
			wantCode: exitError, wantStderr: "DOCKER_HOST"},
		{name: "set DOCKER_HOST not build-time", args: []string{"var", "set", "DOCKER_HOST=x"}, wantStored: []string{"DOCKER_HOST"}},
		{name: "set HTTP_PROXY build-time with a tcp docker host", args: []string{"var", "set", "HTTP_PROXY=x", "--build-time"},
			dockerHost: "tcp://10.0.0.5:2375", wantStored: []string{"HTTP_PROXY"}},
		{name: "import with the refused name last", args: []string{"var", "import", "--build-time"},
			imported: "ALPHA=1\nBETA=2\nDOCKER_HOST=x\n", wantCode: exitError, wantStderr: "DOCKER_HOST"},
		{name: "import the same names not build-time", args: []string{"var", "import"},
			imported: "ALPHA=1\nBETA=2\nDOCKER_HOST=x\n", wantStored: []string{"ALPHA", "BETA", "DOCKER_HOST"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dsn := storetest.DSN(t)
			key := randomKey(t)
			t.Setenv("DOCKER_HOST", tc.dockerHost)
			args := append([]string{}, tc.args...)
			if tc.imported != "" {
				file := filepath.Join(t.TempDir(), ".env")
				if err := os.WriteFile(file, []byte(tc.imported), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--file", file)
			}
			args = append(args, "--secrets-key", key, "--database-url", dsn)
			code, _, stderr := runCLI(t, args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, tc.wantCode, stderr)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want it to name %s", stderr, tc.wantStderr)
			}
			_, stdout, _ := runCLI(t, "var", "list", "--secrets-key", key, "--database-url", dsn)
			for _, name := range []string{"ALPHA", "BETA", "DOCKER_HOST", "HTTP_PROXY"} {
				want := false
				for _, s := range tc.wantStored {
					want = want || s == name
				}
				if got := strings.Contains(stdout, name); got != want {
					t.Errorf("%s stored = %v, want %v\n%s", name, got, want, stdout)
				}
			}
		})
	}
}
