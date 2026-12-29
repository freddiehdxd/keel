package qr

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// update rewrites the golden files from the encoder's current output. After
// using it, every file must be read back by an independent decoder before it
// is committed; see TestGoldenMatrices.
var update = flag.Bool("update", false, "rewrite the golden matrices in testdata")

// golden lists the payloads whose matrices are kept in testdata. Each one
// was drawn as an image and read back with OpenCV's QRCodeDetector, which
// returned exactly the payload, before the file was committed. The files
// therefore pin the encoder to output a real reader accepts.
var golden = []struct {
	name    string
	version int
	payload string
}{
	{"v1-hello", 1, "HELLO"},
	{"v2-url", 2, "https://example.com/a"},
	{"v4-otpauth-short", 4, "otpauth://totp/Keel:a@b.co?secret=JBSWY3DPEHPK3PXP&issuer=Keel"},
	{"v7-otpauth", 7, "otpauth://totp/Example%20Site:person@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Example%20Site"},
	{"v8-otpauth-full", 8, "otpauth://totp/Example%20Site:person.with.a.long.name@mail.example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Example%20Site&algorithm=SHA1"},
	{"v10-otpauth-long", 10, "otpauth://totp/A%20Site%20With%20A%20Long%20Name:someone.with.a.very.long.address@a-long-subdomain.example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=A%20Site%20With%20A%20Long%20Name&algorithm=SHA1"},
	{"v13-long", 13, strings.Repeat("otpauth://totp/Keel:someone@example.com?secret=ABCDEFGH&", 5) + "issuer=Keel&algorithm=SHA1&digits=6&period=30"},
	{"v15-full", 15, strings.Repeat("The quick brown fox jumps over the lazy dog. ", 9) + "1234567"},
}

func TestGoldenMatrices(t *testing.T) {
	for _, g := range golden {
		t.Run(g.name, func(t *testing.T) {
			c, err := Encode([]byte(g.payload))
			if err != nil {
				t.Fatal(err)
			}
			if c.Version != g.version {
				t.Fatalf("version = %d, want %d (payload is %d bytes)", c.Version, g.version, len(g.payload))
			}
			// The first line is the payload, so the file can be checked by a
			// decoder that knows nothing about this package.
			got := g.payload + "\n" + c.String()
			path := filepath.Join("testdata", g.name+".txt")
			if *update {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
				t.Fatalf("the matrix for %q changed. It was verified with a real decoder; verify the new one the same way before updating testdata.\n%s", g.name, c.String())
			}
		})
	}
}

func TestCapacityMatchesTheStandard(t *testing.T) {
	// Byte capacity at level M, from ISO/IEC 18004 table 7.
	want := []int{0, 14, 26, 42, 62, 84, 106, 122, 152, 180, 213, 251, 287, 331, 362, 412}
	for v := 1; v <= maxVersion; v++ {
		if got := capacity(v); got != want[v] {
			t.Errorf("version %d holds %d bytes, want %d", v, got, want[v])
		}
	}
	if capacity(maxVersion) != MaxBytes {
		t.Errorf("MaxBytes = %d, but the largest version holds %d", MaxBytes, capacity(maxVersion))
	}
}

// The number of modules left over once the fixed patterns are drawn must be
// exactly the version's codewords, plus the few spare bits the standard
// lists. This catches a wrong block table and a wrong alignment table.
func TestFreeModulesMatchTheCodewordCount(t *testing.T) {
	spare := []int{0, 0, 7, 7, 7, 7, 7, 0, 0, 0, 0, 0, 0, 0, 3, 3}
	for v := 1; v <= maxVersion; v++ {
		c := newCode(v)
		c.drawFunctionPatterns()
		free := 0
		for y := range c.function {
			for x := range c.function[y] {
				if !c.function[y][x] {
					free++
				}
			}
		}
		b := levelM[v]
		codewords := b.dataCodewords() + (b.n1+b.n2)*b.ec
		if free != codewords*8+spare[v] {
			t.Errorf("version %d: %d free modules, want %d codewords and %d spare bits (%d)", v, free, codewords, spare[v], codewords*8+spare[v])
		}
	}
}

