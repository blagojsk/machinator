package hub

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// The proxy. A domain is a row; the proxy on a host is two columns on it;
// and everything that changes either recomputes that host's whole route set
// and sends it as one configure_proxy command. The agent keeps no state of
// its own, so there is nothing to reconcile and nothing to diff -- the
// snapshot the host last received is the whole of what it serves.
//
// Nothing here waits on an agent inside a request. Configuring a proxy pulls
// an image the first time and asks a certificate authority for a
// certificate after that, which is minutes; a caller gets its row back and
// the outcome arrives as an event.

// ErrHostNotInApplication is returned when a domain names a host the
// application does not run on: there would be nothing on that host to
// proxy to.
var ErrHostNotInApplication = fmt.Errorf("the application does not run on that host")

// ErrInvalidPort is returned when a proxied domain's port is not one a
// service could listen on -- a caller's mistake, like an invalid name, and
// not a reason to answer with anything but a refusal that says so.
var ErrInvalidPort = fmt.Errorf("invalid port")

// Domains returns an application's domains, sorted by name.
func (s *Service) Domains(ctx context.Context, p model.Principal, applicationID string) ([]model.Domain, error) {
	if _, err := s.Application(ctx, p, applicationID); err != nil {
		return nil, err
	}
	return s.org(p).Domains(ctx, applicationID)
}

// AllDomains returns every domain in the organization, sorted by name. The
// projects page reads it once for a whole fleet, like every other list on
// it, rather than asking each application in turn.
func (s *Service) AllDomains(ctx context.Context, p model.Principal) ([]model.Domain, error) {
	domains, err := s.org(p).ListDomains(ctx)
	if err != nil || p.Reach.All() {
		return domains, err
	}
	projects, err := s.applicationProjects(ctx, p)
	if err != nil {
		return nil, err
	}
	kept := make([]model.Domain, 0, len(domains))
	for _, d := range domains {
		if p.Reach.Reaches(projects[d.ApplicationID]) {
			kept = append(kept, d)
		}
	}
	return kept, nil
}

// HostRoutes returns the route set the hub would send this host: every
// domain it serves, with the service behind it and the compose project whose
// network reaches that service -- and, when this host relays for others, the
// domains of every host behind NAT that forwards to it.
func (s *Service) HostRoutes(ctx context.Context, p model.Principal, hostID string) ([]model.ProxyRoute, error) {
	return hostRoutes(ctx, s.org(p), hostID)
}

// hostRoutes is the whole route set for one host, over whichever scoped
// handle the caller holds: its own domains, and the ones it answers on behalf
// of the hosts that relay through it.
//
// The two are read separately and joined here rather than in one query
// because they are two different things: a host's own route names a compose
// service on that machine, and a relayed route names a loopback port an SSH
// reverse tunnel is listening on. Sorting is the agent's own -- checkedRoutes
// sorts by domain before it renders -- so the order here is only the order
// they were read in.
func hostRoutes(ctx context.Context, org *store.OrgStore, hostID string) ([]model.ProxyRoute, error) {
	own, err := org.HostRoutes(ctx, hostID)
	if err != nil {
		return nil, err
	}
	relayed, err := org.RelayedRoutes(ctx, hostID)
	if err != nil {
		return nil, err
	}
	return append(own, relayed...), nil
}

// ProxyState is a host's proxy as the API, MCP and the dashboard present it:
// whether the hub drives one, the address a certificate authority is given,
// and the routes it is serving.
func (s *Service) ProxyState(ctx context.Context, p model.Principal, host model.Host) (model.ProxyState, error) {
	routes, err := hostRoutes(ctx, s.org(p), host.ID)
	if err != nil {
		return model.ProxyState{}, err
	}
	return model.ProxyState{
		HostID:  host.ID,
		Enabled: host.ProxyEnabled,
		Email:   host.ProxyEmail,
		Routes:  routes,
	}, nil
}

