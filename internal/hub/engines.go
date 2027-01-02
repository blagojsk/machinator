package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Engine targets. A host's targets are rows the hub owns; the agent holds them in memory only, so the hub sends
// the whole of them as one configure_engines command whenever they change or an agent reports a different
// revision from the one the hub holds.

// engineRetryAfter is how long the hub waits before sending the same revision to a host again after a command
// failed or went unanswered, so an agent with a fault costs one command per interval and not one per report.
const engineRetryAfter = 10 * time.Minute

// EngineInput is what setting an engine target takes. A postgresql target names exactly one of Database and URL,
// an nginx target no Database and an optional URL.
type EngineInput struct {
	Kind     model.EngineKind
	Name     string
	Database string
	URL      string
}

// engineGuard is what the hub remembers of the configure_engines commands it sent one host. It is memory only: a
// restart forgets it and sends once more, which is harmless.
type engineGuard struct {
	inflight        int // commands queued and not yet answered or given up on
	sent            bool
	sentRevision    string
	sentAt          time.Time
	refused         bool
	refusedRevision string
	refusedVersion  string
}

// engineGuardFor returns a host's guard, creating it on first use. The caller holds engineMu.
func (s *Service) engineGuardFor(hostID string) *engineGuard {
	g, ok := s.engineGuards[hostID]
	if !ok {
		g = &engineGuard{}
		s.engineGuards[hostID] = g
	}
	return g
}

// engineLock returns the mutex serialising engine configuration for one host, so a host's targets are read and
// sent under the same lock and the last change is the one that stays.
func (s *Service) engineLock(hostID string) *sync.Mutex {
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	lock, ok := s.engineLocks[hostID]
	if !ok {
		lock = &sync.Mutex{}
		s.engineLocks[hostID] = lock
	}
	return lock
}

// Engines returns a host's engine targets, each with its newest sample and never a URL. An empty hostID is every
// host's. The list is never nil.
func (s *Service) Engines(ctx context.Context, p model.Principal, hostID string) ([]model.EngineTarget, error) {
	return s.org(p).EngineTargets(ctx, hostID)
}

// SetEngine creates the target named in.Name on host, or replaces how an existing target of the same kind is
// reached, and reports whether it created one. It writes one action event naming the actor, and queues the host's
// whole engine configuration. A URL is sealed by the store and appears in no event, log or result.
func (s *Service) SetEngine(ctx context.Context, p model.Principal, host model.Host, in EngineInput) (model.EngineTarget, bool, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.EngineTarget{}, false, err
	}
	if err := refuseAct(); err != nil {
		return model.EngineTarget{}, false, err
	}
	if !in.Kind.Valid() {
		return model.EngineTarget{}, false, model.NewEngineRefusal(fmt.Sprintf("%s is not an engine kind", in.Kind))
	}
	if !model.ValidName(in.Name) {
		return model.EngineTarget{}, false, fmt.Errorf("%w: %q", model.ErrInvalidName, in.Name)
	}
	org := s.org(p)
	input := store.EngineTargetInput{HostID: host.ID, Kind: in.Kind, Name: in.Name}
	switch in.Kind {
	case model.EngineKindPostgreSQL:
		if (in.Database == "") == (in.URL == "") {
			return model.EngineTarget{}, false, model.NewEngineRefusal("a postgresql engine takes exactly one of database and url")
		}
		if in.Database != "" {
			id, err := s.managedPostgreSQL(ctx, org, host, in.Database)
			if err != nil {
				return model.EngineTarget{}, false, err
			}
			input.DatabaseID = id
		}
	case model.EngineKindNginx:
		if in.Database != "" {
			return model.EngineTarget{}, false, model.NewEngineRefusal("an nginx engine takes no database")
		}
	}
	if in.URL != "" {
		normalised, err := model.NormalizeEngineURL(in.Kind, in.URL)
		if err != nil {
			return model.EngineTarget{}, false, err
		}
		input.URL = normalised
	}
	target, created, err := org.SetEngineTarget(ctx, input)
	if err != nil {
		return model.EngineTarget{}, false, err
	}
	s.action(ctx, p, target.Name, fmt.Sprintf("engine %s (%s) set on %s by %s", target.Name, target.Kind, host.Name, p.Actor()))
	s.configureEngines(ctx, host.OrgID, host.ID)
	return target, created, nil
}

