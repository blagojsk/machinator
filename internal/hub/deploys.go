package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// A deploy is a row before it is a command. Deploy and Rollback write one
// queued deployment per host and return them; the dispatcher below claims
// each row, sends the host the command it describes, and writes back what
// came home. Nothing that answers a request ever waits on an agent.
//
// The row is the queue, not the broker's in-memory list, and that is what
// lets the management CLI queue a deploy against a database with no hub
// process of its own attached to it, and what stops a hub restart from
// losing a deploy that had not been handed over yet.

// The errors a caller distinguishes, beside the ones in hub.go.
var (
	// ErrNoHosts is returned when an application that names no hosts is
	// asked to deploy: there is nowhere to send it.
	ErrNoHosts = errors.New("the application runs on no hosts")
	// ErrNothingToRollBackTo is returned when an application has no earlier
	// succeeded deployment to put back.
	ErrNothingToRollBackTo = errors.New("no earlier succeeded deployment")
	// ErrInvalidRef is returned when a deploy names a ref that could not be
	// handed to git as one.
	ErrInvalidRef = errors.New("invalid ref")
)

// HookActor is the actor a deploy triggered by a signed webhook records. It
// is not a token and not a user: the credential was the signature over the
// request body, and the event log should say so rather than name whoever
// created the hook months ago.
const HookActor = "hook"

// hookSignatureHeader carries the signature a webhook is verified by:
// "sha256=" and the hex HMAC-SHA256 of the raw request body under the
// application's own hook secret. The name is the one every git host already
// sends, so a repository needs no adapter to reach this endpoint.
const hookSignatureHeader = "X-Hub-Signature-256"

// HookSignatureHeader is the header name a webhook's signature travels in.
func HookSignatureHeader() string { return hookSignatureHeader }

// Deploy queues the application on every host it runs on and returns the
// rows straight away, still queued: the agent has minutes of work ahead of
// it and no request waits for that.
//
// ref overrides the application's own source ref for this one deploy -- a
// branch, a tag or a commit -- and is empty for the ordinary case of
// deploying whatever the application points at. It is recorded on the row
// rather than only in the command, because the row is the queue and the hub
// that dispatches it may not be the process that wrote it.
//
// actor is who asked, for the rows and the event. It is the principal's own
// actor unless a caller has one the principal cannot express -- the webhook,
// whose credential is a signature and not a token.
func (s *Service) Deploy(ctx context.Context, p model.Principal, app model.Application, ref, actor string) ([]model.Deployment, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return nil, err
	}
	if err := refuseAct(); err != nil {
		return nil, err
	}
	if ref != "" && !model.ValidRef(ref) {
		return nil, fmt.Errorf("%q is not a branch, a tag or a commit: %w", ref, ErrInvalidRef)
	}
	return s.queueDeployments(ctx, p, app,
		model.Deployment{Kind: model.DeployKind, Ref: ref, Actor: orActor(actor, p)})
}

// Rollback queues every host of the application back onto an earlier
// deployment's image set. to names that deployment; empty means the
// application's previous succeeded one -- the set that was running before
// the one running now.
//
// One deployment, not one per host: a rollback is "put deployment 7 back",
// and every host gets the image set deployment 7 recorded. An application
// whose hosts somehow ran different images is the case this deliberately
// collapses rather than the case it serves.
func (s *Service) Rollback(ctx context.Context, p model.Principal, app model.Application, to, actor string) ([]model.Deployment, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return nil, err
	}
	if err := refuseAct(); err != nil {
		return nil, err
	}
	target, err := s.rollbackTarget(ctx, p, app, to)
	if err != nil {
		return nil, err
	}
	return s.queueDeployments(ctx, p, app, model.Deployment{
		Kind:       model.RollbackKind,
		RollbackOf: target.ID,
		Commit:     target.Commit,
		ImageSet:   target.ImageSet,
		Actor:      orActor(actor, p),
	})
}

