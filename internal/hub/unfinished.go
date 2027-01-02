package hub

import (
	"context"
	"fmt"

	"github.com/blagojsk/machinator/internal/model"
)

// unfinishedText is why work an earlier release left under way is failed.
const unfinishedText = "machinator only monitors: this was not carried out, or not to its end"

// failUnfinishedWork fails every cloud server that is being created or deleted, every deployment that is queued or
// running, every backup that is running and every runbook run that waits or is running. Nothing carries them out any
// more, and a row left as it is would show as under way for ever, or start when an older release is put back.
func (s *Service) failUnfinishedWork(ctx context.Context) {
	servers, err := s.st.Across().FailUnfinishedWorkAcrossOrganizations(ctx, unfinishedText)
	if err != nil {
		s.log.Error("hub: fail unfinished work", "error", err)
		return
	}
	for _, srv := range servers {
		s.emit(ctx, srv.OrgID, model.Event{
			HostID: srv.HostID, Kind: model.EventServerFailed, Subject: srv.Name, Severity: model.Warning,
			Message: fmt.Sprintf("server %s was left %s and may still exist at %s: look there, machinator only monitors",
				srv.Name, srv.Status, srv.Provider),
		})
	}
}
