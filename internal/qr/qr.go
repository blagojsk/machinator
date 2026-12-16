// Package qr encodes text as a QR Code (ISO/IEC 18004) and draws it as SVG.
//
// It is deliberately small: byte mode, error-correction level M and versions 1
// to 10, which is what an otpauth:// URI needs. It takes nothing outside the
// standard library.
package qr

import (
	"errors"
)

const (
	// MaxVersion is the largest symbol version the encoder makes.
	MaxVersion = 10
	// MaxBytes is how many bytes version 10 at level M holds in byte mode.
	MaxBytes = 213
)

// ErrTooLong is returned for a payload larger than MaxBytes.
var ErrTooLong = errors.New("qr: payload is longer than 213 bytes")

// Code is an encoded symbol: a square matrix of dark and light modules, with
// no quiet zone.
type Code struct {
	version, mask, size int
	dark                []bool
}

// Version is the symbol version, 1 to 10.
func (c *Code) Version() int { return c.version }

// Mask is the data mask, 0 to 7, that the penalty rules chose.
func (c *Code) Mask() int { return c.mask }

// Size is the number of modules along one side.
func (c *Code) Size() int { return c.size }

// Dark reports whether the module in column x and row y is dark; anything
// outside the symbol is light.
func (c *Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.size && y < c.size && c.dark[y*c.size+x]
}

// Encode makes the smallest symbol that holds data in byte mode at level M.
func Encode(data string) (*Code, error) {
	return encode([]byte(data), 1, -1)
}

// level is one version's block structure at level M.
type level struct{ data, ecc, blocks int }

// levelM is indexed by version; entry 0 is unused. data is the number of data
// codewords, ecc the error-correction codewords of each block, and the blocks
// are as equal in size as possible, the shorter ones first (ISO/IEC 18004,
// table 9).
var levelM = [MaxVersion + 1]level{
	{}, {16, 10, 1}, {28, 16, 1}, {44, 26, 1}, {64, 18, 2}, {86, 24, 2},
	{108, 16, 4}, {124, 18, 4}, {154, 22, 4}, {182, 22, 5}, {216, 26, 5},
}

// alignment holds the alignment-pattern centre coordinates (table E.1).
var alignment = [MaxVersion + 1][]int{
	nil, nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50},
}

// encode builds the symbol at the first version from minVersion up that holds
// data. A mask below 0 means choose by the penalty rules; 0 to 7 forces one.
func encode(data []byte, minVersion, mask int) (*Code, error) {
	if len(data) > MaxBytes {
		return nil, ErrTooLong
	}
	version := minVersion
	for ; version < MaxVersion; version++ {
		if headerBits(version)+8*len(data) <= 8*levelM[version].data {
			break
		}
	}
	words := interleave(version, dataWords(version, data))
	g := newGrid(version)
	g.place(words)
	if mask >= 0 {
		return g.masked(mask, version), nil
	}
	var best *Code
	bestScore := 0
	for m := range 8 {
		c := g.masked(m, version)
		if score := c.penalty(); best == nil || score < bestScore {
			best, bestScore = c, score
		}
	}
	return best, nil
}

// headerBits is the mode indicator and the character count: 4 and 8 bits, or
// 16 bits from version 10.
func headerBits(version int) int {
	if version >= 10 {
		return 4 + 16
	}
	return 4 + 8
}

// bitBuffer collects bits, most significant first.
type bitBuffer struct {
	b []byte
	n int
}

func (w *bitBuffer) add(value uint, count int) {
	for i := count - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.n/8] |= byte(value>>uint(i)&1) << (7 - uint(w.n%8))
		w.n++
	}
}

// dataWords is the segment, terminator and padding that fill a version's data
// codewords.
func dataWords(version int, data []byte) []byte {
	var w bitBuffer
	w.add(0b0100, 4)
	if version >= 10 {
		w.add(uint(len(data)), 16)
	} else {
		w.add(uint(len(data)), 8)
	}
	for _, b := range data {
		w.add(uint(b), 8)
	}
	capacity := 8 * levelM[version].data
	w.add(0, min(4, capacity-w.n))
	w.add(0, (8-w.n%8)%8)
	for pad := byte(0xEC); len(w.b) < levelM[version].data; pad ^= 0xEC ^ 0x11 {
		w.b = append(w.b, pad)
	}
	return w.b
}