func TestFixedPatterns(t *testing.T) {
	for _, n := range []int{1, 40, 150, 300, 412} {
		c, err := Encode(bytes.Repeat([]byte("k"), n))
		if err != nil {
			t.Fatal(err)
		}
		if c.Size != c.Version*4+17 {
			t.Fatalf("version %d has size %d", c.Version, c.Size)
		}
		finder := []string{
			"#######",
			"#.....#",
			"#.###.#",
			"#.###.#",
			"#.###.#",
			"#.....#",
			"#######",
		}
		for _, corner := range [][2]int{{0, 0}, {c.Size - 7, 0}, {0, c.Size - 7}} {
			for dy, row := range finder {
				for dx, ch := range row {
					if c.Dark(corner[0]+dx, corner[1]+dy) != (ch == '#') {
						t.Fatalf("%d bytes: the finder pattern at %v is wrong\n%s", n, corner, c)
					}
				}
			}
		}
		// The separators next to the top left finder are light.
		for i := 0; i < 8; i++ {
			if c.Dark(7, i) || c.Dark(i, 7) {
				t.Fatalf("%d bytes: the separator is not light", n)
			}
		}
		// Timing lines alternate, starting dark.
		for i := 8; i < c.Size-8; i++ {
			if c.Dark(i, 6) != (i%2 == 0) || c.Dark(6, i) != (i%2 == 0) {
				t.Fatalf("%d bytes: the timing line is wrong at %d", n, i)
			}
		}
		if !c.Dark(8, c.Size-8) {
			t.Fatalf("%d bytes: the dark module is missing", n)
		}
		if c.Dark(-1, 0) || c.Dark(0, c.Size) {
			t.Fatal("a module outside the grid is dark")
		}
	}
}

// formatWords are the 15-bit format words for level M and masks 0 to 7, from
// ISO/IEC 18004 annex C.
var formatWords = []string{
	"101010000010010",
	"101000100100101",
	"101111001111100",
	"101101101001011",
	"100010111111001",
	"100000011001110",
	"100111110010111",
	"100101010100000",
}

// versionWords are the 18-bit version words for versions 7 to 15, from
// ISO/IEC 18004 annex D.
var versionWords = map[int]uint32{7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3, 11: 0x0BBF6, 12: 0x0C762, 13: 0x0D847, 14: 0x0E60D, 15: 0x0F928}

// readFormat reads both copies of the format word.
func readFormat(c *Code) (first, second string) {
	bit := func(x, y int) byte {
		if c.Dark(x, y) {
			return '1'
		}
		return '0'
	}
	a := make([]byte, 15)
	b := make([]byte, 15)
	// Bit 14 is written first in the word; position i holds bit i.
	at := func(i int) (x, y int) {
		switch {
		case i <= 5:
			return 8, i
		case i == 6:
			return 8, 7
		case i == 7:
			return 8, 8
		case i == 8:
			return 7, 8
		}
		return 14 - i, 8
	}
	for i := 0; i < 15; i++ {
		x, y := at(i)
		a[14-i] = bit(x, y)
		if i < 8 {
			b[14-i] = bit(c.Size-1-i, 8)
		} else {
			b[14-i] = bit(8, c.Size-15+i)
		}
	}
	return string(a), string(b)
}

func TestFormatAndVersionWords(t *testing.T) {
	seen := map[int]bool{}
	for n := 0; n <= MaxBytes; n += 7 {
		c, err := Encode(bytes.Repeat([]byte{byte(n)}, n))
		if err != nil {
			t.Fatal(err)
		}
		first, second := readFormat(c)
		if first != formatWords[c.Mask] || second != formatWords[c.Mask] {
			t.Fatalf("%d bytes, mask %d: format words %s and %s, want %s", n, c.Mask, first, second, formatWords[c.Mask])
		}
		seen[c.Mask] = true
		if c.Version >= 7 {
			var a, b uint32
			for i := 17; i >= 0; i-- {
				a <<= 1
				b <<= 1
				if c.Dark(c.Size-11+i%3, i/3) {
					a |= 1
				}
				if c.Dark(i/3, c.Size-11+i%3) {
					b |= 1
				}
			}
			if a != versionWords[c.Version] || b != versionWords[c.Version] {
				t.Fatalf("version %d: version words %05X and %05X, want %05X", c.Version, a, b, versionWords[c.Version])
			}
		}
	}
	if len(seen) < 3 {
		t.Fatalf("only masks %v were ever chosen; mask selection looks broken", seen)
	}
}

