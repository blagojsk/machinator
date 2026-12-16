package qr

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// matrix reads a reference module matrix: one line per row, "#" dark, "." light.
func matrix(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatalf("read the reference matrix: %v", err)
	}
	return strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

// cases reads testdata/cases.tsv: name, minimum version, input; a "+\t" line continues the input above it.
func cases(t *testing.T) (names []string, versions map[string]int, inputs map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "cases.tsv"))
	if err != nil {
		t.Fatalf("read cases: %v", err)
	}
	versions, inputs = map[string]int{}, map[string]string{}
	last := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "+\t"); ok {
			if last == "" {
				t.Fatalf("cases.tsv line %q: a continuation with no case above it", line)
			}
			inputs[last] += rest
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			t.Fatalf("cases.tsv line %q: want name, version and input", line)
		}
		v, err := strconv.Atoi(f[1])
		if err != nil {
			t.Fatalf("cases.tsv line %q: %v", line, err)
		}
		names = append(names, f[0])
		versions[f[0]], inputs[f[0]] = v, f[2]
		last = f[0]
	}
	return names, versions, inputs
}

// diff names the first module in which c differs from the reference rows.
func diff(c *Code, want []string) string {
	if len(want) != c.Size() {
		return "size " + strconv.Itoa(c.Size()) + ", reference " + strconv.Itoa(len(want))
	}
	for y, row := range want {
		for x := range row {
			if c.Dark(x, y) != (row[x] == '#') {
				return "first difference at column " + strconv.Itoa(x) + ", row " + strconv.Itoa(y)
			}
		}
	}
	return ""
}

// TestAgainstReference compares whole matrices with qrencode's: at a forced
// version with the mask the penalty rules pick, and at qrencode's own version.
func TestAgainstReference(t *testing.T) {
	names, versions, inputs := cases(t)
	if len(names) < 15 {
		t.Fatalf("only %d cases in testdata/cases.tsv", len(names))
	}
	masks := map[int]bool{}
	defer func() {
		if len(masks) != 8 {
			t.Errorf("the reference cases choose %d of the 8 masks: %v", len(masks), masks)
		}
	}()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			want := matrix(t, name)
			var c *Code
			var err error
			if versions[name] == 0 {
				c, err = Encode(inputs[name])
			} else {
				c, err = encode([]byte(inputs[name]), versions[name], -1)
			}
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if got := 17 + 4*c.Version(); got != len(want) {
				t.Fatalf("version %d (%d modules), the reference has %d", c.Version(), got, len(want))
			}
			if d := diff(c, want); d != "" {
				t.Errorf("version %d, mask %d: %s", c.Version(), c.Mask(), d)
			}
			masks[c.Mask()] = true
		})
	}

}

func TestReferenceIsRecorded(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "REFERENCE"))
	if err != nil || !strings.HasPrefix(string(raw), "qrencode version ") {
		t.Errorf("testdata/REFERENCE = %q, %v; want the reference encoder's name and version", raw, err)
	}
}

// TestCapacity checks each version's block structure: the codewords add up to
// the symbol's modules less the remainder bits, and the longest payload for
// each version fits it and no smaller one.
func TestCapacity(t *testing.T) {
	remainder := []int{0, 0, 7, 7, 7, 7, 7, 0, 0, 0, 0} // table 1, by version
	maxBytes := []int{0, 14, 26, 42, 62, 84, 106, 122, 152, 180, 213}
	for v := 1; v <= MaxVersion; v++ {
		t.Run("version "+strconv.Itoa(v), func(t *testing.T) {
			lv := levelM[v]
			g := newGrid(v)
			free := 0
			for _, f := range g.fixed {
				if !f {
					free++
				}
			}
			if want := 8*(lv.data+lv.blocks*lv.ecc) + remainder[v]; free != want {
				t.Errorf("%d modules for data, want %d", free, want)
			}
			if got := len(interleave(v, dataWords(v, nil))); got != lv.data+lv.blocks*lv.ecc {
				t.Errorf("%d codewords, want %d", got, lv.data+lv.blocks*lv.ecc)
			}
			c, err := encode(bytes.Repeat([]byte{'a'}, maxBytes[v]), 1, -1)
			if err != nil || c.Version() != v {
				t.Errorf("%d bytes made version %v, %v; want version %d", maxBytes[v], c, err, v)
			}
			if v < MaxVersion {
				c, err = encode(bytes.Repeat([]byte{'a'}, maxBytes[v]+1), 1, -1)
				if err != nil || c.Version() != v+1 {
					t.Errorf("%d bytes made version %v, %v; want version %d", maxBytes[v]+1, c, err, v+1)
				}
			}
		})
	}
}

func TestTooLong(t *testing.T) {
	tests := []struct {
		name string
		n    int
		err  error
	}{
		{"empty", 0, nil},
		{"the version 10 limit", MaxBytes, nil},
		{"one over", MaxBytes + 1, ErrTooLong},
		{"far over", 2000, ErrTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Encode(strings.Repeat("x", tt.n))
			if !errors.Is(err, tt.err) || (err == nil) != (c != nil) {
				t.Errorf("Encode(%d bytes) = %v, %v; want error %v", tt.n, c, err, tt.err)
			}
		})
	}
}

