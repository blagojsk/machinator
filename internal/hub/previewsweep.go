package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// previewClaimGrace is added to the deploy timeout to make a removal's claim: no second hub sends the command while
// the first one still waits for its answer.
const previewClaimGrace = 5 * time.Minute

// owedDeployGrace is how long a deploy is owed before the sweep queues it: the request that made the preview is
// still queueing it until then.
const owedDeployGrace = time.Minute

// maxPreviewError bounds what a host's answer leaves on a preview's row.
const maxPreviewError = 500

// startPreviewSweep starts one sweep unless the previous one is still running.
func (s *Service) startPreviewSweep(ctx context.Context) {
	if s.deferWork {
		return
	}
	select {
	case <-s.previewSweeping:
	default:
		return
	}
	runCtx := context.WithoutCancel(ctx)
	s.background(func() {
		defer func() { s.previewSweeping <- struct{}{} }()
		s.sweepPreviews(runCtx)
	})
}

// sweepPreviews is one sweep: previews past their age go to removing, the deploys owed for more than a minute are
// queued, and every removing preview is carried one step
// further, each on a goroutine of its own because a removal waits on a host for as long as a deploy may take. It
// returns when they have.
func (s *Service) sweepPreviews(ctx context.Context) {
	s.expirePreviews(ctx)
	s.queueOwedPreviews(ctx)
	removing, err := s.st.Across().RemovingPreviewsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list removing previews", "error", err)
		return
	}
	var wg sync.WaitGroup
	for _, pv := range removing {
		wg.Add(1)
		go func() {
			defer wg.Done()
			one, cancel := context.WithTimeout(ctx, s.deployTimeout+deployGrace)
			defer cancel()
			s.removePreview(one, pv)
		}()
	}
	wg.Wait()
}

// expirePreviews marks removing, with the reason expired, every active preview not deployed within its age limit.
func (s *Service) expirePreviews(ctx context.Context) {
	due, err := s.st.Across().ExpiredPreviewsAcrossOrganizations(ctx, s.now())
	if err != nil {
		s.log.Error("hub: list expired previews", "error", err)
		return
	}
	for _, pv := range due {
		org := s.st.Org(pv.OrgID)
		moved, err := org.MarkPreviewRemoving(ctx, pv.ID, model.RemovalExpired)
		if err != nil {
			s.log.Error("hub: expire a preview", "preview", pv.ID, "error", err)
			continue
		}
		if moved {
			s.emit(ctx, pv.OrgID, model.Event{
				Kind: model.EventAction, Subject: pv.Name, Severity: model.Info, Actor: PreviewActor,
				Message: fmt.Sprintf("preview %s of %s removal requested by %s: not deployed within its age limit",
					pv.Name, s.previewBaseName(ctx, org, pv), PreviewActor),
			})
		}
	}
}

// queueOwedPreviews queues the deploy of every active preview that has owed one for longer than the grace. A failure
// is logged, and left on the row as its last_error when that says something new, and the deploy stays owed for the
// next sweep.
func (s *Service) queueOwedPreviews(ctx context.Context) {
	owed, err := s.st.Across().OwedPreviewDeploysAcrossOrganizations(ctx, s.now().Add(-owedDeployGrace))
	if err != nil {
		s.log.Error("hub: list owed preview deploys", "error", err)
		return
	}
	for _, pv := range owed {
		if err := s.requireOpenOrganization(ctx, pv.OrgID); err != nil {
			continue
		}
		org := s.st.Org(pv.OrgID)
		if _, _, err := s.queueOwedPreview(ctx, org, pv, PreviewActor); err != nil {
			s.log.Error("hub: deploy an owed preview", "preview", pv.ID, "error", err)
			text := previewNotQueued
			if errors.Is(err, store.ErrNoHosts) {
				text += ": " + store.ErrNoHosts.Error()
			}
			if text == pv.LastError {
				continue
			}
			if setErr := org.SetPreviewNotQueued(context.WithoutCancel(ctx), pv.ApplicationID, text); setErr != nil {
				s.log.Error("hub: preview error", "preview", pv.ID, "error", setErr)
			}
		}
	}
}

