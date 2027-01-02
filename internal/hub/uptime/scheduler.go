package uptime

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// intervalFor is the interval a check's own loop runs on. A package-level
// var rather than a method, so a test can shrink it below any real check's
// IntervalSeconds without touching the check's own stored record.
var intervalFor = func(chk model.Check) time.Duration {
	return time.Duration(chk.IntervalSeconds) * time.Second
}

// runningCheck is what Run remembers about one check's goroutine: how to
// stop it, and the Check it was started with, so a later reload can tell
// whether anything that matters has changed.
type runningCheck struct {
	cancel context.CancelFunc
	chk    model.Check
}

// Run loads the checks, starts one goroutine per enabled check, re-reads the
// list every ReloadEvery — starting new checks, stopping deleted or disabled
// ones, restarting ones whose URL, interval or timeout changed — and returns
// nil once ctx is done and every goroutine it started has stopped.
//
// The map of running checks is touched only from this goroutine, never from
// the checks' own goroutines, so starting, stopping and diffing on reload
// needs no lock even though the checks it starts run concurrently with each
// other and with this loop.
func (c *Checker) Run(ctx context.Context) error {
	active := make(map[int64]*runningCheck)
	var wg sync.WaitGroup

	start := func(chk model.Check) {
		cctx, cancel := context.WithCancel(ctx)
		active[chk.ID] = &runningCheck{cancel: cancel, chk: chk}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.runCheck(cctx, chk)
		}()
	}
	stop := func(id int64) {
		active[id].cancel()
		delete(active, id)
	}

	reload := func() {
		list, err := c.store.Across().ChecksAcrossOrganizations(ctx)
		if err != nil {
			c.logger.Warn("uptime: list checks failed", "error", err)
			return
		}
		seen := make(map[int64]bool, len(list))
		for _, chk := range list {
			seen[chk.ID] = true
			r, isRunning := active[chk.ID]

			switch {
			case !chk.Enabled:
				if isRunning {
					stop(chk.ID)
				}
			case !isRunning:
				start(chk)
			case r.chk.URL != chk.URL || r.chk.IntervalSeconds != chk.IntervalSeconds || r.chk.TimeoutSeconds != chk.TimeoutSeconds:
				stop(chk.ID)
				start(chk)
			default:
				// Nothing that changes behaviour changed; keep the
				// comparison baseline current for the next reload.
				r.chk = chk
			}
		}
		for id := range active {
			if !seen[id] {
				stop(id)
			}
		}
	}

	reload()
	ticker := time.NewTicker(c.reloadEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			for id := range active {
				stop(id)
			}
			wg.Wait()
			return nil
		case <-ticker.C:
			reload()
		}
	}
}

// runCheck probes chk immediately, then again on every tick of its own
// interval, until ctx is done.
func (c *Checker) runCheck(ctx context.Context, chk model.Check) {
	c.probeAndRecord(ctx, chk, true)
	ticker := time.NewTicker(intervalFor(chk))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.probeAndRecord(ctx, chk, false)
		}
	}
}

// probeAndRecord runs one probe, stores it, and emits check_down or
// check_up against the check's own history. The lookup happens before the
// store, not after, so "previous" is always the result before this one —
// never this one read back.
//
// The first probe since the check was started also emits check_down when the check was failing before and no alert
// says so: its alert may have been closed while it was disabled.
func (c *Checker) probeAndRecord(ctx context.Context, chk model.Check, first bool) {
	org := c.store.Org(chk.OrgID)
	previous, found, err := org.LatestCheckResult(ctx, chk.ID)
	if err != nil {
		c.logger.Warn("uptime: read latest result failed", "check", chk.Name, "error", err)
	}

	result := c.Probe(ctx, chk)

	if ctx.Err() != nil {
		// The checker is stopping, and Probe's request failed with "context
		// canceled" because of that, not because the target stopped
		// answering. Storing that as a result or emitting check_down on it
		// would report every healthy check as newly down on every hub
		// restart -- a shutdown describing itself, not a transition.
		c.logger.Debug("uptime: probe cancelled", "check", chk.Name)
		return
	}

	if err := org.AddCheckResult(ctx, result); err != nil {
		c.logger.Warn("uptime: store result failed", "check", chk.Name, "error", err)
	}

	switch {
	case !result.OK && (!found || previous.OK || first && c.unalerted(ctx, org, chk)):
		c.emit(ctx, chk.OrgID, model.EventCheckDown, model.Critical, chk.Name, downMessage(chk.Name, result))
	case result.OK && found && !previous.OK:
		c.emit(ctx, chk.OrgID, model.EventCheckUp, model.Info, chk.Name, upMessage(chk.Name, result))
	}
}

// unalerted reports whether no check_down alert is open for the check. A failed read counts as one being open.
func (c *Checker) unalerted(ctx context.Context, org *store.OrgStore, chk model.Check) bool {
	open, err := org.AlertOpen(ctx, model.EventCheckDown, "", chk.Name)
	if err != nil {
		c.logger.Warn("uptime: read the check's alert failed", "check", chk.Name, "error", err)
		return false
	}
	return !open
}

// emit hands one event to the sink, logging rather than propagating a
// failure: an event the sink could not accept is not a reason to stop
// probing.
func (c *Checker) emit(ctx context.Context, orgID, kind string, sev model.Severity, subject, message string) {
	e := model.Event{
		At:       c.clock(),
		Kind:     kind,
		Subject:  subject,
		Message:  message,
		Severity: sev,
	}
	if err := c.sink.Emit(ctx, orgID, e); err != nil {
		c.logger.Warn("uptime: emit event failed", "kind", kind, "subject", subject, "error", err)
	}
}

// downMessage and upMessage are the event text a person or an agent reads
// off the dashboard or the event log; the failure kind — a bad status
// versus a request that never got one — is worth keeping visible in the
// sentence, not only in the structured fields.
func downMessage(name string, r model.CheckResult) string {
	if r.Error != "" {
		return fmt.Sprintf("%s is down: %s", name, r.Error)
	}
	return fmt.Sprintf("%s is down: HTTP %d", name, r.Status)
}

func upMessage(name string, r model.CheckResult) string {
	return fmt.Sprintf("%s is up: HTTP %d in %dms", name, r.Status, r.LatencyMS)
}
