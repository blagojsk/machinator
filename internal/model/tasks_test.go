package model

import (
	"errors"
	"testing"
	"time"
)

func TestApplicationTaskValidate(t *testing.T) {
	t.Parallel()

	longArgv := make([]string, 65)
	for i := range longArgv {
		longArgv[i] = "x"
	}

	tests := []struct {
		name    string
		task    ApplicationTask
		wantErr bool
	}{
		{
			name: "a valid task",
			task: ApplicationTask{
				Name:     "nightly-backup",
				Service:  "web",
				Argv:     []string{"backup.sh", "--full"},
				Schedule: "daily at 03:30",
			},
		},
		{
			name: "a blank name",
			task: ApplicationTask{
				Name:     "   ",
				Argv:     []string{"backup.sh"},
				Schedule: "daily at 03:30",
			},
			wantErr: true,
		},
		{
			name: "a name ValidName rejects",
			task: ApplicationTask{
				Name:     "bad name",
				Argv:     []string{"backup.sh"},
				Schedule: "daily at 03:30",
			},
			wantErr: true,
		},
		{
			name: "a bad service name",
			task: ApplicationTask{
				Name:     "nightly-backup",
				Service:  "-bad",
				Argv:     []string{"backup.sh"},
				Schedule: "daily at 03:30",
			},
			wantErr: true,
		},
		{
			name: "an empty argv",
			task: ApplicationTask{
				Name:     "nightly-backup",
				Argv:     nil,
				Schedule: "daily at 03:30",
			},
			wantErr: true,
		},
		{
			name: "an argv over 64 elements",
			task: ApplicationTask{
				Name:     "nightly-backup",
				Argv:     longArgv,
				Schedule: "daily at 03:30",
			},
			wantErr: true,
		},
		{
			name: "an unparseable schedule",
			task: ApplicationTask{
				Name:     "nightly-backup",
				Argv:     []string{"backup.sh"},
				Schedule: "whenever",
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.task.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Validate() = nil, want an error")
				}
				if !errors.Is(err, ErrInvalidTask) {
					t.Errorf("Validate() error = %v, want it to wrap ErrInvalidTask", err)
				}
				return
			}
			if err != nil {
				t.Errorf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestParseSchedule(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		schedule   string
		wantErr    bool
		wantEvery  time.Duration
		wantHour   int
		wantMinute int
		wantDaily  bool
	}{
		{name: "every 15 minutes", schedule: "every 15m", wantEvery: 15 * time.Minute},
		{name: "every 2 hours", schedule: "every 2h", wantEvery: 2 * time.Hour},
		{name: "daily at a two-digit hour", schedule: "daily at 03:30", wantHour: 3, wantMinute: 30, wantDaily: true},
		{name: "daily at a one-digit hour", schedule: "daily at 0:05", wantHour: 0, wantMinute: 5, wantDaily: true},

		{name: "empty", schedule: "", wantErr: true},
		{name: "a zero interval", schedule: "every 0m", wantErr: true},
		{name: "an interval in seconds", schedule: "every 30s", wantErr: true},
		{name: "an interval with an unknown unit", schedule: "every 1x", wantErr: true},
		{name: "an hour of 24", schedule: "daily at 24:00", wantErr: true},
		{name: "a minute of 60", schedule: "daily at 03:60", wantErr: true},
		{name: "a bare word", schedule: "hourly", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSchedule(tt.schedule)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseSchedule(%q) = %v, nil, want an error", tt.schedule, got)
				}
				if !errors.Is(err, ErrInvalidTask) {
					t.Errorf("ParseSchedule(%q) error = %v, want it to wrap ErrInvalidTask", tt.schedule, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSchedule(%q) error = %v, want nil", tt.schedule, err)
			}
			if got.Every != tt.wantEvery {
				t.Errorf("ParseSchedule(%q).Every = %v, want %v", tt.schedule, got.Every, tt.wantEvery)
			}
			if got.Hour != tt.wantHour {
				t.Errorf("ParseSchedule(%q).Hour = %v, want %v", tt.schedule, got.Hour, tt.wantHour)
			}
			if got.Minute != tt.wantMinute {
				t.Errorf("ParseSchedule(%q).Minute = %v, want %v", tt.schedule, got.Minute, tt.wantMinute)
			}
			if got.Daily() != tt.wantDaily {
				t.Errorf("ParseSchedule(%q).Daily() = %v, want %v", tt.schedule, got.Daily(), tt.wantDaily)
			}
		})
	}
}

func TestScheduleDueAt(t *testing.T) {
	t.Parallel()

	t.Run("an interval schedule becomes due exactly one interval after base", func(t *testing.T) {
		base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		s := Schedule{Every: 15 * time.Minute}
		want := base.Add(15 * time.Minute)
		if got := s.DueAt(base); !got.Equal(want) {
			t.Errorf("DueAt(%v) = %v, want %v", base, got, want)
		}
	})

	t.Run("a daily schedule stays on the same day when the time of day has not passed", func(t *testing.T) {
		s, err := ParseSchedule("daily at 03:30")
		if err != nil {
			t.Fatalf("ParseSchedule: %v", err)
		}
		base := time.Date(2024, 1, 1, 1, 0, 0, 0, time.UTC)
		want := time.Date(2024, 1, 1, 3, 30, 0, 0, time.UTC)
		if got := s.DueAt(base); !got.Equal(want) {
			t.Errorf("DueAt(%v) = %v, want %v", base, got, want)
		}
	})

	t.Run("a daily schedule rolls to the next day when the time of day has already passed", func(t *testing.T) {
		s, err := ParseSchedule("daily at 03:30")
		if err != nil {
			t.Fatalf("ParseSchedule: %v", err)
		}
		base := time.Date(2024, 1, 1, 5, 0, 0, 0, time.UTC)
		want := time.Date(2024, 1, 2, 3, 30, 0, 0, time.UTC)
		if got := s.DueAt(base); !got.Equal(want) {
			t.Errorf("DueAt(%v) = %v, want %v", base, got, want)
		}
	})

	t.Run("a daily schedule rolls to the next day when base is exactly the time of day", func(t *testing.T) {
		s, err := ParseSchedule("daily at 03:30")
		if err != nil {
			t.Fatalf("ParseSchedule: %v", err)
		}
		base := time.Date(2024, 1, 1, 3, 30, 0, 0, time.UTC)
		want := time.Date(2024, 1, 2, 3, 30, 0, 0, time.UTC)
		if got := s.DueAt(base); !got.Equal(want) {
			t.Errorf("DueAt(%v) = %v, want %v", base, got, want)
		}
	})
}

func TestScheduleDue(t *testing.T) {
	t.Parallel()

	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	s := Schedule{Every: 15 * time.Minute}

	tests := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"at base, not yet due", base, false},
		{"one nanosecond before due", base.Add(15*time.Minute - time.Nanosecond), false},
		{"exactly one interval after base", base.Add(15 * time.Minute), true},
		{"well after one interval", base.Add(20 * time.Minute), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.Due(tt.now, base); got != tt.want {
				t.Errorf("Due(%v, %v) = %v, want %v", tt.now, base, got, tt.want)
			}
		})
	}
}

func TestApplicationTaskTaskBase(t *testing.T) {
	t.Parallel()

	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	lastRun := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		task ApplicationTask
		want time.Time
	}{
		{"never run: uses CreatedAt", ApplicationTask{CreatedAt: created}, created},
		{"has run: uses LastRunAt", ApplicationTask{CreatedAt: created, LastRunAt: lastRun}, lastRun},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.task.TaskBase(); !got.Equal(tt.want) {
				t.Errorf("TaskBase() = %v, want %v", got, tt.want)
			}
		})
	}
}
