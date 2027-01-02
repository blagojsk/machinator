package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// The refusals of a close, each followed by what the hub sees.
var (
	// ErrAlertStands is returned for an alert whose cause the hub's last word on its subject still shows.
	ErrAlertStands = errors.New("the problem is still there")
	// ErrAlertUnclear is returned for an alert whose subject the hub cannot see right now.
	ErrAlertUnclear = errors.New("the hub cannot tell yet whether the problem is gone")
	// ErrAlertWaits is returned for an alert that a person's decision resolves.
	ErrAlertWaits = errors.New("this alert waits on a decision and closes with it")
)

// IsAlertRefusal reports whether err is one of the refusals of a close.
func IsAlertRefusal(err error) bool {
	return errors.Is(err, ErrAlertStands) || errors.Is(err, ErrAlertUnclear) || errors.Is(err, ErrAlertWaits)
}

// AlertWaits reports whether an alert of this kind is resolved by a person's decision, and so is never closed by hand.
func AlertWaits(kind string) bool {
	return kind == model.EventRunbookPending || kind == model.EventSubscriptionLapsed
}

// AlertCloser notifies that a person closed an alert. The alert notifier implements it, and the service finds it as it
// finds an [AlertReleaser].
type AlertCloser interface {
	Closed(ctx context.Context, orgID string, a store.Alert, by string)
}

// silenceMeansGone is how long a host's reports may say nothing about Docker, its certificates or its security updates
// before what it said of them counts as gone. Until then a close waits: a restarting daemon empties the snapshot of
// everything that is wrong in it, and an agent that has just started has looked nothing up yet.
const silenceMeansGone = time.Hour

// lastReport is what the hub keeps in memory of a host's last report since the hub started: the causes of alerts that
// no stored row shows.
type lastReport struct {
	unitsUnknown []string
	osUpdates    *model.OSUpdates
	certificates []model.Certificate
	dockerAway   time.Time // since when the reports carry no Docker, zero while they do
	certsAway    time.Time // the same for certificates
	updatesAway  time.Time // since when os_updates carry no security count, zero while they do or there are none
}

// noteReport records r before anything is written or raised from it, so a close that misses the alert a report opens
// sees its cause.
func (s *Service) noteReport(hk hostKey, r model.Report, now time.Time) {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	last := s.lastReports[hk]
	if !r.UnitsFailed {
		last.unitsUnknown = r.UnitsUnknown
	}
	last.osUpdates, last.certificates = r.OSUpdates, r.Certificates
	last.dockerAway = awaySince(last.dockerAway, r.Docker || r.ContainersFailed, now)
	last.certsAway = awaySince(last.certsAway, r.Certificates != nil, now)
	last.updatesAway = awaySince(last.updatesAway, r.OSUpdates == nil || r.OSUpdates.Security != nil, now)
	s.lastReports[hk] = last
}

func awaySince(since time.Time, here bool, now time.Time) time.Time {
	switch {
	case here:
		return time.Time{}
	case since.IsZero():
		return now
	}
	return since
}

func (s *Service) awayTooShort(since time.Time) bool {
	return !since.IsZero() && s.now().Sub(since) < silenceMeansGone
}

// openAlerts is a host's open alerts, by kind and subject.
type openAlerts map[alertAbout]struct{}

type alertAbout struct{ kind, subject string }

func (o openAlerts) has(kind, subject string) bool {
	_, ok := o[alertAbout{kind, subject}]
	return ok
}

// openOnHost reads a host's open alerts. The rows are the only record of what is open, so an alert closed or reopened
// by hand is what the next report finds.
func (s *Service) openOnHost(ctx context.Context, hk hostKey) (openAlerts, error) {
	alerts, err := s.st.Org(hk.org).OpenAlertsOnHost(ctx, hk.host)
	if err != nil {
		return nil, err
	}
	open := make(openAlerts, len(alerts))
	for _, a := range alerts {
		open[alertAbout{a.Kind, a.Subject}] = struct{}{}
	}
	return open, nil
}

// ListAlerts returns the organization's open alerts, oldest first. It needs no scope: it is a read.
func (s *Service) ListAlerts(ctx context.Context, p model.Principal) ([]model.Alert, error) {
	open, err := s.org(p).OpenAlerts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Alert, 0, len(open))
	for _, a := range open {
		out = append(out, shownAlert(a))
	}
	return out, nil
}

func shownAlert(a store.Alert) model.Alert {
	return model.Alert{ID: a.ID, Kind: a.Kind, HostID: a.HostID, Subject: a.Subject, Severity: a.Severity,
		Message: a.Message, OpenedAt: a.OpenedAt, ResolvedAt: a.ResolvedAt, HeldBy: a.HeldBy}
}

