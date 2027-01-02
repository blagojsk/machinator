package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/blagojsk/machinator/internal/hub/cloud"
	"github.com/blagojsk/machinator/internal/hub/store"
	"github.com/blagojsk/machinator/internal/model"
)

// Cloud provisioning: creating a server at Hetzner Cloud or DigitalOcean
// with the agent installed by cloud-init, and deleting it again (the
// cloud-provisioning spec). ProvisionServer and DeleteServer are the two
// writes, each an action naming its principal; the ticker started by Run
// polls a provider for a server still creating or deleting and turns what
// it learns into the same shape of event ingest already raises for a unit
// or a container -- a state change nobody asked for, with no actor.

// ListCloudCredentials returns the organization's credentials, never with a
// token.
func (s *Service) ListCloudCredentials(ctx context.Context, p model.Principal) ([]model.CloudCredential, error) {
	return s.org(p).ListCloudCredentials(ctx)
}

// ResolveCloudCredential finds a credential by id or by name, the same
// shape every other resolver in this package takes.
func (s *Service) ResolveCloudCredential(ctx context.Context, p model.Principal, idOrName string) (model.CloudCredential, error) {
	cred, err := s.org(p).CloudCredentialByID(ctx, idOrName)
	if err == nil {
		return cred, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.CloudCredential{}, err
	}
	cred, err = s.org(p).CloudCredentialByName(ctx, idOrName)
	if err != nil {
		return model.CloudCredential{}, fmt.Errorf("cloud credential %q: %w", idOrName, err)
	}
	return cred, nil
}

// AddCloudCredential stores one provider account's token and records who
// added it. The event names the credential, never the token: an event log
// a secret leaks into is a second copy of the secret in clear.
func (s *Service) AddCloudCredential(ctx context.Context, p model.Principal, provider model.CloudProvider, name, token string) (model.CloudCredential, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CloudCredential{}, err
	}
	created, err := s.org(p).AddCloudCredential(ctx, provider, name, token)
	if err != nil {
		return model.CloudCredential{}, err
	}
	s.action(ctx, p, created.Name,
		fmt.Sprintf("cloud credential %s (%s) added by %s", created.Name, created.Provider, p.Actor()))
	return created, nil
}

// DeleteCloudCredential removes one credential and records who removed it.
// A server it once provisioned keeps its own row -- see 019_cloud.sql -- so
// this never erases the history of what it created.
func (s *Service) DeleteCloudCredential(ctx context.Context, p model.Principal, idOrName string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	cred, err := s.ResolveCloudCredential(ctx, p, idOrName)
	if err != nil {
		return err
	}
	if err := s.org(p).DeleteCloudCredential(ctx, cred.ID); err != nil {
		return err
	}
	s.action(ctx, p, cred.Name, fmt.Sprintf("cloud credential %s removed by %s", cred.Name, p.Actor()))
	return nil
}