// decode reads a code back the way a scanner does once it has the grid:
// format word, mask, codewords, error correction check, payload. It is
// written separately from the encoder on purpose.
func decode(t *testing.T, c *Code) []byte {
	t.Helper()
	size := c.Size
	version := (size - 17) / 4
	if size != version*4+17 || version < 1 || version > maxVersion {
		t.Fatalf("size %d is not a version this package draws", size)
	}
	word, _ := readFormat(c)
	mask := -1
	for m, w := range formatWords {
		if w == word {
			mask = m
		}
	}
	if mask < 0 {
		t.Fatalf("format word %s is not one for level M", word)
	}

	// Which modules carry data: everything outside the fixed patterns.
	fixed := func(x, y int) bool {
		if x == 6 || y == 6 {
			return true
		}
		if (x <= 8 && y <= 8) || (x >= size-8 && y <= 8) || (x <= 8 && y >= size-8) {
			return true
		}
		if version >= 7 && ((x >= size-11 && y <= 5) || (x <= 5 && y >= size-11)) {
			return true
		}
		centres := alignment[version]
		for i, cy := range centres {
			for j, cx := range centres {
				corner := (i == 0 && j == 0) || (i == 0 && j == len(centres)-1) || (i == len(centres)-1 && j == 0)
				if !corner && x >= cx-2 && x <= cx+2 && y >= cy-2 && y <= cy+2 {
					return true
				}
			}
		}
		return false
	}
	flip := func(x, y int) bool {
		switch mask {
		case 0:
			return (y+x)%2 == 0
		case 1:
			return y%2 == 0
		case 2:
			return x%3 == 0
		case 3:
			return (y+x)%3 == 0
		case 4:
			return (y/2+x/3)%2 == 0
		case 5:
			return (y*x)%2+(y*x)%3 == 0
		case 6:
			return ((y*x)%2+(y*x)%3)%2 == 0
		}
		return ((y+x)%2+(y*x)%3)%2 == 0
	}

	var bits []bool
	up := true
	for col := size - 1; col > 0; col -= 2 {
		if col == 6 {
			col--
		}
		for step := 0; step < size; step++ {
			y := step
			if up {
				y = size - 1 - step
			}
			for _, x := range []int{col, col - 1} {
				if !fixed(x, y) {
					bits = append(bits, c.Dark(x, y) != flip(x, y))
				}
			}
		}
		up = !up
	}
	codewords := make([]byte, len(bits)/8)
	for i := range codewords {
		for j := 0; j < 8; j++ {
			codewords[i] <<= 1
			if bits[i*8+j] {
				codewords[i] |= 1
			}
		}
	}

	b := levelM[version]
	count := b.n1 + b.n2
	if len(codewords) != b.dataCodewords()+count*b.ec {
		t.Fatalf("version %d: read %d codewords, want %d", version, len(codewords), b.dataCodewords()+count*b.ec)
	}
	blockData := make([][]byte, count)
	pos := 0
	for i := 0; i <= b.d1; i++ {
		for k := 0; k < count; k++ {
			length := b.d1
			if k >= b.n1 {
				length++
			}
			if i < length {
				blockData[k] = append(blockData[k], codewords[pos])
				pos++
			}
		}
	}
	blockEC := make([][]byte, count)
	for i := 0; i < b.ec; i++ {
		for k := 0; k < count; k++ {
			blockEC[k] = append(blockEC[k], codewords[pos])
			pos++
		}
	}
	var data []byte
	for k := 0; k < count; k++ {
		// A valid Reed-Solomon block is zero at the first ec powers of 2.
		block := append(append([]byte{}, blockData[k]...), blockEC[k]...)
		for root := 0; root < b.ec; root++ {
			var sum byte
			for _, cw := range block {
				sum = gfMul(sum, gfExp[root]) ^ cw
			}
			if sum != 0 {
				t.Fatalf("version %d block %d: the error correction does not check out at root %d", version, k, root)
			}
		}
		data = append(data, blockData[k]...)
	}

	// Parse the bit stream.
	read := func(offset, n int) int {
		v := 0
		for i := 0; i < n; i++ {
			v = v<<1 | int(data[(offset+i)/8]>>(7-uint((offset+i)%8))&1)
		}
		return v
	}
	if mode := read(0, 4); mode != 4 {
		t.Fatalf("mode = %04b, want byte mode", mode)
	}
	lengthBits := 8
	if version >= 10 {
		lengthBits = 16
	}
	n := read(4, lengthBits)
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(read(4+lengthBits+8*i, 8))
	}
	// What follows is a terminator and then the two padding bytes in turn.
	end := 4 + lengthBits + 8*n
	if end+4 <= len(data)*8 && read(end, 4) != 0 {
		t.Fatal("no terminator after the data")
	}
	for i, at := 0, (end+4+7)/8; at < len(data); i, at = i+1, at+1 {
		if want := []byte{0xEC, 0x11}[i%2]; data[at] != want {
			t.Fatalf("padding byte %d is %02X, want %02X", i, data[at], want)
		}
	}
	return out
}

