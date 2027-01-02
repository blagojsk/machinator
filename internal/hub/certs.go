package hub

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

// certKey names one watched certificate: a name on a host of one organization.
type certKey struct {
	hostKey
	name string
}

// certState is whether one certificate's cert_expiring and cert_invalid alerts are open. The two flags are the state
// the transition table speaks of.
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

// diffCerts raises and resolves certificate events on a change of state, one event at a time. A report without
// certificates leaves everything alone; a name it no longer lists has its open alerts resolved.
func (s *Service) diffCerts(ctx context.Context, host model.Host, r model.Report, open openAlerts, now time.Time) {
	if r.Certificates == nil {
		return
	}
	hk := hostKey{org: host.OrgID, host: host.ID}
	state := func(name string) certState {
		return certState{
			expiring: open.has(model.EventCertExpiring, name),
			invalid:  open.has(model.EventCertInvalid, name),
		}
	}

	listed := make(map[string]struct{}, len(r.Certificates))
	for _, c := range r.Certificates {
		listed[c.Name] = struct{}{}
		s.moveCert(ctx, host, certKey{hostKey: hk, name: c.Name}, state(c.Name), c, now)
	}

	var gone []string
	for a := range open {
		if a.kind != model.EventCertExpiring && a.kind != model.EventCertInvalid {
			continue
		}
		if _, ok := listed[a.subject]; !ok {
			listed[a.subject] = struct{}{}
			gone = append(gone, a.subject)
		}
	}
	sort.Strings(gone)
	for _, name := range gone {
		s.settleCert(ctx, host, certKey{hostKey: hk, name: name}, state(name), certOK, "", true)
	}
}

// moveCert brings one listed certificate's state to what its entry says.
func (s *Service) moveCert(ctx context.Context, host model.Host, key certKey, st certState, c model.Certificate,
	now time.Time) {
	switch classifyCert(c, now, s.certWarn) {
	case certInvalid:
		if st.invalid {
			return
		}
		msg := c.Error
		if msg == "" && c.NotAfter != nil {
			msg = "expired " + c.NotAfter.UTC().Format(time.RFC3339)
		} else if msg == "" {
			msg = "no certificate was received"
		}
		s.emitCert(ctx, host, key, model.EventCertInvalid, model.Critical,
			fmt.Sprintf("%s on %s is invalid: %s", key.name, host.Name, msg))
	case certExpiring:
		msg := fmt.Sprintf("%s on %s expires in %s (%s)", key.name, host.Name,
			timeLeft(c.NotAfter.Sub(now)), c.NotAfter.UTC().Format(time.RFC3339))
		s.settleCert(ctx, host, key, st, certExpiring, msg, false)
	default:
		s.settleCert(ctx, host, key, st, certOK, "", false)
	}
}

// settleCert moves a certificate that is not invalid to want: cert_valid for an open cert_invalid, then
// cert_renewed for an open cert_expiring that want no longer holds, or cert_expiring when want holds and it is not
// open. A cert_valid that did not close its alert ends the walk; the next report starts it again. With dropped set the
// name is no longer listed, and the resolving events say so instead of claiming the certificate recovered.
func (s *Service) settleCert(ctx context.Context, host model.Host, key certKey, st certState, want certClass,
	msg string, dropped bool) {
	validMsg, renewedMsg := key.name+" on "+host.Name+" is valid again", key.name+" on "+host.Name+" is renewed"
	if dropped {
		validMsg = key.name + " is no longer watched on " + host.Name
		renewedMsg = validMsg
	}
	if st.invalid {
		if !s.emitCert(ctx, host, key, model.EventCertValid, model.Info, validMsg) ||
			s.hostAlertOpen(ctx, key.hostKey, model.EventCertInvalid, key.name, true) {
			return
		}
	}
	switch {
	case want == certExpiring && !st.expiring:
		s.emitCert(ctx, host, key, model.EventCertExpiring, model.Warning, msg)
	case want != certExpiring && st.expiring:
		s.emitCert(ctx, host, key, model.EventCertRenewed, model.Info, renewedMsg)
	}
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
