package hub

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/alert"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// raise opens an alert as its event would, and returns its row.
func (h *snoozeHub) raise(t *testing.T, kind, hostID, subject string) store.Alert {
	t.Helper()
	err := h.Emit(context.Background(), h.orgID, model.Event{At: h.clock.Now(), Kind: kind, HostID: hostID,
		Subject: subject, Message: "it went wrong", Severity: model.Warning})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	return h.openRow(t, kind, subject)
}

func (h *snoozeHub) openRow(t *testing.T, kind, subject string) store.Alert {
	t.Helper()
	open, err := h.org.OpenAlerts(context.Background())
	if err != nil {
		t.Fatalf("OpenAlerts: %v", err)
	}
	for _, a := range open {
		if a.Kind == kind && a.Subject == subject {
			return a
		}
	}
	t.Fatalf("no open %s alert for %q in %+v", kind, subject, open)
	return store.Alert{}
}

func (h *snoozeHub) report(t *testing.T, change func(*model.Report)) {
	t.Helper()
	r := report()
	if change != nil {
		change(&r)
	}
	if _, err := h.Ingest(context.Background(), h.host, r); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
}

func (h *snoozeHub) actions(t *testing.T) []model.Event {
	t.Helper()
	events, err := h.org.Events(context.Background(), store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

// TestAlertCause walks every kind that opens an alert: what keeps it open, and what lets it be closed.
func TestAlertCause(t *testing.T) {
	ctx := context.Background()
	containers := func(cs ...model.Container) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) { h.report(t, func(r *model.Report) { r.Containers = cs }) }
	}
	sick := container("web", "running")
	sick.Health = model.HealthUnhealthy
	security, reboot := dur(time.Minute), dur(time.Minute)
	updates := func(sec, reb *time.Duration) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { *r = osReport(h.clock.Now(), sec, reb) })
		}
	}
	certs := func(cs ...model.Certificate) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) { h.report(t, func(r *model.Report) { *r = certReport(cs...) }) }
	}
	check := func(enabled bool, results ...bool) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			c, err := h.org.AddCheck(ctx, model.Check{Name: "api", URL: "https://example.com",
				IntervalSeconds: 60, TimeoutSeconds: 5, Enabled: enabled})
			if err != nil {
				t.Fatalf("AddCheck: %v", err)
			}
			for i, ok := range results {
				at := h.clock.Now().Add(time.Duration(i) * time.Second)
				if err := h.org.AddCheckResult(ctx, model.CheckResult{CheckID: c.ID, At: at, OK: ok}); err != nil {
					t.Fatalf("AddCheckResult: %v", err)
				}
			}
		}
	}
	rule := func(enabled bool, cpu float64) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			_, err := h.org.AddAlertRule(ctx, model.AlertRule{Name: "high-cpu", Metric: model.MetricCPUPercent,
				Op: model.OpGreaterThan, Threshold: 90, Severity: model.Critical, Enabled: enabled})
			if err != nil {
				t.Fatalf("AddAlertRule: %v", err)
			}
			h.report(t, func(r *model.Report) { r.Sample.CPUPercent = cpu })
		}
	}
	reported := func(t *testing.T, h *snoozeHub) { h.report(t, nil) }
	restarted := func(t *testing.T, h *snoozeHub) {
		h.report(t, nil)
		h.Service.lastReports = map[hostKey]lastReport{}
	}
	offline := func(t *testing.T, h *snoozeHub) {
		restarted(t, h)
		if err := h.org.SetHostOnline(ctx, h.host.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	noCerts := func(after time.Duration) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			certs(failing("refused"))(t, h)
			h.report(t, nil)
			h.clock.advance(after)
			h.report(t, nil)
		}
	}
	unknownUpdates := func(t *testing.T, h *snoozeHub) {
		h.report(t, func(r *model.Report) { r.OSUpdates = &model.OSUpdates{RebootPackages: []string{}} })
	}
	restarts := func(ago time.Duration) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) {
				u := unit("api.service", "active", "running")
				u.RestartsSince = 1
				r.Units = []model.Unit{u}
				r.ContainerSamples = []model.ContainerSample{{ContainerID: "c0ffee", Name: "web", RestartsSince: 1}}
			})
			h.clock.advance(ago)
		}
	}
	noDocker := func(after time.Duration) func(*testing.T, *snoozeHub) {
		return func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.Docker = false })
			h.clock.advance(after)
			h.report(t, func(r *model.Report) { r.Docker = false })
		}
	}

	tests := []struct {
		name    string
		kind    string
		subject string
		state   func(*testing.T, *snoozeHub)
		want    error // nil: it may be closed
	}{
		{"the host is offline", model.EventHostOffline, "", offline, ErrAlertStands},
		{"the host reports", model.EventHostOffline, "", reported, nil},
		{"the unit is failed", model.EventUnitFailed, "api.service", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.Units = []model.Unit{unit("api.service", "failed", "failed")} })
		}, ErrAlertStands},
		{"the unit is active", model.EventUnitFailed, "api.service", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.Units = []model.Unit{unit("api.service", "active", "running")} })
		}, nil},
		{"the unit is gone", model.EventUnitFailed, "api.service", reported, nil},
		{"the container is exited", model.EventContainerExited, "web", containers(container("web", "exited")), ErrAlertStands},
		{"the container runs", model.EventContainerExited, "web", containers(container("web", "running")), nil},
		{"the container is gone", model.EventContainerExited, "web", reported, nil},
		{"Docker has just gone", model.EventContainerExited, "web", noDocker(time.Minute), ErrAlertUnclear},
		{"Docker has been gone for an hour", model.EventContainerExited, "web", noDocker(silenceMeansGone), nil},
		{"no report since the hub started", model.EventContainerExited, "web", restarted, ErrAlertUnclear},
		{"the container is gone and its host is offline", model.EventContainerExited, "web", offline, nil},
		{"the container is unhealthy", model.EventContainerUnhealthy, "web", containers(sick), ErrAlertStands},
		{"the container has no health", model.EventContainerUnhealthy, "web", containers(container("web", "running")), nil},
		{"the stack is partial", model.EventStackDegraded, "shop",
			containers(labelled("a", "running", "shop"), labelled("b", "exited", "shop")), ErrAlertStands},
		{"the stack runs", model.EventStackDegraded, "shop", containers(labelled("a", "running", "shop")), nil},
		{"the stack is gone", model.EventStackDegraded, "shop", reported, nil},
		{"the disk is full", model.EventDiskHigh, "/", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { *r = withDisk(*r, 95) })
		}, ErrAlertStands},
		{"the disk has room", model.EventDiskHigh, "/", reported, nil},
		{"the mount is gone", model.EventDiskHigh, "/data", reported, nil},
		{"the check fails", model.EventCheckDown, "api", check(true, true, false), ErrAlertStands},
		{"the check passes", model.EventCheckDown, "api", check(true, false, true), nil},
		{"the check is disabled", model.EventCheckDown, "api", check(false, false), nil},
		{"the check is gone", model.EventCheckDown, "api", reported, nil},
		{"the rule breaches", model.EventRuleFired, "high-cpu", rule(true, 95), ErrAlertStands},
		{"the rule does not breach", model.EventRuleFired, "high-cpu", rule(true, 10), nil},
		{"the rule is disabled", model.EventRuleFired, "high-cpu", rule(false, 95), nil},
		{"the rule is gone", model.EventRuleFired, "high-cpu", reported, nil},
		{"a timer is unknown", model.EventTimersUnknown, "", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.UnitsUnknown = []string{"backup.timer"} })
		}, ErrAlertStands},
		{"a failed unit read keeps what was unknown", model.EventTimersUnknown, "", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.UnitsUnknown = []string{"backup.timer"} })
			h.report(t, func(r *model.Report) { r.UnitsFailed = true })
		}, ErrAlertStands},
		{"every timer is known, but no systemd", model.EventTimersUnknown, "", func(t *testing.T, h *snoozeHub) {
			h.report(t, func(r *model.Report) { r.Systemd = false })
		}, nil},
		{"updates wait", model.EventUpdatesPending, "", updates(security, nil), ErrAlertStands},
		{"no updates wait", model.EventUpdatesPending, "", updates(nil, nil), nil},
		{"the host does not know its updates", model.EventUpdatesPending, "", unknownUpdates, ErrAlertUnclear},
		{"the host has not known its updates for an hour", model.EventUpdatesPending, "",
			func(t *testing.T, h *snoozeHub) {
				unknownUpdates(t, h)
				h.clock.advance(silenceMeansGone)
				unknownUpdates(t, h)
			}, nil},
		{"the host reports no updates any more", model.EventUpdatesPending, "", func(t *testing.T, h *snoozeHub) {
			updates(security, reboot)(t, h)
			h.report(t, nil)
		}, nil},
		{"updates, and no report since the hub started", model.EventUpdatesPending, "", restarted, ErrAlertUnclear},
		{"updates, and the host is offline", model.EventUpdatesPending, "", offline, nil},
		{"a reboot waits", model.EventRebootPending, "", updates(nil, reboot), ErrAlertStands},
		{"no reboot waits, and the updates are unknown", model.EventRebootPending, "", unknownUpdates, nil},
		{"the certificate expires soon", model.EventCertExpiring, certName, certs(leaving(24 * time.Hour)), ErrAlertStands},
		{"the certificate is not watched any more", model.EventCertExpiring, certName, certs(), nil},
		{"a restarted agent has not looked it up yet", model.EventCertInvalid, certName, noCerts(time.Minute),
			ErrAlertUnclear},
		{"no word on certificates for an hour", model.EventCertInvalid, certName, noCerts(silenceMeansGone), nil},
		{"the certificate is invalid", model.EventCertInvalid, certName, certs(failing("refused")), ErrAlertStands},
		{"the invalid certificate is not watched any more", model.EventCertInvalid, certName, certs(), nil},
		{"a unit has just restarted", model.EventUnitRestarted, "api.service", restarts(time.Minute), ErrAlertStands},
		{"a unit restarted long ago", model.EventUnitRestarted, "api.service", restarts(defaultRestartQuiet), nil},
		{"a container has just restarted", model.EventContainerRestarted, "web", restarts(time.Minute), ErrAlertStands},
		{"a container restarted long ago", model.EventContainerRestarted, "web", restarts(defaultRestartQuiet), nil},
		{"restarts, and no report since the hub started", model.EventUnitRestarted, "api.service", restarted,
			ErrAlertUnclear},
		{"a runbook waits", model.EventRunbookPending, "restart", reported, ErrAlertWaits},
		{"a subscription lapsed", model.EventSubscriptionLapsed, "", reported, ErrAlertWaits},
	}
	covered := map[string]bool{}
	for _, tt := range tests {
		covered[tt.kind] = true
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newSnoozeHub(t)
			tt.state(t, h)
			hostID := h.host.ID
			if tt.kind == model.EventCheckDown || tt.kind == model.EventSubscriptionLapsed {
				hostID = ""
			}
			row := h.raise(t, tt.kind, hostID, tt.subject)
			before, heard := len(h.actions(t)), len(h.hook.all())

			got, err := h.CloseAlert(ctx, h.actor, row.ID)
			if !errors.Is(err, tt.want) {
				t.Fatalf("CloseAlert = %v, want %v", err, tt.want)
			}
			after, err := h.org.AlertByID(ctx, row.ID)
			if err != nil {
				t.Fatalf("AlertByID: %v", err)
			}
			closed := 0
			if tt.want == nil {
				closed = 1
				if got.ID != row.ID || got.ResolvedAt == nil {
					t.Errorf("CloseAlert answered %+v, want the alert resolved", got)
				}
			}
			if (after.ResolvedAt != nil) != (tt.want == nil) {
				t.Errorf("resolved_at = %v", after.ResolvedAt)
			}
			if n := len(h.actions(t)) - before; n != closed {
				t.Errorf("%d action events, want %d", n, closed)
			}
			if n := len(h.hook.all()) - heard; n != closed {
				t.Errorf("%d notifications, want %d", n, closed)
			}
		})
	}
	for _, kind := range alert.OpeningKinds() {
		if !covered[kind] {
			t.Errorf("%s opens an alert and has no case here: say what its cause is in alertCause", kind)
		}
	}
}

