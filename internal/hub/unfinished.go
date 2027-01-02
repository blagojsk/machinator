package hub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// unfinishedText is why work an earlier release left under way is failed.
const unfinishedText = "machinator only monitors: this was not carried out, or not to its end"

// maxUnfinishedSweeps bounds each loop below: the store answers in batches, and every row one hands back is finished,
// so only rows that cannot be written would keep it going.
const maxUnfinishedSweeps = 50

// failUnfinishedWork fails every cloud server that is being created or deleted, every deployment that is queued or
// running and every runbook run that is approved or running. Nothing carries them out any more, and a row left as it
// is would show as under way for ever, or start when an older release is put back.
func (s *Service) failUnfinishedWork(ctx context.Context) {
	across := s.st.Across()
	servers, err := across.CloudServersInFlightAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list cloud servers in flight", "error", err)
	}
	for _, srv := range servers {
		if err := s.st.Org(srv.OrgID).SetCloudServerStatus(ctx, srv.ID, model.CloudServerFailed, srv.IPv4); err != nil {
			s.log.Error("hub: settle cloud server", "server", srv.ID, "error", err)
			continue
		}
		s.emit(ctx, srv.OrgID, model.Event{
			HostID: srv.HostID, Kind: model.EventServerFailed, Subject: srv.Name, Severity: model.Warning,
			Message: fmt.Sprintf("server %s was left %s and may still exist at %s: look there, machinator only monitors",
				srv.Name, srv.Status, srv.Provider),
		})
	}
	for range maxUnfinishedSweeps {
		queued, err := across.QueuedDeploymentsAcrossOrganizations(ctx)
		if err != nil {
			s.log.Error("hub: list queued deployments", "error", err)
			break
		}
		running, err := across.RunningDeploymentsAcrossOrganizations(ctx, s.now().Add(time.Second))
		if err != nil {
			s.log.Error("hub: list running deployments", "error", err)
			break
		}
		if len(queued)+len(running) == 0 {
			break
		}
		for _, d := range append(queued, running...) {
			s.finishDeployment(ctx, d, model.DeploymentFailed, unfinishedText+"\n", "", nil)
		}
	}
	for range maxUnfinishedSweeps {
		approved, err := across.ApprovedRunbookRunsAcrossOrganizations(ctx)
		if err != nil {
			s.log.Error("hub: list approved runbook runs", "error", err)
			return
		}
		// A run finishes from running alone, so an approved one is claimed first.
		for _, run := range approved {
			if _, err := s.st.Org(run.OrgID).ClaimRunbookRun(ctx, run.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log.Error("hub: claim runbook run", "run", run.ID, "error", err)
			}
		}
		running, err := across.RunningRunbookRunsAcrossOrganizations(ctx)
		if err != nil {
			s.log.Error("hub: list running runbook runs", "error", err)
			return
		}
		if len(running) == 0 {
			return
		}
		for _, run := range running {
			runbook, err := s.st.Org(run.OrgID).RunbookByID(ctx, run.RunbookID)
			if err != nil {
				s.log.Error("hub: runbook of run", "run", run.ID, "error", err)
			}
			s.finishRunbookRun(ctx, run, runbook, model.RunFailed, "the upgrade: "+unfinishedText)
		}
	}
}