// ResolveDomain turns what a caller typed into one of the application's
// domains: its id, or the domain itself, which is what an operator has in
// front of them.
func (s *Service) ResolveDomain(ctx context.Context, p model.Principal, applicationID, idOrName string) (model.Domain, error) {
	domains, err := s.Domains(ctx, p, applicationID)
	if err != nil {
		return model.Domain{}, err
	}
	for _, d := range domains {
		if d.ID == idOrName || d.Domain == idOrName {
			return d, nil
		}
	}
	return model.Domain{}, fmt.Errorf("domain %q: %w", idOrName, store.ErrNotFound)
}

// SetDomain gives an application a domain on one of its hosts, replacing
// whatever that host already served under that name. Setting the same domain
// again keeps its id, which is what makes it idempotent.
//
// d.HostID is a host id the caller has already resolved, and d.RedirectTo is
// either empty, another of the application's domain ids, or the domain
// itself -- resolved here, so no caller has to know which of the two it was
// handed.
func (s *Service) SetDomain(ctx context.Context, p model.Principal, app model.Application, d model.Domain) (model.Domain, error) {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return model.Domain{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Domain{}, err
	}
	if !model.ValidDomain(d.Domain) {
		return model.Domain{}, fmt.Errorf("%q is not a hostname: lower-case letters, digits, - and dots: %w",
			d.Domain, model.ErrInvalidName)
	}
	host, err := s.org(p).HostByID(ctx, d.HostID)
	if err != nil {
		return model.Domain{}, err
	}
	if !slices.Contains(app.Hosts, host.ID) {
		return model.Domain{}, fmt.Errorf("%s is not one of %s's hosts: %w", host.Name, app.Name, ErrHostNotInApplication)
	}
	if d.RedirectTo != "" {
		target, err := s.ResolveDomain(ctx, p, app.ID, d.RedirectTo)
		if err != nil {
			return model.Domain{}, err
		}
		if target.Domain == d.Domain {
			return model.Domain{}, model.Refused(fmt.Errorf("%s cannot redirect to itself", d.Domain))
		}
		if loops, err := s.redirectLoops(ctx, p, app, d.Domain, target); err != nil {
			return model.Domain{}, err
		} else if loops {
			return model.Domain{}, model.Refused(fmt.Errorf("%s cannot redirect to %s: it would loop back to %s",
				d.Domain, target.Domain, d.Domain))
		}
		d.RedirectTo = target.ID
		// A redirect proxies nothing, and a service and a port left on the
		// row would read as though it did.
		d.Service, d.Port = "", 0
	} else {
		// An application's own name is what its compose file calls its one
		// service often enough -- and always for the image kind, which
		// generates that file -- that requiring it again would be asking for
		// what is already known.
		if d.Service == "" {
			d.Service = app.Name
		}
		if !model.ValidComposeName(d.Service) {
			return model.Domain{}, fmt.Errorf("service %q is not a compose service: lower-case letters, digits, - and _: %w",
				d.Service, model.ErrInvalidName)
		}
		if !model.ValidPort(d.Port) {
			return model.Domain{}, fmt.Errorf("port %d is not a port the service could listen on: %w", d.Port, ErrInvalidPort)
		}
	}
	d.ApplicationID = app.ID
	promote, err := s.onlyInstantDomains(ctx, p, app.ID)
	if err != nil {
		return model.Domain{}, err
	}
	if promote {
		d.Primary = true
	}
	stored, err := s.org(p).SetDomain(ctx, d)
	if err != nil {
		return model.Domain{}, err
	}
	if promote {
		s.demoteInstantDomains(ctx, p, app.ID, stored.ID)
	}
	s.action(ctx, p, stored.Domain,
		fmt.Sprintf("%s on %s set for %s by %s", stored.Domain, host.Name, app.Name, p.Actor()))
	s.reconfigureProxy(ctx, host)
	// Routes follow domains through a tunnel as well: a host behind NAT has
	// just gained a name its tunnel does not carry yet, and a name a tunnel
	// does not carry answers nothing however well the proxy behind it is
	// configured.
	s.reconfigureTunnel(ctx, p, host)
	return stored, nil
}

