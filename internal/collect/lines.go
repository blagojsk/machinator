package collect

import (
	"bytes"
	"io"
	"strings"
)

// LogOptions narrows what Systemd.Logs and Docker.Logs return beyond a
// trailing line count. The zero value asks for exactly what Logs always
// returned: the trailing lines, unfiltered.
type LogOptions struct {
	// Since is a duration ("30m", "2h"), a day count ("7d"), or an RFC 3339
	// time; "" means no lower bound.
	Since string
	// Match is a case-insensitive substring every returned line must
	// contain; "" means every line.
	Match string
}

// Log line counts get two treatments: what a caller asked to see, and what
// is pulled from the underlying tool to get there.
const (
	defaultLogLines = 100
	maxLogLines     = 5000
)

// clampLines normalises a requested log line count for both Systemd.Logs
// and Docker.Logs: non-positive means "use the default", and everything is
// capped so an agent can never be made to pull an unbounded amount of log
// text in one command.
func clampLines(lines int) int {
	if lines <= 0 {
		return defaultLogLines
	}
	if lines > maxLogLines {
		return maxLogLines
	}
	return lines
}

// logFetchLines is how many trailing lines to ask the underlying tool for.
// A match filter needs more raw lines than the caller asked to see, because
// a sparse match's hits can sit well before the caller's own limit, so a
// match pulls the full cap and matchLines applies the caller's count
// afterward, in Go, to what actually matched.
func logFetchLines(lines int, match string) int {
	if match != "" {
		return maxLogLines
	}
	return clampLines(lines)
}

// matchLines filters output to the lines containing match, case-
// insensitively, keeping at most the last clampLines(lines) of them. match
// == "" returns output unchanged: there is nothing to filter, and the
// caller already fetched exactly the lines it needed.
func matchLines(output, match string, lines int) string {
	if match == "" {
		return output
	}
	needle := strings.ToLower(match)
	all := strings.Split(output, "\n")
	matched := make([]string, 0, len(all))
	for _, line := range all {
		if strings.Contains(strings.ToLower(line), needle) {
			matched = append(matched, line)
		}
	}
	if want := clampLines(lines); len(matched) > want {
		matched = matched[len(matched)-want:]
	}
	return strings.Join(matched, "\n")
}

// LineFilter is the io.Writer a follow reads through: it re-assembles whole
// lines out of however the underlying stream happened to chunk them and
// passes on the ones containing match, case-insensitively. A tail is watched
// by a person, so a half-line held back until its remainder arrives is what
// makes the search box mean the same thing here as it does on a fetched log.
//
// Everything after the last newline is held until either more arrives or
// Flush is called, which is what the end of a stream does with a final line
// the tool never terminated.
type LineFilter struct {
	w       io.Writer
	needle  string
	partial []byte
}

// NewLineFilter returns a LineFilter writing whole lines to w, keeping only
// the ones containing match. An empty match keeps every line.
func NewLineFilter(w io.Writer, match string) *LineFilter {
	return &LineFilter{w: w, needle: strings.ToLower(match)}
}

// maxPartialLine bounds what a follow holds back waiting for a newline. A
// program that prints megabytes without one -- a progress bar redrawing over
// itself with carriage returns is the ordinary case -- would otherwise grow
// this buffer without limit, so what has accumulated is passed on unbroken
// instead. A match still applies to it; it is simply a longer piece than a
// line.
const maxPartialLine = 64 << 10

// Write accepts any chunking and emits whole lines. It always reports the
// whole of p as written: what it holds back is buffered, not lost, and a
// short count would look to io.Copy like a failed write.
func (f *LineFilter) Write(p []byte) (int, error) {
	f.partial = append(f.partial, p...)
	for {
		i := bytes.IndexByte(f.partial, '\n')
		if i < 0 {
			if len(f.partial) > maxPartialLine {
				return len(p), f.Flush()
			}
			return len(p), nil
		}
		line := f.partial[:i+1]
		f.partial = f.partial[i+1:]
		if err := f.emit(line); err != nil {
			return len(p), err
		}
	}
}

// Flush writes whatever is left over, ending it with a newline of its own,
// so the last line of a stream that ended mid-line still reaches the reader.
func (f *LineFilter) Flush() error {
	if len(f.partial) == 0 {
		return nil
	}
	line := append(f.partial, '\n')
	f.partial = nil
	return f.emit(line)
}

// emit passes one whole line on when it matches. The needle is compared
// against a lowercased copy rather than the line being lowercased in place:
// what reaches the reader is what the tool actually printed.
func (f *LineFilter) emit(line []byte) error {
	if f.needle != "" && !strings.Contains(strings.ToLower(string(line)), f.needle) {
		return nil
	}
	_, err := f.w.Write(line)
	return err
}
