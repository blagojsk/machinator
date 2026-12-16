package tunnel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// envReader is a fakeRunner that reads the env-file a docker run names while the command runs, which is the only
// time the file exists.
type envReader struct {
	*fakeRunner
	seen string
	mode os.FileMode
}

func (r *envReader) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	for i, a := range args {
		if a == "--env-file" && i+1 < len(args) {
			body, _ := os.ReadFile(args[i+1])
			r.seen = string(body)
			if info, err := os.Stat(args[i+1]); err == nil {
				r.mode = info.Mode().Perm()
			}
		}
	}
	return r.fakeRunner.Run(ctx, name, args...)
}

func TestConfigureCloudflareTakesTheTokenFromAnEnvFile(t *testing.T) {
	const token = "sentinel-connector-token"
	tests := []struct {
		name    string
		token   string
		wantErr bool
	}{
		{name: "a token", token: token},
		{name: "a token holding a line break is refused", token: "a\nb", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			run := &envReader{fakeRunner: newFakeRunner()}
			c := newTestConfigurer(t, run)
			_, err := c.Configure(context.Background(), model.TunnelSpec{
				Provider: model.CloudflareTunnel, Enabled: true, Token: tc.token,
			})
			if tc.wantErr {
				if err == nil {
					t.Fatal("Configure accepted a token it cannot carry")
				}
				if run.ran("run -d") {
					t.Error("a container was started")
				}
				return
			}
			if err != nil {
				t.Fatalf("Configure: %v", err)
			}
			var started string
			for _, line := range run.lines() {
				if strings.HasPrefix(line, "docker run -d") {
					started = line
				}
			}
			if !strings.Contains(started, " --env-file ") || !strings.HasSuffix(started, CloudflaredImage+" tunnel run") {
				t.Errorf("the connector was started as %q", started)
			}
			if run.seen != "TUNNEL_TOKEN="+token+"\n" {
				t.Errorf("the env-file held %q while the command ran", run.seen)
			}
			if run.mode != 0o600 {
				t.Errorf("the env-file's mode was %v, want 0600", run.mode)
			}
			left, _ := filepath.Glob(filepath.Join(c.root, Dir, "env-*"))
			if len(left) != 0 {
				t.Errorf("env-file directories left behind: %v", left)
			}
		})
	}
}

// TestCloudflaredReadsTheTokenFromTheEnvironment runs the pinned image on a made-up, well-formed token and on
// none: the two have to fail differently, or the variable is not what the image reads.
func TestCloudflaredReadsTheTokenFromTheEnvironment(t *testing.T) {
	// base64 of {"a":"0123456789abcdef0123456789abcdef","s":"c2VjcmV0","t":"11111111-2222-3333-4444-555555555555"}
	const token = "eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWYiLCJzIjoiYzJWamNtVjAiLCJ0IjoiMTExMTExMTEtMjIyMi0zMzMzLTQ0NDQtNTU1NTU1NTU1NTU1In0="
	envFile := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(envFile, []byte("TUNNEL_TOKEN="+token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) string {
		cmd := exec.Command("docker", append([]string{"run", "--rm", "--name", name}, args...)...)
		done := make(chan struct{})
		var out []byte
		go func() {
			out, _ = cmd.CombinedOutput()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = exec.Command("docker", "rm", "-fv", name).Run()
			<-done
		}
		return string(out)
	}
	suffix := filepath.Base(filepath.Dir(envFile))
	with := run("machinator-argvtest-cf-with-"+suffix, "--env-file", envFile, CloudflaredImage, "tunnel", "--no-autoupdate", "run")
	without := run("machinator-argvtest-cf-without-"+suffix, CloudflaredImage, "tunnel", "--no-autoupdate", "run")
	const missing = "requires the ID or name of the tunnel"
	if !strings.Contains(without, missing) {
		t.Fatalf("a run with no token did not fail as a run with no token does:\n%s", without)
	}
	if strings.Contains(with, missing) {
		t.Errorf("a run with TUNNEL_TOKEN in the environment fails as one with none does:\n%s", with)
	}
}

func TestConfigureReportsTheStackRevision(t *testing.T) {
	tests := []struct {
		name string
		spec model.TunnelSpec
		fail bool
		want int
	}{
		{name: "a connector that came up", spec: model.TunnelSpec{
			Provider: model.CloudflareTunnel, Enabled: true, Token: "t"}, want: model.StackRevisionEnvFile},
		{name: "a connector that did not", spec: model.TunnelSpec{
			Provider: model.CloudflareTunnel, Enabled: true, Token: "t"}, fail: true, want: 0},
		{name: "a tunnel taken down", spec: model.TunnelSpec{Enabled: false}, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			run := newFakeRunner()
			if tc.fail {
				run.respond("run -d", "no such image", errors.New("exit status 1"))
			}
			c := newTestConfigurer(t, run)
			res, _ := c.Configure(context.Background(), tc.spec)
			if res.StackRevision != tc.want {
				t.Errorf("StackRevision = %d, want %d", res.StackRevision, tc.want)
			}
		})
	}
}
