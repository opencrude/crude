package scene3d

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"math"
)

// pointColor is the color of a point cloud that has none.
var pointColor = color.RGBA{R: 230, G: 230, B: 230, A: 255}

// cloud collects the points of one file. A point has a color, or a strength
// such as the return of a laser scanner, which shows as a gray level.
type cloud struct {
	count     counter
	positions []Vec3
	colors    []color.RGBA
	strength  []float64
}

// scene returns the points. A point that is not finite is a hole in a scan.
func (c *cloud) scene() (*Scene, error) {
	if len(c.colors) == 0 && len(c.strength) == len(c.positions) {
		low, high := math.Inf(1), math.Inf(-1)
		for i, v := range c.strength {
			if c.positions[i].Finite() && !math.IsNaN(v) && !math.IsInf(v, 0) {
				low, high = min(low, v), max(high, v)
			}
		}
		if high > low {
			c.colors = make([]color.RGBA, len(c.positions))
			for i, v := range c.strength {
				level := uint8(40)
				if v >= low && v <= high {
					level += uint8((v - low) / (high - low) * 215)
				}
				c.colors[i] = color.RGBA{R: level, G: level, B: level, A: 255}
			}
		}
	}
	if len(c.colors) != len(c.positions) {
		c.colors = nil
	}
	kept := 0
	for i, p := range c.positions {
		if !p.Finite() {
			continue
		}
		c.positions[kept] = p
		if c.colors != nil {
			c.colors[kept] = c.colors[i]
		}
		kept++
	}
	if kept == 0 {
		return nil, ErrEmpty
	}
	set := &PointSet{Positions: c.positions[:kept], Color: pointColor, Size: 2}
	if c.colors != nil {
		set.Colors = c.colors[:kept]
	}
	return finish(&Scene{Points: []*PointSet{set}, Up: Vec3{Z: 1}})
}

// loadXYZ reads one point on each line: x, y and z, then perhaps a strength,
// a color or a normal. It covers XYZ, XYZRGB and PTS files. A line of an XYZ
// file for molecules starts with the name of an atom.
func loadXYZ(data []byte) (*Scene, error) {
	var c cloud
	var values [7]float64
	columns, lineNo, bad := 0, 0, 0
	colors := newColorColumns()
	for line := range bytes.SplitSeq(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), []byte("\n")) {
		lineNo++
		if i := bytes.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if bytes.HasPrefix(line, []byte("//")) {
			continue
		}
		n, first := 0, true
		f := separated{data: line}
		for token := f.next(); token != nil && n < len(values); token = f.next() {
			v, ok := parseFloat(token)
			if !ok {
				if first {
					first = false
					continue // the name of an atom, or a heading
				}
				n = 0
				break
			}
			first = false
			values[n] = v
			n++
		}
		if n < 3 {
			// A count, a heading or a comment comes before the points.
			if n == 0 && len(bytes.TrimSpace(line)) > 0 && len(c.positions) > 0 {
				bad++
			}
			continue
		}
		if columns == 0 {
			columns = n
		}
		if err := c.count.addPoints(1); err != nil {
			return nil, err
		}
		c.positions = append(c.positions, Vec3{values[0], values[1], values[2]})
		if columns == 4 || columns == 7 {
			c.strength = append(c.strength, values[3])
		}
		if columns >= 6 && n >= columns {
			colors.add(values[columns-3 : columns])
		}
	}
	if len(c.positions) == 0 || bad > len(c.positions) {
		return nil, fmt.Errorf("%w: no line of %d has x, y and z", ErrFormat, lineNo)
	}
	c.colors = colors.result(len(c.positions))
	return c.scene()
}

// separated splits a line at spaces, tabs, commas and semicolons.
type separated struct {
	data []byte
	pos  int
}

func (s *separated) next() []byte {
	split := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == ',' || c == ';' }
	for s.pos < len(s.data) && split(s.data[s.pos]) {
		s.pos++
	}
	start := s.pos
	for s.pos < len(s.data) && !split(s.data[s.pos]) {
		s.pos++
	}
	if start == s.pos {
		return nil
	}
	return s.data[start:s.pos]
}