// interleave splits the data codewords into blocks, appends each block's
// Reed-Solomon codewords and returns the codewords in transmission order.
func interleave(version int, data []byte) []byte {
	lv := levelM[version]
	short := lv.blocks - lv.data%lv.blocks
	size := lv.data / lv.blocks
	blocks := make([][]byte, lv.blocks)
	ecc := make([][]byte, lv.blocks)
	for i, at := 0, 0; i < lv.blocks; i++ {
		n := size
		if i >= short {
			n++
		}
		blocks[i] = data[at : at+n]
		ecc[i] = reedSolomon(blocks[i], lv.ecc)
		at += n
	}
	out := make([]byte, 0, lv.data+lv.blocks*lv.ecc)
	for i := 0; i <= size; i++ {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := range lv.ecc {
		for _, e := range ecc {
			out = append(out, e[i])
		}
	}
	return out
}

// GF(256) with the polynomial x^8+x^4+x^3+x^2+1 (0x11D), as the standard has it.
var gfExp, gfLog = gfTables()

func gfTables() (exp [510]byte, log [256]int) {
	x := 1
	for i := range 255 {
		exp[i], log[x] = byte(x), i
		if x <<= 1; x > 255 {
			x ^= 0x11D
		}
	}
	copy(exp[255:], exp[:255])
	return exp, log
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[gfLog[a]+gfLog[b]]
}

// reedSolomon is the remainder of data*x^n divided by the generator
// (x-1)(x-a)...(x-a^(n-1)), which are the n error-correction codewords.
func reedSolomon(data []byte, n int) []byte {
	gen := make([]byte, n) // the coefficients below the leading 1, highest degree first
	gen[n-1] = 1
	for i := range n {
		for j := range n {
			gen[j] = gfMul(gen[j], gfExp[i])
			if j+1 < n {
				gen[j] ^= gen[j+1]
			}
		}
	}
	rem := make([]byte, n)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i := range rem {
			rem[i] ^= gfMul(gen[i], factor)
		}
	}
	return rem
}

// grid is a symbol being drawn; fixed marks the function patterns, which data
// and masks leave alone.
type grid struct {
	size  int
	dark  []bool
	fixed []bool
}