// CloudOptions lists what a credential's own provider will accept as a
// server's region, size and image.
func (s *Service) CloudOptions(ctx context.Context, p model.Principal, credentialIDOrName string) (regions, sizes, images []cloud.Option, err error) {
	cred, err := s.ResolveCloudCredential(ctx, p, credentialIDOrName)
	if err != nil {
		return nil, nil, nil, err
	}
	_, token, err := s.org(p).CloudCredentialToken(ctx, cred.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	provider, err := s.cloudProviders(cred.Provider, token)
	if err != nil {
		return nil, nil, nil, err
	}
	return provider.Options(ctx)
}

// ListCloudServers returns the organization's servers, deleted ones
// included: a delete is a status, not a disappearance.
func (s *Service) ListCloudServers(ctx context.Context, p model.Principal) ([]model.CloudServer, error) {
	servers, err := s.org(p).ListCloudServers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range servers {
		servers[i] = narrowPlacement(p, servers[i])
	}
	return servers, nil
}

// narrowPlacement blanks the project and environment of a server whose project the principal does not reach: a
// cloud server is the organization's, and only where it was placed is the project's to disclose.
func narrowPlacement(p model.Principal, srv model.CloudServer) model.CloudServer {
	if srv.ProjectID != "" && !p.Reach.Reaches(srv.ProjectID) {
		srv.ProjectID, srv.EnvironmentID = "", ""
	}
	return srv
}

// ResolveCloudServer finds a server by id or by name.
func (s *Service) ResolveCloudServer(ctx context.Context, p model.Principal, idOrName string) (model.CloudServer, error) {
	srv, err := s.org(p).CloudServerByID(ctx, idOrName)
	if err == nil {
		return narrowPlacement(p, srv), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.CloudServer{}, err
	}
	srv, err = s.org(p).CloudServerByName(ctx, idOrName)
	if err != nil {
		return model.CloudServer{}, fmt.Errorf("cloud server %q: %w", idOrName, err)
	}
	return narrowPlacement(p, srv), nil
}

// ProvisionRequest is what ProvisionServer is asked for. Credential, Project and Environment are each an id or a
// name; Project and Environment are optional, and an Environment needs its Project.
type ProvisionRequest struct {
	Credential, Name, Region, Size, Image string
	Project, Environment                  string
}

// ErrEnvironmentNeedsProject is the refusal of a provision request that names an environment and no project.
var ErrEnvironmentNeedsProject = errors.New("an environment needs its project")

// ErrServerNotRunning is the refusal of a reboot of a server whose status is not running.
var ErrServerNotRunning = errors.New("hub: cloud server is not running")

// serverNotRunningError is ErrServerNotRunning with the sentence a caller is shown.
type serverNotRunningError struct {
	name   string
	status model.CloudServerStatus
}

func (e *serverNotRunningError) Error() string {
	return fmt.Sprintf("cloud server %s is %s, not running", e.name, e.status)
}

func (e *serverNotRunningError) Is(target error) bool { return target == ErrServerNotRunning }

// resolvePlacement decides where a provisioned server is placed, before anything exists: the project needs the
// operator role in it, and the environment must be one of that project's. Neither named is no placement.
func (s *Service) resolvePlacement(ctx context.Context, p model.Principal,
	project, environment string) (string, string, error) {
	if project == "" {
		if environment != "" {
			return "", "", ErrEnvironmentNeedsProject
		}
		return "", "", nil
	}
	proj, err := s.ResolveProject(ctx, p, project)
	if err != nil {
		return "", "", err
	}
	if err := mayOperate(p, proj.ID); err != nil {
		return "", "", err
	}
	if environment == "" {
		return proj.ID, "", nil
	}
	env, err := s.ResolveEnvironment(ctx, p, proj.ID, environment)
	if err != nil {
		return "", "", err
	}
	return proj.ID, env.ID, nil
}

// ProvisionServer creates a machinator host, hands its token to a new
// server's cloud-init, and asks the credential's provider to create it. The
// host exists, with its token generated, before the provider is ever
// called: the token travels nowhere but into that one cloud-init body, so it
// has to exist first, and a create call that fails leaves nothing else to
// clean up but the host itself, which this removes again before returning.
// A create call that succeeds and is then followed by a persistence failure
// -- AddCloudServer or SetCloudServerProviderID, a database outage or a
// crash between the two -- is undone the same way, this time at the
// provider too: see cleanupOrphanedProvisioning. Without it the server would
// go on existing, and billing, with nothing anywhere recording the id that
// could ever delete it again.
//
// The row it returns is "creating" -- the ticker Run starts polls the
// provider from here on, and turns what it learns into server_provisioned
// or server_failed. The host itself goes online through the ordinary agent
// path, the first time it reports; nothing here waits for that.
func (s *Service) ProvisionServer(ctx context.Context, p model.Principal,
	req ProvisionRequest) (model.CloudServer, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CloudServer{}, err
	}
	if err := refuseAct(); err != nil {
		return model.CloudServer{}, err
	}
	if s.publicURL == "" {
		return model.CloudServer{}, ErrPublicURLRequired
	}
	projectID, environmentID, err := s.resolvePlacement(ctx, p, req.Project, req.Environment)
	if err != nil {
		return model.CloudServer{}, err
	}
	name := req.Name
	cred, err := s.ResolveCloudCredential(ctx, p, req.Credential)
	if err != nil {
		return model.CloudServer{}, err
	}
	_, token, err := s.org(p).CloudCredentialToken(ctx, cred.ID)
	if err != nil {
		return model.CloudServer{}, err
	}
	provider, err := s.cloudProviders(cred.Provider, token)
	if err != nil {
		return model.CloudServer{}, err
	}

	host, hostToken, err := s.org(p).AddHost(ctx, name)
	if err != nil {
		return model.CloudServer{}, err
	}
	userData := cloud.CloudInit(s.installerURL, s.publicURL, hostToken, s.githubToken)

	created, err := provider.CreateServer(ctx, cloud.CreateRequest{
		Name: name, Region: req.Region, Size: req.Size, Image: req.Image, UserData: userData,
	})
	if err != nil {
		// Nothing else was created at the provider, so the only thing to
		// undo is the host: a best-effort cleanup, logged and not returned,
		// since the caller's own error already says what went wrong.
		if rmErr := s.org(p).RemoveHost(ctx, host.ID); rmErr != nil {
			s.log.Error("hub: remove host after failed provisioning", "host", host.Name, "error", rmErr)
		}
		return model.CloudServer{}, err
	}

	stored, err := s.org(p).AddCloudServer(ctx, model.CloudServer{
		CredentialID: cred.ID, Provider: cred.Provider, Name: name,
		Region: req.Region, Size: req.Size, Image: req.Image, HostID: host.ID,
		ProjectID: projectID, EnvironmentID: environmentID,
	})
	if err != nil {
		// The server now exists at the provider with nothing here recording
		// its id -- a database outage right now would otherwise orphan a
		// billed machine no ticker and no later delete could ever find
		// again. Best-effort, and logged rather than returned: the caller's
		// own error already says what went wrong.
		s.cleanupOrphanedProvisioning(ctx, p, provider, created.ID, host)
		return model.CloudServer{}, err
	}
	if err := s.org(p).SetCloudServerProviderID(ctx, stored.ID, created.ID); err != nil {
		s.cleanupOrphanedProvisioning(ctx, p, provider, created.ID, host)
		// The row survives AddCloudServer above with no provider id and no
		// way to ever get one now, so it is marked failed here rather than
		// left "creating": pollCreating would otherwise call GetServer with
		// an empty id, forever, on every tick.
		if failErr := s.org(p).SetCloudServerStatus(ctx, stored.ID, model.CloudServerFailed, ""); failErr != nil {
			s.log.Error("hub: mark orphaned cloud server failed", "server", stored.Name, "error", failErr)
		}
		return model.CloudServer{}, err
	}
	stored.ProviderID = created.ID

	s.action(ctx, p, stored.Name,
		fmt.Sprintf("cloud server %s provisioning at %s (%s) by %s", stored.Name, cred.Provider, req.Credential, p.Actor()))
	return stored, nil
}

