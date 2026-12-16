package hub

import "testing"

// TestEscapeFilter covers what a scrolling pane cannot act on — no cursor to
// move, no screen to clear, no title bar to set: every sequence is recognised
// and stripped while the text around it survives untouched.
func TestEscapeFilter(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text passes through unchanged",
			in:   "hello\tworld\nsecond line\n",
			want: "hello\tworld\nsecond line\n",
		},
		{
			name: "CSI colour sequence is removed",
			in:   "\x1b[32mok\x1b[0m\n",
			want: "ok\n",
		},
		{
			name: "cursor move and clear screen CSI is removed entirely",
			in:   "\x1b[2J\x1b[H",
			want: "",
		},
		{
			name: "OSC window title ended by BEL is removed",
			in:   "\x1b]0;title\x07$ ",
			want: "$ ",
		},
		{
			name: "OSC sequence ended by string terminator is removed",
			in:   "\x1b]0;t\x1b\\x",
			want: "x",
		},
		{
			name: "two-byte escape ESC 7 is removed",
			in:   "\x1b7abc",
			want: "abc",
		},
		{
			name: "two-byte escape ESC M is removed",
			in:   "\x1bMabc",
			want: "abc",
		},
		{
			name: "ESC with an intermediate byte is removed",
			in:   "\x1b(Babc",
			want: "abc",
		},
		{
			name: "a string sequence with no terminator ends at the line feed",
			in:   "\x1b]0;never ended\nnext line\n",
			want: "\nnext line\n",
		},
		{
			name: "carriage returns are dropped",
			in:   "a\r\nb\r\n",
			want: "a\nb\n",
		},
		{
			name: "a bare carriage return is dropped",
			in:   "\rprogress",
			want: "progress",
		},
		{
			name: "other C0 controls and DEL are dropped",
			in:   "a\x07\x08b\x7fc",
			want: "abc",
		},
		{
			name: "empty input yields an empty result",
			in:   "",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &escapeFilter{}
			got := string(f.filter([]byte(tt.in)))
			if got != tt.want {
				t.Errorf("filter(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if tt.want == "" && len(got) != 0 {
				t.Errorf("filter(%q) produced non-empty result %q", tt.in, got)
			}
		})
	}
}

// TestEscapeFilterSplitChunks proves the filter carries state across calls:
// a sequence cut in half by a chunk boundary must still be recognised once
// the second half arrives, which is why escapeFilter is a type and not a
// function.
func TestEscapeFilterSplitChunks(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name:   "cut between ESC and the CSI marker",
			chunks: []string{"a\x1b", "[32mok\x1b[0mb"},
			want:   "aokb",
		},
		{
			name:   "cut in the middle of a CSI's parameters",
			chunks: []string{"\x1b[3", "2mok\x1b[0m"},
			want:   "ok",
		},
		{
			name:   "cut between ESC and the backslash of a string terminator",
			chunks: []string{"\x1b]0;t\x1b", "\\x"},
			want:   "x",
		},
		{
			name:   "cut inside an OSC payload before the BEL",
			chunks: []string{"\x1b]0;ti", "tle\x07$ "},
			want:   "$ ",
		},
		{
			name:   "cut between ESC and a two-byte escape's final byte",
			chunks: []string{"a\x1b", "7bc"},
			want:   "abc",
		},
		{
			name:   "cut between ESC and an intermediate byte",
			chunks: []string{"a\x1b", "(Bbc"},
			want:   "abc",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &escapeFilter{}
			var got string
			for _, chunk := range tt.chunks {
				got += string(f.filter([]byte(chunk)))
			}
			if got != tt.want {
				t.Errorf("chunks %q = %q, want %q", tt.chunks, got, tt.want)
			}
		})
	}
}