// onlyInstantDomains reports whether every domain app has today, if it has
// any, is an instant address rather than one a caller chose. That is exactly
// the moment a domain being set is the application's first real one, and the
// one SetDomain promotes to primary, demoting whatever instant address stood
// in for it: nothing here ever sets Instant itself, so a caller's own domain
// never trips this a second time once one exists.
func (s *Service) onlyInstantDomains(ctx context.Context, p model.Principal, applicationID string) (bool, error) {
	domains, err := s.org(p).Domains(ctx, applicationID)
	if err != nil {
		return false, err
	}
	found := false
	for _, d := range domains {
		if !d.Instant {
			return false, nil
		}
		found = true
	}
	return found, nil
}

// demoteInstantDomains clears is_primary on every instant domain of app
// except keep -- the one just promoted -- now that a real domain has taken
// over as primary. A failure here is logged, not returned: the domain that
// matters, the one SetDomain just stored, is already written.
func (s *Service) demoteInstantDomains(ctx context.Context, p model.Principal, applicationID, keep string) {
	domains, err := s.org(p).Domains(ctx, applicationID)
	if err != nil {
		s.log.Error("hub: demote instant domains", "application", applicationID, "error", err)
		return
	}
	for _, d := range domains {
		if d.ID == keep || !d.Instant || !d.Primary {
			continue
		}
		if err := s.org(p).SetDomainPrimary(ctx, d.ID, false); err != nil {
			s.log.Error("hub: demote instant domain", "domain", d.Domain, "error", err)
		}
	}
}

// redirectLoops reports whether target's own redirect chain -- within app's
// domains, since that is as far as ResolveDomain ever looks -- eventually
// points back at name. SetDomain already refuses a domain that redirects to
// itself directly; this is the same refusal for the indirect form, where A
// redirects to B and B, already or through a longer chain, redirects back to
// A. Caddy would answer every one of those requests with a 308 to the next
// hop forever, so this stops the loop from being written rather than
// discovering it in a browser.
func (s *Service) redirectLoops(ctx context.Context, p model.Principal, app model.Application, name string, target model.Domain) (bool, error) {
	seen := map[string]bool{name: true}
	for target.RedirectTo != "" {
		if seen[target.Domain] {
			// A loop already exists further down the chain, but not one this
			// write would create -- nothing more to learn by continuing.
			return false, nil
		}
		seen[target.Domain] = true
		next, err := s.ResolveDomain(ctx, p, app.ID, target.RedirectTo)
		if err != nil {
			return false, err
		}
		if next.Domain == name {
			return true, nil
		}
		target = next
	}
	return false, nil
}

// RemoveDomain takes a domain off the host that served it. A domain that
// redirected to this one keeps its own row, pointing nowhere, so the loss is
// visible rather than silent.
func (s *Service) RemoveDomain(ctx context.Context, p model.Principal, app model.Application, d model.Domain) error {
	if err := mayOperate(p, app.ProjectID); err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if err := s.org(p).DeleteDomain(ctx, d.ID); err != nil {
		return err
	}
	host, err := s.org(p).HostByID(ctx, d.HostID)
	if err != nil {
		// The row is gone either way; a host that went with it simply has
		// nothing left to reconfigure.
		s.action(ctx, p, d.Domain, fmt.Sprintf("%s removed from %s by %s", d.Domain, app.Name, p.Actor()))
		return nil
	}
	s.action(ctx, p, d.Domain,
		fmt.Sprintf("%s on %s removed from %s by %s", d.Domain, host.Name, app.Name, p.Actor()))
	s.reconfigureProxy(ctx, host)
	s.reconfigureTunnel(ctx, p, host)
	return nil
}

// EnableProxy turns the proxy on for a host and sends it the route set it
// should be serving. email is the address a certificate authority is given
// for the account; a host serving only internal names needs none.
func (s *Service) EnableProxy(ctx context.Context, p model.Principal, host model.Host, email string) (model.ProxyState, error) {
	return s.setProxy(ctx, p, host, true, email)
}

