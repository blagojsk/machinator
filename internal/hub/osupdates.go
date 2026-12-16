package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// osUpdateState is what the hub remembers of one host's update alerts: whether each is open. The first-seen times
// belong to the agent, which keeps them across restarts; the hub only compares them with its windows.
type osUpdateState struct {
	updatesOpen bool
	rebootOpen  bool
}

// diffOSUpdates opens updates_pending and reboot_pending once the agent's first-seen times are older than their
// windows, and resolves each when its time is null again; it leaves the updates alert alone while the report's
// security count is null. State moves only after the alert's own row confirms what Emit did, since Emit does not
// return a handler's failure. A report without os_updates changes nothing.
func (s *Service) diffOSUpdates(ctx context.Context, host model.Host, r model.Report, now time.Time) {
	if r.OSUpdates == nil {
		return
	}
	hk := hostKey{org: host.OrgID, host: host.ID}
	u := *r.OSUpdates
	s.osMu.Lock()
	s.osLast[hk] = &u
	s.osMu.Unlock()

	st, ok := s.seedOSUpdates(ctx, hk)
	if !ok {
		return
	}
	// A null security count is the agent saying it does not know, so security_since says nothing either way.
	if u.Security != nil {
		st.updatesOpen = s.diffOSAlert(ctx, host, hk, st.updatesOpen, u.SecuritySince, s.securityUpdatesMax, now, osAlert{
			opens: model.EventUpdatesPending, resolves: model.EventUpdatesApplied,
			openMessage: fmt.Sprintf("%s has had %d security update(s) waiting since %s",
				host.Name, *u.Security, sinceText(u.SecuritySince)),
			resolveMessage: host.Name + " has no security updates waiting",
		})
	}
	st.rebootOpen = s.diffOSAlert(ctx, host, hk, st.rebootOpen, u.RebootRequiredSince, s.rebootMax, now, osAlert{
		opens: model.EventRebootPending, resolves: model.EventRebootDone,
		openMessage: fmt.Sprintf("%s has needed a reboot since %s%s",
			host.Name, sinceText(u.RebootRequiredSince), packagesText(u.RebootPackages)),
		resolveMessage: host.Name + " no longer needs a reboot",
	})
	s.osMu.Lock()
	s.osTrack[hk] = st
	s.osMu.Unlock()
}

// osAlert is the pair of events one alert of diffOSUpdates raises and resolves.
type osAlert struct {
	opens, resolves string
	openMessage     string
	resolveMessage  string
}

// diffOSAlert advances one alert and returns whether it is open afterwards.
func (s *Service) diffOSAlert(ctx context.Context, host model.Host, hk hostKey, open bool, since *time.Time,
	window time.Duration, now time.Time, a osAlert) bool {
	switch {
	case since == nil && open:
		err := s.Emit(ctx, host.OrgID, model.Event{
			At: now, HostID: host.ID, Kind: a.resolves, Message: a.resolveMessage, Severity: model.Info,
		})
		if err != nil {
			s.log.Error("hub: store event", "kind", a.resolves, "error", err)
			return open
		}
		return s.hostAlertOpen(ctx, hk, a.opens, "", true)
	case since != nil && !open && now.Sub(*since) > window:
		err := s.Emit(ctx, host.OrgID, model.Event{
			At: now, HostID: host.ID, Kind: a.opens, Message: a.openMessage, Severity: model.Warning,
		})
		if err != nil {
			s.log.Error("hub: store event", "kind", a.opens, "error", err)
			return open
		}
		return s.hostAlertOpen(ctx, hk, a.opens, "", false)
	}
	return open
}

func sinceText(t *time.Time) string {
	if t == nil {
		return "unknown"
	}
	return t.UTC().Format(time.RFC3339)
}

func packagesText(pkgs []string) string {
	if len(pkgs) == 0 {
		return ""
	}
	return " (" + joinMax(pkgs, 5) + ")"
}

// joinMax joins up to n names with commas and says how many more there were.
func joinMax(names []string, n int) string {
	out := ""
	for i, name := range names {
		if i == n {
			return out + fmt.Sprintf(", and %d more", len(names)-n)
		}
		if i > 0 {
			out += ", "
		}
		out += name
	}
	return out
}

// seedOSUpdates runs once per host after the hub starts: an open updates_pending or reboot_pending alert for the host
// counts as open, so a hub restart cannot raise a second opener. It reports false when the store failed; the next
// report retries.
func (s *Service) seedOSUpdates(ctx context.Context, hk hostKey) (osUpdateState, bool) {
	s.osMu.Lock()
	st, done := s.osTrack[hk]
	s.osMu.Unlock()
	if done {
		return st, true
	}
	open, err := s.st.Org(hk.org).OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: seed os update alerts", "host", hk.host, "error", err)
		return osUpdateState{}, false
	}
	for _, a := range open {
		if a.HostID != hk.host {
			continue
		}
		switch a.Kind {
		case model.EventUpdatesPending:
			st.updatesOpen = true
		case model.EventRebootPending:
			st.rebootOpen = true
		}
	}
	return st, true
}

// withOSUpdates fills in the host's last reported update state, null when it has reported none since the hub started.
func (s *Service) withOSUpdates(h model.Host) model.Host {
	s.osMu.Lock()
	defer s.osMu.Unlock()
	if u := s.osLast[hostKey{org: h.OrgID, host: h.ID}]; u != nil {
		c := *u
		h.OSUpdates = &c
	}
	return h
}