// rollbackTarget finds the deployment a rollback is going back to.
func (s *Service) rollbackTarget(ctx context.Context, p model.Principal, app model.Application, to string) (model.Deployment, error) {
	if to != "" {
		target, err := s.org(p).DeploymentByID(ctx, to)
		if err != nil {
			return model.Deployment{}, err
		}
		// A deployment of another application is not this one's to go back
		// to, and saying so here is what keeps a path that names both
		// consistent.
		if target.ApplicationID != app.ID {
			return model.Deployment{}, fmt.Errorf("deployment %q: %w", to, store.ErrNotFound)
		}
		if target.Status != model.DeploymentSucceeded {
			return model.Deployment{}, fmt.Errorf("deployment %d did not succeed: %w", target.Number, ErrNothingToRollBackTo)
		}
		return target, nil
	}
	history, err := s.org(p).ListDeployments(ctx, app.ID, 0)
	if err != nil {
		return model.Deployment{}, err
	}
	target, ok := model.PreviousSucceededDeployment(history)
	if !ok {
		return model.Deployment{}, fmt.Errorf("%s: %w", app.Name, ErrNothingToRollBackTo)
	}
	return target, nil
}

// queueDeployments writes the rows and starts the dispatch that claims them.
// The action event is written here, once per deploy rather than once per
// host: asking for a deploy is one act, and one line per host would bury the
// log of a fleet.
//
// An application with a build host is the one case where the rows are not one
// per host it runs on. The act writes a single row, on the builder, whose
// command builds the image and pushes it; the rows for the hosts that run the
// application are written by [Service.queueBuiltDeployment] once that has
// succeeded, so a row that exists is always one that can be carried out on
// its own -- which is what the dispatch a restart runs depends on.
func (s *Service) queueDeployments(ctx context.Context, p model.Principal, app model.Application, template model.Deployment) ([]model.Deployment, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return nil, err
	}
	if err := refuseAct(); err != nil {
		return nil, err
	}
	if len(app.Hosts) == 0 {
		return nil, fmt.Errorf("%s: %w", app.Name, ErrNoHosts)
	}
	hosts := app.Hosts
	verb := "deploy of"
	switch {
	case template.Kind == model.RollbackKind:
		verb = "rollback of"
	case app.BuildHostID != "":
		hosts = []string{app.BuildHostID}
		verb = "build of"
	}
	template.ApplicationID = app.ID
	rows, err := s.org(p).AddDeployments(ctx, template, hosts)
	if err != nil {
		return nil, err
	}
	s.announceDeployments(ctx, p.OrgID, app.Name, verb, template.Actor, rows)
	return rows, nil
}

// announceDeployments writes the action event of a deploy whose rows are inserted and starts the dispatch that
// claims them.
func (s *Service) announceDeployments(ctx context.Context, orgID, name, verb, actor string, rows []model.Deployment) {
	s.emit(ctx, orgID, model.Event{
		Kind:     model.EventAction,
		Subject:  name,
		Message:  fmt.Sprintf("%s %s to %d host(s) requested by %s", verb, name, len(rows), actor),
		Severity: model.Info,
		Actor:    actor,
	})
	// Detached from the request: the caller has its rows and is about to
	// answer, and the deploy runs for as long as the host needs. One
	// goroutine per row is right here and only here: an act writes one row
	// per host, so no two of these share a host to be ordered against.
	for _, row := range rows {
		s.startDeployment(ctx, row)
	}
}