// DisableProxy turns the proxy off and takes the container down on the host.
// The certificates stay on their volume, so enabling it again resumes rather
// than starts over.
func (s *Service) DisableProxy(ctx context.Context, p model.Principal, host model.Host) (model.ProxyState, error) {
	return s.setProxy(ctx, p, host, false, host.ProxyEmail)
}

// SetHostWildcard records the domain whose DNS wildcard -- "*.<domain>" --
// this host answers instant addresses under, or clears it when domain is
// empty. Changing it away from what was there, to a different domain or to
// none, removes the host's existing instant domains: they were built under
// the wildcard now gone, and each application's next deploy recreates its
// address under whichever wildcard the host has by then, or gets none if it
// has none.
func (s *Service) SetHostWildcard(ctx context.Context, p model.Principal, host model.Host, domain string) (model.Host, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Host{}, err
	}
	if err := refuseAct(); err != nil {
		return model.Host{}, err
	}
	if domain != "" && !model.ValidDomain(domain) {
		return model.Host{}, fmt.Errorf("%q is not a hostname: lower-case letters, digits, - and dots: %w",
			domain, model.ErrInvalidName)
	}
	stale := host.WildcardDomain != "" && host.WildcardDomain != domain
	if err := s.org(p).SetHostWildcard(ctx, host.ID, domain); err != nil {
		return model.Host{}, err
	}
	host.WildcardDomain = domain
	verb := fmt.Sprintf("set to %s", domain)
	if domain == "" {
		verb = "cleared"
	}
	s.action(ctx, p, host.Name, fmt.Sprintf("wildcard domain on %s %s by %s", host.Name, verb, p.Actor()))
	if stale {
		if err := s.org(p).RemoveInstantDomains(ctx, host.ID); err != nil {
			s.log.Error("hub: remove instant domains", "host", host.Name, "error", err)
		}
		s.reconfigureProxy(ctx, host)
	}
	return host, nil
}

// setProxy is both, and always sends the command: turning the proxy off is
// as much a change the host has to be told about as turning it on.
func (s *Service) setProxy(ctx context.Context, p model.Principal, host model.Host, enabled bool, email string) (model.ProxyState, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.ProxyState{}, err
	}
	if err := refuseAct(); err != nil {
		return model.ProxyState{}, err
	}
	if err := s.org(p).SetHostProxy(ctx, host.ID, enabled, email); err != nil {
		return model.ProxyState{}, err
	}
	host.ProxyEnabled, host.ProxyEmail = enabled, email
	verb := "disabled"
	if enabled {
		verb = "enabled"
	}
	s.action(ctx, p, host.Name, fmt.Sprintf("proxy on %s %s by %s", host.Name, verb, p.Actor()))
	s.configureProxy(ctx, host.OrgID, host.ID)
	return s.ProxyState(ctx, p, host)
}

// reconfigureProxy sends the host its route set, if the hub drives a proxy
// there at all. A domain set on a host whose proxy is off is a row and
// nothing more, and enabling the proxy later is what puts it into service.
func (s *Service) reconfigureProxy(ctx context.Context, host model.Host) {
	if !host.ProxyEnabled {
		return
	}
	s.configureProxy(ctx, host.OrgID, host.ID)
}

// reconfigureAffectedHosts sends every host among domains its route set
// again, once per host. It exists for the delete paths a domain row never
// goes through RemoveDomain for: deleting an application, an environment or
// a project takes its domains with it through the foreign key alone, and
// without this call a host that was serving one of them would keep doing so
// indefinitely -- the next real change to that host being the only thing
// that would otherwise tell it. A host RemoveDomain itself could not resolve
// is skipped exactly as RemoveDomain skips it: the row is gone either way.
func (s *Service) reconfigureAffectedHosts(ctx context.Context, p model.Principal, domains []model.Domain) {
	seen := make(map[string]bool, len(domains))
	for _, d := range domains {
		if seen[d.HostID] {
			continue
		}
		seen[d.HostID] = true
		host, err := s.org(p).HostByID(ctx, d.HostID)
		if err != nil {
			continue
		}
		s.reconfigureProxy(ctx, host)
		s.reconfigureTunnel(ctx, p, host)
	}
}

