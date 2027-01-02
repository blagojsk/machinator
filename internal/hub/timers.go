package hub

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// diffTimers raises timers_unknown for a host whose reports have named unknown units for a restart quiet window, and
// timers_known for a report that names none while that alert is open. Since when they have been unknown is memory only.
func (s *Service) diffTimers(ctx context.Context, host model.Host, r model.Report, open openAlerts, now time.Time) {
	if r.UnitsFailed {
		return
	}
	hk := hostKey{org: host.OrgID, host: host.ID}
	raised := open.has(model.EventTimersUnknown, "")
	if len(r.UnitsUnknown) == 0 {
		s.timerMu.Lock()
		delete(s.timerSince, hk)
		s.timerMu.Unlock()
		if r.Systemd && raised {
			s.emit(ctx, host.OrgID, model.Event{
				At:       now,
				HostID:   host.ID,
				Kind:     model.EventTimersKnown,
				Message:  "every timer is known again",
				Severity: model.Info,
			})
		}
		return
	}

	s.timerMu.Lock()
	since, ok := s.timerSince[hk]
	if !ok {
		since = now
		s.timerSince[hk] = now
	}
	s.timerMu.Unlock()
	if !raised && now.Sub(since) >= s.restartQuiet {
		names := append([]string(nil), r.UnitsUnknown...)
		sort.Strings(names)
		s.emit(ctx, host.OrgID, model.Event{
			At:       now,
			HostID:   host.ID,
			Kind:     model.EventTimersUnknown,
			Message:  fmt.Sprintf("%s cannot read %s for %s", host.Name, strings.Join(names, ", "), s.restartQuiet),
			Severity: model.Warning,
		})
	}
}
