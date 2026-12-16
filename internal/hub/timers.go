package hub

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// timerState is what the hub remembers of one host's timers: since when its reports have named unknown units, and
// whether the timers_unknown alert is open. A host has an entry once it is seeded.
type timerState struct {
	since time.Time
	open  bool
}

// diffTimers raises timers_unknown for a host whose reports have named unknown units for a restart quiet window, and
// timers_known for the first report that names none while that alert is open. State moves only once Emit returned.
func (s *Service) diffTimers(ctx context.Context, host model.Host, r model.Report, now time.Time) {
	if r.UnitsFailed {
		return
	}
	hk := hostKey{org: host.OrgID, host: host.ID}
	if !s.seedTimers(ctx, hk) {
		return
	}
	s.timerMu.Lock()
	st := s.timerTrack[hk]
	s.timerMu.Unlock()

	if len(r.UnitsUnknown) == 0 {
		st.since = time.Time{}
		if r.Systemd && st.open {
			err := s.Emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventTimersKnown,
				Message:  "every timer is known again",
				Severity: model.Info,
			})
			if err != nil {
				s.log.Error("hub: store event", "kind", model.EventTimersKnown, "error", err)
			} else {
				st.open = s.hostAlertOpen(ctx, hk, model.EventTimersUnknown, "", true)
			}
		}
		s.setTimers(hk, st)
		return
	}

	if st.since.IsZero() {
		st.since = now
	}
	if !st.open && now.Sub(st.since) >= s.restartQuiet {
		names := append([]string(nil), r.UnitsUnknown...)
		sort.Strings(names)
		err := s.Emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventTimersUnknown,
			Message:  fmt.Sprintf("%s cannot read %s for %s", host.Name, strings.Join(names, ", "), s.restartQuiet),
			Severity: model.Warning,
		})
		if err != nil {
			s.log.Error("hub: store event", "kind", model.EventTimersUnknown, "error", err)
		} else {
			st.open = s.hostAlertOpen(ctx, hk, model.EventTimersUnknown, "", false)
		}
	}
	s.setTimers(hk, st)
}

func (s *Service) setTimers(hk hostKey, st timerState) {
	s.timerMu.Lock()
	s.timerTrack[hk] = st
	s.timerMu.Unlock()
}

// seedTimers runs once per host after the hub starts: an open timers_unknown alert for the host counts as open, so a
// hub restart cannot strand it. It reports whether the host is seeded; a store failure is retried on the next report.
func (s *Service) seedTimers(ctx context.Context, hk hostKey) bool {
	s.timerMu.Lock()
	_, done := s.timerTrack[hk]
	s.timerMu.Unlock()
	if done {
		return true
	}
	open, err := s.st.Org(hk.org).OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: seed timers alerts", "host", hk.host, "error", err)
		return false
	}
	st := timerState{}
	for _, a := range open {
		if a.HostID == hk.host && a.Kind == model.EventTimersUnknown {
			st.open = true
		}
	}
	s.setTimers(hk, st)
	return true
}