// CloseAlert resolves an open alert whose problem is gone, records who did, and tells whoever heard it open. An alert
// that is already resolved is answered as it is. A token needs the act scope, and a person the role of operator or
// above.
//
// The cause is asked for again once the row is closed: what a report brought back in between found the alert still
// open and raised nothing. Every cause is recorded before its event, so one of the two sees it, and the close is taken
// back.
func (s *Service) CloseAlert(ctx context.Context, p model.Principal, id int64) (model.Alert, error) {
	if err := refuseRestrictedToken(p); err != nil {
		return model.Alert{}, err
	}
	if !p.Has(model.ScopeAct) && !personOperates(p) {
		return model.Alert{}, fmt.Errorf("%w: closing an alert needs the act scope", ErrForbidden)
	}
	org := s.org(p)
	a, err := org.AlertByID(ctx, id)
	if err != nil {
		return model.Alert{}, err
	}
	if a.ResolvedAt != nil {
		return shownAlert(a), nil
	}
	ruleID, err := s.ruleOfAlert(ctx, org, a)
	if err != nil {
		return model.Alert{}, err
	}
	if err := s.alertCause(ctx, org, a); err != nil {
		return model.Alert{}, err
	}
	closed, ok, err := org.CloseAlert(ctx, id, ruleID, s.now())
	if err != nil {
		return model.Alert{}, err
	}
	if !ok {
		a, err := org.AlertByID(ctx, id)
		return shownAlert(a), err
	}
	// From here the row is written, so a caller that leaves cannot stop what follows from it.
	ctx = context.WithoutCancel(ctx)
	if s.beforeCloseCheck != nil {
		s.beforeCloseCheck()
	}
	if cause := s.alertCause(ctx, org, closed); cause != nil {
		if _, err := org.ReopenAlert(ctx, closed, ruleID); err != nil {
			s.log.Error("hub: reopen an alert whose cause came back", "alert", id, "error", err)
		}
		return model.Alert{}, cause
	}

	s.action(ctx, p, closed.Subject, fmt.Sprintf("alert %s closed by %s", s.describeAlert(ctx, org, closed), p.Actor()))
	if closer, ok := s.handler.(AlertCloser); ok && closed.HeldBy == "" {
		closer.Closed(ctx, p.OrgID, closed, p.Actor())
	}
	return shownAlert(closed), nil
}

// personOperates reports whether the principal is a person whose role in the organization is operator or above.
func personOperates(p model.Principal) bool {
	return p.Token == nil && p.User != nil &&
		slices.Contains([]model.Role{model.RoleOwner, model.RoleAdmin, model.RoleOperator}, p.Role)
}

// describeAlert names an alert's kind, subject and host for its action event.
func (s *Service) describeAlert(ctx context.Context, org *store.OrgStore, a store.Alert) string {
	text := a.Kind
	if a.Subject != "" {
		text += " for " + a.Subject
	}
	if a.HostID == "" {
		return text
	}
	name := a.HostID
	if h, err := org.HostByID(ctx, a.HostID); err == nil {
		name = h.Name
	}
	return text + " on " + name
}

// ruleOfAlert is the id of the rule a rule_fired alert came from, "" for any other alert and for a rule that is gone.
func (s *Service) ruleOfAlert(ctx context.Context, org *store.OrgStore, a store.Alert) (string, error) {
	if a.Kind != model.EventRuleFired {
		return "", nil
	}
	rule, err := ruleNamed(ctx, org, a.Subject)
	if rule == nil {
		return "", err
	}
	return rule.ID, nil
}

func ruleNamed(ctx context.Context, org *store.OrgStore, name string) (*model.AlertRule, error) {
	rules, err := org.ListAlertRules(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if r.Name == name {
			return &r, nil
		}
	}
	return nil, nil
}

func stands(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrAlertStands, fmt.Sprintf(format, args...))
}

func unclear(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrAlertUnclear, fmt.Sprintf(format, args...))
}

// alertCause returns why an alert may not be closed: its cause as the hub last saw it, or that the hub cannot see. It
// returns nil once the cause is gone. Every kind that opens an alert has its own case.
func (s *Service) alertCause(ctx context.Context, org *store.OrgStore, a store.Alert) error {
	switch {
	case AlertWaits(a.Kind):
		return ErrAlertWaits
	case a.Kind == model.EventCheckDown:
		return checkCause(ctx, org, a.Subject)
	}

	host, err := org.HostByID(ctx, a.HostID)
	if err != nil {
		return err
	}
	switch a.Kind {
	case model.EventHostOffline:
		if !host.Online {
			return stands("%s is offline", host.Name)
		}
		return nil
	case model.EventUnitFailed:
		units, err := org.Units(ctx, host.ID, unitFailed)
		if err != nil {
			return err
		}
		for _, u := range units {
			if u.Name == a.Subject {
				return stands("%s is failed", u.Name)
			}
		}
		return nil
	case model.EventContainerExited, model.EventContainerUnhealthy, model.EventStackDegraded:
		return s.containerCause(ctx, org, host, a)
	case model.EventDiskHigh:
		if host.Latest == nil {
			return nil
		}
		if m, ok := mountsByPath(*host.Latest)[a.Subject]; ok && mountPercent(m) >= s.diskThreshold {
			return stands("%s is %.1f%% full", a.Subject, mountPercent(m))
		}
		return nil
	case model.EventRuleFired:
		return s.ruleCause(ctx, org, host, a.Subject)
	case model.EventTimersUnknown, model.EventUpdatesPending, model.EventRebootPending, model.EventCertExpiring,
		model.EventCertInvalid, model.EventUnitRestarted, model.EventContainerRestarted:
		return s.reportCause(host, a)
	}
	return unclear("it does not know what ends %s", a.Kind)
}

