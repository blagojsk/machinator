package hub

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// hostKey names one host of one organization.
type hostKey struct{ org, host string }

// restartKey names the thing a restart alert is about: a unit or a container of one host.
type restartKey struct {
	hostKey
	kind    string
	subject string
}

// diffRestarts raises a restarted event for every unit and container this report says restarted, and a steady event
// for every one that restarted before and has now gone a quiet window without. The time of the last rise is memory
// only, so the first report a host sends after the hub starts seeds it from the alerts still open.
func (s *Service) diffRestarts(ctx context.Context, host model.Host, r model.Report, now time.Time) {
	hk := hostKey{org: host.OrgID, host: host.ID}
	s.seedRestarts(ctx, hk, now)

	rose := make(map[restartKey]struct{})
	rise := func(kind, subject, message string) {
		key := restartKey{hostKey: hk, kind: kind, subject: subject}
		rose[key] = struct{}{}
		s.restartMu.Lock()
		s.restartLast[key] = now
		s.restartMu.Unlock()
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     kind,
			Subject:  subject,
			Message:  message,
			Severity: model.Warning,
		})
	}
	for _, u := range r.Units {
		if u.RestartsSince > 0 {
			rise(model.EventUnitRestarted, u.Name, fmt.Sprintf("%s restarted %d time(s)", u.Name, u.RestartsSince))
		}
	}
	for _, c := range r.ContainerSamples {
		if c.RestartsSince > 0 && !model.IsVerifyContainer(c.Name) {
			rise(model.EventContainerRestarted, c.Name, fmt.Sprintf("%s restarted %d time(s)", c.Name, c.RestartsSince))
		}
	}

	var steady []restartKey
	s.restartMu.Lock()
	for key, last := range s.restartLast {
		if key.hostKey != hk || now.Sub(last) < s.restartQuiet {
			continue
		}
		if (r.UnitsFailed || r.RestartsUnknown) && key.kind == model.EventUnitRestarted {
			continue
		}
		if r.ContainersFailed && key.kind == model.EventContainerRestarted {
			continue
		}
		if _, again := rose[key]; again {
			continue
		}
		steady = append(steady, key)
	}
	s.restartMu.Unlock()

	sort.Slice(steady, func(i, j int) bool {
		if steady[i].kind != steady[j].kind {
			return steady[i].kind < steady[j].kind
		}
		return steady[i].subject < steady[j].subject
	})
	for _, key := range steady {
		kind := model.EventUnitSteady
		if key.kind == model.EventContainerRestarted {
			kind = model.EventContainerSteady
		}
		err := s.Emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     kind,
			Subject:  key.subject,
			Message:  fmt.Sprintf("%s has not restarted for %s", key.subject, s.restartQuiet),
			Severity: model.Info,
		})
		if err != nil {
			s.log.Error("hub: store event", "kind", kind, "subject", key.subject, "error", err)
			continue
		}
		if s.restartAlertOpen(ctx, key) {
			continue
		}
		s.restartMu.Lock()
		if last, ok := s.restartLast[key]; ok && now.Sub(last) >= s.restartQuiet {
			delete(s.restartLast, key)
		}
		s.restartMu.Unlock()
	}
}

// restartAlertOpen reports whether the restart alert for key is still open, or cannot be told.
func (s *Service) restartAlertOpen(ctx context.Context, key restartKey) bool {
	return s.hostAlertOpen(ctx, key.hostKey, key.kind, key.subject, true)
}

// hostAlertOpen reports whether the alert of a kind and subject on a host is open, or unreadable when that cannot be
// told: Emit does not return a handler's failure, so only the alert's own row says an event opened or resolved it.
func (s *Service) hostAlertOpen(ctx context.Context, hk hostKey, kind, subject string, unreadable bool) bool {
	open, err := s.st.Org(hk.org).OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: check alert", "kind", kind, "subject", subject, "error", err)
		return unreadable
	}
	for _, a := range open {
		if a.Kind == kind && a.HostID == hk.host && a.Subject == subject {
			return true
		}
	}
	return false
}

// seedRestarts runs once per host after the hub starts: every restart alert still open for the host counts as
// having risen now, so a hub restart cannot strand it open. A store failure is retried on the host's next report.
func (s *Service) seedRestarts(ctx context.Context, hk hostKey, now time.Time) {
	s.restartMu.Lock()
	_, done := s.restartSeeded[hk]
	s.restartMu.Unlock()
	if done {
		return
	}
	open, err := s.st.Org(hk.org).OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: seed restart alerts", "host", hk.host, "error", err)
		return
	}
	s.restartMu.Lock()
	defer s.restartMu.Unlock()
	s.restartSeeded[hk] = struct{}{}
	for _, a := range open {
		if a.HostID != hk.host || (a.Kind != model.EventUnitRestarted && a.Kind != model.EventContainerRestarted) {
			continue
		}
		key := restartKey{hostKey: hk, kind: a.Kind, subject: a.Subject}
		if _, tracked := s.restartLast[key]; !tracked {
			s.restartLast[key] = now
		}
	}
}
