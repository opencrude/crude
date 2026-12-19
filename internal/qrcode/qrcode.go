// Package qrcode encodes short text as a QR code (ISO/IEC 18004) for a
// terminal or a page to draw. It covers what Crude shows: byte mode, error
// correction levels M and L, versions 1 to 10, up to 213 bytes, enough
// for a pairing address.
package qrcode

import (
	"errors"
	"strings"
)

// MaxBytes is the longest text Encode accepts.
const MaxBytes = 213

const maxVersion = 10

// Error correction and format bits per ISO/IEC 18004 tables 9 and 12.
type level struct {
	format           int
	perBlock, blocks [maxVersion + 1]int
}

var (
	medium = level{0, [maxVersion + 1]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26}, [maxVersion + 1]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5}}
	low    = level{1, [maxVersion + 1]int{0, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18}, [maxVersion + 1]int{0, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4}}
)

// Code is a square of modules. Dark(x, y) is true for a dark module.
type Code struct {
	size     int
	modules  []bool
	function []bool
	version  int
	mask     int
	format   int
}

// Size is the number of modules on each side, without the quiet zone.
func (c *Code) Size() int { return c.size }

// Version is the QR version, 1 to 10.
func (c *Code) Version() int { return c.version }

// Mask is the mask pattern that the encoder chose, 0 to 7.
func (c *Code) Mask() int { return c.mask }

// Dark reports a dark module. Coordinates outside the code are light, so a
// caller draws the quiet zone by reading past the edges.
func (c *Code) Dark(x, y int) bool {
	if x < 0 || y < 0 || x >= c.size || y >= c.size {
		return false
	}
	return c.modules[y*c.size+x]
}

// Encode makes the smallest code that holds text and picks the mask with
// the lowest penalty.
func Encode(text string) (*Code, error) {
	return encode([]byte(text), -1, false)
}

// EncodeCompact uses level L only when that saves a size step on a small
// screen. Leave the full four-module quiet zone intact at either level.
func EncodeCompact(text string) (*Code, error) {
	return encode([]byte(text), -1, true)
}

// encode with mask -1 chooses the mask; tests fix it.
func encode(data []byte, mask int, compact bool) (*Code, error) {
	if len(data) > MaxBytes {
		return nil, errors.New("qrcode: text too long")
	}
	ecc := &medium
	version := 1
	for ; version <= maxVersion; version++ {
		bits := 4 + countBits(version) + 8*len(data)
		if bits <= medium.dataCodewords(version)*8 {
			break
		}
		if compact && bits <= low.dataCodewords(version)*8 {
			ecc = &low
			break
		}
	}
	if version > maxVersion {
		return nil, errors.New("qrcode: text too long")
	}
	bits := bitBuffer{}
	bits.append(0b0100, 4)
	bits.append(uint32(len(data)), countBits(version))
	for _, b := range data {
		bits.append(uint32(b), 8)
	}
	capacity := ecc.dataCodewords(version) * 8
	bits.append(0, min(4, capacity-len(bits)))
	bits.append(0, (8-len(bits)%8)%8)
	for pad := uint32(0xEC); len(bits) < capacity; pad ^= 0xEC ^ 0x11 {
		bits.append(pad, 8)
	}
	codewords := make([]byte, len(bits)/8)
	for i, bit := range bits {
		codewords[i>>3] |= bit << (7 - i&7)
	}
	c := &Code{size: version*4 + 17, version: version, format: ecc.format}
	c.modules = make([]bool, c.size*c.size)
	c.function = make([]bool, c.size*c.size)
	c.drawFunctionPatterns()
	c.drawCodewords(ecc.addECC(codewords, version))
	if mask < 0 {
		best := -1
		for m := range 8 {
			c.applyMask(m)
			c.drawFormat(m)
			if p := c.penalty(); best < 0 || p < best {
				best, mask = p, m
			}
			c.applyMask(m)
		}
	}
	c.mask = mask
	c.applyMask(mask)
	c.drawFormat(mask)
	return c, nil
}