// queueBuiltDeployment writes the rows that run what a build host just built:
// one per host the application names, each carrying the image set the build
// recorded, so every one of them is a plain image deploy of a reference that
// already exists in the registry.
//
// It is a second act with a number of its own, not more rows under the
// build's. A build and a deploy are two things that happen on two machines,
// each with its own log and its own outcome, and giving them one number would
// make "deployment 7 on host x" mean two different jobs.
//
// A hub that stops between the two leaves the image pushed and no deploy
// queued. Nothing recovers that, deliberately: the tag carries the commit, so
// the next deploy of the same commit finds the image already built and is the
// cheap half of the work.
func (s *Service) queueBuiltDeployment(ctx context.Context, app model.Application, build model.Deployment) {
	if len(build.ImageSet) == 0 {
		s.log.Error("hub: build recorded no image", "deployment", build.ID, "application", app.ID)
		return
	}
	p := model.Principal{OrgID: build.OrgID, Reach: model.ReachAll()}
	_, err := s.queueDeployments(ctx, p, model.Application{
		ID: app.ID, OrgID: app.OrgID, Name: app.Name, Hosts: app.Hosts,
		// The build host is deliberately left out: this act is the deploy,
		// and putting it back would queue a second build of what was just
		// built.
	}, model.Deployment{
		Kind:     model.DeployKind,
		Ref:      build.Commit,
		Commit:   build.Commit,
		ImageSet: build.ImageSet,
		Actor:    build.Actor,
	})
	if err != nil {
		s.log.Error("hub: queue the deploy of a built image", "application", app.ID, "error", err)
	}
}

// Deployments returns an application's deployments, newest first, without
// their logs.
func (s *Service) Deployments(ctx context.Context, p model.Principal, applicationID string, limit int) ([]model.Deployment, error) {
	if _, err := s.Application(ctx, p, applicationID); err != nil {
		return nil, err
	}
	return s.org(p).ListDeployments(ctx, applicationID, limit)
}

// LatestDeploymentsPerApplication returns the newest few deployments of
// every application in the organization, without their logs. It is what the
// projects page reads once for a whole fleet, instead of asking each
// application in turn.
func (s *Service) LatestDeploymentsPerApplication(ctx context.Context, p model.Principal, perApplication int) ([]model.Deployment, error) {
	deployments, err := s.org(p).LatestDeploymentsPerApplication(ctx, perApplication)
	if err != nil || p.Reach.All() {
		return deployments, err
	}
	projects, err := s.applicationProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	kept := make([]model.Deployment, 0, len(deployments))
	for _, d := range deployments {
		if p.Reach.Reaches(projects[d.ApplicationID]) {
			kept = append(kept, d)
		}
	}
	return kept, nil
}

// Deployment returns one deployment, its build log included, and — while it
// is running on this hub process — the stream its build log is arriving on,
// so a page can show the build happening rather than waiting for it.
func (s *Service) Deployment(ctx context.Context, p model.Principal, id string) (model.Deployment, error) {
	d, err := s.org(p).DeploymentByID(ctx, id)
	if err != nil {
		return model.Deployment{}, err
	}
	if !p.Reach.All() {
		project, err := s.projectOfApplication(ctx, p, d.ApplicationID)
		if err == nil {
			err = reaches(p, project)
		}
		if err != nil {
			return model.Deployment{}, err
		}
	}
	d.StreamID = s.streamForDeployment(d.ID)
	return d, nil
}

// CreateHookSecret rolls the webhook secret an application's deploy hook is
// signed with, replacing whatever it had, and returns it once. Rotating one
// is the same call: there is nothing to read back afterwards.
func (s *Service) CreateHookSecret(ctx context.Context, p model.Principal, app model.Application) (string, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return "", err
	}
	if err := refuseAct(); err != nil {
		return "", err
	}
	secret, err := s.org(p).SetHookSecret(ctx, app.ID)
	if err != nil {
		return "", err
	}
	s.action(ctx, p, app.Name, fmt.Sprintf("deploy hook secret for %s rolled by %s", app.Name, p.Actor()))
	return secret, nil
}

