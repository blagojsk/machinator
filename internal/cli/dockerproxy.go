package cli

import (
	"context"
	"os"
	"path/filepath"

	"github.com/blagojsk/machinator/v2/internal/collect"
	"github.com/blagojsk/machinator/v2/internal/dockerproxy"
)

// systemdSocket is the first descriptor systemd passes; a variable so a test never touches its own descriptor 3.
var systemdSocket = func() *os.File { return os.NewFile(3, "systemd socket") }

// runDockerProxy serves the read-only Docker proxy. It takes no log level or any other setting, and opens no
// database.
func runDockerProxy(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "docker-proxy", "[--upstream PATH]")
	upstream := fs.String("upstream", envOr("MACHINATOR_DOCKER_PROXY_UPSTREAM", collect.DefaultDockerSocket),
		"Docker's own Unix socket, an absolute path (MACHINATOR_DOCKER_PROXY_UPSTREAM)")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if !filepath.IsAbs(*upstream) {
		return usagef(fs.Usage, "--upstream %q is not an absolute path", *upstream)
	}
	listener, err := dockerproxy.Listener(os.Getenv("LISTEN_PID"), os.Getenv("LISTEN_FDS"), os.Getpid(), systemdSocket)
	if err != nil {
		return usagef(nil, "%v", err)
	}
	logger, err := newLogger(e.stderr, "info")
	if err != nil {
		return err
	}
	handler := dockerproxy.Handler(collect.DockerUpstream(collect.UnixSocket(*upstream)), logger)
	return dockerproxy.Serve(ctx, listener, handler, logger)
}