// cleanupOrphanedProvisioning undoes a server ProvisionServer already
// created at the provider once a persistence step after it has failed: the
// host, and the provider's own resource by the id it was assigned, since
// nothing else will ever be able to name it once this call returns. Both
// are best-effort, logged and not returned -- the caller's own error already
// says what went wrong, and a cleanup failure here must not hide it.
func (s *Service) cleanupOrphanedProvisioning(ctx context.Context, p model.Principal, provider cloud.Provider, providerID string, host model.Host) {
	if err := provider.DeleteServer(ctx, providerID); err != nil {
		s.log.Error("hub: delete orphaned server at provider after failed provisioning",
			"provider_id", providerID, "error", err)
	}
	if err := s.org(p).RemoveHost(ctx, host.ID); err != nil {
		s.log.Error("hub: remove host after failed provisioning", "host", host.Name, "error", err)
	}
}

// DeleteServer asks the credential's provider to delete a server, removes
// the machinator host it reported as, and records who asked for it. The
// server is marked "deleting" before the provider is called so a crash
// between the two leaves something the ticker's own retry -- see pollCloud
// -- can finish rather than a row nobody is watching.
//
// The action event is written as soon as the deletion is accepted -- here,
// before the provider is ever called -- rather than once every step has
// finished: a provider outage or a crash can leave deleteAtProvider or
// completeCloudServerDeletion to pollDeleting's retry, which runs with no
// principal at all, and CLAUDE.md never allows an action with no event
// naming its actor, deferred or not.
func (s *Service) DeleteServer(ctx context.Context, p model.Principal, idOrName string) error {
	if err := refuseRestrictedToken(p); err != nil {
		return err
	}
	org := s.org(p)
	srv, err := s.ResolveCloudServer(ctx, p, idOrName)
	if err != nil {
		return err
	}
	if err := refuseAct(); err != nil {
		return err
	}
	if err := org.SetCloudServerStatus(ctx, srv.ID, model.CloudServerDeleting, srv.IPv4); err != nil {
		return err
	}
	s.action(ctx, p, srv.Name, fmt.Sprintf("cloud server %s deletion requested by %s", srv.Name, p.Actor()))
	if err := s.deleteAtProvider(ctx, org, srv); err != nil {
		return err
	}
	if err := s.completeCloudServerDeletion(ctx, org, srv); err != nil {
		return err
	}
	return nil
}