// removePreview carries one removing preview one step: it sends the command, or finishes the removal once a report
// shows the stack is gone. Whatever it cannot do is left on the row for the next sweep, which resumes from the
// columns.
func (s *Service) removePreview(ctx context.Context, pv model.Preview) {
	if err := s.requireOpenOrganization(ctx, pv.OrgID); err != nil {
		return
	}
	org := s.st.Org(pv.OrgID)
	claimed, err := s.st.Across().ClaimPreviewRemoval(ctx, pv.ID, s.now(), s.now().Add(-(s.deployTimeout + previewClaimGrace)))
	if err != nil {
		s.log.Error("hub: claim a preview removal", "preview", pv.ID, "error", err)
		return
	}
	if !claimed {
		return
	}
	app, err := org.ApplicationByID(ctx, pv.ApplicationID)
	if err != nil {
		// The application is already gone: nothing is left on any host that this hub could find, and the row ends.
		if errors.Is(err, store.ErrNotFound) {
			s.finishPreview(ctx, org, pv, "", "")
		}
		return
	}
	busy, err := s.deploymentInFlight(ctx, org, app.ID)
	if err != nil || busy {
		s.releasePreviewClaim(ctx, org, pv)
		return
	}
	project, env, err := s.previewNames(ctx, org, app)
	if err != nil {
		s.failPreviewRemoval(ctx, org, pv, "the project or the environment cannot be read")
		return
	}
	composeProject, err := model.ComposeProject(project, env, app.Name, app.ID)
	if err != nil {
		s.failPreviewRemoval(ctx, org, pv, "the compose project's name is not usable")
		return
	}
	host, err := s.previewHostOf(ctx, org, app)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// No host holds it any more, so there is no stack to wait for.
			s.finishPreview(ctx, org, pv, "", composeProject)
			return
		}
		s.failPreviewRemoval(ctx, org, pv, "the host cannot be read")
		return
	}
	if pv.DownedAt != nil {
		s.afterRemovalCommand(ctx, org, pv, app, host, composeProject)
		return
	}
	cmd, err := s.newCommand(model.RemoveApplication, app.Name, 0, "", "")
	if err != nil {
		s.failPreviewRemoval(ctx, org, pv, "the command could not be built")
		return
	}
	cmd.Deploy = &model.DeploySpec{
		ApplicationID: app.ID, ApplicationName: app.Name, Project: project, Environment: env, Kind: app.Kind,
	}
	res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
	switch {
	case err != nil:
		s.failPreviewRemoval(ctx, org, pv, err.Error())
	case !res.OK:
		s.failPreviewRemoval(ctx, org, pv, res.Error)
	default:
		if err := org.SetPreviewDowned(ctx, pv.ID, s.now()); err != nil {
			s.log.Error("hub: record a preview's removal", "preview", pv.ID, "error", err)
		}
	}
}

// afterRemovalCommand is the step after the host answered: the removal ends only on a report newer than the answer
// that shows no container of the preview's compose project. A report that still shows one clears the answer, and the
// command goes again.
func (s *Service) afterRemovalCommand(ctx context.Context, org *store.OrgStore, pv model.Preview,
	app model.Application, host model.Host, composeProject string) {
	fresh, err := org.HostByID(ctx, host.ID)
	if err != nil {
		s.releasePreviewClaim(ctx, org, pv)
		return
	}
	if !fresh.LastSeen.After(*pv.DownedAt) {
		s.releasePreviewClaim(ctx, org, pv)
		return
	}
	containers, err := org.Containers(ctx, host.ID, "")
	if err != nil {
		s.releasePreviewClaim(ctx, org, pv)
		return
	}
	for _, c := range containers {
		if c.Labels[composeProjectLabel] == composeProject {
			s.failPreviewRemoval(ctx, org, pv, "the stack is still on the host after the command answered")
			return
		}
	}
	s.finishPreview(ctx, org, pv, host.ID, composeProject)
}

// previewNames is the project and environment names a preview's compose project is made of.
func (s *Service) previewNames(ctx context.Context, org *store.OrgStore, app model.Application) (project, env string, _ error) {
	p, err := org.ProjectByID(ctx, app.ProjectID)
	if err != nil {
		return "", "", err
	}
	e, err := org.EnvironmentByID(ctx, app.EnvironmentID)
	if err != nil {
		return "", "", err
	}
	return p.Name, e.Name, nil
}

// previewHostOf is the host a preview's application runs on.
func (s *Service) previewHostOf(ctx context.Context, org *store.OrgStore, app model.Application) (model.Host, error) {
	if len(app.Hosts) == 0 {
		return model.Host{}, store.ErrNotFound
	}
	return org.HostByID(ctx, app.Hosts[0])
}

// deploymentInFlight reports whether an application has a deployment queued or running: the sweep does not send the
// command then, so a stack is never brought down under a deploy that is bringing it up.
func (s *Service) deploymentInFlight(ctx context.Context, org *store.OrgStore, applicationID string) (bool, error) {
	rows, err := org.ListDeployments(ctx, applicationID, 20)
	if err != nil {
		return false, err
	}
	for _, d := range rows {
		if d.Status == model.DeploymentQueued || d.Status == model.DeploymentRunning {
			return true, nil
		}
	}
	return false, nil
}

// releasePreviewClaim clears a claim so the next sweep takes the removal at once.
func (s *Service) releasePreviewClaim(ctx context.Context, org *store.OrgStore, pv model.Preview) {
	if err := org.ReleasePreviewClaim(ctx, pv.ID); err != nil {
		s.log.Error("hub: release a preview claim", "preview", pv.ID, "error", err)
	}
}

