// Package qr draws QR codes. It is a small encoder for one job: the link an
// authenticator app scans when two-factor login is set up.
//
// It writes byte mode only, at error correction level M (about 15 percent of
// the code can be damaged and still be read), in versions 1 to 15, which is
// room for 412 bytes. The result is a grid of dark and light squares, with
// the same layout as ISO/IEC 18004 describes, and an SVG path that draws it.
package qr

import (
	"errors"
	"strconv"
	"strings"
)

// MaxBytes is the longest text Encode accepts.
const MaxBytes = 412

// ErrTooLong means the text does not fit in the largest code this package
// draws.
var ErrTooLong = errors.New("qr: the text is too long for a QR code of this kind")

// maxVersion is the largest version (size) this package draws.
const maxVersion = 15

// blocks describes how a version's codewords are split at level M: every
// block carries ec error correction codewords; n1 blocks carry d1 data
// codewords and n2 blocks carry d1+1.
type blocks struct {
	ec, n1, d1, n2 int
}

// levelM is the table for versions 1 to 15 at level M, from ISO/IEC 18004
// table 9. Index 0 is unused.
var levelM = [maxVersion + 1]blocks{
	{},
	{10, 1, 16, 0},
	{16, 1, 28, 0},
	{26, 1, 44, 0},
	{18, 2, 32, 0},
	{24, 2, 43, 0},
	{16, 4, 27, 0},
	{18, 4, 31, 0},
	{22, 2, 38, 2},
	{22, 3, 36, 2},
	{26, 4, 43, 1},
	{30, 1, 50, 4},
	{22, 6, 36, 2},
	{22, 8, 37, 1},
	{24, 4, 40, 5},
	{24, 5, 41, 5},
}

// alignment lists the centres of the alignment patterns for each version,
// from ISO/IEC 18004 annex E. Index 0 is unused; version 1 has none.
var alignment = [maxVersion + 1][]int{
	nil,
	nil,
	{6, 18},
	{6, 22},
	{6, 26},
	{6, 30},
	{6, 34},
	{6, 22, 38},
	{6, 24, 42},
	{6, 26, 46},
	{6, 28, 50},
	{6, 30, 54},
	{6, 32, 58},
	{6, 34, 62},
	{6, 26, 46, 66},
	{6, 26, 48, 70},
}

// dataCodewords returns how many data codewords a version holds.
func (b blocks) dataCodewords() int { return b.n1*b.d1 + b.n2*(b.d1+1) }

// countBits returns the width of the length field for byte mode.
func countBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

// capacity returns how many bytes of text a version holds.
func capacity(version int) int {
	return (levelM[version].dataCodewords()*8 - 4 - countBits(version)) / 8
}

// Code is a QR code: a square grid of dark and light modules.
type Code struct {
	// Version is the QR version, 1 to 15. It decides the size.
	Version int
	// Size is the number of modules along one side, without the quiet zone.
	Size int
	// Mask is the mask pattern that was chosen, 0 to 7.
	Mask int
	// modules holds the grid by row then column; true is dark.
	modules [][]bool
	// function marks the modules that are part of the fixed patterns and
	// carry no data.
	function [][]bool
}

// Dark reports whether the module in column x of row y is dark. Anything
// outside the grid is light.
func (c *Code) Dark(x, y int) bool {
	if x < 0 || y < 0 || x >= c.Size || y >= c.Size {
		return false
	}
	return c.modules[y][x]
}

// Encode returns the smallest QR code that holds data.
func Encode(data []byte) (*Code, error) {
	version := 0
	for v := 1; v <= maxVersion; v++ {
		if len(data) <= capacity(v) {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrTooLong
	}
	codewords := interleave(version, dataBits(version, data))

	c := newCode(version)
	c.drawFunctionPatterns()
	c.drawCodewords(codewords)

	// Try every mask and keep the one that reads best.
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		c.applyMask(mask)
		c.drawFormat(mask)
		if p := c.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		c.applyMask(mask) // applying a mask twice removes it
	}
	c.applyMask(best)
	c.drawFormat(best)
	c.Mask = best
	return c, nil
}

