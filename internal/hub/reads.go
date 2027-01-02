package hub

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// Every read below takes a [model.Principal] and reaches the store through the
// handle built from it. That is the whole of tenancy above the store: a
// handler cannot ask for another organization's data because there is no
// parameter to ask with, and a resource an organization does not hold is
// ErrNotFound rather than a refusal that would confirm it exists.

// org is the store as this principal sees it.
func (s *Service) org(p model.Principal) *store.OrgStore {
	return s.st.Org(p.OrgID)
}

// AuthenticateHost resolves the token an agent presents on /api/agent/*. The
// host it returns carries the organization every row the report writes will
// belong to.
//
// It and AuthenticateToken are two functions over two tables on purpose: there
// is no path by which a host token becomes an API token, or the reverse, and
// keeping them apart is a property of the code and not of a careful handler.
func (s *Service) AuthenticateHost(ctx context.Context, secret string) (model.Host, error) {
	host, err := s.st.HostByToken(ctx, secret)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// The store's error names the row that was missing. What goes back
			// to the caller says only that the secret did not work.
			return model.Host{}, ErrUnauthorized
		}
		return model.Host{}, err
	}
	if err := s.requireOpenOrganization(ctx, host.OrgID); err != nil {
		return model.Host{}, err
	}
	return host, nil
}

// AuthenticateToken resolves the bearer token on an API or MCP request and
// records that it was used. The principal it returns is the organization the
// token belongs to and the scopes it carries; both are the caller's to check
// and neither is ever taken from the request.
func (s *Service) AuthenticateToken(ctx context.Context, secret string) (model.Principal, error) {
	token, err := s.st.TokenBySecret(ctx, secret)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Principal{}, ErrUnauthorized
		}
		return model.Principal{}, err
	}
	if err := s.requireOpenOrganization(ctx, token.OrgID); err != nil {
		return model.Principal{}, err
	}
	reach := model.ReachAll()
	if token.ProjectID != "" {
		// A restricted token holds no role: it reaches its project at the highest a grant carries, so its scopes decide.
		reach = model.ReachProjects(map[string]model.Role{token.ProjectID: model.RoleAdmin})
	}
	if token.UserID != "" {
		return s.boundByMember(ctx, token)
	}
	return model.Principal{OrgID: token.OrgID, Token: &token, Reach: reach}, nil
}

// boundByMember is the principal of a token a person consented to: it reaches what that member reaches now and
// carries act only while their role may. Nothing is written to the token, so a change to the member is the next
// request's. A member who has been deactivated holds no principal, as they hold no session.
func (s *Service) boundByMember(ctx context.Context, token model.Token) (model.Principal, error) {
	user, role, err := s.st.MemberOf(ctx, token.OrgID, token.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Principal{}, ErrUnauthorized
		}
		return model.Principal{}, err
	}
	if !user.Active {
		return model.Principal{}, ErrUnauthorized
	}
	reach, err := s.memberReach(ctx, token.OrgID, token.UserID, role)
	if err != nil {
		return model.Principal{}, err
	}
	if !role.MayAct() {
		scopes := make([]model.Scope, 0, len(token.Scopes))
		for _, sc := range token.Scopes {
			if sc != model.ScopeAct {
				scopes = append(scopes, sc)
			}
		}
		token.Scopes = scopes
	}
	return model.Principal{OrgID: token.OrgID, Token: &token, Reach: reach}, nil
}

// requireOpenOrganization refuses a credential whose organization has been
// disabled by a lapsed subscription. It is checked at authentication, where
// both doors already are, so there is no second gate downstream for an
// endpoint to be added without.
//
// Only a hosted hub asks: nothing sets disabled_at on a self-hosted one, and
// an agent reporting every ten seconds should not pay for a read that can
// only ever answer the same way. The dashboard is deliberately not gated here
// -- it authenticates through Viewer, so a customer can still sign in, see the
// banner and pay.
func (s *Service) requireOpenOrganization(ctx context.Context, orgID string) error {
	if !s.hosted {
		return nil
	}
	org, err := s.st.OrganizationByID(ctx, orgID)
	if err != nil {
		return err
	}
	if org.Disabled() {
		return ErrOrganizationDisabled
	}
	return nil
}

