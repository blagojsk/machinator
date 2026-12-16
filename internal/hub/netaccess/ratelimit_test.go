package netaccess

import (
	"testing"
	"time"
)

func TestRateLimiterAllow(t *testing.T) {
	const window = 15 * time.Minute
	tests := []struct {
		name  string
		steps []struct {
			after time.Duration
			key   string
			want  bool
		}
	}{
		{"attempts inside the limit pass and the next is refused", []struct {
			after time.Duration
			key   string
			want  bool
		}{{0, "a", true}, {time.Second, "a", true}, {time.Second, "a", true}, {time.Second, "a", false}}},
		{"keys are counted apart", []struct {
			after time.Duration
			key   string
			want  bool
		}{{0, "a", true}, {0, "a", true}, {0, "a", true}, {0, "b", true}, {0, "a", false}}},
		{"a window that elapsed starts afresh", []struct {
			after time.Duration
			key   string
			want  bool
		}{{0, "a", true}, {0, "a", true}, {0, "a", true}, {0, "a", false}, {window, "a", true}}},
		{"just short of the window still counts", []struct {
			after time.Duration
			key   string
			want  bool
		}{{0, "a", true}, {0, "a", true}, {0, "a", true}, {window - time.Second, "a", false}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
			l := NewRateLimiter(3, window)
			l.now = func() time.Time { return now }
			for i, s := range tt.steps {
				now = now.Add(s.after)
				if got := l.Allow(s.key); got != s.want {
					t.Fatalf("step %d: Allow(%q) = %v, want %v", i, s.key, got, s.want)
				}
			}
		})
	}
}

func TestRateLimiterSweepsElapsedWindows(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	l := NewRateLimiter(1, time.Minute)
	l.now = func() time.Time { return now }
	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	now = now.Add(2 * time.Minute)
	l.Allow("d")
	if len(l.attempts) != 1 {
		t.Errorf("%d windows kept after the sweep, want 1", len(l.attempts))
	}
}