// managedPostgreSQL resolves idOrName to a managed PostgreSQL database on host.
func (s *Service) managedPostgreSQL(ctx context.Context, org *store.OrgStore, host model.Host, idOrName string) (string, error) {
	databases, err := org.DatabasesOnHost(ctx, host.ID)
	if err != nil {
		return "", err
	}
	var byName []model.Database
	for _, d := range databases {
		if d.Engine != model.EnginePostgreSQL {
			continue
		}
		if d.ID == idOrName {
			return d.ID, nil
		}
		if d.Name == idOrName {
			byName = append(byName, d)
		}
	}
	switch len(byName) {
	case 0:
		return "", model.NewEngineRefusal(fmt.Sprintf("database %s is not a postgresql database on this host", idOrName))
	case 1:
		return byName[0].ID, nil
	default:
		return "", model.NewEngineRefusal(fmt.Sprintf("database %s names more than one database on this host; use its id", idOrName))
	}
}

// RemoveEngine deletes the target named name from host and, with it, its series. It writes one action event naming
// the actor and queues the host's whole engine configuration.
func (s *Service) RemoveEngine(ctx context.Context, p model.Principal, host model.Host, name string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	target, err := s.org(p).EngineTargetByName(ctx, host.ID, name)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteEngineTarget(ctx, host.ID, name); err != nil {
		return err
	}
	s.action(ctx, p, target.Name, fmt.Sprintf("engine %s (%s) removed from %s by %s", target.Name, target.Kind, host.Name, p.Actor()))
	s.configureEngines(ctx, host.OrgID, host.ID)
	return nil
}

// EngineMetrics returns one target's samples from since onwards, averaged into buckets of step when step is
// positive, with the tier they were read from, chosen exactly as Metrics chooses one.
func (s *Service) EngineMetrics(ctx context.Context, p model.Principal, host model.Host, name string, since time.Time, step time.Duration) ([]model.EngineSample, model.Tier, error) {
	org := s.org(p)
	target, err := org.EngineTargetByName(ctx, host.ID, name)
	if err != nil {
		return nil, "", err
	}
	tier := s.tierFor(since)
	samples, err := org.EngineSamples(ctx, target.ID, since, step, tier)
	return samples, tier, err
}