// Status returns the organization's fleet summary.
func (s *Service) Status(ctx context.Context, p model.Principal) (model.Status, error) {
	return s.org(p).Status(ctx)
}

// ListHosts returns the organization's hosts, each with its latest sample.
func (s *Service) ListHosts(ctx context.Context, p model.Principal) ([]model.Host, error) {
	hosts, err := s.org(p).ListHosts(ctx)
	for i := range hosts {
		hosts[i] = s.withOSUpdates(hosts[i])
	}
	return hosts, err
}

// ResolveHost finds a host by id or, failing that, by name, inside the
// principal's organization. This is the one place either is turned into a
// host: the API, MCP and the dashboard all accept both, and a second
// implementation would eventually accept a different both.
func (s *Service) ResolveHost(ctx context.Context, p model.Principal, idOrName string) (model.Host, error) {
	host, err := s.org(p).HostByID(ctx, idOrName)
	if err == nil {
		return s.withOSUpdates(host), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Host{}, err
	}
	host, err = s.org(p).HostByName(ctx, idOrName)
	if err != nil {
		return model.Host{}, fmt.Errorf("host %q: %w", idOrName, err)
	}
	return s.withOSUpdates(host), nil
}

// Metrics returns a host's samples from since onwards, averaged into buckets
// of step when step is positive, together with the tier they were read from:
// raw samples, a 5-minute rollup, or an hourly one, chosen by how far since
// reaches back.
func (s *Service) Metrics(ctx context.Context, p model.Principal, hostID string, since time.Time, step time.Duration) ([]model.Sample, model.Tier, error) {
	tier := s.tierFor(since)
	samples, err := s.org(p).Samples(ctx, hostID, since, step, tier)
	return samples, tier, err
}

// DiskThreshold is the percent of a mount that raises disk_high, as
// configured on this hub. The dashboard reads it to badge a mount's
// percentage the same way ingest decides whether to alert on it.
func (s *Service) DiskThreshold() float64 {
	return s.diskThreshold
}

// MountUsage returns a host's latest per-mount disk usage recorded since.
// The zero time asks for whatever is current, regardless of age.
func (s *Service) MountUsage(ctx context.Context, p model.Principal, hostID string, since time.Time) ([]model.Mount, error) {
	return s.org(p).MountUsage(ctx, hostID, since)
}

// MountMetrics returns one mount's usage since onwards, averaged into
// buckets of step when step is positive, together with the tier it was read
// from, exactly as Metrics chooses one for a whole host.
func (s *Service) MountMetrics(ctx context.Context, p model.Principal, hostID, path string, since time.Time, step time.Duration) ([]model.MountSample, model.Tier, error) {
	tier := s.tierFor(since)
	samples, err := s.org(p).MountSeries(ctx, hostID, path, since, step, tier)
	return samples, tier, err
}

// Units returns a host's units. An empty activeState returns them all.
func (s *Service) Units(ctx context.Context, p model.Principal, hostID, activeState string) ([]model.Unit, error) {
	return s.org(p).Units(ctx, hostID, activeState)
}

// ContainerStatus is a container together with its latest resource sample,
// as the API's and MCP's container lists and the dashboard's containers
// table show it. Latest is nil for a container Docker has not produced a
// stats reading for yet -- freshly started, or on a host whose agent
// predates container resource samples -- which is not an error.
type ContainerStatus struct {
	model.Container
	Latest *model.ContainerSample `json:"latest,omitempty"`
}

// Containers returns a host's containers, each with its latest resource
// sample. An empty state returns them all.
func (s *Service) Containers(ctx context.Context, p model.Principal, hostID, state string) ([]ContainerStatus, error) {
	org := s.org(p)
	containers, err := org.Containers(ctx, hostID, state)
	if err != nil {
		return nil, err
	}
	latest, err := org.LatestContainerSamples(ctx, hostID)
	if err != nil {
		return nil, err
	}
	// Matched by id first and by name second: the ordinary case is that a
	// container's samples carry the same id the containers snapshot just
	// gave back, and the name is the fallback for the brief window right
	// after a redeploy where the two have not caught up with each other yet.
	byID := make(map[string]model.ContainerSample, len(latest))
	byName := make(map[string]model.ContainerSample, len(latest))
	for _, cs := range latest {
		byID[cs.ContainerID] = cs
		byName[cs.Name] = cs
	}
	out := make([]ContainerStatus, 0, len(containers))
	for _, c := range containers {
		status := ContainerStatus{Container: c}
		if cs, ok := byID[c.ID]; ok {
			status.Latest = &cs
		} else if cs, ok := byName[c.Name]; ok {
			status.Latest = &cs
		}
		out = append(out, status)
	}
	return out, nil
}

