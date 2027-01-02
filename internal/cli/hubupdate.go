package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/release"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
	"github.com/blagojsk/machinator/v2/internal/update"
)

// hubUpdateMaxFailures is how many starts in a row with an unconfirmed
// marker `machinator hub` tolerates before it gives up and rolls back. Every
// start counts one, whatever ended the one before it: systemd's own
// Restart=always is what brings the process back after a crash, and this
// package has no way to tell that apart from a start an operator triggered
// on purpose, so it does not try to.
const hubUpdateMaxFailures = 3

// hubUpdateHealthyAfter is how long a start with a marker present has to
// keep running -- serving, not merely alive -- before the update it followed
// is confirmed and the marker is removed. It matches the agent's own
// two-minute window for the same decision.
const hubUpdateHealthyAfter = 2 * time.Minute

// runHubUpdate is `machinator hub update`: the binary-install path's half of
// self-update, mirroring deploy/install.sh's own download, verify and
// install, but for a binary already running rather than a fresh host. It
// never touches the systemd unit -- CLAUDE.md keeps systemctl out of every
// package but internal/collect, this one included -- so the swap it makes
// takes effect only once something restarts the service; the printed
// instruction at the end says so.
func runHubUpdate(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "hub update", "[flags]")
	ver := fs.String("version", "", "version to update to; empty means the latest release")
	githubToken := fs.String("github-token", envOr("MACHINATOR_GITHUB_TOKEN", ""), "GitHub token for a private repository (MACHINATOR_GITHUB_TOKEN)")
	releasesRepo := fs.String("releases-repo", envOr("MACHINATOR_RELEASES_REPO", release.DefaultRepo), "owner/repo releases are read from (MACHINATOR_RELEASES_REPO)")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "hub update takes flags only")
	}
	// Checked before it is ever printed, container branch included: this is
	// the same value an operator following the instructions below would
	// paste straight into a shell, and ValidVersion's pattern is also what
	// keeps it free of anything that could change what that command does.
	if *ver != "" && !model.ValidVersion(*ver) {
		return fmt.Errorf("hub update: %q is not a valid version", *ver)
	}

	if inContainer() {
		fmt.Fprintln(e.stdout, "machinator is running in a container; update it with:")
		if *ver != "" {
			// A release is tagged v1.2.3 and its images 1.2.3.
			tag := model.NormalizeVersion(*ver)
			fmt.Fprintf(e.stdout, "  MACHINATOR_VERSION=%s docker compose pull && MACHINATOR_VERSION=%s docker compose up -d\n",
				tag, tag)
		} else {
			fmt.Fprintln(e.stdout, "  docker compose pull && docker compose up -d")
		}
		return nil
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("hub update: locate the running binary: %w", err)
	}

	src := release.New(release.Config{Repo: *releasesRepo, Token: *githubToken})
	resolved := *ver
	if resolved == "" {
		versions, err := src.Versions(ctx)
		if err != nil {
			return fmt.Errorf("hub update: list releases: %w", err)
		}
		if len(versions) == 0 {
			return errors.New("hub update: no releases found")
		}
		resolved = versions[0]
	}
	if !model.ValidVersion(resolved) {
		return fmt.Errorf("hub update: %q is not a valid version", resolved)
	}
	// Normalized: resolved is a GitHub tag ("v0.3.1") and version carries no
	// "v". A pseudo-version or +dirty build equals no tag, so it updates.
	if model.NormalizeVersion(resolved) == model.NormalizeVersion(version) {
		fmt.Fprintf(e.stdout, "already running %s\n", version)
		return nil
	}

	fmt.Fprintf(e.stdout, "downloading machinator %s (%s/%s)...\n", resolved, runtime.GOOS, runtime.GOARCH)
	data, sum, err := src.Binary(ctx, resolved, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return fmt.Errorf("hub update: download %s: %w", resolved, err)
	}

	if err := update.Apply(update.PathsFor(exePath), data, sum, version, time.Now()); err != nil {
		return fmt.Errorf("hub update: apply: %w", err)
	}

	fmt.Fprintf(e.stdout, "machinator hub updated from %s to %s on disk.\n", version, resolved)
	fmt.Fprintln(e.stdout, "Restart the service to run it -- this command never touches systemd itself:")
	fmt.Fprintln(e.stdout, "  systemctl restart machinator-hub")
	fmt.Fprintln(e.stdout, "machinator hub, on its next start, applies migrations, waits two minutes, and")
	fmt.Fprintln(e.stdout, "rolls back to the previous binary if it does not stay up that long.")
	return nil
}