// dataBits builds the data codewords for a version: the mode, the length,
// the bytes, a terminator, and padding up to the version's capacity.
func dataBits(version int, data []byte) []byte {
	total := levelM[version].dataCodewords()
	out := make([]byte, 0, total)
	var acc uint32
	var n uint
	put := func(value uint32, bits uint) {
		acc = acc<<bits | value
		n += bits
		for n >= 8 {
			out = append(out, byte(acc>>(n-8)))
			n -= 8
		}
	}
	put(0b0100, 4) // byte mode
	put(uint32(len(data)), uint(countBits(version)))
	for _, b := range data {
		put(uint32(b), 8)
	}
	// The terminator is up to four zero bits; then zeros to the next whole
	// codeword. Both are covered by flushing with zeros.
	if len(out) < total {
		put(0, 4)
	}
	if n > 0 {
		put(0, 8-n)
	}
	for pad := byte(0xEC); len(out) < total; pad ^= 0xEC ^ 0x11 {
		out = append(out, pad)
	}
	return out[:total]
}

// interleave splits the data codewords into blocks, adds each block's error
// correction codewords, and returns all of them in the order they are drawn:
// the first codeword of every block, then the second of every block, and so
// on, data first and error correction after.
func interleave(version int, data []byte) []byte {
	b := levelM[version]
	count := b.n1 + b.n2
	dataBlocks := make([][]byte, count)
	ecBlocks := make([][]byte, count)
	gen := generator(b.ec)
	pos := 0
	for i := 0; i < count; i++ {
		size := b.d1
		if i >= b.n1 {
			size++
		}
		dataBlocks[i] = data[pos : pos+size]
		ecBlocks[i] = remainder(dataBlocks[i], gen)
		pos += size
	}
	out := make([]byte, 0, len(data)+count*b.ec)
	for i := 0; i <= b.d1; i++ {
		for _, block := range dataBlocks {
			if i < len(block) {
				out = append(out, block[i])
			}
		}
	}
	for i := 0; i < b.ec; i++ {
		for _, block := range ecBlocks {
			out = append(out, block[i])
		}
	}
	return out
}

// Arithmetic in the field GF(256) that QR codes use, with the polynomial
// x^8 + x^4 + x^3 + x^2 + 1.
var gfExp, gfLog = func() (exp [510]byte, log [256]byte) {
	x := 1
	for i := 0; i < 255; i++ {
		exp[i] = byte(x)
		exp[i+255] = byte(x)
		log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	return exp, log
}()

// gfMul multiplies two field elements.
func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// generator returns the Reed-Solomon generator polynomial of the given
// degree, highest power first, without its leading 1.
func generator(degree int) []byte {
	g := make([]byte, degree)
	g[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		// Multiply g by (x - root).
		for j := 0; j < degree; j++ {
			g[j] = gfMul(g[j], root)
			if j+1 < degree {
				g[j] ^= g[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return g
}

// remainder returns the error correction codewords for data: the remainder
// of dividing it by the generator polynomial.
func remainder(data, gen []byte) []byte {
	rem := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[len(rem)-1] = 0
		for i, g := range gen {
			rem[i] ^= gfMul(g, factor)
		}
	}
	return rem
}

// newCode returns an empty grid for a version.
func newCode(version int) *Code {
	size := version*4 + 17
	c := &Code{Version: version, Size: size, modules: make([][]bool, size), function: make([][]bool, size)}
	for y := range c.modules {
		c.modules[y] = make([]bool, size)
		c.function[y] = make([]bool, size)
	}
	return c
}

// set draws one module of a fixed pattern.
func (c *Code) set(x, y int, dark bool) {
	c.modules[y][x] = dark
	c.function[y][x] = true
}

// drawFunctionPatterns draws everything that is not data: the three finder
// patterns and their separators, the timing lines, the alignment patterns,
// and the places kept for the format and version information.
func (c *Code) drawFunctionPatterns() {
	size := c.Size
	for i := 0; i < size; i++ {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	c.drawFinder(3, 3)
	c.drawFinder(size-4, 3)
	c.drawFinder(3, size-4)

	centres := alignment[c.Version]
	last := len(centres) - 1
	for i, cy := range centres {
		for j, cx := range centres {
			// The three corners with finder patterns have no alignment
			// pattern.
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	// The format is written once a mask is chosen; draw it now so the
	// modules are marked as taken.
	c.drawFormat(0)
	c.drawVersion()
}

// drawFinder draws a finder pattern centred at (cx, cy), with the light
// separator around it.
func (c *Code) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x < 0 || y < 0 || x >= c.Size || y >= c.Size {
				continue
			}
			d := max(abs(dx), abs(dy))
			c.set(x, y, d != 2 && d != 4)
		}
	}
}

// drawFormat writes the two copies of the format information: the error
// correction level and the mask, protected by a BCH code.
func (c *Code) drawFormat(mask int) {
	// Level M is written as 00.
	data := uint32(mask)
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>uint(i)&1 == 1 }
	size := c.Size

	// The first copy runs around the top left finder pattern.
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	// The second copy is split between the other two finder patterns.
	for i := 0; i < 8; i++ {
		c.set(size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, size-15+i, bit(i))
	}
	c.set(8, size-8, true) // always dark
}

// drawVersion writes the two copies of the version number, which codes of
// version 7 and above carry.
func (c *Code) drawVersion() {
	if c.Version < 7 {
		return
	}
	rem := uint32(c.Version)
	for i := 0; i < 12; i++ {
		rem = rem<<1 ^ (rem>>11)*0x1F25
	}
	bits := uint32(c.Version)<<12 | rem
	for i := 0; i < 18; i++ {
		dark := bits>>uint(i)&1 == 1
		a, b := c.Size-11+i%3, i/3
		c.set(a, b, dark)
		c.set(b, a, dark)
	}
}

// drawCodewords places the bits of the codewords in the free modules,
// working up and down in columns two modules wide from the right edge.
func (c *Code) drawCodewords(data []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 { // the vertical timing line
			right = 5
		}
		for vert := 0; vert < c.Size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = c.Size - 1 - vert
				}
				if c.function[y][x] || i >= len(data)*8 {
					continue
				}
				c.modules[y][x] = data[i>>3]>>(7-uint(i&7))&1 == 1
				i++
			}
		}
	}
}

