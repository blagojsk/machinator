package hub

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/blagojsk/machinator/internal/model"
)

// certKey names one watched certificate: a name on a host of one organization.
type certKey struct {
	hostKey
	name string
}

// certState is what the hub remembers of one certificate: whether its cert_expiring and its cert_invalid alerts are
// open. The two flags are the state the transition table speaks of.
type certState struct {
	expiring bool
	invalid  bool
}

// certClass is how one report entry reads against the warning window.
type certClass int

const (
	certOK certClass = iota
	certExpiring
	certInvalid
)

// classifyCert reads an entry: invalid when the agent reports an error, when no expiry came with it, or when its
// not_after is past; expiring within warn of not_after; ok otherwise.
func classifyCert(c model.Certificate, now time.Time, warn time.Duration) certClass {
	switch {
	case c.Error != "" || c.NotAfter == nil || c.NotAfter.Before(now):
		return certInvalid
	case c.NotAfter.Sub(now) < warn:
		return certExpiring
	default:
		return certOK
	}
}

// diffCerts raises and resolves certificate events on a change of state. State moves one event at a time, each only
// once its event was stored and the alert row says what the event should have done, since Emit returns nil when the
// alert handler fails. A report without certificates leaves everything alone; a name it no longer lists has its open
// alerts resolved and is forgotten.
func (s *Service) diffCerts(ctx context.Context, host model.Host, r model.Report, now time.Time) {
	if r.Certificates == nil {
		return
	}
	hk := hostKey{org: host.OrgID, host: host.ID}
	if !s.seedCerts(ctx, hk) {
		return
	}

	listed := make(map[string]struct{}, len(r.Certificates))
	for _, c := range r.Certificates {
		listed[c.Name] = struct{}{}
		key := certKey{hostKey: hk, name: c.Name}
		st := s.certGet(key)
		s.certSet(key, s.moveCert(ctx, host, key, st, c, now), false)
	}

	var gone []certKey
	s.certMu.Lock()
	for key := range s.certTrack {
		if _, ok := listed[key.name]; key.hostKey == hk && !ok {
			gone = append(gone, key)
		}
	}
	s.certMu.Unlock()
	sort.Slice(gone, func(i, j int) bool { return gone[i].name < gone[j].name })
	for _, key := range gone {
		s.certSet(key, s.settleCert(ctx, host, key, s.certGet(key), certOK, "", true), true)
	}
}

// moveCert brings one listed certificate's state to what its entry says.
func (s *Service) moveCert(ctx context.Context, host model.Host, key certKey, st certState, c model.Certificate,
	now time.Time) certState {
	switch classifyCert(c, now, s.certWarn) {
	case certInvalid:
		if st.invalid {
			return st
		}
		msg := c.Error
		if msg == "" && c.NotAfter != nil {
			msg = "expired " + c.NotAfter.UTC().Format(time.RFC3339)
		} else if msg == "" {
			msg = "no certificate was received"
		}
		if s.emitCert(ctx, host, key, model.EventCertInvalid, model.Critical,
			fmt.Sprintf("%s on %s is invalid: %s", key.name, host.Name, msg)) {
			st.invalid = s.hostAlertOpen(ctx, key.hostKey, model.EventCertInvalid, key.name, false)
		}
		return st
	case certExpiring:
		msg := fmt.Sprintf("%s on %s expires in %s (%s)", key.name, host.Name,
			timeLeft(c.NotAfter.Sub(now)), c.NotAfter.UTC().Format(time.RFC3339))
		return s.settleCert(ctx, host, key, st, certExpiring, msg, false)
	default:
		return s.settleCert(ctx, host, key, st, certOK, "", false)
	}
}

