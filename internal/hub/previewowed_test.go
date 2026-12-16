package hub

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store/storetest"
)

func TestPreviewDeployOwedAfterFailedApplicationRead(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	req := PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
	// The application cannot be read once the preview row is written, which is after the row's own commit point.
	storeFault := `CREATE FUNCTION spoil_application() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN UPDATE applications SET settings = '{"services": "x"}'::jsonb WHERE id = NEW.application_id; RETURN NEW; END $$;
		CREATE TRIGGER spoil_application AFTER INSERT ON previews FOR EACH ROW EXECUTE FUNCTION spoil_application()`
	storetest.Exec(t, f.st, storeFault)
	if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("first request err = %v, want ErrPreviewDeploy", err)
	}
	pvs := f.previews(t)
	if len(pvs) != 1 || pvs[0].ClaimedAt == nil {
		t.Fatalf("previews = %+v, want one with its deploy owed", pvs)
	}
	if got := f.deploymentsOf(t, pvs[0]); got != 0 {
		t.Fatalf("%d deployments, want none", got)
	}
	storetest.Exec(t, f.st, `DROP TRIGGER spoil_application ON previews`)
	storetest.Exec(t, f.st, `UPDATE applications SET settings = '{}'::jsonb WHERE id = $1`, pvs[0].ApplicationID)
	if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
		t.Fatalf("same request again err = %v", err)
	}
	f.settledPreview(t, pvs[0], 1)
	if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
		t.Fatalf("third request err = %v", err)
	}
	if got := f.deploymentsOf(t, pvs[0]); got != 1 {
		t.Errorf("%d deployments, want exactly 1", got)
	}
}

func TestPreviewDeployOwedAfterCancel(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	refuseDeploys(t, f, "1")
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		for range 400 {
			if len(f.previews(t)) == 1 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, _ = f.CreatePreview(cancelCtx, f.actor, PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"})
	<-cancelled
	if cancelCtx.Err() == nil {
		t.Fatal("the request was never cancelled")
	}
	allowDeploys(t, f)
	pv := f.previews(t)[0]
	if pv.ClaimedAt == nil || f.deploymentsOf(t, pv) != 0 {
		t.Fatalf("preview = %+v, want its deploy owed and nothing queued", pv)
	}
	f.clock.advance(30 * time.Second)
	f.sweepPreviews(ctx)
	if got := f.deploymentsOf(t, pv); got != 0 {
		t.Fatalf("%d deployments inside the grace, want none", got)
	}
	f.clock.advance(time.Minute)
	f.sweepPreviews(ctx)
	f.settledPreview(t, pv, 1)
	if got := f.previews(t)[0]; got.ClaimedAt != nil {
		t.Errorf("claimed_at = %v after the sweep, want nothing owed", got.ClaimedAt)
	}
}

func TestPreviewDeployOwedAcrossRestart(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	refuseDeploys(t, f, "0")
	req := PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
	if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("request err = %v, want ErrPreviewDeploy", err)
	}
	allowDeploys(t, f)
	pv := f.previews(t)[0]
	fresh := New(f.st, Config{Clock: f.clock.Now, QueueOnly: true}, f.events)
	f.clock.advance(2 * time.Minute)
	fresh.sweepPreviews(ctx)
	if got := f.deploymentsOf(t, pv); got != 1 {
		t.Fatalf("%d deployments after the fresh service's sweep, want 1", got)
	}
	fresh.sweepPreviews(ctx)
	if got := f.deploymentsOf(t, pv); got != 1 {
		t.Errorf("%d deployments after a second sweep, want still 1", got)
	}
}

func TestPreviewDeployRequestRacesSweep(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	refuseDeploys(t, f, "0")
	req := PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}
	if _, err := f.CreatePreview(ctx, f.actor, req); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("first request err = %v, want ErrPreviewDeploy", err)
	}
	allowDeploys(t, f)
	f.clock.advance(2 * time.Minute)
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		if _, err := f.CreatePreview(ctx, f.actor, req); err != nil {
			t.Errorf("request err = %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		f.sweepPreviews(ctx)
	}()
	close(start)
	wg.Wait()
	pv := f.previews(t)[0]
	if got := f.deploymentsOf(t, pv); got != 1 {
		t.Errorf("%d deployments, want 1", got)
	}
	f.settledPreview(t, pv, 1)
}

func TestPreviewNewHeadKeepsCommitWhenQueueFails(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	if _, err := f.hook(t, "pull_request", f.pullRequestEvent(73, "open", "t", sha("a"), "acme/shop", "main")); err != nil {
		t.Fatal(err)
	}
	pv := f.previews(t)[0]
	f.settledPreview(t, pv, 1)
	refuseDeploys(t, f, "0")
	rows, err := f.hook(t, "pull_request", f.pullRequestEvent(73, "open", "t", sha("b"), "acme/shop", "main"))
	if err != nil || len(rows) != 0 {
		t.Fatalf("hook = %v, %v; want nothing queued and no error", rows, err)
	}
	if got := f.previews(t)[0]; got.Commit != sha("b") || got.ClaimedAt == nil {
		t.Fatalf("preview = %+v, want the new head kept and its deploy owed", got)
	}
	f.gh.set(nil, map[int]string{73: pullJSON(73, "open", "t", sha("b"), "acme/shop", "main")})
	if _, err := f.CreatePreview(ctx, f.actor,
		PreviewRequest{ApplicationID: f.app.ID, PullRequest: 73}); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("manual request err = %v, want ErrPreviewDeploy", err)
	}
	allowDeploys(t, f)
	f.clock.advance(2 * time.Minute)
	f.sweepPreviews(ctx)
	f.settledPreview(t, pv, 2)
	if got := f.previews(t)[0]; got.Commit != sha("b") || got.ClaimedAt != nil {
		t.Errorf("preview = %+v, want the new head deployed and nothing owed", got)
	}
}

func TestPreviewDeployOwedFailureIsWrittenOnlyWhenItDiffers(t *testing.T) {
	ctx := context.Background()
	f := newPreviewFixture(t)
	refuseDeploys(t, f, "0")
	if _, err := f.CreatePreview(ctx, f.actor,
		PreviewRequest{ApplicationID: f.app.ID, Branch: "feature/x", Label: "x"}); !errors.Is(err, ErrPreviewDeploy) {
		t.Fatalf("request err = %v, want ErrPreviewDeploy", err)
	}
	var logged safeBuffer
	sweeper := New(f.st, Config{Clock: f.clock.Now, QueueOnly: true,
		Logger: slog.New(slog.NewTextHandler(&logged, nil))}, f.events)
	f.clock.advance(2 * time.Minute)
	sweeper.sweepPreviews(ctx)
	if got := f.previews(t)[0]; got.LastError != previewNotQueued || got.ClaimedAt == nil {
		t.Fatalf("preview = %+v, want the failure shown and the deploy still owed", got)
	}
	storetest.Exec(t, f.st, `CREATE FUNCTION refuse_same_error() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'same error written again'; END $$;
		CREATE TRIGGER refuse_same_error BEFORE UPDATE ON previews FOR EACH ROW
		WHEN (OLD.last_error = NEW.last_error) EXECUTE FUNCTION refuse_same_error()`)
	f.clock.advance(time.Minute)
	sweeper.sweepPreviews(ctx)
	if strings.Contains(logged.String(), "preview error") {
		t.Errorf("a second identical failure was written again: %s", logged.String())
	}
}