// ContainerMetrics returns one container's CPU, memory, network and
// restart-count samples since onwards, matched by name or id, averaged into
// buckets of step when step is positive, together with the tier it was read
// from, exactly as Metrics chooses one for a whole host.
func (s *Service) ContainerMetrics(ctx context.Context, p model.Principal, hostID, containerNameOrID string, since time.Time, step time.Duration) ([]model.ContainerSample, model.Tier, error) {
	tier := s.tierFor(since)
	samples, err := s.org(p).ContainerSeries(ctx, hostID, containerNameOrID, since, step, tier)
	return samples, tier, err
}

// Processes returns a host's process inventory from its last report: the
// top processes by CPU and by memory the agent selected, highest CPU first.
func (s *Service) Processes(ctx context.Context, p model.Principal, hostID string) ([]model.Process, error) {
	return s.org(p).Processes(ctx, hostID)
}

// Listeners returns a host's listening TCP sockets and bound UDP sockets
// from its last report.
func (s *Service) Listeners(ctx context.Context, p model.Principal, hostID string) ([]model.Listener, error) {
	return s.org(p).Listeners(ctx, hostID)
}

// Events returns the organization's event log, newest first.
func (s *Service) Events(ctx context.Context, p model.Principal, f store.EventFilter) ([]model.Event, error) {
	return s.org(p).Events(ctx, f)
}

// CheckStatus is a check together with its newest probe. Latest is nil for a
// check that has not run yet, which is what a check created a moment ago looks
// like and is not an error.
type CheckStatus struct {
	model.Check
	Latest *model.CheckResult `json:"latest,omitempty"`
}

// Checks returns the organization's checks with their latest results.
func (s *Service) Checks(ctx context.Context, p model.Principal) ([]CheckStatus, error) {
	org := s.org(p)
	checks, err := org.ListChecks(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := s.reachedApplications(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]CheckStatus, 0, len(checks))
	for _, c := range checks {
		if !checkReached(p, projects, c) {
			continue
		}
		status := CheckStatus{Check: c}
		latest, ok, err := org.LatestCheckResult(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			status.Latest = &latest
		}
		out = append(out, status)
	}
	return out, nil
}

// ResolveCheck finds a check by id or by name. A string of digits is an id: a
// check named "42" would be unreachable this way, which is the price of letting
// every path take either.
func (s *Service) ResolveCheck(ctx context.Context, p model.Principal, idOrName string) (model.Check, error) {
	var c model.Check
	var err error
	if id, perr := strconv.ParseInt(idOrName, 10, 64); perr == nil {
		c, err = s.org(p).CheckByID(ctx, id)
	} else {
		c, err = s.org(p).CheckByName(ctx, idOrName)
	}
	if err == nil {
		err = s.requireCheckReached(ctx, p, c)
	}
	if err != nil {
		return model.Check{}, fmt.Errorf("check %q: %w", idOrName, err)
	}
	return c, nil
}

// reachedApplications maps application ids to project ids for a principal that does not reach every project, and
// is nil for one that does, which needs no lookup.
func (s *Service) reachedApplications(ctx context.Context, p model.Principal) (map[string]string, error) {
	if p.Reach.All() {
		return nil, nil
	}
	return s.applicationProjects(ctx, p)
}

// checkReached is false for a check bound to an application whose project the principal does not reach; a check
// bound to none is the organization's and every member sees it.
func checkReached(p model.Principal, projects map[string]string, c model.Check) bool {
	return c.ApplicationID == "" || p.Reach.All() || p.Reach.Reaches(projects[c.ApplicationID])
}