// String draws the code with half blocks, two rows of modules to a line,
// with a quiet zone of border modules. Light modules use full blocks, so the
// result reads correctly as light text on a dark background.
func (c *Code) String(border int) string {
	var b strings.Builder
	for y := -border; y < c.size+border; y += 2 {
		for x := -border; x < c.size+border; x++ {
			// The unused lower half of the final cell is quiet zone too.
			top, bottom := !c.Dark(x, y), !c.Dark(x, y+1)
			switch {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		if y+2 < c.size+border {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// countBits is the width of the byte-mode length field.
func countBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

type bitBuffer []byte

func (b *bitBuffer) append(value uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, byte(value>>i&1))
	}
}

func rawDataModules(version int) int {
	result := (16*version+128)*version + 64
	if version >= 2 {
		align := version/7 + 2
		result -= (25*align-10)*align - 55
		if version >= 7 {
			result -= 36
		}
	}
	return result
}

func (e *level) dataCodewords(version int) int {
	return rawDataModules(version)/8 - e.perBlock[version]*e.blocks[version]
}

// addECC splits data into blocks, adds Reed-Solomon codewords to each, and
// interleaves the result.
func (e *level) addECC(data []byte, version int) []byte {
	blocks, eccLen := e.blocks[version], e.perBlock[version]
	raw := rawDataModules(version) / 8
	short := blocks - raw%blocks
	shortLen := raw / blocks
	divisor := rsDivisor(eccLen)
	all := make([][]byte, 0, blocks)
	k := 0
	for i := range blocks {
		n := shortLen - eccLen
		if i >= short {
			n++
		}
		block := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(block, divisor)
		if i < short {
			block = append(block, 0)
		}
		all = append(all, append(block, ecc...))
	}
	out := make([]byte, 0, raw)
	for i := range all[0] {
		for j, block := range all {
			if i != shortLen-eccLen || j >= short {
				out = append(out, block[i])
			}
		}
	}
	return out
}

func gfMul(x, y byte) byte {
	var z byte
	for i := 7; i >= 0; i-- {
		z = z<<1 ^ (z>>7)*0x1D
		z ^= (y >> i & 1) * x
	}
	return z
}

func rsDivisor(degree int) []byte {
	result := make([]byte, degree)
	result[degree-1] = 1
	root := byte(1)
	for range degree {
		for j := range result {
			result[j] = gfMul(result[j], root)
			if j+1 < len(result) {
				result[j] ^= result[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return result
}

func rsRemainder(data, divisor []byte) []byte {
	result := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ result[0]
		copy(result, result[1:])
		result[len(result)-1] = 0
		for i, coef := range divisor {
			result[i] ^= gfMul(coef, factor)
		}
	}
	return result
}

func (c *Code) set(x, y int, dark bool) {
	c.modules[y*c.size+x] = dark
	c.function[y*c.size+x] = true
}

func (c *Code) drawFunctionPatterns() {
	for i := range c.size {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	c.drawFinder(3, 3)
	c.drawFinder(c.size-4, 3)
	c.drawFinder(3, c.size-4)
	positions := c.alignmentPositions()
	last := len(positions) - 1
	for i, x := range positions {
		for j, y := range positions {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(x+dx, y+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormat(0)
	if c.version >= 7 {
		rem := c.version
		for range 12 {
			rem = rem<<1 ^ (rem>>11)*0x1F25
		}
		bits := c.version<<12 | rem
		for i := range 18 {
			dark := bits>>i&1 == 1
			a, b := c.size-11+i%3, i/3
			c.set(a, b, dark)
			c.set(b, a, dark)
		}
	}
}

func (c *Code) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x >= 0 && x < c.size && y >= 0 && y < c.size {
				d := max(abs(dx), abs(dy))
				c.set(x, y, d != 2 && d != 4)
			}
		}
	}
}

func (c *Code) alignmentPositions() []int {
	if c.version == 1 {
		return nil
	}
	n := c.version/7 + 2
	step := (c.version*4 + n*2 + 1) / (n*2 - 2) * 2
	out := make([]int, n)
	out[0] = 6
	for i, pos := n-1, c.size-7; i >= 1; i, pos = i-1, pos-step {
		out[i] = pos
	}
	return out
}

// drawFormat writes the format information for the correction level and mask.
func (c *Code) drawFormat(mask int) {
	data := c.format<<3 | mask
	rem := data
	for range 10 {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := range 6 {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := range 8 {
		c.set(c.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.size-15+i, bit(i))
	}
	c.set(8, c.size-8, true)
}

func (c *Code) drawCodewords(data []byte) {
	i := 0
	for right := c.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := range c.size {
			for j := range 2 {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = c.size - 1 - vert
				}
				if !c.function[y*c.size+x] && i < len(data)*8 {
					c.modules[y*c.size+x] = data[i>>3]>>(7-i&7)&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(mask int) {
	for y := range c.size {
		for x := range c.size {
			var invert bool
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (x/3+y/2)%2 == 0
			case 5:
				invert = x*y%2+x*y%3 == 0
			case 6:
				invert = (x*y%2+x*y%3)%2 == 0
			default:
				invert = ((x+y)%2+x*y%3)%2 == 0
			}
			if invert && !c.function[y*c.size+x] {
				c.modules[y*c.size+x] = !c.modules[y*c.size+x]
			}
		}
	}
}

// penalty scores a masked code by the four rules of ISO/IEC 18004 7.8.3.
func (c *Code) penalty() int {
	total := 0
	line := func(get func(int) bool) {
		run, prev := 0, false
		for i := range c.size {
			if v := get(i); i > 0 && v == prev {
				run++
				if run == 5 {
					total += 3
				} else if run > 5 {
					total++
				}
			} else {
				run, prev = 1, v
			}
		}
		// A finder-like 1:1:3:1:1 run with four light modules on a side.
		for i := 0; i+11 <= c.size+4; i++ {
			match := func(pattern string) bool {
				for k, p := range pattern {
					idx := i + k - 4
					dark := idx >= 0 && idx < c.size && get(idx)
					if dark != (p == '1') {
						return false
					}
				}
				return true
			}
			if match("10111010000") || match("00001011101") {
				total += 40
			}
		}
	}
	for y := range c.size {
		line(func(x int) bool { return c.Dark(x, y) })
	}
	for x := range c.size {
		line(func(y int) bool { return c.Dark(x, y) })
	}
	dark := 0
	for y := range c.size {
		for x := range c.size {
			v := c.Dark(x, y)
			if v {
				dark++
			}
			if x+1 < c.size && y+1 < c.size && v == c.Dark(x+1, y) && v == c.Dark(x, y+1) && v == c.Dark(x+1, y+1) {
				total += 3
			}
		}
	}
	all := c.size * c.size
	k := (abs(dark*20-all*10) + all - 1) / all
	total += max(0, k-1) * 10
	return total
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