// RebootServer asks a running server's own provider for a soft reboot. The action event is written before the
// provider is asked, as DeleteServer does, so an accepted reboot never lacks the event naming who asked.
// server_rebooted says the provider accepted the call: the machine may still ignore the signal.
func (s *Service) RebootServer(ctx context.Context, p model.Principal, idOrName string) (model.CloudServer, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.CloudServer{}, err
	}
	srv, err := s.ResolveCloudServer(ctx, p, idOrName)
	if err != nil {
		return model.CloudServer{}, err
	}
	if err := refuseAct(); err != nil {
		return model.CloudServer{}, err
	}
	if srv.Status != model.CloudServerRunning {
		return model.CloudServer{}, &serverNotRunningError{name: srv.Name, status: srv.Status}
	}
	s.action(ctx, p, srv.Name, fmt.Sprintf("cloud server %s reboot requested by %s", srv.Name, p.Actor()))
	provider, err := s.cloudProviderFor(ctx, s.org(p), srv.CredentialID, srv.Provider)
	if err != nil {
		return model.CloudServer{}, err
	}
	if err := provider.RebootServer(ctx, srv.ProviderID); err != nil {
		return model.CloudServer{}, err
	}
	s.emit(ctx, srv.OrgID, model.Event{
		HostID: srv.HostID, Kind: model.EventServerRebooted, Subject: srv.Name,
		Message:  fmt.Sprintf("cloud server %s reboot accepted by %s", srv.Name, srv.Provider),
		Severity: model.Info,
	})
	return srv, nil
}

// deleteAtProvider asks srv's provider to delete it, reading the
// credential's token fresh rather than trusting a value the caller might
// have cached. A provider that already has no such server -- a 404 -- is
// exactly what a second attempt at the same delete looks like, and is
// treated as success rather than a failure to report.
func (s *Service) deleteAtProvider(ctx context.Context, org *store.OrgStore, srv model.CloudServer) error {
	if srv.CredentialID == "" || srv.ProviderID == "" {
		// The credential was removed, or the provider never answered the
		// create call in the first place: there is nothing left to ask.
		return nil
	}
	provider, err := s.cloudProviderFor(ctx, org, srv.CredentialID, srv.Provider)
	if err != nil {
		return err
	}
	if err := provider.DeleteServer(ctx, srv.ProviderID); err != nil {
		var cerr *cloud.Error
		if errors.As(err, &cerr) && cerr.Status == http.StatusNotFound {
			return nil
		}
		return err
	}
	return nil
}