// cutOnRune cuts text to at most limit bytes without splitting a character, which PostgreSQL would refuse.
func cutOnRune(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// failPreviewRemoval records a removal that did not end. The text stays on the row, which is read through the
// project; the event names the preview and not what the host printed. The event is written on the first failure and
// on every sixtieth after it, so an offline host does not fill the log.
func (s *Service) failPreviewRemoval(ctx context.Context, org *store.OrgStore, pv model.Preview, text string) {
	text = strings.TrimSpace(text)
	text = cutOnRune(text, maxPreviewError)
	attempts, err := org.FailPreviewRemoval(ctx, pv.ID, text)
	if err != nil {
		s.log.Error("hub: record a failed preview removal", "preview", pv.ID, "error", err)
		return
	}
	if attempts%60 == 1 {
		s.emit(ctx, pv.OrgID, model.Event{
			Kind: model.EventPreviewRemovalFailed, Subject: pv.Name, Severity: model.Warning, Actor: PreviewActor,
			Message: fmt.Sprintf("preview %s of %s could not be removed", pv.Name, s.previewBaseName(ctx, org, pv)),
		})
	}
}

// finishPreview ends a removal: the row and the application go in one transaction, and the alerts the stack's going
// opened are resolved, whole under removalEndMu so that a report cannot read the row, lose it to the delete and then
// open an alert after the resolve has run.
func (s *Service) finishPreview(ctx context.Context, org *store.OrgStore, pv model.Preview, hostID, composeProject string) {
	if s.beforeRemovalEnd != nil {
		s.beforeRemovalEnd("preview")
	}
	s.removalEndMu.Lock()
	defer s.removalEndMu.Unlock()
	was, err := org.FinishPreviewRemoval(ctx, pv.ID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("hub: finish a preview removal", "preview", pv.ID, "error", err)
		}
		return
	}
	if composeProject != "" {
		s.resolvePreviewAlerts(ctx, org, composeProject)
	}
	if hostID != "" {
		s.recordFinishedRemoval(finishedKey{kind: finishedPreview, org: pv.OrgID, host: hostID, subject: was.ApplicationID})
		// Its domains went with the application; the host is sent the route set again so they stop being served.
		s.configureProxy(ctx, pv.OrgID, hostID)
	}
	s.emit(ctx, pv.OrgID, model.Event{
		Kind: model.EventPreviewRemoved, Subject: was.Name, Severity: model.Info, Actor: PreviewActor,
		Message: fmt.Sprintf("preview %s of %s removed (%s)", was.Name, s.previewBaseName(ctx, org, was), was.RemovalReason),
	})
}

// resolvePreviewAlerts resolves every open container_exited and stack_degraded alert of a compose project, each with
// its recovery event, as a destroyed database's are.
func (s *Service) resolvePreviewAlerts(ctx context.Context, org *store.OrgStore, composeProject string) {
	alerts, err := org.OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: list open alerts for a removed preview", "project", composeProject, "error", err)
		return
	}
	for _, a := range alerts {
		switch {
		case a.Kind == model.EventContainerExited && strings.HasPrefix(a.Subject, composeProject+"-"):
			s.emit(ctx, org.OrgID(), model.Event{
				HostID: a.HostID, Kind: model.EventContainerRecovered, Subject: a.Subject, Severity: model.Info,
				Message: a.Subject + " was removed with its preview",
			})
		case a.Kind == model.EventStackDegraded && a.Subject == composeProject:
			s.emit(ctx, org.OrgID(), model.Event{
				HostID: a.HostID, Kind: model.EventStackRecovered, Subject: a.Subject, Severity: model.Info,
				Message: "stack " + a.Subject + " was removed with its preview",
			})
		}
	}
}

// previewRemoved is the removal rule for a preview's containers: a container whose compose project ends in an
// application id left a report on purpose when a removing preview names that application, or when the hub finished
// removing that application from this host within the window. A stack the hub did not remove is never silenced, and a
// database's container is the database rule's alone. Ingest asks under removalEndMu, which the finish holds while
// it writes the record.
func (s *Service) previewRemoved(ctx context.Context, host model.Host, container model.Container) bool {
	if _, database := model.DatabaseIDFromContainer(container.Name); database {
		return false
	}
	id, ok := composeProjectTrailingID(container.Labels[composeProjectLabel])
	if !ok {
		return false
	}
	if _, err := s.st.Org(host.OrgID).RemovingPreviewByApplication(ctx, id); err == nil {
		return true
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Error("hub: ingest: preview record", "application", id, "error", err)
		return false
	}
	return s.removedWithinWindow(finishedKey{kind: finishedPreview, org: host.OrgID, host: host.ID, subject: id})
}