// HookDeploy verifies a webhook's signature over body and, if it holds,
// deploys the application it names.
//
// Every refusal is [store.ErrNotFound] -- an application id nobody holds, an
// application with no hook, a missing signature, a wrong one -- so the
// endpoint answers 404 to all of them and a caller cannot use it to find out
// which applications exist.
func (s *Service) HookDeploy(ctx context.Context, applicationID, signature string, body []byte) ([]model.Deployment, error) {
	if err := refuseAct(); err != nil {
		return nil, err
	}
	app, err := s.st.Across().ApplicationAcrossOrganizations(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	secret, err := s.st.Org(app.OrgID).HookSecret(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	if !validSignature(secret, signature, body) {
		return nil, fmt.Errorf("hook %q: %w", applicationID, store.ErrNotFound)
	}
	// AuthenticateHost and AuthenticateToken both gate on this once the
	// credential has checked out; a hook authenticates by its own signature
	// rather than through either, so it has to ask here instead of getting
	// the gate for free the way every other door does.
	if err := s.requireOpenOrganization(ctx, app.OrgID); err != nil {
		return nil, err
	}
	// The principal carries the organization and nothing else, and that is
	// not a hole: no door in the hub asks Service to check a scope, because
	// each one checks its own credential first. /api/* and /mcp check the
	// act scope on an API token, the dashboard checks the viewer's role, and
	// this checks the signature above. A synthetic act-scoped token here
	// would name a credential that does not exist, and the authority is
	// already bounded to the narrowest possible act: deploy this one
	// application, fixed by which secret signed the body.
	return s.Deploy(ctx, model.Principal{OrgID: app.OrgID, Reach: model.ReachAll()}, app, "", HookActor)
}

// validSignature checks "sha256=<hex>" against the HMAC of body under
// secret, in constant time. A signature that is missing, wrongly prefixed or
// not hex fails the same way a wrong one does.
func validSignature(secret, signature string, body []byte) bool {
	hexDigest, ok := strings.CutPrefix(signature, "sha256=")
	if !ok {
		return false
	}
	presented, err := hex.DecodeString(strings.TrimSpace(hexDigest))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(presented, mac.Sum(nil))
}

// orActor is the actor a row records: what the caller named, or the
// principal's own when it named nothing.
func orActor(actor string, p model.Principal) string {
	if actor != "" {
		return actor
	}
	return p.Actor()
}

// startDeployment runs one queued deployment on a goroutine of its own, with
// a context detached from whatever request produced it: the request is about
// to be answered and the deploy is minutes from finishing.
func (s *Service) startDeployment(ctx context.Context, d model.Deployment) {
	s.startDeployments(ctx, []model.Deployment{d})
}

// startDeployments runs a host's deployments on one goroutine, in the order
// given, so a deploy and the rollback that supersedes it reach that host in
// the order they were queued. Every caller passes rows for a single host:
// one act's rows are one per host, and the dispatcher groups by host before
// it gets here.
//
// Ordering cannot be left to the agent. It runs the commands it is given one
// at a time in arrival order, but a goroutine per row decides that arrival
// order by a race, and the last deployment to reach the host is the one that
// decides what runs there.
func (s *Service) startDeployments(ctx context.Context, ds []model.Deployment) {
	if len(ds) == 0 || s.deferWork {
		return
	}
	// WithoutCancel keeps the request's values -- there are none the store
	// reads, but a later one would be inherited rather than lost -- while
	// dropping its cancellation. The budget is per deployment, since they
	// run one after another.
	runCtx := context.WithoutCancel(ctx)
	s.background(func() {
		for _, d := range ds {
			one, cancel := context.WithTimeout(runCtx, s.deployTimeout+deployGrace)
			s.runDeployment(one, d)
			cancel()
		}
	})
}

// runDeployment claims one queued deployment, sends its host the command and
// records what came back. A deployment it cannot claim is one another
// dispatch already took, which is the whole point of claiming.
func (s *Service) runDeployment(ctx context.Context, queued model.Deployment) {
	org := s.st.Org(queued.OrgID)
	d, err := org.ClaimDeployment(ctx, queued.ID)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		s.log.Error("hub: claim deployment", "deployment", queued.ID, "error", err)
		return
	}
	s.publishWork(d.OrgID, WorkDeployment, d.ID, string(model.DeploymentRunning), false)

	host, cmd, err := s.deployCommand(ctx, org, d)
	if err != nil {
		s.finishDeployment(ctx, d, model.DeploymentFailed,
			s.storedText(err, "the deploy", "deployment", d.ID), "", nil)
		return
	}
	// The build log arrives twice: line by line on this stream while the
	// host is working, and whole with the result, which is what is stored.
	// The stream is a copy for whoever is watching and never the record --
	// an agent that cannot open it deploys exactly as it always did.
	scope := ""
	if app, err := org.ApplicationByID(ctx, d.ApplicationID); err == nil {
		scope = app.ProjectID
	} else {
		scope = everyProject // an application that cannot be read is no project's to show
	}
	cmd.StreamID = s.newStream(d.OrgID, host.ID, streamOptions{deploymentID: d.ID, scope: scope})
	defer s.EndStream(cmd.StreamID, "the deploy finished")
	res, err := s.runCommand(ctx, host, cmd, s.deployTimeout)
	if err != nil {
		// A host that is not polling and one that never answered are the
		// same thing to a deployment: it did not run, and the log is why.
		s.finishDeployment(ctx, d, model.DeploymentFailed, err.Error(), "", nil)
		return
	}
	status := model.DeploymentSucceeded
	log := res.Output
	if !res.OK {
		status = model.DeploymentFailed
		log = strings.TrimRight(log, "\n") + "\n\n" + res.Error + "\n"
	}
	s.finishDeployment(ctx, d, status, log, res.Commit, res.ImageSet)
}

// deployCommand builds what one deployment asks of its host: the
// application, the names its compose project is keyed by, and the variables
// that become its .env.
func (s *Service) deployCommand(ctx context.Context, org *store.OrgStore, d model.Deployment) (model.Host, model.Command, error) {
	host, err := org.HostByID(ctx, d.HostID)
	if err != nil {
		return model.Host{}, model.Command{}, fmt.Errorf("host %q: %w", d.HostID, err)
	}
	app, err := org.ApplicationByID(ctx, d.ApplicationID)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	// A preview that is being removed is not brought up again: a stack must never appear after it was taken down.
	if app.PreviewOf != "" {
		pv, err := org.PreviewByApplication(ctx, app.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return model.Host{}, model.Command{}, err
		}
		if err != nil || pv.Status != model.PreviewActive {
			return model.Host{}, model.Command{}, model.Refused(errors.New("the preview is being removed"))
		}
	}
	project, err := org.ProjectByID(ctx, app.ProjectID)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	env, err := org.EnvironmentByID(ctx, app.EnvironmentID)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	// The one read in the hub that returns secrets in clear. They travel to
	// the host because they have to become its .env; the channel is the
	// agent's own authenticated long-poll.
	resolved, err := s.resolveVariables(ctx, org, app)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	variables := make(map[string]string, len(resolved))
	// Build-time variables are in both maps: every one of them is still part
	// of the application's .env, and the second map is what a build is given
	// before there is a container to read one in.
	buildArgs := make(map[string]string)
	for _, v := range resolved {
		variables[v.Name] = v.Value
		if v.BuildTime {
			buildArgs[v.Name] = v.Value
		}
	}

	kind, appKind := model.DeployApplication, app.Kind
	source := model.DeploySourceOf(app.Source)
	switch {
	case d.Kind == model.RollbackKind:
		kind = model.RollbackApplication
	case app.BuildHostID != "" && d.HostID == app.BuildHostID:
		// The builder's own row: it builds and pushes and brings nothing up.
		kind = model.BuildApplication
	}
	// Every row of an application built elsewhere that is not the builder's
	// runs a plain image, whether it is a deploy of what was just pushed or a
	// rollback to what an earlier one recorded. The reference is the
	// deployment's own image set, so there is nothing to look up and nothing
	// to recompute.
	if app.BuildHostID != "" && d.HostID != app.BuildHostID {
		image := d.ImageSet[app.Name]
		if image == "" {
			return model.Host{}, model.Command{}, model.Refused(fmt.Errorf(
				"deployment %s records no image for %s: the build it belongs to did not push one", d.ID, app.Name))
		}
		appKind, source = model.KindImage, model.DeploySource{Image: image}
	}

	cmd, err := s.newCommand(kind, app.Name, 0, "", "")
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	// The credential the application's git source carries, resolved per
	// deploy: a private key that travels beside the variables, or a clone
	// url a token was just minted into. Both are secrets in clear on the
	// same channel and for the same reason the variables are.
	credential, err := s.gitCredential(ctx, org, app, appKind, source)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	// The registry credential travels the same way, and for the same reason:
	// `docker login` takes the password itself, and the agent puts it on the
	// command's stdin rather than in an argument.
	registry, err := s.registryCredential(ctx, org, app)
	if err != nil {
		return model.Host{}, model.Command{}, err
	}
	spec := &model.DeploySpec{
		ApplicationID:   app.ID,
		ApplicationName: app.Name,
		Project:         project.Name,
		Environment:     env.Name,
		Kind:            appKind,
		Source:          source,
		Settings:        app.Settings,
		Variables:       variables,
		BuildArgs:       buildArgs,
		ImageSet:        d.ImageSet,
		Commit:          d.Commit,
		Ref:             d.Ref,
		BaseDir:         app.BaseDir,
		CloneURL:        credential.cloneURL,
		DeployKey:       credential.deployKey,
		Registry:        registry,
	}
	if kind == model.BuildApplication {
		if registry == nil {
			return model.Host{}, model.Command{}, fmt.Errorf("%s: %w", app.Name, ErrBuildHostNeedsRegistry)
		}
		spec.ImageRepository = model.BuildImageRepository(registry.Server, registry.Username, app.ID)
	}
	cmd.Deploy = spec
	return host, cmd, nil
}

// finishDeployment records the outcome and says so as an event. The event is
// what alerting and the log see; the row is what the dashboard and the API
// read.
func (s *Service) finishDeployment(ctx context.Context, d model.Deployment, status model.DeploymentStatus, log, commit string, images map[string]string) {
	done, err := s.st.Org(d.OrgID).FinishDeployment(ctx, d.ID, status, log, commit, images)
	if errors.Is(err, store.ErrNotFound) {
		// Somebody finished it first: the deployment's own goroutine and the
		// dispatch's reaper can both reach a deployment that ran right up to
		// its timeout. Only one of them writes the row, and neither is wrong.
		return
	}
	if err != nil {
		s.log.Error("hub: finish deployment", "deployment", d.ID, "error", err)
		return
	}
	app, err := s.st.Org(d.OrgID).ApplicationByID(ctx, d.ApplicationID)
	if err != nil {
		s.log.Error("hub: deployment application", "deployment", d.ID, "error", err)
		s.publishWork(d.OrgID, WorkDeployment, d.ID, string(status), true)
		return
	}
	kind, severity, outcome := model.EventDeploySucceeded, model.Info, "succeeded"
	if status == model.DeploymentFailed {
		kind, severity, outcome = model.EventDeployFailed, model.Warning, "failed"
	}
	// The event kinds are unchanged: a build is a step of a deploy and not a
	// third thing to alert on, so it succeeds and fails as a deploy does. The
	// step it was is in the message, which names the host it ran on through
	// the event's own host id.
	s.emit(ctx, d.OrgID, model.Event{
		HostID:   done.HostID,
		Kind:     kind,
		Subject:  app.Name,
		Message:  fmt.Sprintf("%s %d of %s %s", done.Kind, done.Number, app.Name, outcome),
		Severity: severity,
		Actor:    done.Actor,
	})
	s.publishWork(d.OrgID, WorkDeployment, d.ID, string(status), true)
	s.notePreviewDeploy(ctx, app, done, status)
	// A build that worked is half of a deploy: the image is in the registry
	// and the hosts that run the application have not been asked for anything
	// yet. This is where they are.
	if status == model.DeploymentSucceeded && done.Kind == model.DeployKind &&
		app.BuildHostID != "" && done.HostID == app.BuildHostID {
		s.queueBuiltDeployment(ctx, app, done)
	}
	if status == model.DeploymentSucceeded {
		// A deploy replaces the containers the proxy reaches and, on the
		// first one, creates the network it reaches them through. Sending
		// the route set again is what joins that network and what makes a
		// domain set before the application existed start working now.
		// ensureInstantDomain runs first so that a host with a wildcard
		// domain gets its new route into the very set this send carries,
		// rather than waiting for whatever change happens to come next.
		if host, err := s.st.Org(d.OrgID).HostByID(ctx, done.HostID); err == nil {
			s.ensureInstantDomain(ctx, s.st.Org(d.OrgID), app, host)
			s.reconfigureProxy(ctx, host)
		}
	}
}

// dispatchDeployments picks up the deployments no request handed over: one
// the management CLI queued straight into the database, and one a hub that
// restarted left behind. It also fails the deployments a restart left
// running, which nothing is waiting for any more.
func (s *Service) dispatchDeployments(ctx context.Context) {
	queued, err := s.st.Across().QueuedDeploymentsAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list queued deployments", "error", err)
		return
	}
	// Grouped by host, not started one by one: the query is ordered oldest
	// first, and two rows for one host have to reach it in that order.
	for _, byHost := range deploymentsByHost(queued) {
		s.startDeployments(ctx, byHost)
	}

	// A deployment claimed by a hub that is gone has nobody left to finish
	// it. The cutoff is the whole time a deploy is allowed plus the grace
	// the wait itself carries, so a deploy that is genuinely still running
	// is never mistaken for an abandoned one.
	stale, err := s.st.Across().RunningDeploymentsAcrossOrganizations(ctx, s.now().Add(-s.deployTimeout-deployGrace))
	if err != nil {
		s.log.Error("hub: list running deployments", "error", err)
		return
	}
	for _, d := range stale {
		s.finishDeployment(ctx, d, model.DeploymentFailed,
			"the hub stopped while this deployment was running; what the host did with it is not recorded\n", "", nil)
	}
}