// completeCloudServerDeletion removes srv's host, if it still has one, and
// marks the row deleted, then emits server_deleted. It is the second half
// of both DeleteServer and pollCloud's retry of a "deleting" row: whichever
// one gets a server fully gone at the provider finishes it the same way.
func (s *Service) completeCloudServerDeletion(ctx context.Context, org *store.OrgStore, srv model.CloudServer) error {
	if srv.HostID != "" {
		if err := org.RemoveHost(ctx, srv.HostID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if err := org.MarkCloudServerDeleted(ctx, srv.ID); err != nil {
		return err
	}
	s.emit(ctx, srv.OrgID, model.Event{
		Kind: model.EventServerDeleted, Subject: srv.Name,
		Message:  fmt.Sprintf("cloud server %s deleted", srv.Name),
		Severity: model.Info,
	})
	return nil
}

// cloudProviderFor builds the provider client for one server's credential.
// Read fresh on every call -- never cached on the server row or the
// Service -- so a rotated or removed credential is honoured immediately.
func (s *Service) cloudProviderFor(ctx context.Context, org *store.OrgStore, credentialID string, provider model.CloudProvider) (cloud.Provider, error) {
	_, token, err := org.CloudCredentialToken(ctx, credentialID)
	if err != nil {
		return nil, err
	}
	return s.cloudProviders(provider, token)
}

// startCloudPoll runs one pollCloud sweep on its own goroutine, never on the
// caller's -- Run's select loop drives every other ticker from the same
// goroutine, and a provider slow enough to hold up cloudRequestTimeout must
// not delay offline detection, retention, rollups, dispatch or cleanup along
// with it.
//
// It takes the one token cloudPolling holds rather than starting a sweep
// unconditionally, so a provider still answering the previous tick is never
// piled onto with a second, concurrent one; that tick is skipped, and the
// next tick after this sweep finishes finds the token again.
func (s *Service) startCloudPoll(ctx context.Context) {
	select {
	case <-s.cloudPolling:
	default:
		return
	}
	go func() {
		defer func() { s.cloudPolling <- struct{}{} }()
		s.pollCloud(ctx)
	}()
}

// pollCloud is the cloud ticker's one tick: every server still creating or
// deleting, across every organization, exactly as the rollup ticker
// enumerates every host. A failure on one server is logged and does not
// stop the sweep -- the next tick tries it again.
func (s *Service) pollCloud(ctx context.Context) {
	servers, err := s.st.Across().CloudServersInFlightAcrossOrganizations(ctx)
	if err != nil {
		s.log.Error("hub: list cloud servers in flight", "error", err)
		return
	}
	for _, srv := range servers {
		org := s.st.Org(srv.OrgID)
		switch srv.Status {
		case model.CloudServerCreating:
			s.pollCreating(ctx, org, srv)
		case model.CloudServerDeleting:
			s.pollDeleting(ctx, org, srv)
		}
	}
}

// pollCreating asks srv's provider how it is doing and, once it is running
// with an address or has failed outright, stores that and emits the event
// that says which.
//
// The write is conditional on srv still being "creating" -- see
// SetCloudServerStatusIfCreating -- because GetServer can take a while to
// answer, and a DeleteServer racing against this same tick may have already
// moved the row to "deleting" by the time it does. ErrNotFound then means
// the race, not a missing row: nothing to store or emit this tick, since the
// server is on its way out rather than up.
func (s *Service) pollCreating(ctx context.Context, org *store.OrgStore, srv model.CloudServer) {
	provider, err := s.cloudProviderFor(ctx, org, srv.CredentialID, srv.Provider)
	if err != nil {
		s.log.Error("hub: poll cloud server: provider", "server", srv.Name, "error", err)
		return
	}
	remote, err := provider.GetServer(ctx, srv.ProviderID)
	if err != nil {
		s.log.Error("hub: poll cloud server", "server", srv.Name, "error", err)
		return
	}
	switch {
	case serverIsRunning(srv.Provider, remote.Status) && remote.IPv4 != "":
		if err := org.SetCloudServerStatusIfCreating(ctx, srv.ID, model.CloudServerRunning, remote.IPv4); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				s.log.Error("hub: store cloud server running", "server", srv.Name, "error", err)
			}
			return
		}
		s.emit(ctx, srv.OrgID, model.Event{
			HostID: srv.HostID, Kind: model.EventServerProvisioned, Subject: srv.Name,
			Message:  fmt.Sprintf("cloud server %s is running at %s", srv.Name, remote.IPv4),
			Severity: model.Info,
		})
		s.publishWork(srv.OrgID, WorkCloudServer, srv.ID, string(model.CloudServerRunning), true)
	case serverFailed(srv.Provider, remote.Status):
		if err := org.SetCloudServerStatusIfCreating(ctx, srv.ID, model.CloudServerFailed, remote.IPv4); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				s.log.Error("hub: store cloud server failed", "server", srv.Name, "error", err)
			}
			return
		}
		s.emit(ctx, srv.OrgID, model.Event{
			HostID: srv.HostID, Kind: model.EventServerFailed, Subject: srv.Name,
			Message:  fmt.Sprintf("cloud server %s failed to provision (status %s)", srv.Name, remote.Status),
			Severity: model.Critical,
		})
		s.publishWork(srv.OrgID, WorkCloudServer, srv.ID, string(model.CloudServerFailed), true)
	}
	// Anything else is still on its way: nothing to store this tick.
}

// pollDeleting retries a delete that was interrupted between asking the
// provider and finishing the row -- a crash, or a provider that was briefly
// unreachable. A server still creating never reaches here from anywhere but
// this same retry, since DeleteServer is the only writer of "deleting".
func (s *Service) pollDeleting(ctx context.Context, org *store.OrgStore, srv model.CloudServer) {
	if err := s.deleteAtProvider(ctx, org, srv); err != nil {
		s.log.Error("hub: retry cloud server delete", "server", srv.Name, "error", err)
		return
	}
	if err := s.completeCloudServerDeletion(ctx, org, srv); err != nil {
		s.log.Error("hub: complete cloud server delete", "server", srv.Name, "error", err)
	}
}

// serverIsRunning reports whether a provider's own status word means the
// server has finished coming up. Hetzner and DigitalOcean spell "up" two
// different ways; neither has been checked against a real account -- see
// the cloud-provisioning spec.
func serverIsRunning(provider model.CloudProvider, status string) bool {
	switch provider {
	case model.Hetzner:
		return status == "running"
	case model.DigitalOcean:
		return status == "active"
	}
	return false
}

// serverFailed is serverIsRunning's counterpart: a status word that means
// the provider gave up on the create, rather than one still on its way to
// running. Provisional in the same way serverIsRunning is.
func serverFailed(provider model.CloudProvider, status string) bool {
	switch provider {
	case model.Hetzner:
		return status == "error"
	case model.DigitalOcean:
		return status == "errored"
	}
	return false
}