func TestEveryLengthReadsBack(t *testing.T) {
	for n := 0; n <= MaxBytes; n++ {
		payload := make([]byte, n)
		for i := range payload {
			payload[i] = byte(i*31 + n)
		}
		c, err := Encode(payload)
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if n > 0 && c.Version > 1 && n <= capacity(c.Version-1) {
			t.Fatalf("%d bytes got version %d, but fits version %d", n, c.Version, c.Version-1)
		}
		if got := decode(t, c); !bytes.Equal(got, payload) {
			t.Fatalf("%d bytes did not read back", n)
		}
	}
}

func TestTooLong(t *testing.T) {
	if _, err := Encode(make([]byte, MaxBytes+1)); err != ErrTooLong {
		t.Fatalf("a text one byte too long: %v", err)
	}
}

// The path must fill exactly the dark modules, moved by the quiet zone.
func TestPathDrawsExactlyTheDarkModules(t *testing.T) {
	c, err := Encode([]byte("otpauth://totp/Keel:a@b.co?secret=JBSWY3DPEHPK3PXP&issuer=Keel"))
	if err != nil {
		t.Fatal(err)
	}
	const quiet = 4
	path := c.Path(quiet)
	for _, r := range path {
		if !strings.ContainsRune("Mhvz0123456789 -", r) {
			t.Fatalf("unexpected character %q in the path", r)
		}
	}
	total := c.Size + 2*quiet
	drawn := make([][]bool, total)
	for i := range drawn {
		drawn[i] = make([]bool, total)
	}
	for _, part := range strings.Split(strings.TrimSuffix(path, "z"), "z") {
		var x, y, w, back int
		if _, err := fmt.Sscanf(part, "M%d %dh%dv1h-%d", &x, &y, &w, &back); err != nil || w != back || w < 1 {
			t.Fatalf("path part %q: %v", part, err)
		}
		for i := 0; i < w; i++ {
			if drawn[y][x+i] {
				t.Fatalf("module %d,%d is drawn twice", x+i, y)
			}
			drawn[y][x+i] = true
		}
	}
	for y := 0; y < total; y++ {
		for x := 0; x < total; x++ {
			if drawn[y][x] != c.Dark(x-quiet, y-quiet) {
				t.Fatalf("module %d,%d: drawn %v, dark %v", x, y, drawn[y][x], c.Dark(x-quiet, y-quiet))
			}
		}
	}
	if c.Path(0) == path {
		t.Fatal("the quiet zone does not move the path")
	}
}

func TestStringShape(t *testing.T) {
	c, err := Encode([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(c.String(), "\n"), "\n")
	if len(lines) != 21 {
		t.Fatalf("%d lines, want 21", len(lines))
	}
	for i, line := range lines {
		if len(line) != 21 || strings.Trim(line, "#.") != "" {
			t.Fatalf("line %d is %s", i, strconv.Quote(line))
		}
	}
}