// colorColumns decides what three more numbers on each line mean. Levels up to
// 255 or 1 are a color. A negative number makes them the direction of a surface.
type colorColumns struct {
	values []float32
	top    float64
	normal bool
}

func newColorColumns() *colorColumns { return &colorColumns{} }

func (c *colorColumns) add(rgb []float64) {
	for _, v := range rgb {
		c.normal = c.normal || v < 0 || v > 255 || math.IsNaN(v)
		c.top = max(c.top, v)
		c.values = append(c.values, float32(v))
	}
}

func (c *colorColumns) result(points int) []color.RGBA {
	if c.normal || c.top == 0 || len(c.values) != points*3 {
		return nil
	}
	scale := float32(1)
	if c.top <= 1 {
		scale = 255
	}
	colors := make([]color.RGBA, points)
	for i := range colors {
		v := c.values[i*3:]
		colors[i] = color.RGBA{R: uint8(v[0] * scale), G: uint8(v[1] * scale), B: uint8(v[2] * scale), A: 255}
	}
	return colors
}

// loadLAS reads the points of a laser scan in LAS 1.0 to 1.4 form.
func loadLAS(data []byte) (*Scene, error) {
	const header = 227 // of LAS 1.0 to 1.2, the shortest
	if len(data) < header || !bytes.HasPrefix(data, []byte("LASF")) {
		return nil, fmt.Errorf("%w: the LAS header is missing", ErrFormat)
	}
	u16, u32 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32
	f64 := func(at int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(data[at:])) }
	format, size := data[104], int(u16(data[105:]))
	if format&0xc0 != 0 {
		return nil, fmt.Errorf("%w: compressed LAZ points", ErrUnsupported)
	}
	start, points := uint64(u32(data[96:])), uint64(u32(data[107:]))
	if data[25] >= 4 && points == 0 && len(data) >= 255 {
		points = binary.LittleEndian.Uint64(data[247:])
	}
	colorAt, known := map[byte]int{0: 0, 1: 0, 2: 20, 3: 28, 4: 0, 5: 28, 6: 0, 7: 30, 8: 30, 9: 0, 10: 30}[format]
	if !known {
		return nil, fmt.Errorf("%w: LAS point format %d", ErrUnsupported, format)
	}
	if size < 20 || colorAt > 0 && size < colorAt+6 || start < header || start > uint64(len(data)) || points > (uint64(len(data))-start)/uint64(size) {
		return nil, fmt.Errorf("%w: the LAS file ends early", ErrFormat)
	}
	if points > MaxPoints {
		return nil, fmt.Errorf("%w: %d points", ErrTooLarge, points)
	}
	scale, offset := Vec3{f64(131), f64(139), f64(147)}, Vec3{f64(155), f64(163), f64(171)}
	n := int(points)
	c := cloud{positions: make([]Vec3, n), strength: make([]float64, n)}
	records := data[start:]
	top := uint16(0)
	for i := range n {
		r := records[i*size:]
		c.positions[i] = Vec3{float64(int32(u32(r))), float64(int32(u32(r[4:]))), float64(int32(u32(r[8:])))}.Mul(scale).Add(offset)
		c.strength[i] = float64(u16(r[12:]))
		if colorAt > 0 {
			top = max(top, u16(r[colorAt:]), u16(r[colorAt+2:]), u16(r[colorAt+4:]))
		}
	}
	if top > 0 {
		// The format has 16 bits for a color; many programs write only 8.
		shift := 8
		if top <= 255 {
			shift = 0
		}
		c.colors = make([]color.RGBA, n)
		for i := range n {
			r := records[i*size+colorAt:]
			c.colors[i] = color.RGBA{R: uint8(u16(r) >> shift), G: uint8(u16(r[2:]) >> shift), B: uint8(u16(r[4:]) >> shift), A: 255}
		}
	}
	return c.scene()
}