// settleCert moves a certificate that is not invalid to want: cert_valid for an open cert_invalid, then
// cert_renewed for an open cert_expiring that want no longer holds, or cert_expiring when want holds and it is not
// open. A failed event ends the walk with the flags as far as they got. With dropped set the name is no longer
// listed, and the resolving events say so instead of claiming the certificate recovered.
func (s *Service) settleCert(ctx context.Context, host model.Host, key certKey, st certState, want certClass,
	msg string, dropped bool) certState {
	validMsg, renewedMsg := key.name+" on "+host.Name+" is valid again", key.name+" on "+host.Name+" is renewed"
	if dropped {
		validMsg = key.name + " is no longer watched on " + host.Name
		renewedMsg = validMsg
	}
	if st.invalid {
		if !s.emitCert(ctx, host, key, model.EventCertValid, model.Info, validMsg) {
			return st
		}
		st.invalid = s.hostAlertOpen(ctx, key.hostKey, model.EventCertInvalid, key.name, true)
		if st.invalid {
			return st
		}
	}
	switch {
	case want == certExpiring && !st.expiring:
		if s.emitCert(ctx, host, key, model.EventCertExpiring, model.Warning, msg) {
			st.expiring = s.hostAlertOpen(ctx, key.hostKey, model.EventCertExpiring, key.name, false)
		}
	case want != certExpiring && st.expiring:
		if s.emitCert(ctx, host, key, model.EventCertRenewed, model.Info, renewedMsg) {
			st.expiring = s.hostAlertOpen(ctx, key.hostKey, model.EventCertExpiring, key.name, true)
		}
	}
	return st
}

// timeLeft is d in whole days, or in whole hours once under a day.
func timeLeft(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d >= day:
		return plural(int(d/day), "day")
	case d >= time.Hour:
		return plural(int(d/time.Hour), "hour")
	default:
		return "under an hour"
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// emitCert stores one certificate event and reports whether it was stored.
func (s *Service) emitCert(ctx context.Context, host model.Host, key certKey, kind string, sev model.Severity,
	msg string) bool {
	err := s.Emit(ctx, host.OrgID, model.Event{
		At:       s.now(),
		HostID:   host.ID,
		Kind:     kind,
		Subject:  key.name,
		Message:  msg,
		Severity: sev,
	})
	if err != nil {
		s.log.Error("hub: store event", "kind", kind, "subject", key.name, "error", err)
		return false
	}
	return true
}

func (s *Service) certGet(key certKey) certState {
	s.certMu.Lock()
	defer s.certMu.Unlock()
	return s.certTrack[key]
}

// certSet stores st; with forget set and nothing open left in it, the name is dropped instead.
func (s *Service) certSet(key certKey, st certState, forget bool) {
	s.certMu.Lock()
	defer s.certMu.Unlock()
	if forget && st == (certState{}) {
		delete(s.certTrack, key)
		return
	}
	s.certTrack[key] = st
}

// seedCerts runs once per host after the hub starts: each open cert_expiring and cert_invalid alert for the host is
// the state of its name, so a hub restart cannot strand it. It reports whether the host is seeded; a store failure
// is retried on the next report.
func (s *Service) seedCerts(ctx context.Context, hk hostKey) bool {
	s.certMu.Lock()
	_, done := s.certSeeded[hk]
	s.certMu.Unlock()
	if done {
		return true
	}
	open, err := s.st.Org(hk.org).OpenAlerts(ctx)
	if err != nil {
		s.log.Error("hub: seed certificate alerts", "host", hk.host, "error", err)
		return false
	}
	s.certMu.Lock()
	defer s.certMu.Unlock()
	s.certSeeded[hk] = struct{}{}
	for _, a := range open {
		if a.HostID != hk.host || (a.Kind != model.EventCertExpiring && a.Kind != model.EventCertInvalid) {
			continue
		}
		key := certKey{hostKey: hk, name: a.Subject}
		st := s.certTrack[key]
		if a.Kind == model.EventCertExpiring {
			st.expiring = true
		} else {
			st.invalid = true
		}
		s.certTrack[key] = st
	}
	return true
}