// NoticedEngines says which engines a host looks like it runs and has no target for. It reads the last report's
// containers and units and nothing on the host, and a target is never created from it: collecting needs a URL an
// operator supplied.
func (s *Service) NoticedEngines(ctx context.Context, p model.Principal, host model.Host) ([]model.EngineKind, error) {
	org := s.org(p)
	noticed := make([]model.EngineKind, 0, 1)
	targets, err := org.EngineTargets(ctx, host.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range targets {
		if t.Kind == model.EngineKindPostgreSQL {
			return noticed, nil
		}
	}
	containers, err := org.Containers(ctx, host.ID, "running")
	if err != nil {
		return nil, err
	}
	for _, c := range containers {
		if c.State == containerRunning && strings.HasPrefix(imageName(c.Image), "postgres") {
			return append(noticed, model.EngineKindPostgreSQL), nil
		}
	}
	units, err := org.Units(ctx, host.ID, "active")
	if err != nil {
		return nil, err
	}
	for _, u := range units {
		if u.Name == "postgresql.service" && u.ActiveState == "active" {
			return append(noticed, model.EngineKindPostgreSQL), nil
		}
	}
	return noticed, nil
}

// imageName is the last path segment of an image reference without its tag or digest: "postgres" for
// "docker.io/library/postgres:16" and "postgres-ha" for "ghcr.io/x/postgres-ha:1".
func imageName(image string) string {
	if i := strings.LastIndex(image, "/"); i >= 0 {
		image = image[i+1:]
	}
	if i := strings.IndexAny(image, ":@"); i >= 0 {
		image = image[:i]
	}
	return image
}

// syncEngines queues configure_engines for a host whose report shows the agent does not hold the targets the hub
// does. It is keyed on the revision the report carries and on nothing about the host having been offline: an agent
// restarts faster than a host goes offline.
func (s *Service) syncEngines(ctx context.Context, host model.Host, r model.Report, now time.Time) {
	revision, err := s.st.Org(host.OrgID).EnginesRevision(ctx, host.ID)
	if err != nil {
		s.log.Warn("hub: engines revision", "host", host.Name, "error", err)
		return
	}
	if !s.engineSendDue(host.ID, revision, r, now) {
		return
	}
	runCtx := context.WithoutCancel(ctx)
	s.background(func() { s.runEngineConfiguration(runCtx, host.OrgID, host.ID) })
}

// engineSendDue decides whether a report calls for a configure_engines, and when it does marks one outstanding
// before returning, so a report arriving a moment later cannot start a second.
func (s *Service) engineSendDue(hostID, revision string, r model.Report, now time.Time) bool {
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	g := s.engineGuardFor(hostID)
	if r.EnginesRevision != "" {
		g.refused = false
	}
	if g.refused && (g.refusedRevision != revision || g.refusedVersion != r.Host.AgentVersion) {
		g.refused = false
	}
	switch {
	case r.EnginesRevision == revision, g.refused, g.inflight > 0:
		return false
	case g.sent && g.sentRevision == revision && now.Sub(g.sentAt) < engineRetryAfter:
		return false
	}
	g.inflight++
	return true
}

// configureEngines queues a host's whole engine configuration after its targets changed, on a goroutine of its
// own with a context detached from the request that changed them.
func (s *Service) configureEngines(ctx context.Context, orgID, hostID string) {
	s.engineMu.Lock()
	s.engineGuardFor(hostID).inflight++
	s.engineMu.Unlock()
	runCtx := context.WithoutCancel(ctx)
	s.background(func() { s.runEngineConfiguration(runCtx, orgID, hostID) })
}

// runEngineConfiguration reads the host's targets and sends them, with the per-host lock held across both so the
// last change wins, and records how it went. The caller has already counted it in the guard's inflight.
func (s *Service) runEngineConfiguration(ctx context.Context, orgID, hostID string) {
	lock := s.engineLock(hostID)
	lock.Lock()
	defer lock.Unlock()

	ctx, cancel := context.WithTimeout(ctx, s.commandTimeout+deployGrace)
	defer cancel()

	org := s.st.Org(orgID)
	host, err := org.HostByID(ctx, hostID)
	if err != nil {
		s.log.Error("hub: configure engines: host", "host", hostID, "error", err)
		s.engineFinished(hostID, "", "", false, err)
		return
	}
	spec, err := org.EngineTargetSpecs(ctx, hostID)
	if err != nil {
		s.log.Error("hub: configure engines: targets", "host", host.Name, "error", err)
		s.engineFinished(hostID, "", host.Info.AgentVersion, false, err)
		return
	}
	cmd, err := s.newCommand(model.ConfigureEngines, model.EnginesTarget, 0, "", "")
	if err != nil {
		s.log.Error("hub: configure engines: command", "host", host.Name, "error", err)
		s.engineFinished(hostID, spec.Revision, host.Info.AgentVersion, false, err)
		return
	}
	cmd.Engines = &spec

	res, err := s.runCommand(ctx, host, cmd, s.commandTimeout)
	switch {
	case err != nil:
		s.log.Warn("hub: configure engines", "host", host.Name, "error", err)
	case !res.OK:
		s.log.Warn("hub: configure engines refused", "host", host.Name, "error", res.Error)
	}
	refusal := err == nil && !res.OK &&
		(model.IsMonitorOnlyRefusal(res.Error) || model.IsUnknownKindRefusal(res.Error))
	if err == nil && !res.OK {
		err = errors.New("refused")
	}
	s.engineFinished(hostID, spec.Revision, host.Info.AgentVersion, refusal, err)
}

// engineFinished records the end of one configure_engines; a nil err is a send the agent accepted. A host that was not
// reporting, or a command withdrawn from the queue before an agent took it, was never tried, so it owes no wait, and
// neither does a successful send, which clears any earlier one: an agent that took the configuration and then restarted
// reports no revision and is sent it again at once. Every other failure and an unanswered command wait engineRetryAfter
// before the same revision goes again, and a refusal that cannot change is remembered with the agent version that gave
// it.
func (s *Service) engineFinished(hostID, revision, agentVersion string, refusal bool, err error) {
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	g := s.engineGuardFor(hostID)
	if g.inflight > 0 {
		g.inflight--
	}
	if errors.Is(err, ErrHostUnreachable) || errors.Is(err, errWithdrawn) {
		return
	}
	if err == nil {
		g.sent = false
		return
	}
	g.sent, g.sentRevision, g.sentAt = true, revision, s.now()
	if refusal {
		g.refused, g.refusedRevision, g.refusedVersion = true, revision, agentVersion
	}
}