// requireCheckReached answers store.ErrNotFound, never a 403, for a check bound to an application of a project the
// principal does not reach, so the check's existence is not disclosed.
func (s *Service) requireCheckReached(ctx context.Context, p model.Principal, c model.Check) error {
	if c.ApplicationID == "" || p.Reach.All() {
		return nil
	}
	projects, err := s.applicationProjects(ctx, p)
	if err != nil {
		return err
	}
	if !checkReached(p, projects, c) {
		return fmt.Errorf("check %d: %w", c.ID, store.ErrNotFound)
	}
	return nil
}

// AddCheck creates a check and records who created it. Creating a check changes
// what the hub does, so it is an action and it names its actor -- which is the
// principal's own name, never a name a caller supplied.
//
// A check bound to an application resolves it through the organization's own handle first, so another
// organization's application is store.ErrNotFound.
func (s *Service) AddCheck(ctx context.Context, p model.Principal, c model.Check) (model.Check, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Check{}, err
	}
	if c.ApplicationID != "" {
		app, err := s.org(p).ApplicationByID(ctx, c.ApplicationID)
		if err != nil {
			return model.Check{}, fmt.Errorf("application %q: %w", c.ApplicationID, err)
		}
		if err := mayOperate(p, app.ProjectID); err != nil {
			return model.Check{}, fmt.Errorf("application %q: %w", c.ApplicationID, err)
		}
		c.ApplicationID = app.ID
	}
	created, err := s.org(p).AddCheck(ctx, c)
	if err != nil {
		return model.Check{}, err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  created.Name,
		Message:  fmt.Sprintf("check %s (%s) added by %s", created.Name, created.URL, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return created, nil
}

// DeleteCheck removes a check and records who removed it. The check is read
// first so the event can name it: after the delete there is nothing left to ask.
func (s *Service) DeleteCheck(ctx context.Context, p model.Principal, id int64) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	c, err := org.CheckByID(ctx, id)
	if err != nil {
		return fmt.Errorf("check %d: %w", id, err)
	}
	if c.ApplicationID != "" && !p.Reach.All() {
		projects, err := s.applicationProjects(ctx, p)
		if err != nil {
			return err
		}
		if !checkReached(p, projects, c) {
			return fmt.Errorf("check %d: %w", c.ID, store.ErrNotFound)
		}
		if err := mayOperate(p, projects[c.ApplicationID]); err != nil {
			return err
		}
	}
	if err := org.DeleteCheck(ctx, id); err != nil {
		return err
	}
	s.emit(ctx, p.OrgID, model.Event{
		Kind:     model.EventAction,
		Subject:  c.Name,
		Message:  fmt.Sprintf("check %s removed by %s", c.Name, p.Actor()),
		Severity: model.Info,
		Actor:    p.Actor(),
	})
	return nil
}

// CheckResults returns a check's probes from since onwards, oldest first.
func (s *Service) CheckResults(ctx context.Context, p model.Principal, checkID int64, since time.Time) ([]model.CheckResult, error) {
	c, err := s.org(p).CheckByID(ctx, checkID)
	if err != nil {
		return nil, fmt.Errorf("check %d: %w", checkID, err)
	}
	if err := s.requireCheckReached(ctx, p, c); err != nil {
		return nil, err
	}
	return s.org(p).CheckResults(ctx, checkID, since)
}

// ExportEvents streams the organization's event log at or after since, oldest
// first, calling fn once per event -- the audit trail export, over the same
// door every other read goes through. A cursor that is not the zero value
// starts the stream after that event, in the store's own order.
func (s *Service) ExportEvents(
	ctx context.Context, p model.Principal, since time.Time, cursor store.EventCursor, fn func(model.Event) error) error {
	return s.org(p).EventsForExport(ctx, since, cursor, fn)
}

// EventCSVHeader is the column order EventCSVRow follows.
var EventCSVHeader = []string{"id", "at", "host_id", "kind", "subject", "message", "severity", "actor"}

// EventCSVRow renders one event the way the audit export's csv format holds
// it: RFC 3339 for the timestamp, everything else as the API's JSON already
// spells it. The route and the export_events tool both write it.
func EventCSVRow(e model.Event) []string {
	return []string{
		strconv.FormatInt(e.ID, 10), e.At.Format(time.RFC3339), e.HostID,
		e.Kind, e.Subject, e.Message, string(e.Severity), e.Actor,
	}
}
