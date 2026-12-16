package hub

// A pty writes more than text. A shell asked to draw a prompt sends colour,
// a cursor move, a window title; a program that clears the screen sends the
// sequence for it. The page a web terminal arrives on is a scrolling pane of
// lines, which can act on none of that, so the hub takes it out on the way
// through — once, here, rather than in every client that watches a terminal.
//
// This is deliberately a filter and not an emulator. It removes what it can
// recognise and keeps the rest verbatim; it never moves text around, because
// a pane that shows what the shell printed in the order it printed it is the
// whole of what this feature promises.

// escapeState is where the filter is in a sequence it has begun to read. A
// chunk boundary lands mid-sequence often enough to matter — the hub publishes
// whatever the host had written when it read, not whole lines — so the state
// is the filter's and not one call's.
type escapeState int

const (
	// escapeText is ordinary output: everything is kept but the control
	// characters below.
	escapeText escapeState = iota
	// escapeESC is one byte after an ESC, deciding which kind of sequence
	// this is.
	escapeESC
	// escapeIntermediate is inside the intermediate bytes of an ESC sequence
	// that has them, such as the ESC ( B a shell sends to pick a character
	// set: they run until the final byte, which ends it.
	escapeIntermediate
	// escapeCSI is inside a control sequence (ESC [ …), which ends at the
	// first byte in 0x40–0x7e.
	escapeCSI
	// escapeString is inside a string sequence (ESC ] for an operating system
	// command, ESC P, ESC ^ or ESC _), which ends at a BEL, a string
	// terminator (ESC \), or any other control character -- see filter for
	// why the last of those is not optional.
	escapeString
	// escapeStringESC is one byte after an ESC inside a string sequence: a
	// backslash ends the sequence, anything else is still inside it.
	escapeStringESC
)

// The bytes the filter names.
const (
	escByte = 0x1b
	belByte = 0x07
	delByte = 0x7f
)

// escapeFilter removes terminal escape sequences from a stream of chunks,
// carrying whatever a chunk cut in half into the next one.
type escapeFilter struct {
	state escapeState
}

// filter returns p with its escape sequences and unprintable control
// characters removed. Line feeds and tabs are kept, because a pane made of
// lines needs both; a carriage return is not, because the pty's own CRLF
// would show as a stray character and a bare one meant a redraw this pane
// cannot do.
//
// The result is a fresh slice: p belongs to whoever read it off the host's
// request and a filter that wrote back into it would be filtering their
// buffer.
func (f *escapeFilter) filter(p []byte) []byte {
	out := make([]byte, 0, len(p))
	for _, b := range p {
		switch f.state {
		case escapeText:
			switch {
			case b == escByte:
				f.state = escapeESC
			case b == '\n' || b == '\t':
				out = append(out, b)
			case b < 0x20 || b == delByte:
				// Every other C0 control: a carriage return, a backspace, a
				// bell. Nothing a scrolling pane can act on.
			default:
				out = append(out, b)
			}
		case escapeESC:
			switch {
			case b == '[':
				f.state = escapeCSI
			case b == ']' || b == 'P' || b == '^' || b == '_':
				f.state = escapeString
			case b >= 0x20 && b <= 0x2f:
				f.state = escapeIntermediate
			default:
				// A two-byte sequence: ESC 7, ESC c, ESC M and the rest. Both
				// bytes are gone and the next one is text again.
				f.state = escapeText
			}
		case escapeIntermediate:
			if b < 0x20 || b > 0x2f {
				f.state = escapeText
			}
		case escapeCSI:
			if b >= 0x40 && b <= 0x7e {
				f.state = escapeText
			}
		case escapeString:
			switch {
			case b == belByte:
				f.state = escapeText
			case b == escByte:
				f.state = escapeStringESC
			case b < 0x20:
				// A string sequence with no terminator -- `printf
				// '\033]0;title'`, or a shell asked to cat something that is
				// not text -- would otherwise swallow the whole rest of the
				// session, and a pane that stops with no end frame looks like
				// the hub died. A control character ends it, so at most the
				// line it started on is lost, and the line feed that ended it
				// still gets through.
				f.state = escapeText
				if b == '\n' || b == '\t' {
					out = append(out, b)
				}
			}
		case escapeStringESC:
			if b == '\\' {
				f.state = escapeText
			} else {
				f.state = escapeString
			}
		}
	}
	return out
}