func newGrid(version int) *grid {
	size := 17 + 4*version
	g := &grid{size: size, dark: make([]bool, size*size), fixed: make([]bool, size*size)}
	for i := range size {
		g.set(6, i, i%2 == 0)
		g.set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				if x, y := c[0]+dx, c[1]+dy; x >= 0 && y >= 0 && x < size && y < size {
					d := max(abs(dx), abs(dy))
					g.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	centres := alignment[version]
	for i, cy := range centres {
		for j, cx := range centres {
			if (i == 0 && j == 0) || (i == 0 && j == len(centres)-1) || (i == len(centres)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					g.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	g.formatInfo(0) // reserves the format areas and sets the always-dark module
	if version >= 7 {
		g.versionInfo(version)
	}
	return g
}

func abs(n int) int { return max(n, -n) }

func (g *grid) set(x, y int, dark bool) {
	g.dark[y*g.size+x], g.fixed[y*g.size+x] = dark, true
}

// bch returns value followed by the n check bits of its division by poly.
func bch(value, poly uint32, n int) uint32 {
	rem := value
	for i := n; i > 0; i-- {
		rem = rem<<1 ^ (rem>>(uint(n)-1))*poly
	}
	return value<<uint(n) | rem
}

// formatInfo writes both copies of the 15 format bits: level M (00) and the mask.
func (g *grid) formatInfo(mask int) {
	f := bch(uint32(mask), 0x537, 10) ^ 0x5412
	bit := func(i int) bool { return f>>uint(i)&1 == 1 }
	n := g.size
	for i := range 6 {
		g.set(8, i, bit(i))
	}
	g.set(8, 7, bit(6))
	g.set(8, 8, bit(7))
	g.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		g.set(14-i, 8, bit(i))
	}
	for i := range 8 {
		g.set(n-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		g.set(8, n-15+i, bit(i))
	}
	g.set(8, n-8, true)
}

// versionInfo writes both copies of the 18 version bits.
func (g *grid) versionInfo(version int) {
	v := bch(uint32(version), 0x1F25, 12)
	for i := range 18 {
		on := v>>uint(i)&1 == 1
		a, b := g.size-11+i%3, i/3
		g.set(a, b, on)
		g.set(b, a, on)
	}
}

// place writes the codewords into the modules the function patterns leave, in
// the standard's zigzag of two-module columns from the bottom right.
func (g *grid) place(words []byte) {
	i := 0
	for right := g.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for v := range g.size {
			for j := range 2 {
				x := right - j
				y := v
				if (right+1)&2 == 0 {
					y = g.size - 1 - v
				}
				if !g.fixed[y*g.size+x] && i < 8*len(words) {
					g.dark[y*g.size+x] = words[i/8]>>(7-uint(i%8))&1 == 1
					i++
				}
			}
		}
	}
}

// maskBit is the data mask condition of ISO/IEC 18004 table 10, for the module
// in row i and column j.
func maskBit(mask, i, j int) bool {
	switch mask {
	case 0:
		return (i+j)%2 == 0
	case 1:
		return i%2 == 0
	case 2:
		return j%3 == 0
	case 3:
		return (i+j)%3 == 0
	case 4:
		return (i/2+j/3)%2 == 0
	case 5:
		return i*j%2+i*j%3 == 0
	case 6:
		return (i*j%2+i*j%3)%2 == 0
	default:
		return ((i+j)%2+i*j%3)%2 == 0
	}
}

// masked is the grid with data mask applied and its format information drawn.
func (g *grid) masked(mask, version int) *Code {
	m := &grid{size: g.size, dark: append([]bool(nil), g.dark...), fixed: g.fixed}
	for y := range g.size {
		for x := range g.size {
			if !g.fixed[y*g.size+x] && maskBit(mask, y, x) {
				m.dark[y*g.size+x] = !m.dark[y*g.size+x]
			}
		}
	}
	m.formatInfo(mask)
	return &Code{version: version, mask: mask, size: g.size, dark: m.dark}
}

// penalty is the four rules of ISO/IEC 18004 section 7.8.3 added up. Rules 1
// and 3 are read from the runs of a line, as the reference encoder reads them.
func (c *Code) penalty() int {
	n := c.size
	score := 0
	for y := range n - 1 {
		for x := range n - 1 {
			if d := c.Dark(x, y); d == c.Dark(x+1, y) && d == c.Dark(x, y+1) && d == c.Dark(x+1, y+1) {
				score += 3
			}
		}
	}
	for line := range n {
		for _, runs := range [][]int{c.runs(line, true), c.runs(line, false)} {
			for _, r := range runs {
				if r >= 5 {
					score += 3 + r - 5
				}
			}
			score += finderPenalty(runs)
		}
	}
	dark := 0
	for _, d := range c.dark {
		if d {
			dark++
		}
	}
	return score + 10*(abs(dark*100/len(c.dark)-50)/5)
}

// runs is the lengths of the alternating light and dark runs along a row or a
// column, a light one first: a line that starts dark has a first run of -1.
func (c *Code) runs(line int, row bool) []int {
	at := func(k int) bool {
		if row {
			return c.Dark(k, line)
		}
		return c.Dark(line, k)
	}
	runs := []int{}
	if at(0) {
		runs = append(runs, -1)
	}
	runs = append(runs, 1)
	for k := 1; k < c.size; k++ {
		if at(k) != at(k-1) {
			runs = append(runs, 1)
		} else {
			runs[len(runs)-1]++
		}
	}
	return runs
}

// finderPenalty is rule 3 for one line: a dark-light-dark-light-dark run
// sequence in the ratio 1:1:3:1:1, with a light run of four times the unit
// before or after it. The edge of the symbol counts as light.
func finderPenalty(runs []int) int {
	score := 0
	for i := 3; i < len(runs)-2; i += 2 {
		if runs[i]%3 != 0 {
			continue
		}
		unit := runs[i] / 3
		if runs[i-2] != unit || runs[i-1] != unit || runs[i+1] != unit || runs[i+2] != unit {
			continue
		}
		if i == 3 || runs[i-3] >= 4*unit || i+4 >= len(runs) || runs[i+3] >= 4*unit {
			score += 40
		}
	}
	return score
}