func checkCause(ctx context.Context, org *store.OrgStore, name string) error {
	check, err := org.CheckByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !check.Enabled {
		return nil
	}
	result, found, err := org.LatestCheckResult(ctx, check.ID)
	if err != nil {
		return err
	}
	if found && !result.OK {
		return stands("the last probe of %s failed", name)
	}
	return nil
}

func (s *Service) containerCause(ctx context.Context, org *store.OrgStore, host model.Host, a store.Alert) error {
	last, reported := s.reportOf(host)
	switch {
	case !reported && host.Online:
		return unclear("%s has not reported since the hub started", host.Name)
	case s.awayTooShort(last.dockerAway):
		return unclear("Docker does not answer on %s", host.Name)
	}
	containers, err := org.Containers(ctx, host.ID, "")
	if err != nil {
		return err
	}
	if a.Kind == model.EventStackDegraded {
		for _, st := range Stacks(containers, nil, nil) {
			if st.Project == a.Subject && st.State != model.StackRunning {
				return stands("%s is %s", st.Project, st.State)
			}
		}
		return nil
	}
	for _, c := range containers {
		switch {
		case c.Name != a.Subject:
		case a.Kind == model.EventContainerExited && c.State != containerRunning:
			return stands("%s is %s", c.Name, c.State)
		case a.Kind == model.EventContainerUnhealthy && c.Health == model.HealthUnhealthy:
			return stands("%s is unhealthy", c.Name)
		}
	}
	return nil
}

func (s *Service) ruleCause(ctx context.Context, org *store.OrgStore, host model.Host, name string) error {
	rule, err := ruleNamed(ctx, org, name)
	if err != nil {
		return err
	}
	if rule == nil || !rule.Enabled || (rule.HostID != "" && rule.HostID != host.ID) {
		return nil
	}
	if host.Latest == nil {
		return nil
	}
	if value, ok := metricFromSample(*host.Latest, rule.Metric); ok && compareThreshold(rule.Op, value, rule.Threshold) {
		return stands("%s on %s is %.2f, %s %.2f", rule.Metric, host.Name, value, opWord(rule.Op), rule.Threshold)
	}
	return nil
}

// reportOf returns what the hub keeps of the host's last report, and whether it has had one since it started.
func (s *Service) reportOf(host model.Host) (lastReport, bool) {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	last, ok := s.lastReports[hostKey{org: host.OrgID, host: host.ID}]
	return last, ok
}

// reportCause answers for the kinds whose cause only the host's reports since the hub started show.
func (s *Service) reportCause(host model.Host, a store.Alert) error {
	last, reported := s.reportOf(host)
	if !reported {
		if host.Online {
			return unclear("%s has not reported since the hub started", host.Name)
		}
		return nil
	}
	switch a.Kind {
	case model.EventTimersUnknown:
		if len(last.unitsUnknown) > 0 {
			return stands("%s cannot read %s", host.Name, strings.Join(slices.Sorted(slices.Values(last.unitsUnknown)), ", "))
		}
	case model.EventUpdatesPending, model.EventRebootPending:
		u := last.osUpdates
		switch {
		case u == nil:
		case a.Kind == model.EventUpdatesPending && s.awayTooShort(last.updatesAway):
			return unclear("%s does not know its updates right now", host.Name)
		case a.Kind == model.EventUpdatesPending && u.SecuritySince != nil:
			return stands("%s has had security updates waiting since %s", host.Name, sinceText(u.SecuritySince))
		case a.Kind == model.EventRebootPending && u.RebootRequiredSince != nil:
			return stands("%s has needed a reboot since %s", host.Name, sinceText(u.RebootRequiredSince))
		}
	case model.EventUnitRestarted, model.EventContainerRestarted:
		s.restartMu.Lock()
		rose, ok := s.restartLast[restartKey{hostKey{host.OrgID, host.ID}, a.Kind, a.Subject}]
		s.restartMu.Unlock()
		if ok && s.now().Sub(rose) < s.restartQuiet {
			return stands("%s restarted at %s, less than %s ago", a.Subject, sinceText(&rose), s.restartQuiet)
		}
	default:
		if s.awayTooShort(last.certsAway) {
			return unclear("%s has not looked up its certificates", host.Name)
		}
		for _, c := range last.certificates {
			if c.Name != a.Subject {
				continue
			}
			switch classifyCert(c, s.now(), s.certWarn) {
			case certInvalid:
				return stands("%s is not valid", c.Name)
			case certExpiring:
				return stands("%s expires at %s", c.Name, sinceText(c.NotAfter))
			}
		}
	}
	return nil
}
