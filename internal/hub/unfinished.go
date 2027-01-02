package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// unfinishedText is why work an earlier release left under way is failed.
const unfinishedText = "machinator only monitors: this was not carried out, or not to its end"

// failUnfinishedWork fails every cloud server that is being created or deleted, every deployment that is queued or
// running, every backup that is running and every runbook run that waits or is running. Nothing carries them out any
// more, and a row left as it is would show as under way for ever, or start when an older release is put back. Each is
// one event, since no page lists those rows; none of these kinds opens an alert, which nothing would resolve.
func (s *Service) failUnfinishedWork(ctx context.Context) {
	events, err := s.st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, unfinishedText, s.describeUnfinished)
	if err != nil {
		s.log.Error("hub: fail unfinished work", "error", err)
		return
	}
	for _, e := range events {
		s.afterEvent(context.WithoutCancel(ctx), e.OrgID, e.Event)
	}
}

// describeUnfinished makes the one warning for each thing left under way.
func (s *Service) describeUnfinished(left store.Unfinished) []store.OrgEvent {
	var events []store.OrgEvent
	at := s.now()
	warn := func(orgID, hostID, kind, subject, format string, args ...any) {
		events = append(events, store.OrgEvent{OrgID: orgID, Event: model.Event{
			At: at, HostID: hostID, Kind: kind, Subject: subject, Severity: model.Warning,
			Message: fmt.Sprintf(format, args...),
		}})
	}
	for _, d := range left.Deployments {
		how := "queued and did not start: machinator only monitors"
		if d.Status == "running" {
			how = "running and may be half done on " + strings.Join(d.Hosts, ", ") + ": look there, machinator only monitors"
		}
		warn(d.OrgID, d.HostID, model.EventDeployFailed, d.Application,
			"%s %d of %s was left %s", d.Kind, d.Number, d.Application, how)
	}
	for _, b := range left.Backups {
		warn(b.OrgID, b.HostID, model.EventBackupFailed, b.Database,
			"a backup of %s was left running and may be incomplete: machinator only monitors", b.Database)
	}
	for _, r := range left.Runs {
		how := "waiting for an approval and did not start: machinator only monitors"
		switch r.Status {
		case "approved":
			how = "approved and did not start: machinator only monitors"
		case "running":
			how = "running and may be half done: look at what its steps act on, machinator only monitors"
		}
		warn(r.OrgID, "", model.EventRunbookFailed, r.Runbook, "run %s of runbook %s was left %s", r.ID, r.Runbook, how)
	}
	for _, srv := range left.Servers {
		warn(srv.OrgID, srv.HostID, model.EventServerFailed, srv.Name,
			"server %s was left %s and may still exist at %s: look there, machinator only monitors",
			srv.Name, srv.Status, srv.Provider)
	}
	return events
}