// ensureInstantDomain gives app its instant address on host, idempotent: a
// second call after the first already wrote the row changes nothing. It runs
// from finishDeployment, the same place a successful deploy resends the
// host's route set, so an application answers at an address before anyone
// sets one of its own.
//
// It reaches org directly rather than through s.org(p): a deploy's own
// goroutine carries an organization id, not a caller's Principal, and this is
// bookkeeping the deploy already authorized rather than a fresh act a person
// or a token asked for -- so it writes no action event of its own, the way
// the route resend beside it does not either.
func (s *Service) ensureInstantDomain(ctx context.Context, org *store.OrgStore, app model.Application, host model.Host) {
	if host.WildcardDomain == "" || !model.ValidComposeName(app.Name) {
		return
	}
	env, err := org.EnvironmentByID(ctx, app.EnvironmentID)
	if err != nil {
		s.log.Error("hub: instant domain: environment", "application", app.Name, "error", err)
		return
	}
	domain := model.InstantLabel(app.Name, env.Name) + "." + host.WildcardDomain
	if !model.ValidDomain(domain) {
		s.log.Warn("hub: instant domain: not a valid domain", "application", app.Name, "domain", domain)
		return
	}
	existing, err := org.Domains(ctx, app.ID)
	if err != nil {
		s.log.Error("hub: instant domain: existing domains", "application", app.Name, "error", err)
		return
	}
	primary := true
	for _, d := range existing {
		if d.HostID == host.ID && d.Domain == domain {
			return
		}
		if d.Primary {
			primary = false
		}
	}
	service, port := app.Name, model.InstantPort
	if app.PreviewOf != "" {
		var ok bool
		if service, port, ok = s.previewAddress(ctx, org, app, host, domain); !ok {
			return
		}
	}
	if _, err := org.SetDomain(ctx, model.Domain{
		ApplicationID: app.ID,
		HostID:        host.ID,
		Domain:        domain,
		Service:       service,
		Port:          port,
		Primary:       primary,
		TLS:           true,
		Instant:       true,
	}); err != nil {
		s.log.Error("hub: instant domain: set", "application", app.Name, "domain", domain, "error", err)
	}
}

// configureProxy recomputes a host's route set and sends it, on a goroutine
// of its own with a context detached from whatever request produced it: the
// caller is about to be answered and configuring a proxy is minutes.
func (s *Service) configureProxy(ctx context.Context, orgID, hostID string) {
	runCtx := context.WithoutCancel(ctx)
	s.background(func() { s.runProxyConfiguration(runCtx, orgID, hostID) })
}

// runProxyConfiguration reads the host's current state and route set and
// sends it as one command, holding that host's proxy lock for the whole of
// it.
//
// The lock is what makes the last change win. Two changes in quick
// succession are two goroutines carrying no state of their own, and without
// it the order they reach the host in would be decided by a race -- so the
// older snapshot could be the one that arrives last and stays. Held across
// the read as well as the send, it means the second configuration reads
// after the first has landed.
//
// The deadline is taken from the lock, not from when the goroutine was
// launched: a configuration that has been queued behind another one has
// spent none of its own budget yet. Starting it earlier would let a
// configuration waiting near the full timeout reach the lock with almost no
// time left, fail on an already-expired context, and leave the route set it
// carried never sent -- exactly the older-snapshot-wins race the lock exists
// to prevent, just moved from the send to the deadline.
func (s *Service) runProxyConfiguration(ctx context.Context, orgID, hostID string) {
	lock := s.proxyLock(hostID)
	lock.Lock()
	defer lock.Unlock()

	ctx, cancel := context.WithTimeout(ctx, s.proxyTimeout+deployGrace)
	defer cancel()

	org := s.st.Org(orgID)
	host, err := org.HostByID(ctx, hostID)
	if err != nil {
		s.log.Error("hub: configure proxy: host", "host", hostID, "error", err)
		return
	}
	routes, err := hostRoutes(ctx, org, hostID)
	if err != nil {
		s.log.Error("hub: configure proxy: routes", "host", host.Name, "error", err)
		return
	}
	cmd, err := s.newCommand(model.ConfigureProxy, model.ProxyTarget, 0, "", "")
	if err != nil {
		s.log.Error("hub: configure proxy: command", "host", host.Name, "error", err)
		return
	}
	cmd.Proxy = &model.ProxySpec{Enabled: host.ProxyEnabled, Email: host.ProxyEmail, Routes: routes}

	res, err := s.runCommand(ctx, host, cmd, s.proxyTimeout)
	if err != nil {
		s.emitProxyEvent(ctx, host, false, err.Error())
		return
	}
	if !res.OK {
		s.emitProxyEvent(ctx, host, false, res.Error)
		return
	}
	if !host.ProxyEnabled {
		s.emitProxyEvent(ctx, host, true, "the proxy is off and its container has been taken down")
		return
	}
	s.emitProxyEvent(ctx, host, true,
		fmt.Sprintf("serving %d domain(s), caddyfile sha256:%s", len(routes), shortHash(res.ConfigHash)))
}