// TestMasks checks the eight mask conditions of ISO/IEC 18004 table 10 against
// the formulas as the standard writes them, on every module of a version-10
// symbol. The reference encoder's command line cannot force a mask, so the
// conditions are checked here against the formulas; TestAgainstReference then
// shows each of the eight chosen by the penalty rules and matching qrencode.
func TestMasks(t *testing.T) {
	formulas := []func(i, j int) bool{
		func(i, j int) bool { return (i+j)%2 == 0 },
		func(i, j int) bool { return i%2 == 0 },
		func(i, j int) bool { return j%3 == 0 },
		func(i, j int) bool { return (i+j)%3 == 0 },
		func(i, j int) bool { return (i/2+j/3)%2 == 0 },
		func(i, j int) bool { return (i*j)%2+(i*j)%3 == 0 },
		func(i, j int) bool { return ((i*j)%2+(i*j)%3)%2 == 0 },
		func(i, j int) bool { return ((i+j)%2+(i*j)%3)%2 == 0 },
	}
	base := newGrid(10)
	for mask, formula := range formulas {
		t.Run("mask "+strconv.Itoa(mask), func(t *testing.T) {
			c := base.masked(mask, 10)
			for y := range base.size {
				for x := range base.size {
					if base.fixed[y*base.size+x] {
						continue
					}
					if flipped := c.Dark(x, y) != base.dark[y*base.size+x]; flipped != formula(y, x) {
						t.Fatalf("row %d column %d: flipped %v, formula says %v", y, x, flipped, formula(y, x))
					}
				}
			}
			if got := encodeForced(t, mask); got.Mask() != mask {
				t.Errorf("forced mask %d, symbol says %d", mask, got.Mask())
			}
		})
	}
}

func encodeForced(t *testing.T, mask int) *Code {
	t.Helper()
	c, err := encode([]byte("forced"), 1, mask)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return c
}

// TestFormatAndVersionInfo checks the BCH codes against the standard's own
// tables: the format bits for level M with each mask (table C.1) and the
// version bits (table D.1).
func TestFormatAndVersionInfo(t *testing.T) {
	formats := []uint32{
		0b101010000010010, 0b101000100100101, 0b101111001111100, 0b101101101001011,
		0b100010111111001, 0b100000011001110, 0b100111110010111, 0b100101010100000,
	}
	for mask, want := range formats {
		t.Run("format mask "+strconv.Itoa(mask), func(t *testing.T) {
			if got := bch(uint32(mask), 0x537, 10) ^ 0x5412; got != want {
				t.Errorf("format bits = %015b, want %015b", got, want)
			}
		})
	}
	versions := map[int]uint32{7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3}
	for v, want := range versions {
		t.Run("version "+strconv.Itoa(v), func(t *testing.T) {
			if got := bch(uint32(v), 0x1F25, 12); got != want {
				t.Errorf("version bits = %#x, want %#x", got, want)
			}
		})
	}
}

// TestReedSolomon checks the error-correction codewords of the version 1-M
// worked example that is in wide use (the "HELLO WORLD" message).
func TestReedSolomon(t *testing.T) {
	data := []byte{0x20, 0x5B, 0x0B, 0x78, 0xD1, 0x72, 0xDC, 0x4D, 0x43, 0x40, 0xEC, 0x11, 0xEC, 0x11, 0xEC, 0x11}
	want := []byte{0xC4, 0x23, 0x27, 0x77, 0xEB, 0xD7, 0xE7, 0xE2, 0x5D, 0x17}
	if got := reedSolomon(data, 10); !bytes.Equal(got, want) {
		t.Errorf("reedSolomon = %X, want %X", got, want)
	}
}

func TestSVG(t *testing.T) {
	c, err := Encode("hello")
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	svg := c.SVG()
	side := strconv.Itoa(c.Size() + 8)
	tests := []struct {
		name string
		ok   bool
	}{
		{"an svg element", strings.HasPrefix(svg, "<svg ") && strings.HasSuffix(svg, "</svg>")},
		{"a viewBox with a quiet zone of 4", strings.Contains(svg, `viewBox="0 0 `+side+` `+side+`"`)},
		{"crisp edges", strings.Contains(svg, `shape-rendering="crispEdges"`)},
		{"one path", strings.Count(svg, "<path") == 1},
		{"no script or external reference", !strings.Contains(svg, "<script") && !strings.Contains(svg, "href")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.ok {
				t.Errorf("not so: %s", svg)
			}
		})
	}
	t.Run("the path draws exactly the dark modules", func(t *testing.T) {
		d := svg[strings.Index(svg, ` d="`)+4:]
		d = d[:strings.Index(d, `"`)]
		drawn := map[[2]int]bool{}
		for _, sub := range strings.Split(strings.TrimPrefix(d, "M"), "M") {
			var x, y, run int
			if _, err := fmtSscanf(sub, &x, &y, &run); err != nil {
				t.Fatalf("subpath %q: %v", sub, err)
			}
			for i := range run {
				drawn[[2]int{x + i - 4, y - 4}] = true
			}
		}
		dark := 0
		for y := range c.Size() {
			for x := range c.Size() {
				if c.Dark(x, y) {
					dark++
					if !drawn[[2]int{x, y}] {
						t.Fatalf("dark module at column %d, row %d is not drawn", x, y)
					}
				}
			}
		}
		if dark != len(drawn) {
			t.Errorf("%d modules drawn, %d dark", len(drawn), dark)
		}
	})
}

// fmtSscanf reads one "X Yh<run>v1h-<run>z" subpath.
func fmtSscanf(s string, x, y, run *int) (int, error) {
	space := strings.IndexByte(s, ' ')
	h := strings.IndexByte(s, 'h')
	v := strings.IndexByte(s, 'v')
	var err error
	for _, p := range []struct {
		to  *int
		str string
	}{{x, s[:space]}, {y, s[space+1 : h]}, {run, s[h+1 : v]}} {
		if *p.to, err = strconv.Atoi(p.str); err != nil {
			return 0, err
		}
	}
	return 3, nil
}
