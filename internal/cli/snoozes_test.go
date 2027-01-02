package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
	"github.com/blagojsk/machinator/v2/internal/model"
)

func TestSnoozeAddListRemove(t *testing.T) {
	dsn := storetest.DSN(t)
	ctx := context.Background()
	_, org := openOrgStore(t, dsn, "default")
	host, _, err := org.AddHost(ctx, "web-2")
	if err != nil {
		t.Fatalf("AddHost: %v", err)
	}

	code, stdout, stderr := runCLI(t, "snooze", "add", "--level", "host", "--host", "web-2",
		"--for", "1h", "--reason", "upgrade", "--min-severity", "critical", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("snooze add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "snooze ") || !strings.Contains(stdout, "until ") {
		t.Errorf("snooze add printed:\n%s", stdout)
	}
	snoozes, err := org.ListSnoozes(ctx)
	if err != nil || len(snoozes) != 1 {
		t.Fatalf("stored snoozes = %+v, %v, want one", snoozes, err)
	}
	sn := snoozes[0]
	if sn.Level != model.SnoozeHost || sn.HostID != host.ID || sn.Reason != "upgrade" ||
		sn.MinSeverity != model.Critical || sn.CreatedBy != "cli" {
		t.Errorf("stored = %+v, want a host snooze on web-2 by cli", sn)
	}

	if _, err := org.OpenAlert(ctx, store.Alert{
		Key: "unit_failed|" + host.ID + "|shop.service", Kind: model.EventUnitFailed, HostID: host.ID,
		Subject: "shop.service", Severity: model.Warning, Message: "x", HeldBy: sn.ID,
	}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}
	code, stdout, stderr = runCLI(t, "snooze", "list", "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("snooze list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{sn.ID, "web-2", "host", "upgrade", "critical", "holds", "unit_failed", "shop.service"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("snooze list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, "snooze", "remove", sn.ID, "--database-url", dsn)
	if code != exitOK {
		t.Fatalf("snooze remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed snooze "+sn.ID) {
		t.Errorf("snooze remove printed:\n%s", stdout)
	}
	if left, _ := org.ListSnoozes(ctx); len(left) != 0 {
		t.Errorf("snoozes after remove = %+v, want none", left)
	}
	events, err := org.Events(ctx, store.EventFilter{Kind: model.EventAction})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var added, removed bool
	for _, e := range events {
		added = added || (e.Actor == "cli" && strings.Contains(e.Message, "added by cli") &&
			strings.Contains(e.Message, "host "+host.ID) && strings.Contains(e.Message, "reason: upgrade") &&
			strings.Contains(e.Message, "still notifying from critical"))
		removed = removed || (e.Actor == "cli" && strings.Contains(e.Message, "removed by cli"))
	}
	if !added || !removed {
		t.Errorf("action events = %+v, want one for each of the add and the remove", events)
	}
}

func TestSnoozeAddRefusals(t *testing.T) {
	dsn := storetest.DSN(t)
	_, org := openOrgStore(t, dsn, "default")
	if _, _, err := org.AddHost(context.Background(), "web-2"); err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"no level", []string{"--for", "1h"}, exitUsage},
		{"neither until nor for", []string{"--level", "org"}, exitUsage},
		{"more than 30 days", []string{"--level", "org", "--for", "745h"}, exitError},
		{"a host that is not there", []string{"--level", "host", "--host", "nope", "--for", "1h"}, exitError},
		{"a unit without a host", []string{"--level", "subject", "--subject", "x.service", "--for", "1h"}, exitError},
		{"an unknown level", []string{"--level", "service", "--for", "1h"}, exitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"snooze", "add", "--database-url", dsn}, tt.args...)
			if code, _, stderr := runCLI(t, args...); code != tt.want {
				t.Errorf("exit %d, want %d, stderr: %s", code, tt.want, stderr)
			}
			if left, _ := org.ListSnoozes(context.Background()); len(left) != 0 {
				t.Errorf("stored = %+v, want nothing", left)
			}
		})
	}
}

func TestRemoteSnooze(t *testing.T) {
	h := newRemoteTestHub(t)
	ctx := context.Background()
	hub := []string{"--hub", h.server.URL}

	code, _, stderr := runCLI(t, append([]string{"remote", "snooze", "add", "--level", "org", "--for", "1h",
		"--token", h.readToken}, hub...)...)
	if code == exitOK {
		t.Fatalf("remote snooze add with a read-only token succeeded, stderr: %s", stderr)
	}

	code, stdout, stderr := runCLI(t, append([]string{"remote", "snooze", "add", "--level", "host", "--host", "web-1",
		"--for", "1h", "--reason", "upgrade", "--token", h.actToken}, hub...)...)
	if code != exitOK {
		t.Fatalf("remote snooze add: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "added, until ") {
		t.Errorf("remote snooze add printed:\n%s", stdout)
	}
	snoozes, err := h.org.ListSnoozes(ctx)
	if err != nil || len(snoozes) != 1 || snoozes[0].HostID != h.host.ID || snoozes[0].CreatedBy != "actor" {
		t.Fatalf("stored = %+v, %v, want a host snooze on web-1 by actor", snoozes, err)
	}
	sn := snoozes[0]
	if _, err := h.org.OpenAlert(ctx, store.Alert{
		Key: "unit_failed|" + h.host.ID + "|shop.service", Kind: model.EventUnitFailed, HostID: h.host.ID,
		Subject: "shop.service", Severity: model.Critical, Message: "x", OpenedAt: time.Now(), HeldBy: sn.ID,
	}); err != nil {
		t.Fatalf("OpenAlert: %v", err)
	}

	code, stdout, stderr = runCLI(t, append([]string{"remote", "snooze", "list", "--token", h.readToken}, hub...)...)
	if code != exitOK {
		t.Fatalf("remote snooze list: exit %d, stderr: %s", code, stderr)
	}
	for _, want := range []string{sn.ID, "web-1", "upgrade", "holds", "unit_failed", "shop.service"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("remote snooze list did not mention %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, append([]string{"remote", "snooze", "remove", sn.ID, "--token", h.actToken}, hub...)...)
	if code != exitOK {
		t.Fatalf("remote snooze remove: exit %d, stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "removed snooze "+sn.ID) {
		t.Errorf("remote snooze remove printed:\n%s", stdout)
	}
	if held, _ := h.org.HeldAlerts(ctx); len(held) != 0 {
		t.Errorf("held after the removal = %+v, want none: the hub decided the alert again", held)
	}
	code, _, _ = runCLI(t, append([]string{"remote", "snooze", "remove", sn.ID, "--token", h.actToken}, hub...)...)
	if code == exitOK {
		t.Error("removing it again succeeded, want not found")
	}
}