func TestAlertOfAnUnknownKindIsNotClosed(t *testing.T) {
	h := newSnoozeHub(t)
	ctx := context.Background()
	h.report(t, nil)
	_, err := h.org.OpenAlert(ctx, store.Alert{Key: "x", Kind: "door_open", HostID: h.host.ID, Subject: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CloseAlert(ctx, h.actor, h.openRow(t, "door_open", "x").ID); !errors.Is(err, ErrAlertUnclear) {
		t.Errorf("CloseAlert = %v, want ErrAlertUnclear", err)
	}
}

// TestCloseAlert covers who may close, what is written and what is heard.
func TestCloseAlert(t *testing.T) {
	ctx := context.Background()
	h := newSnoozeHub(t)
	h.report(t, nil)
	row := h.raise(t, model.EventContainerExited, h.host.ID, "job")

	reader, restricted, elsewhere := h.actor, h.actor, h.actor
	reader.Token = &model.Token{Name: "reader", Scopes: []model.Scope{model.ScopeRead}}
	restricted.Token = &model.Token{Name: "ci", Scopes: h.actor.Token.Scopes, ProjectID: "0a1b2c3d"}
	other, err := h.st.AddOrganization(ctx, "elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere.OrgID = other.ID
	person := model.Principal{OrgID: h.orgID, User: &model.User{Email: "ana@example.com"}, Role: model.RoleViewer,
		Reach: model.ReachAll()}
	for _, tt := range []struct {
		name string
		p    model.Principal
		id   int64
		want error
	}{
		{"without the act scope", reader, row.ID, ErrForbidden},
		{"a person who may only read", person, row.ID, ErrForbidden},
		{"a token restricted to a project", restricted, row.ID, ErrTokenRestricted},
		{"another organization", elsewhere, row.ID, store.ErrNotFound},
		{"no such alert", h.actor, row.ID + 1000, store.ErrNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := h.CloseAlert(ctx, tt.p, tt.id); !errors.Is(err, tt.want) {
				t.Errorf("CloseAlert = %v, want %v", err, tt.want)
			}
		})
	}
	if listed, err := h.ListAlerts(ctx, elsewhere); err != nil || listed == nil || len(listed) != 0 {
		t.Errorf("ListAlerts of another organization = %+v, %v; want an empty list", listed, err)
	}
	listed, err := h.ListAlerts(ctx, reader)
	if err != nil || len(listed) != 1 || listed[0].ID != row.ID || listed[0].Message != "it went wrong" {
		t.Fatalf("ListAlerts = %+v, %v; want the one alert", listed, err)
	}

	if _, err := h.CloseAlert(ctx, h.actor, row.ID); err != nil {
		t.Fatalf("CloseAlert: %v", err)
	}
	actions := h.actions(t)
	if len(actions) != 1 || actions[0].Actor != h.actor.Actor() ||
		actions[0].Message != "alert container_exited for job on web-1 closed by "+h.actor.Actor() {
		t.Errorf("actions = %+v", actions)
	}
	recovered, err := h.org.Events(ctx, store.EventFilter{Kind: model.EventContainerRecovered})
	if err != nil || len(recovered) != 0 {
		t.Errorf("container_recovered events = %+v, %v; nothing recovered", recovered, err)
	}
	heard := h.hook.all()
	last := heard[len(heard)-1]
	if len(heard) != 2 || !last.Resolved || !strings.Contains(last.Text, "closed by "+h.actor.Actor()) ||
		last.Title != "container_exited resolved on web-1" {
		t.Errorf("heard %+v, want the opening and one all-clear that names who closed it", heard)
	}

	again, err := h.CloseAlert(ctx, h.actor, row.ID)
	if err != nil || again.ResolvedAt == nil {
		t.Errorf("a second close = %+v, %v; want the alert as it is", again, err)
	}
	if len(h.actions(t)) != 1 || len(h.hook.all()) != 2 {
		t.Error("a second close wrote or said something")
	}
}

func TestAnOperatorClosesAnAlert(t *testing.T) {
	ctx := context.Background()
	h := newSnoozeHub(t)
	h.report(t, nil)
	row := h.raise(t, model.EventContainerExited, h.host.ID, "job")
	p := model.Principal{OrgID: h.orgID, User: &model.User{Email: "ana@example.com"}, Role: model.RoleOperator,
		Reach: model.ReachAll()}
	if _, err := h.CloseAlert(ctx, p, row.ID); err != nil {
		t.Fatalf("CloseAlert: %v", err)
	}
	if actions := h.actions(t); len(actions) != 1 || actions[0].Actor != "ana@example.com" {
		t.Errorf("actions = %+v, want one naming the operator", actions)
	}
}

func TestClosingAHeldAlertIsSilent(t *testing.T) {
	ctx := context.Background()
	h := newSnoozeHub(t)
	h.report(t, nil)
	h.add(t, SnoozeRequest{Level: "org", For: "1h"})
	row := h.raise(t, model.EventContainerExited, h.host.ID, "job")
	if _, err := h.CloseAlert(ctx, h.actor, row.ID); err != nil {
		t.Fatalf("CloseAlert: %v", err)
	}
	if heard := h.hook.all(); len(heard) != 0 {
		t.Errorf("heard %+v, want silence", heard)
	}
}

// TestCloseAlertRace brings the cause back between the close and the check after it, before and after the row is
// written, and follows the alert to its recovery.
func TestCloseAlertRace(t *testing.T) {
	ctx := context.Background()
	exited := func(h *snoozeHub) func(*testing.T) {
		return func(t *testing.T) {
			h.report(t, func(r *model.Report) { r.Containers = []model.Container{container("web", "exited")} })
		}
	}
	running := func(r *model.Report) { r.Containers = []model.Container{container("web", "running")} }

	t.Run("its event came while the alert was still open", func(t *testing.T) {
		h := newSnoozeHub(t)
		h.report(t, running)
		row := h.raise(t, model.EventContainerExited, h.host.ID, "web")
		before, heard := len(h.actions(t)), len(h.hook.all())
		h.beforeCloseCheck = func() {
			// The report has written its snapshot, and its event has already found the alert open and left it alone.
			if _, err := h.org.ReplaceContainers(ctx, h.host.ID, []model.Container{container("web", "exited")}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.CloseAlert(ctx, h.actor, row.ID); !errors.Is(err, ErrAlertStands) {
			t.Fatalf("CloseAlert = %v, want ErrAlertStands", err)
		}
		if a := h.openRow(t, model.EventContainerExited, "web"); a.ID != row.ID {
			t.Errorf("open alert = %d, want %d reopened", a.ID, row.ID)
		}
		if len(h.actions(t)) != before || len(h.hook.all()) != heard {
			t.Error("a close that was taken back wrote or said something")
		}
		h.beforeCloseCheck = nil
		h.report(t, running)
		if open := openKinds(t, h.org); len(open) != 0 {
			t.Errorf("open after the recovery = %v", open)
		}
	})

	t.Run("its event opened a new alert", func(t *testing.T) {
		h := newSnoozeHub(t)
		h.report(t, running)
		row := h.raise(t, model.EventContainerExited, h.host.ID, "web")
		before := len(h.actions(t))
		h.beforeCloseCheck = func() { exited(h)(t) }
		if _, err := h.CloseAlert(ctx, h.actor, row.ID); !errors.Is(err, ErrAlertStands) {
			t.Fatalf("CloseAlert = %v, want ErrAlertStands", err)
		}
		if a := h.openRow(t, model.EventContainerExited, "web"); a.ID == row.ID {
			t.Error("the old alert is open, want the new one alone")
		}
		if open := openKinds(t, h.org); len(open) != 1 {
			t.Errorf("open = %v, want one", open)
		}
		if len(h.actions(t)) != before {
			t.Error("a close that was taken back wrote an action")
		}
	})

	t.Run("a reboot inside its window", func(t *testing.T) {
		h := newSnoozeHub(t)
		h.report(t, nil)
		row := h.raise(t, model.EventRebootPending, h.host.ID, "")
		h.beforeCloseCheck = func() {
			h.report(t, func(r *model.Report) { *r = osReport(h.clock.Now(), nil, dur(time.Minute)) })
		}
		if _, err := h.CloseAlert(ctx, h.actor, row.ID); !errors.Is(err, ErrAlertStands) {
			t.Fatalf("CloseAlert = %v, want ErrAlertStands", err)
		}
		if a := h.openRow(t, model.EventRebootPending, ""); a.ID != row.ID {
			t.Errorf("open alert = %d, want %d reopened", a.ID, row.ID)
		}
		h.report(t, func(r *model.Report) { *r = osReport(h.clock.Now(), nil, nil) })
		if open := openKinds(t, h.org); len(open) != 0 {
			t.Errorf("open after the reboot = %v: the recovery was never seen", open)
		}
	})

	t.Run("a report that has not reached its alerts yet", func(t *testing.T) {
		h := newSnoozeHub(t)
		h.report(t, nil)
		row := h.raise(t, model.EventRebootPending, h.host.ID, "")
		h.beforeCloseCheck = func() {
			hk := hostKey{org: h.orgID, host: h.host.ID}
			h.noteReport(hk, osReport(h.clock.Now(), nil, dur(time.Minute)), h.clock.Now())
		}
		if _, err := h.CloseAlert(ctx, h.actor, row.ID); !errors.Is(err, ErrAlertStands) {
			t.Fatalf("CloseAlert = %v, want ErrAlertStands", err)
		}
	})

	t.Run("a rule", func(t *testing.T) {
		h := newSnoozeHub(t)
		cpu := func(percent float64) func(*model.Report) {
			return func(r *model.Report) { r.Sample.CPUPercent = percent }
		}
		_, err := h.org.AddAlertRule(ctx, model.AlertRule{Name: "high-cpu", Metric: model.MetricCPUPercent,
			Op: model.OpGreaterThan, Threshold: 90, ForSeconds: 60, Severity: model.Critical, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		tick := func(percent float64) {
			h.clock.advance(61 * time.Second)
			h.report(t, cpu(percent))
			h.evaluateAlertRules(ctx)
		}
		tick(95)
		tick(95)
		row := h.openRow(t, model.EventRuleFired, "high-cpu")
		h.clock.advance(time.Second)
		h.report(t, cpu(10))
		h.beforeCloseCheck = func() {
			h.clock.advance(time.Second)
			h.report(t, cpu(95))
			h.evaluateAlertRules(ctx)
		}
		if _, err := h.CloseAlert(ctx, h.actor, row.ID); !errors.Is(err, ErrAlertStands) {
			t.Fatalf("CloseAlert = %v, want ErrAlertStands", err)
		}
		if a := h.openRow(t, model.EventRuleFired, "high-cpu"); a.ID != row.ID {
			t.Errorf("open alert = %d, want %d reopened", a.ID, row.ID)
		}
		tick(10)
		if open := openKinds(t, h.org); len(open) != 0 {
			t.Errorf("open after the breach ended = %v: the rule never cleared it", open)
		}
	})
}

// TestClosedAlertOpensAgain closes an alert while its cause is away and brings the cause back.
func TestClosedAlertOpensAgain(t *testing.T) {
	ctx := context.Background()
	week := 8 * 24 * time.Hour
	timers := func(r *model.Report) { r.UnitsUnknown = []string{"backup.timer"} }
	stopped := container("web", "exited")
	runs := container("web", "running")
	sick := runs
	sick.Health = model.HealthUnhealthy
	with := func(cs ...model.Container) func(*model.Report) {
		return func(r *model.Report) { r.Containers = cs }
	}
	tests := []struct {
		name    string
		kind    string
		subject string
		away    func(*model.Report)
		back    []func(*model.Report)
		opens   bool
	}{
		{"timers", model.EventTimersUnknown, "", nil, []func(*model.Report){timers, timers}, true},
		{"updates", model.EventUpdatesPending, "", nil,
			[]func(*model.Report){func(r *model.Report) { *r = osReport(base, dur(week), nil) }}, true},
		{"a reboot", model.EventRebootPending, "", nil,
			[]func(*model.Report){func(r *model.Report) { *r = osReport(base, nil, dur(week)) }}, true},
		{"a certificate", model.EventCertInvalid, certName, func(r *model.Report) { *r = certReport() },
			[]func(*model.Report){func(r *model.Report) { *r = certReport(failing("refused")) }}, true},
		{"a unit", model.EventUnitFailed, "api.service", nil, []func(*model.Report){func(r *model.Report) {
			r.Units = []model.Unit{unit("api.service", "failed", "failed")}
		}}, true},
		{"a container that runs and exits", model.EventContainerExited, "web", nil,
			[]func(*model.Report){with(runs), with(stopped)}, true},
		{"a container that runs and turns unhealthy", model.EventContainerUnhealthy, "web", nil,
			[]func(*model.Report){with(runs), with(sick)}, true},
		{"a container first seen exited says nothing, as before", model.EventContainerExited, "web", nil,
			[]func(*model.Report){with(stopped)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newSnoozeHub(t)
			h.report(t, tt.away)
			row := h.raise(t, tt.kind, h.host.ID, tt.subject)
			h.report(t, func(r *model.Report) {
				if tt.away != nil {
					tt.away(r)
				}
				r.UnitsFailed = tt.kind == model.EventTimersUnknown
			})
			if _, err := h.CloseAlert(ctx, h.actor, row.ID); err != nil {
				t.Fatalf("CloseAlert: %v", err)
			}
			for _, r := range tt.back {
				h.clock.advance(defaultRestartQuiet)
				h.report(t, r)
			}
			open := openKinds(t, h.org)
			if got := len(open) == 1 && open[0] == tt.kind; got != tt.opens {
				t.Errorf("open = %v, want %s again: %v", open, tt.kind, tt.opens)
			}
		})
	}
}