// deploymentsByHost groups deployments by the host that carries them out,
// each group keeping the order it arrived in. Map iteration decides which
// host goes first, which nothing depends on; what matters is the order
// within one host's slice.
func deploymentsByHost(ds []model.Deployment) map[string][]model.Deployment {
	out := make(map[string][]model.Deployment)
	for _, d := range ds {
		out[d.HostID] = append(out[d.HostID], d)
	}
	return out
}

// deployGrace is how much longer than the command wait a deployment's own
// context lives, so the wait times out and records why rather than being
// cancelled underneath and recording nothing.
const deployGrace = 30 * time.Second

// notePreviewDeploy keeps a preview's row in step with its deployments: a success stamps the deploy time the age
// limit counts from and clears the last error, a failure says so on the row, which the project reads.
func (s *Service) notePreviewDeploy(ctx context.Context, app model.Application, done model.Deployment,
	status model.DeploymentStatus) {
	if app.PreviewOf == "" {
		return
	}
	org := s.st.Org(app.OrgID)
	var err error
	if status == model.DeploymentSucceeded {
		err = org.TouchPreviewDeployed(ctx, app.ID, s.now())
	} else {
		err = org.SetPreviewError(ctx, app.ID, fmt.Sprintf("deployment %d failed", done.Number))
	}
	if err != nil {
		s.log.Error("hub: record a preview deploy", "application", app.ID, "error", err)
	}
}