// masked reports whether a mask pattern flips the module at (x, y).
func masked(mask, x, y int) bool {
	switch mask {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	default:
		return ((x+y)%2+x*y%3)%2 == 0
	}
}

// applyMask flips the data modules a mask pattern selects.
func (c *Code) applyMask(mask int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if !c.function[y][x] && masked(mask, x, y) {
				c.modules[y][x] = !c.modules[y][x]
			}
		}
	}
}

// penalty scores how hard the grid is to read, by the four rules of the
// standard. Lower is better.
func (c *Code) penalty() int {
	size := c.Size
	score := 0
	line := make([]bool, size)
	for i := 0; i < size; i++ {
		score += linePenalty(c.modules[i])
		for y := 0; y < size; y++ {
			line[y] = c.modules[y][i]
		}
		score += linePenalty(line)
	}
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			m := c.modules[y][x]
			if m {
				dark++
			}
			// A two by two block of one colour.
			if x+1 < size && y+1 < size && m == c.modules[y][x+1] && m == c.modules[y+1][x] && m == c.modules[y+1][x+1] {
				score += 3
			}
		}
	}
	// How far the share of dark modules is from half, in steps of five
	// percent.
	total := size * size
	score += abs(dark*20-total*10) / total * 10
	return score
}

// finderLike are the two module sequences that look like part of a finder
// pattern and could confuse a reader.
var finderLike = [2][11]bool{
	{true, false, true, true, true, false, true, false, false, false, false},
	{false, false, false, false, true, false, true, true, true, false, true},
}

// linePenalty scores one row or column: runs of five or more modules of one
// colour, and sequences that look like a finder pattern.
func linePenalty(line []bool) int {
	score := 0
	run := 1
	for i := 1; i <= len(line); i++ {
		if i < len(line) && line[i] == line[i-1] {
			run++
			continue
		}
		if run >= 5 {
			score += 3 + run - 5
		}
		run = 1
	}
	for i := 0; i+11 <= len(line); i++ {
		for _, pattern := range finderLike {
			match := true
			for j, want := range pattern {
				if line[i+j] != want {
					match = false
					break
				}
			}
			if match {
				score += 40
			}
		}
	}
	return score
}

// abs returns the absolute value of n.
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Path returns SVG path data that draws the dark modules as filled
// rectangles, one unit per module, moved right and down by quiet units so
// that a light border of that width surrounds the code. The standard asks
// for a border of four. The drawing is Size + 2*quiet units wide and high.
func (c *Code) Path(quiet int) string {
	var b strings.Builder
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if !c.modules[y][x] {
				continue
			}
			start := x
			for x+1 < c.Size && c.modules[y][x+1] {
				x++
			}
			b.WriteByte('M')
			b.WriteString(strconv.Itoa(start + quiet))
			b.WriteByte(' ')
			b.WriteString(strconv.Itoa(y + quiet))
			b.WriteByte('h')
			b.WriteString(strconv.Itoa(x - start + 1))
			b.WriteString("v1h-")
			b.WriteString(strconv.Itoa(x - start + 1))
			b.WriteByte('z')
		}
	}
	return b.String()
}

// String returns the grid as text, one line per row, with '#' for a dark
// module and '.' for a light one.
func (c *Code) String() string {
	var b strings.Builder
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.modules[y][x] {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
