package collect

import "testing"

func TestClampLines(t *testing.T) {
	tests := []struct {
		name  string
		lines int
		want  int
	}{
		{"non-positive means default", 0, defaultLogLines},
		{"negative means default", -5, defaultLogLines},
		{"within range unchanged", 250, 250},
		{"above cap is capped", 100000, maxLogLines},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clampLines(tt.lines); got != tt.want {
				t.Errorf("clampLines(%d) = %d, want %d", tt.lines, got, tt.want)
			}
		})
	}
}

func TestLogFetchLines(t *testing.T) {
	tests := []struct {
		name  string
		lines int
		match string
		want  int
	}{
		{"no match uses the caller's own count", 50, "", 50},
		{"no match still clamps", 0, "", defaultLogLines},
		{"a match pulls the full cap regardless of lines", 10, "error", maxLogLines},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := logFetchLines(tt.lines, tt.match); got != tt.want {
				t.Errorf("logFetchLines(%d, %q) = %d, want %d", tt.lines, tt.match, got, tt.want)
			}
		})
	}
}

func TestMatchLines(t *testing.T) {
	tests := []struct {
		name   string
		output string
		match  string
		lines  int
		want   string
	}{
		{
			name:   "no match returns output unchanged",
			output: "one\ntwo\nthree",
			match:  "",
			lines:  1,
			want:   "one\ntwo\nthree",
		},
		{
			name:   "case-insensitive substring",
			output: "INFO ok\nERROR boom\ninfo ok again",
			match:  "error",
			lines:  10,
			want:   "ERROR boom",
		},
		{
			name:   "keeps only the last N matches",
			output: "error 1\nnothing\nerror 2\nerror 3\nnothing",
			match:  "error",
			lines:  2,
			want:   "error 2\nerror 3",
		},
		{
			name:   "no matches yields an empty string",
			output: "one\ntwo",
			match:  "missing",
			lines:  10,
			want:   "",
		},
		{
			name:   "a non-positive lines count still defaults, not zero",
			output: "error 1\nerror 2\nerror 3",
			match:  "error",
			lines:  0,
			want:   "error 1\nerror 2\nerror 3",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchLines(tt.output, tt.match, tt.lines); got != tt.want {
				t.Errorf("matchLines() = %q, want %q", got, tt.want)
			}
		})
	}
}
