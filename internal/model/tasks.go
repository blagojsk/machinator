package model

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A scheduled task is a command an operator defined as part of an
// application, run inside that application's own container. It is not a way
// to run a command on a host and it is deliberately not shaped like one: the
// argv is a column of a row somebody wrote, the command an agent receives
// names that row by id, and the only thing a caller ever chooses at call
// time is which task to run.
//
// That is the whole distinction from the arbitrary-command endpoint machinator
// does not have and will not grow. See the scheduled-tasks spec.

// TaskStatus is how a task's last run ended. It is empty until a task has
// run once.
type TaskStatus string

const (
	TaskSucceeded TaskStatus = "succeeded"
	TaskFailed    TaskStatus = "failed"
)

// ApplicationTask is one named command belonging to one application: which
// service to run it in, the argv to run, and when.
type ApplicationTask struct {
	ID            string `json:"id"` // eight hex characters
	OrgID         string `json:"org_id"`
	ApplicationID string `json:"application_id"`
	Name          string `json:"name"`
	// Service is the compose service to run inside. Empty means the
	// application's only service, which an `image` application has and a
	// compose application does not, so it is required for the latter.
	Service string `json:"service"`
	// Argv is the program and its arguments, one element each. It is never a
	// shell string and is never split.
	Argv     []string `json:"argv"`
	Schedule string   `json:"schedule"` // "every 15m", "every 2h" or "daily at 03:30"
	Enabled  bool     `json:"enabled"`
	// LastRunAt is when a run was last started, which is also the claim that
	// keeps two hubs from starting the same one twice.
	LastRunAt  time.Time  `json:"last_run_at"`
	LastStatus TaskStatus `json:"last_status"`
	// LastOutput is what the last run printed, trimmed. It is kept here and nowhere else: an event, a runbook result
	// and a notification say only whether the run succeeded.
	LastOutput string    `json:"last_output"`
	CreatedAt  time.Time `json:"created_at"`
}

// ErrInvalidTask is what every refusal below wraps, so an API handler
// answers 400 for the whole family with one errors.Is.
var ErrInvalidTask = errors.New("invalid task")

// maxTaskArgv bounds an argv at the point where it has stopped being a
// command and started being a payload.
const maxTaskArgv = 64

// Validate reports the first thing wrong with a task, or nil.
func (t ApplicationTask) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("%w: a task needs a name", ErrInvalidTask)
	}
	if !ValidName(t.Name) {
		return fmt.Errorf("%w: %q is not a task name", ErrInvalidTask, t.Name)
	}
	if t.Service != "" && !ValidServiceName(t.Service) {
		return fmt.Errorf("%w: %q is not a compose service name", ErrInvalidTask, t.Service)
	}
	if len(t.Argv) > maxTaskArgv {
		return fmt.Errorf("%w: a task takes at most %d arguments", ErrInvalidTask, maxTaskArgv)
	}
	if err := ValidArgv(t.Argv); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidTask, err)
	}
	if _, err := ParseSchedule(t.Schedule); err != nil {
		return err
	}
	return nil
}

// Schedule is a parsed task schedule: either an interval, or a time of day.
// Its zero value is neither, and ParseSchedule is the only thing that builds
// one.
type Schedule struct {
	// Every is the interval for "every <n>m" and "every <n>h", and 0 for a
	// daily schedule.
	Every time.Duration
	// Hour and Minute are the time of day for "daily at HH:MM", in UTC --
	// the hub's own clock, named so that a schedule means the same thing
	// wherever the hub runs and whatever the host's zone is.
	Hour, Minute int
	daily        bool
}

// Daily reports whether the schedule is a time of day rather than an
// interval.
func (s Schedule) Daily() bool { return s.daily }

// The two schedule forms, spelled out rather than parsed by hand so a
// malformed one is refused with the same sentence every time.
var (
	everyPattern = regexp.MustCompile(`^every ([0-9]+)([mh])$`)
	dailyPattern = regexp.MustCompile(`^daily at ([0-9]{1,2}):([0-9]{2})$`)
)

// minimumEvery is the floor on an interval schedule. The sweep that runs due
// tasks ticks once a minute, so anything under that would only ever run once
// a minute anyway and would say something the hub cannot honour.
const minimumEvery = time.Minute

// ParseSchedule reads the two forms a task's schedule may take: "every <n>m"
// or "every <n>h", and "daily at HH:MM" in UTC. Anything else is refused
// rather than guessed at -- a schedule nobody can read is one that runs at a
// time nobody expects.
func ParseSchedule(s string) (Schedule, error) {
	s = strings.TrimSpace(s)
	if m := everyPattern.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return Schedule{}, fmt.Errorf("%w: %q: the interval must be a positive number", ErrInvalidTask, s)
		}
		unit := time.Minute
		if m[2] == "h" {
			unit = time.Hour
		}
		every := time.Duration(n) * unit
		if every < minimumEvery {
			return Schedule{}, fmt.Errorf("%w: %q: the shortest interval is 1m", ErrInvalidTask, s)
		}
		return Schedule{Every: every}, nil
	}
	if m := dailyPattern.FindStringSubmatch(s); m != nil {
		hour, _ := strconv.Atoi(m[1])
		minute, _ := strconv.Atoi(m[2])
		if hour > 23 || minute > 59 {
			return Schedule{}, fmt.Errorf("%w: %q is not a time of day", ErrInvalidTask, s)
		}
		return Schedule{Hour: hour, Minute: minute, daily: true}, nil
	}
	return Schedule{}, fmt.Errorf("%w: %q is not a schedule: use \"every 15m\", \"every 2h\" or "+
		"\"daily at 03:30\" (UTC)", ErrInvalidTask, s)
}

// DueAt is when a task next becomes due, given the last thing that happened
// to it: its last run, or, for one that has never run, when it was created.
// A task therefore waits one whole interval after it is added rather than
// firing the moment it exists -- adding a nightly migration should not run a
// migration.
func (s Schedule) DueAt(base time.Time) time.Time {
	base = base.UTC()
	if !s.daily {
		return base.Add(s.Every)
	}
	at := time.Date(base.Year(), base.Month(), base.Day(), s.Hour, s.Minute, 0, 0, time.UTC)
	if !at.After(base) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}

// Due reports whether a task whose last run (or creation) was at base should
// run at now.
func (s Schedule) Due(now, base time.Time) bool {
	return !now.Before(s.DueAt(base))
}

// TaskBase is what a task's schedule is measured from: its last run, or its
// creation when it has never run.
func (t ApplicationTask) TaskBase() time.Time {
	if t.LastRunAt.IsZero() {
		return t.CreatedAt
	}
	return t.LastRunAt
}