// inContainer reports whether this process is running inside a container:
// MACHINATOR_IN_CONTAINER=1, set on machinator's own image, or the
// long-standing /.dockerenv convention for anything else that sets neither.
func inContainer() bool {
	if os.Getenv("MACHINATOR_IN_CONTAINER") == "1" {
		return true
	}
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// checkHubUpdateMarker is the startup half of the hub's self-update, run
// once at the very top of runHub, before the store is even opened: a binary
// that cannot get that far is exactly the case the marker exists to catch.
//
// No marker at all is the ordinary start and returns immediately. A marker
// present means this start follows a swap that has not yet proven itself;
// this start counts as one more attempt, and once hubUpdateMaxFailures of
// them have gone by without one confirming healthy, Rollback restores the
// previous binary and this function returns an error, which is what makes
// runHub exit non-zero before it ever binds a port with a binary already
// decided bad.
func checkHubUpdateMarker(exePath string, logger *slog.Logger) (hadMarker bool, err error) {
	paths := update.PathsFor(exePath)
	marker, ok, err := update.ReadMarker(paths.Marker)
	if err != nil {
		logger.Warn("hub: read update marker", "error", err)
		return false, nil
	}
	if !ok {
		return false, nil
	}

	marker.Failures++
	if marker.Failures > hubUpdateMaxFailures {
		logger.Error("hub: update did not stay healthy after repeated attempts; rolling back",
			"old_version", marker.OldVersion, "failures", marker.Failures)
		if err := update.Rollback(paths); err != nil {
			logger.Error("hub: rollback failed", "error", err)
		}
		return true, fmt.Errorf("hub: self-update rolled back after %d failed starts", marker.Failures)
	}
	if err := update.WriteMarker(paths.Marker, marker); err != nil {
		logger.Warn("hub: write update marker", "error", err)
	}
	logger.Info("hub: starting after a self-update", "old_version", marker.OldVersion, "attempt", marker.Failures)
	return true, nil
}

// watchHubUpdateHealth runs for the one start that found a marker: it waits
// hubUpdateHealthyAfter, or until runCtx is done, whichever comes first. A
// timer that fires means this start stayed up -- serving, since it is only
// started once runHub has already bound its listener -- long enough to call
// the update healthy: the marker is removed and hub_updated is recorded into
// every organization, since the update is the whole hub's and belongs to no
// tenant more than another. runCtx finishing first is an ordinary shutdown,
// graceful or not, and is left for whichever start comes next to judge.
func watchHubUpdateHealth(runCtx context.Context, st *store.Store, svc *hub.Service, exePath string, logger *slog.Logger) {
	paths := update.PathsFor(exePath)
	marker, ok, err := update.ReadMarker(paths.Marker)
	if err != nil || !ok {
		return
	}

	timer := time.NewTimer(hubUpdateHealthyAfter)
	defer timer.Stop()
	select {
	case <-runCtx.Done():
		return
	case <-timer.C:
	}

	if err := update.RemoveMarker(paths.Marker); err != nil {
		logger.Warn("hub: remove update marker", "error", err)
	}
	logger.Info("hub: self-update confirmed healthy", "old_version", marker.OldVersion, "version", version)

	orgs, err := st.ListOrganizations(runCtx)
	if err != nil {
		logger.Error("hub: list organizations for hub_updated", "error", err)
		return
	}
	for _, org := range orgs {
		e := model.Event{
			Kind:     model.EventHubUpdated,
			Message:  fmt.Sprintf("the hub updated from %s to %s", marker.OldVersion, version),
			Severity: model.Info,
		}
		if err := svc.Emit(runCtx, org.ID, e); err != nil {
			logger.Error("hub: emit hub_updated", "org", org.Name, "error", err)
		}
	}
}
