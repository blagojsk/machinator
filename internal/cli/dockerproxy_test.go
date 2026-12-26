package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type filer interface {
	File() (*os.File, error)
}

// passSocket makes the command see listener as the one socket systemd passed.
func passSocket(t *testing.T, listener net.Listener) {
	t.Helper()
	file, err := listener.(filer).File()
	if err != nil {
		t.Fatal(err)
	}
	old := systemdSocket
	systemdSocket = func() *os.File { return file }
	t.Cleanup(func() {
		systemdSocket = old
		file.Close() //nolint:errcheck // the command may have closed it
	})
}

func TestDockerProxyRefusesToStart(t *testing.T) {
	const needs = "docker-proxy needs one unix socket from systemd"
	own := strconv.Itoa(os.Getpid())
	tests := []struct {
		name     string
		pid, fds string
		network  string
		args     []string
		upstream string
		want     []string
	}{
		{name: "no passed socket", want: []string{needs}},
		{name: "none", pid: own, fds: "0", want: []string{needs}},
		{name: "two sockets", pid: own, fds: "2", network: "unix", want: []string{needs}},
		{name: "another process's socket", pid: "1", fds: "1", network: "unix", want: []string{needs}},
		{name: "a TCP listener", pid: own, fds: "1", network: "tcp", want: []string{needs}},
		{name: "an argument", pid: own, fds: "1", network: "unix", args: []string{"now"}, want: []string{`"now"`}},
		{name: "a flag it does not take", args: []string{"--listen", "127.0.0.1:2375"}, want: []string{"-listen"}},
		{name: "a relative upstream", args: []string{"--upstream", "docker.sock"}, want: []string{`"docker.sock"`}},
		{name: "a relative variable", upstream: "run/d.sock", want: []string{`"run/d.sock"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LISTEN_PID", tt.pid)
			t.Setenv("LISTEN_FDS", tt.fds)
			if tt.upstream != "" {
				t.Setenv("MACHINATOR_DOCKER_PROXY_UPSTREAM", tt.upstream)
			}
			t.Chdir(t.TempDir())
			switch tt.network {
			case "unix":
				listener, err := net.Listen("unix", "s.sock")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				passSocket(t, listener)
			case "tcp":
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				passSocket(t, listener)
			default:
				old := systemdSocket
				systemdSocket = func() *os.File {
					t.Error("descriptor 3 was opened")
					return nil
				}
				defer func() { systemdSocket = old }()
			}
			// A context that ends, so a start that should have been refused fails the test instead of serving.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var out, errb bytes.Buffer
			code := run(ctx, append([]string{"docker-proxy"}, tt.args...), strings.NewReader(""), &out, &errb)
			if code != exitUsage {
				t.Fatalf("exit %d, want %d; stderr: %s", code, exitUsage, errb.String())
			}
			for _, want := range tt.want {
				if !strings.Contains(errb.String(), want) {
					t.Errorf("stderr does not say %q:\n%s", want, errb.String())
				}
			}
		})
	}
}

func TestDockerProxyServesThePassedSocket(t *testing.T) {
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "1")
	t.Chdir(t.TempDir())
	listener, err := net.Listen("unix", "s.sock")
	if err != nil {
		t.Fatal(err)
	}
	// systemd keeps the socket's file; closing this process's copy must not take it away.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	passSocket(t, listener)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() {
		done <- run(ctx, []string{"docker-proxy", "--upstream", "/nonexistent/d.sock"}, strings.NewReader(""), &out, &errb)
	}()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", "s.sock")
		},
	}}
	for _, tt := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/_ping", http.StatusBadGateway},
		{http.MethodPost, "/containers/web/restart", http.StatusForbidden},
	} {
		req, err := http.NewRequest(tt.method, "http://proxy"+tt.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tt.status {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, resp.StatusCode, tt.status)
		}
	}
	client.CloseIdleConnections()
	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Errorf("exit %d: %s", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the proxy did not stop")
	}
}
