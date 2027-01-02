package hub

import (
	"context"

	"github.com/blagojsk/machinator/v2/internal/model"
)

const containerExited = "exited"

// unfinished drops the finished containers (model.Container.Finished), on a copy.
func unfinished(containers []model.Container) []model.Container {
	out := make([]model.Container, 0, len(containers))
	for _, c := range containers {
		if !c.Finished() {
			out = append(out, c)
		}
	}
	return out
}

// CheckOutcome is what a bound check's latest result says.
type CheckOutcome uint8

const (
	// CheckPending is a check that has not produced a result yet; it says nothing about the application.
	CheckPending CheckOutcome = iota
	// CheckPassing is a check whose latest result succeeded.
	CheckPassing
	// CheckFailing is a check whose latest result failed.
	CheckFailing
)

// ApplicationHealth derives an application's health from its containers, one entry of checks per bound, enabled
// check, and whether every host it runs on is offline. With no known containers, only the checks that have a result
// speak: none of them means unknown. It is pure.
func ApplicationHealth(containers []model.Container, checks []CheckOutcome, offline bool) model.ApplicationHealth {
	known := unfinished(containers)
	running, unhealthy, reported, failing := 0, 0, 0, 0
	for _, c := range known {
		if c.State == containerRunning {
			running++
			if c.Health == model.HealthUnhealthy {
				unhealthy++
			}
		}
	}
	for _, o := range checks {
		if o != CheckPending {
			reported++
		}
		if o == CheckFailing {
			failing++
		}
	}
	if offline || (len(known) == 0 && reported == 0) {
		return model.ApplicationUnknown
	}
	switch {
	case len(known) > 0 && running == 0:
		return model.ApplicationDown
	case len(known) == 0 && failing == reported:
		return model.ApplicationDown
	case running < len(known) || unhealthy > 0 || failing > 0:
		return model.ApplicationDegraded
	}
	return model.ApplicationHealthy
}

// applicationContainers selects, from the containers of an application's hosts, those whose compose project
// ends with the application's id.
func applicationContainers(id string, hosts []string, byHost map[string][]model.Container) []model.Container {
	var out []model.Container
	for _, h := range hosts {
		for _, c := range byHost[h] {
			if got, ok := composeProjectTrailingID(c.Labels[composeProjectLabel]); ok && got == id {
				out = append(out, c)
			}
		}
	}
	return out
}

// fillApplicationHealth sets Health on each application, in two reads beside the hosts: the containers of every
// host any of them names, and every bound check's latest result.
func (s *Service) fillApplicationHealth(ctx context.Context, p model.Principal, apps []model.Application) error {
	if len(apps) == 0 {
		return nil
	}
	org := s.org(p)
	seen := make(map[string]bool)
	var hostIDs []string
	for _, a := range apps {
		for _, h := range a.Hosts {
			if !seen[h] {
				seen[h] = true
				hostIDs = append(hostIDs, h)
			}
		}
	}
	hosts, err := org.ListHosts(ctx)
	if err != nil {
		return err
	}
	online := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		online[h.ID] = h.Online
	}
	byHost, err := org.ContainersOnHosts(ctx, hostIDs)
	if err != nil {
		return err
	}
	states, err := org.BoundCheckStates(ctx)
	if err != nil {
		return err
	}
	checks := make(map[string][]CheckOutcome)
	for _, st := range states {
		outcome := CheckPending
		switch {
		case st.Down:
			outcome = CheckFailing
		case st.Reported:
			outcome = CheckPassing
		}
		checks[st.ApplicationID] = append(checks[st.ApplicationID], outcome)
	}
	for i := range apps {
		offline := len(apps[i].Hosts) > 0
		for _, h := range apps[i].Hosts {
			if online[h] {
				offline = false
			}
		}
		containers := applicationContainers(apps[i].ID, apps[i].Hosts, byHost)
		apps[i].Health = ApplicationHealth(containers, checks[apps[i].ID], offline)
	}
	return nil
}

// withApplicationHealth is fillApplicationHealth for one application, answering it with its error.
func (s *Service) withApplicationHealth(ctx context.Context, p model.Principal, app model.Application,
	err error) (model.Application, error) {
	if err != nil {
		return model.Application{}, err
	}
	apps := []model.Application{app}
	if err := s.fillApplicationHealth(ctx, p, apps); err != nil {
		return model.Application{}, err
	}
	return apps[0], nil
}

// hostOnline reports whether a host the principal's organization holds is reporting.
func (s *Service) hostOnline(ctx context.Context, p model.Principal, hostID string) (bool, error) {
	host, err := s.org(p).HostByID(ctx, hostID)
	if err != nil {
		return false, err
	}
	return host.Online, nil
}
