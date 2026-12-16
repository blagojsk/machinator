package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// SnoozeLevel is how much of an organization a snooze covers.
type SnoozeLevel string

// The three levels, broadest first. The level is named subject, never
// service: that word is systemd's.
const (
	SnoozeOrg     SnoozeLevel = "org"     // every alert of the organization
	SnoozeHost    SnoozeLevel = "host"    // every alert of one host
	SnoozeSubject SnoozeLevel = "subject" // one unit, container or check
)

// SnoozeMode says what a snooze does to the notifications it covers.
type SnoozeMode string

// The two modes. SnoozeOff is the explicit "do not snooze": at a narrower
// level it lets a notification through whatever a broader level says.
const (
	SnoozeOn  SnoozeMode = "snooze"
	SnoozeOff SnoozeMode = "unsnooze"
)

// MaxSnooze is how far ahead a snooze may end. An open-ended snooze is the
// forgotten route removal this replaces, so the bound is a constant and not
// a setting.
const MaxSnooze = 30 * 24 * time.Hour

// SnoozeKeep is how long a snooze that has ended stays in the table, listed
// as inactive, before the retention ticker deletes it.
const SnoozeKeep = 7 * 24 * time.Hour

// ErrInvalidSnooze is what every refusal below wraps, so an API handler
// answers 400 for the whole family with one errors.Is.
var ErrInvalidSnooze = errors.New("invalid snooze")

// HeldAlert is one open alert a snooze currently holds.
type HeldAlert struct {
	Kind     string    `json:"kind"`
	HostID   string    `json:"host_id"` // "" for an alert that belongs to no host, such as a check
	Subject  string    `json:"subject"`
	Severity Severity  `json:"severity"`
	OpenedAt time.Time `json:"opened_at"`
}

// Snooze holds notifications until Until, for the alerts its level covers.
// The event is still recorded and the alert still opens and resolves: only
// the notification is held.
type Snooze struct {
	ID          string      `json:"id"`
	Level       SnoozeLevel `json:"level"`
	HostID      string      `json:"host_id"` // the host level's host; the subject level's, except for a check
	Subject     string      `json:"subject"` // a unit, container or check name, for the subject level
	Mode        SnoozeMode  `json:"mode"`
	Until       time.Time   `json:"until"`
	Reason      string      `json:"reason"`
	MinSeverity Severity    `json:"min_severity"` // "" holds all; else warning or critical: it and above notify
	CreatedBy   string      `json:"created_by"`
	CreatedAt   time.Time   `json:"created_at"`
	Active      bool        `json:"active"`
	Held        []HeldAlert `json:"held"` // never null: [] when the snooze holds nothing
}

// Validate reports the first thing wrong with a snooze about to be stored at
// now, or nil. Whether its host or check exists is the store's to say.
func (s Snooze) Validate(now time.Time) error {
	switch s.Level {
	case SnoozeOrg:
		if s.HostID != "" || s.Subject != "" {
			return fmt.Errorf("%w: an org snooze names no host and no subject", ErrInvalidSnooze)
		}
	case SnoozeHost:
		if s.HostID == "" {
			return fmt.Errorf("%w: a host snooze needs a host", ErrInvalidSnooze)
		}
		if s.Subject != "" {
			return fmt.Errorf("%w: a host snooze names no subject", ErrInvalidSnooze)
		}
	case SnoozeSubject:
		if strings.TrimSpace(s.Subject) == "" {
			return fmt.Errorf("%w: a subject snooze needs a subject", ErrInvalidSnooze)
		}
	default:
		return fmt.Errorf("%w: level %q is not org, host or subject", ErrInvalidSnooze, s.Level)
	}
	switch s.Mode {
	case SnoozeOn, SnoozeOff:
	default:
		return fmt.Errorf("%w: mode %q is not snooze or unsnooze", ErrInvalidSnooze, s.Mode)
	}
	if !s.Until.After(now) {
		return fmt.Errorf("%w: until must be in the future", ErrInvalidSnooze)
	}
	if s.Until.After(now.Add(MaxSnooze)) {
		return fmt.Errorf("%w: until is more than %d days ahead", ErrInvalidSnooze, int(MaxSnooze/(24*time.Hour)))
	}
	switch s.MinSeverity {
	case "", Warning, Critical:
	case Info:
		// Every severity ranks at or above info, so as a floor it holds nothing.
		return fmt.Errorf("%w: min_severity info would hold nothing; use warning or critical, or leave it empty",
			ErrInvalidSnooze)
	default:
		return fmt.Errorf("%w: min_severity %q is not warning or critical", ErrInvalidSnooze, s.MinSeverity)
	}
	return nil
}

// covers reports whether s is one of the snoozes that apply to an alert of
// this host and subject at its own level: a subject snooze to its host and
// subject exactly, a host snooze to its host, an org snooze to every alert.
func (s Snooze) covers(level SnoozeLevel, hostID, subject string) bool {
	if s.Level != level {
		return false
	}
	switch level {
	case SnoozeSubject:
		return s.HostID == hostID && s.Subject == subject
	case SnoozeHost:
		return hostID != "" && s.HostID == hostID
	}
	return true
}

// Holds reports whether this snooze, when it is the one that decides, holds a
// notification of the given severity: never for unsnooze, and never at or
// above its own severity floor.
func (s Snooze) Holds(severity Severity) bool {
	if s.Mode == SnoozeOff {
		return false
	}
	return s.MinSeverity == "" || severity.Rank() < s.MinSeverity.Rank()
}

// DecideSnooze finds the snooze that decides an alert of this host and subject
// at now: the first of the subject, host and org levels with an active
// covering snooze, and within that level the one created last. It is nil when
// none covers. This is the precedence rule, written once for the notifier's
// opening and the hub's decision again.
func DecideSnooze(snoozes []Snooze, hostID, subject string, now time.Time) *Snooze {
	for _, level := range []SnoozeLevel{SnoozeSubject, SnoozeHost, SnoozeOrg} {
		var decider *Snooze
		for i := range snoozes {
			s := &snoozes[i]
			if !s.Until.After(now) || !s.covers(level, hostID, subject) {
				continue
			}
			if decider == nil || s.CreatedAt.After(decider.CreatedAt) ||
				(s.CreatedAt.Equal(decider.CreatedAt) && s.ID > decider.ID) {
				decider = s
			}
		}
		if decider != nil {
			return decider
		}
	}
	return nil
}

// Covers reports whether the snooze applies to an alert of this host and
// subject at its own level, active or not.
func (s Snooze) Covers(hostID, subject string) bool {
	return s.covers(s.Level, hostID, subject)
}

// Describe says what the snooze covers, for the action event naming it.
func (s Snooze) Describe() string {
	parts := []string{string(s.Mode), string(s.Level)}
	if s.Subject != "" {
		parts = append(parts, s.Subject)
	}
	if s.HostID != "" {
		parts = append(parts, "host "+s.HostID)
	}
	if s.MinSeverity != "" {
		parts = append(parts, "still notifying from "+string(s.MinSeverity))
	}
	if s.Reason != "" {
		parts = append(parts, "reason: "+s.Reason)
	}
	return strings.Join(parts, ", ")
}
