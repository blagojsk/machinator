package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blagojsk/machinator/internal/hub"
	"github.com/blagojsk/machinator/internal/model"
)

const (
	// progressWindow is how long a call that carries a progress token stays
	// open, from the moment its rows were queued.
	progressWindow = 10 * time.Minute
	// progressReread is how often such a call re-reads its own rows, so a
	// work notice the broker dropped costs this long and not the call.
	progressReread = 15 * time.Second
)

// notifyFunc sends one progress notification on the call's own session.
type notifyFunc func(ctx context.Context, params *mcp.ProgressNotificationParams) error

// follower follows one queued row on behalf of one progress call.
type follower interface {
	// matches reports whether n names this row.
	matches(n *hub.WorkNotice) bool
	// advance returns one message per state change it finds since it was last
	// asked, and whether the row has finished. n is the notice that woke it,
	// or nil for a re-read.
	advance(ctx context.Context, n *hub.WorkNotice) (messages []string, done bool)
}

// progressCall is one tool call that asked for progress. It is nil for a call
// that did not, and every method is then a no-op, so a handler never branches.
type progressCall struct {
	token   any
	clock   Clock
	notify  notifyFunc
	updates <-chan hub.Update
	release func()
}

// newProgressCall subscribes to orgID's broker. It must run before the Service
// call that queues the work, so a claim that lands in between is not lost, and
// its close must run on every return path.
func newProgressCall(feed Feed, orgID string, token any, clock Clock, notify notifyFunc) *progressCall {
	updates, release := feed.Subscribe(orgID)
	return &progressCall{token: token, clock: clock, notify: notify, updates: updates, release: release}
}

// startProgress opens a progress call when req carries a progress token.
func (t *toolset) startProgress(ctx context.Context, req *mcp.CallToolRequest) *progressCall {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return newProgressCall(t.feed, t.caller(ctx).OrgID, token, t.clock, req.Session.NotifyProgress)
}

// close releases the broker subscription, once.
func (p *progressCall) close() {
	if p != nil && p.release != nil {
		p.release()
		p.release = nil
	}
}

// active reports whether the call asked for progress.
func (p *progressCall) active() bool { return p != nil }

// follow reports each state change of rows until every one is terminal, ctx
// is done or the window ends. total is the number of changes expected.
func (p *progressCall) follow(ctx context.Context, total int, rows []follower) {
	if p == nil || len(rows) == 0 {
		return
	}
	window := p.clock.After(progressWindow)
	reread := p.clock.After(progressReread)
	finished := make([]bool, len(rows))
	remaining := len(rows)
	sent := 0

	step := func(i int, n *hub.WorkNotice) bool {
		messages, done := rows[i].advance(ctx, n)
		for _, message := range messages {
			sent++
			err := p.notify(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: p.token, Progress: float64(sent), Total: float64(total), Message: message,
			})
			if err != nil {
				return false
			}
		}
		if done {
			finished[i] = true
			remaining--
		}
		return true
	}

	for remaining > 0 {
		select {
		case u := <-p.updates:
			if u.Work == nil {
				continue
			}
			for i, row := range rows {
				if !finished[i] && row.matches(u.Work) && !step(i, u.Work) {
					return
				}
			}
		case <-reread:
			reread = p.clock.After(progressReread)
			for i := range rows {
				if !finished[i] && !step(i, nil) {
					return
				}
			}
		case <-window:
			return
		case <-ctx.Done():
			return
		}
	}
}

// stateFollower follows a row that moves through ranked states. A notice
// announces its own state, so the count of notifications does not depend on
// how fast the row moves; a re-read reports the state the row is in and
// nothing it passed through. A follower whose row identity is reused, such as
// a backup that is restored again and again, sets owns: a notice that is not its own is then no more than a
// wake-up, and only what read answers counts.
type stateFollower struct {
	kind, id, label string
	// rank says how far a state is along: 0 for one that is not reported, and
	// done for one that ends the row.
	rank func(state string) (rank int, done bool)
	// read returns the row's present state; nil for a row that has none.
	read func(ctx context.Context) (string, error)
	// owns says whether a notice announces this follower's own row. When it is set, a notice it rejects is a
	// wake-up and never a state: another restore's notice for the same id must not end this call.
	owns func(n *hub.WorkNotice) bool
	seen int
}

func (f *stateFollower) matches(n *hub.WorkNotice) bool { return n.Kind == f.kind && n.ID == f.id }

func (f *stateFollower) advance(ctx context.Context, n *hub.WorkNotice) ([]string, bool) {
	var state string
	if n != nil && (f.owns == nil || f.owns(n)) {
		state = n.State
	} else if f.read != nil {
		var err error
		if state, err = f.read(ctx); err != nil {
			return nil, true
		}
	}
	rank, done := f.rank(state)
	if rank <= f.seen {
		return nil, false
	}
	f.seen = rank
	return []string{fmt.Sprintf("%s: %s", f.label, state)}, done
}

// ranksOf builds a rank function from the states in order, the last of which
// are the ends.
func ranksOf(running []string, ends ...string) func(string) (int, bool) {
	return func(state string) (int, bool) {
		for i, s := range running {
			if s == state {
				return i + 1, false
			}
		}
		for _, s := range ends {
			if s == state {
				return len(running) + 1, true
			}
		}
		return 0, false
	}
}

// runFollower follows a runbook run: one message for the claim, one for each
// step it records and one for its end. Every wake-up reads the run, so a step
// recorded while the previous one was being reported is reported too, in
// order and once.
type runFollower struct {
	id    string
	steps int
	read  func(ctx context.Context) (model.RunbookRun, error)
	sent  int
}

func (f *runFollower) matches(n *hub.WorkNotice) bool {
	return n.Kind == hub.WorkRunbookRun && n.ID == f.id
}

func (f *runFollower) advance(ctx context.Context, _ *hub.WorkNotice) ([]string, bool) {
	run, err := f.read(ctx)
	if err != nil {
		return nil, true
	}
	var all []string
	if run.Status != model.RunPendingApproval {
		all = append(all, fmt.Sprintf("run %s: running", run.ID))
	}
	var failedAt string
	for i, r := range run.Results {
		outcome := "succeeded"
		if !r.OK {
			outcome, failedAt = "failed", r.Step.Describe()
		}
		all = append(all, fmt.Sprintf("run %s step %d of %d: %s %s", run.ID, i+1, f.steps, r.Step.Describe(), outcome))
	}
	done := run.Status == model.RunSucceeded || run.Status == model.RunFailed
	switch {
	case run.Status == model.RunSucceeded:
		all = append(all, fmt.Sprintf("run %s: succeeded", run.ID))
	case run.Status == model.RunFailed && failedAt != "":
		all = append(all, fmt.Sprintf("run %s: failed at %s", run.ID, failedAt))
	case run.Status == model.RunFailed:
		all = append(all, fmt.Sprintf("run %s: failed", run.ID))
	}
	if len(all) <= f.sent {
		return nil, done
	}
	fresh := all[f.sent:]
	f.sent = len(all)
	return fresh, done
}
