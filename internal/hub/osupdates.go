package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// diffOSUpdates opens updates_pending and reboot_pending once the agent's first-seen times are older than their
// windows, and resolves each when its time is null again; it leaves the updates alert alone while the report's
// security count is null. The first-seen times belong to the agent, which keeps them across restarts. A report without
// os_updates changes nothing.
func (s *Service) diffOSUpdates(ctx context.Context, host model.Host, r model.Report, open openAlerts, now time.Time) {
	if r.OSUpdates == nil {
		return
	}
	u := *r.OSUpdates

	// A null security count is the agent saying it does not know, so security_since says nothing either way.
	if u.Security != nil {
		s.diffOSAlert(ctx, host, open, u.SecuritySince, s.securityUpdatesMax, now, osAlert{
			opens: model.EventUpdatesPending, resolves: model.EventUpdatesApplied,
			openMessage: fmt.Sprintf("%s has had %d security update(s) waiting since %s",
				host.Name, *u.Security, sinceText(u.SecuritySince)),
			resolveMessage: host.Name + " has no security updates waiting",
		})
	}
	s.diffOSAlert(ctx, host, open, u.RebootRequiredSince, s.rebootMax, now, osAlert{
		opens: model.EventRebootPending, resolves: model.EventRebootDone,
		openMessage: fmt.Sprintf("%s has needed a reboot since %s%s",
			host.Name, sinceText(u.RebootRequiredSince), packagesText(u.RebootPackages)),
		resolveMessage: host.Name + " no longer needs a reboot",
	})
}

// osAlert is the pair of events one alert of diffOSUpdates raises and resolves.
type osAlert struct {
	opens, resolves string
	openMessage     string
	resolveMessage  string
}

// diffOSAlert opens or resolves one alert when its time calls for it.
func (s *Service) diffOSAlert(ctx context.Context, host model.Host, open openAlerts, since *time.Time,
	window time.Duration, now time.Time, a osAlert) {
	raised := open.has(a.opens, "")
	switch {
	case since == nil && raised:
		s.emit(ctx, host.OrgID, model.Event{
			At: now, HostID: host.ID, Kind: a.resolves, Message: a.resolveMessage, Severity: model.Info,
		})
	case since != nil && !raised && now.Sub(*since) > window:
		s.emit(ctx, host.OrgID, model.Event{
			At: now, HostID: host.ID, Kind: a.opens, Message: a.openMessage, Severity: model.Warning,
		})
	}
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

// rememberOSUpdates keeps a report's update state for withOSUpdates. One without os_updates changes nothing.
func (s *Service) rememberOSUpdates(hk hostKey, r model.Report) {
	if r.OSUpdates == nil {
		return
	}
	u := *r.OSUpdates
	s.osMu.Lock()
	defer s.osMu.Unlock()
	s.osLast[hk] = &u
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
