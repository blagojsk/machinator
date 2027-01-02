package model_test

import (
	"errors"
	"testing"
	"time"

	"github.com/blagojsk/machinator/v2/internal/model"
)

var snoozeBase = time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)

func TestSnoozeValidate(t *testing.T) {
	ok := model.Snooze{Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: snoozeBase.Add(time.Hour)}
	with := func(f func(*model.Snooze)) model.Snooze {
		s := ok
		f(&s)
		return s
	}
	tests := []struct {
		name  string
		s     model.Snooze
		valid bool
	}{
		{"an org snooze", ok, true},
		{"an org snooze naming a host", with(func(s *model.Snooze) { s.HostID = "h" }), false},
		{"a host snooze", with(func(s *model.Snooze) { s.Level, s.HostID = model.SnoozeHost, "h" }), true},
		{"a host snooze without a host", with(func(s *model.Snooze) { s.Level = model.SnoozeHost }), false},
		{"a host snooze with a subject", with(func(s *model.Snooze) { s.Level, s.HostID, s.Subject = model.SnoozeHost, "h", "x" }), false},
		{"a subject snooze", with(func(s *model.Snooze) { s.Level, s.Subject = model.SnoozeSubject, "x" }), true},
		{"a subject snooze without a subject", with(func(s *model.Snooze) { s.Level = model.SnoozeSubject }), false},
		{"service is not a level", with(func(s *model.Snooze) { s.Level = "service" }), false},
		{"an unsnooze", with(func(s *model.Snooze) { s.Mode = model.SnoozeOff }), true},
		{"no mode", with(func(s *model.Snooze) { s.Mode = "" }), false},
		{"until now", with(func(s *model.Snooze) { s.Until = snoozeBase }), false},
		{"until exactly 30 days ahead", with(func(s *model.Snooze) { s.Until = snoozeBase.Add(model.MaxSnooze) }), true},
		{"until a second past 30 days", with(func(s *model.Snooze) { s.Until = snoozeBase.Add(model.MaxSnooze + time.Second) }), false},
		{"a floor", with(func(s *model.Snooze) { s.MinSeverity = model.Warning }), true},
		{"critical as a floor", with(func(s *model.Snooze) { s.MinSeverity = model.Critical }), true},
		{"info as a floor would hold nothing", with(func(s *model.Snooze) { s.MinSeverity = model.Info }), false},
		{"an unknown floor", with(func(s *model.Snooze) { s.MinSeverity = "fatal" }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.s.Validate(snoozeBase)
			if tt.valid && err != nil {
				t.Fatalf("Validate = %v, want nil", err)
			}
			if !tt.valid && !errors.Is(err, model.ErrInvalidSnooze) {
				t.Fatalf("Validate = %v, want ErrInvalidSnooze", err)
			}
		})
	}
}

func TestDecideSnooze(t *testing.T) {
	until := snoozeBase.Add(time.Hour)
	mk := func(id string, ago time.Duration, level model.SnoozeLevel, host, subject string) model.Snooze {
		return model.Snooze{
			ID: id, Level: level, HostID: host, Subject: subject, Mode: model.SnoozeOn,
			Until: until, CreatedAt: snoozeBase.Add(-ago),
		}
	}
	tests := []struct {
		name            string
		snoozes         []model.Snooze
		host, subject   string
		want            string // the deciding snooze's id, "" for none
		wantHoldsCritic bool
	}{
		{"none", nil, "h1", "u", "", false},
		{"the subject level beats the host level", []model.Snooze{
			mk("host", time.Minute, model.SnoozeHost, "h1", ""),
			mk("subj", time.Hour, model.SnoozeSubject, "h1", "u"),
		}, "h1", "u", "subj", true},
		{"the host level beats the org level", []model.Snooze{
			mk("org", time.Minute, model.SnoozeOrg, "", ""),
			mk("host", time.Hour, model.SnoozeHost, "h1", ""),
		}, "h1", "u", "host", true},
		{"the latest at a level wins", []model.Snooze{
			mk("old", time.Hour, model.SnoozeHost, "h1", ""),
			mk("new", time.Minute, model.SnoozeHost, "h1", ""),
		}, "h1", "u", "new", true},
		{"a snooze for another subject does not cover", []model.Snooze{
			mk("subj", time.Minute, model.SnoozeSubject, "h1", "other"),
		}, "h1", "u", "", false},
		{"a subject snooze is for its host's subject", []model.Snooze{
			mk("subj", time.Minute, model.SnoozeSubject, "h2", "u"),
		}, "h1", "u", "", false},
		{"a check has no host and is covered by the org level", []model.Snooze{
			mk("org", time.Minute, model.SnoozeOrg, "", ""),
		}, "", "api", "org", true},
		{"a host snooze never covers a check", []model.Snooze{
			mk("host", time.Minute, model.SnoozeHost, "h1", ""),
		}, "", "api", "", false},
		{"an ended snooze is not asked", []model.Snooze{
			{ID: "gone", Level: model.SnoozeOrg, Mode: model.SnoozeOn, Until: snoozeBase, CreatedAt: snoozeBase.Add(-time.Hour)},
		}, "h1", "u", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := model.DecideSnooze(tt.snoozes, tt.host, tt.subject, snoozeBase)
			if tt.want == "" {
				if got != nil {
					t.Fatalf("DecideSnooze = %+v, want none", got)
				}
				return
			}
			if got == nil || got.ID != tt.want {
				t.Fatalf("DecideSnooze = %+v, want %s", got, tt.want)
			}
			if got.Holds(model.Critical) != tt.wantHoldsCritic {
				t.Errorf("Holds(critical) = %v, want %v", got.Holds(model.Critical), tt.wantHoldsCritic)
			}
		})
	}
}

func TestSnoozeHolds(t *testing.T) {
	tests := []struct {
		name     string
		mode     model.SnoozeMode
		floor    model.Severity
		severity model.Severity
		want     bool
	}{
		{"a snooze holds everything", model.SnoozeOn, "", model.Critical, true},
		{"an unsnooze holds nothing", model.SnoozeOff, "", model.Info, false},
		{"under the floor is held", model.SnoozeOn, model.Critical, model.Warning, true},
		{"at the floor goes out", model.SnoozeOn, model.Critical, model.Critical, false},
		{"above the floor goes out", model.SnoozeOn, model.Warning, model.Critical, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := model.Snooze{Mode: tt.mode, MinSeverity: tt.floor}
			if got := s.Holds(tt.severity); got != tt.want {
				t.Errorf("Holds(%s) = %v, want %v", tt.severity, got, tt.want)
			}
		})
	}
}