// emitProxyEvent says how a configuration went. proxy_failed is critical:
// a host whose proxy did not take the route set is serving the wrong thing
// or nothing at all, which is not something to find out from a page. It is
// not in the alerting vocabulary -- like a failed deploy, it is an act that
// ended rather than a state that resolves itself.
func (s *Service) emitProxyEvent(ctx context.Context, host model.Host, ok bool, detail string) {
	kind, severity := model.EventProxyFailed, model.Critical
	if ok {
		kind, severity = model.EventProxyConfigured, model.Info
	}
	s.emit(ctx, host.OrgID, model.Event{
		HostID:   host.ID,
		Kind:     kind,
		Subject:  host.Name,
		Message:  fmt.Sprintf("the proxy on %s: %s", host.Name, detail),
		Severity: severity,
	})
}

// proxyLock returns the mutex serialising proxy configuration for one host,
// creating it on first use. The map is keyed by host id and is never pruned:
// a fleet is tens of hosts, and an entry is one mutex.
func (s *Service) proxyLock(hostID string) *sync.Mutex {
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	lock, ok := s.proxyLocks[hostID]
	if !ok {
		lock = &sync.Mutex{}
		s.proxyLocks[hostID] = lock
	}
	return lock
}

// shortHash is the twelve characters a person compares two hosts by. The
// whole digest is in the result the agent posted; this is what an event
// reads well with.
func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// previewAddress decides what a preview's instant address proxies to, and whether it may be written at all. A
// preview never takes a name another application holds on the host, because SetDomain is an upsert on the host and
// the name and would move the other application's address: it is left without one and says so. What it proxies to is
// the service and port of the base application's primary domain, which is where the operator already said which
// service of a compose file is public, and the instant rule otherwise.
func (s *Service) previewAddress(ctx context.Context, org *store.OrgStore, app model.Application, host model.Host,
	domain string) (service string, port int, ok bool) {
	held, err := org.DomainsOnHost(ctx, host.ID)
	if err != nil {
		s.log.Error("hub: preview address: domains on host", "application", app.Name, "error", err)
		return "", 0, false
	}
	for _, d := range held {
		if d.Domain == domain && d.ApplicationID != app.ID {
			if err := org.SetPreviewError(ctx, app.ID, ErrPreviewAddress.Error()); err != nil {
				s.log.Error("hub: preview address: record", "application", app.Name, "error", err)
			}
			return "", 0, false
		}
	}
	service, port = app.Name, model.InstantPort
	base, err := org.Domains(ctx, app.PreviewOf)
	if err != nil {
		s.log.Error("hub: preview address: base domains", "application", app.Name, "error", err)
		return service, port, true
	}
	for _, d := range base {
		if d.Primary && d.RedirectTo == "" {
			return d.Service, d.Port, true
		}
	}
	return service, port, true
}
