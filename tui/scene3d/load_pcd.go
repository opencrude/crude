package scene3d

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"math"
	"strconv"
)

// pcdField is one named value of a point in a PCD file.
type pcdField struct {
	name        string
	kind        byte // I, U or F
	size, count int
	offset      int // in the bytes of one point
}

type pcdHeader struct {
	fields []pcdField
	points int
	stride int
	data   string
	body   []byte
}

func pcdHeaderOf(data []byte) (pcdHeader, error) {
	bad := func(what string) (pcdHeader, error) {
		return pcdHeader{}, fmt.Errorf("%w: %s", ErrFormat, what)
	}
	h := pcdHeader{points: -1}
	width, height := -1, 1
	for h.data == "" {
		end := bytes.IndexByte(data, '\n')
		if end < 0 || end > 4096 {
			return bad("the PCD header has no DATA line")
		}
		f := fields{data: data[:end]}
		data = data[end+1:]
		key := string(f.next())
		var words []string
		for word := f.next(); word != nil; word = f.next() {
			words = append(words, string(word))
		}
		numbers := make([]int, len(words))
		for i, word := range words {
			numbers[i], _ = strconv.Atoi(word)
		}
		switch key {
		case "FIELDS", "COLUMNS":
			if len(words) > 256 {
				return bad("too many PCD fields")
			}
			for _, name := range words {
				h.fields = append(h.fields, pcdField{name: name, kind: 'F', size: 4, count: 1})
			}
		case "SIZE", "TYPE", "COUNT":
			if len(words) != len(h.fields) {
				return bad("the PCD " + key + " line does not match FIELDS")
			}
			for i := range h.fields {
				switch field := &h.fields[i]; key {
				case "SIZE":
					field.size = numbers[i]
				case "TYPE":
					field.kind = words[i][0]
				default:
					field.count = numbers[i]
				}
			}
		case "WIDTH", "HEIGHT", "POINTS":
			if len(numbers) != 1 || numbers[0] < 0 || numbers[0] > MaxPoints*16 {
				return bad("bad PCD " + key)
			}
			switch key {
			case "WIDTH":
				width = numbers[0]
			case "HEIGHT":
				height = numbers[0]
			default:
				h.points = numbers[0]
			}
		case "DATA":
			if len(words) != 1 {
				return bad("bad PCD DATA line")
			}
			h.data = words[0]
		}
	}
	h.body = data
	if h.points < 0 && width >= 0 {
		h.points = width * height
	}
	if h.points < 0 || len(h.fields) == 0 {
		return bad("the PCD header has no fields or no points")
	}
	if h.points > MaxPoints {
		return h, fmt.Errorf("%w: %d points", ErrTooLarge, h.points)
	}
	for i := range h.fields {
		f := &h.fields[i]
		valid := f.size == 1 || f.size == 2 || f.size == 4 || f.size == 8
		if !valid || f.kind != 'I' && f.kind != 'U' && f.kind != 'F' || f.kind == 'F' && f.size < 4 || f.count < 1 || f.count > 4096 {
			return bad("bad PCD field " + f.name)
		}
		f.offset = h.stride
		h.stride += f.size * f.count
	}
	return h, nil
}

// value reads the field at b.
func (f *pcdField) value(b []byte) float64 {
	order := binary.LittleEndian
	switch {
	case f.kind == 'F' && f.size == 4:
		return float64(math.Float32frombits(order.Uint32(b)))
	case f.kind == 'F':
		return math.Float64frombits(order.Uint64(b))
	}
	var bits uint64
	switch f.size {
	case 1:
		bits = uint64(b[0])
	case 2:
		bits = uint64(order.Uint16(b))
	case 4:
		bits = uint64(order.Uint32(b))
	default:
		bits = order.Uint64(b)
	}
	if f.kind == 'I' {
		unused := 64 - 8*f.size
		return float64(int64(bits<<unused) >> unused)
	}
	return float64(bits)
}

// loadPCD reads a point cloud of the Point Cloud Library: text, binary or
// compressed, with x, y and z and perhaps a color or an intensity.
func loadPCD(data []byte) (*Scene, error) {
	h, err := pcdHeaderOf(data)
	if err != nil {
		return nil, err
	}
	at := map[string]*pcdField{}
	for i := range h.fields {
		at[h.fields[i].name] = &h.fields[i]
	}
	x, y, z := at["x"], at["y"], at["z"]
	if x == nil || y == nil || z == nil {
		return nil, fmt.Errorf("%w: PCD points have no x, y and z", ErrFormat)
	}
	packed := at["rgb"]
	if packed == nil {
		packed = at["rgba"]
	}
	if packed != nil && packed.size != 4 {
		packed = nil
	}
	strength := at["intensity"]
	c := cloud{positions: make([]Vec3, 0, min(h.points, len(h.body)))}

	// add takes one point. read returns a field's number and bits its raw 32 bits.
	add := func(read func(*pcdField) float64, bits func(*pcdField) uint32) {
		c.positions = append(c.positions, Vec3{read(x), read(y), read(z)})
		if packed != nil {
			v := bits(packed)
			c.colors = append(c.colors, color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255})
		} else if strength != nil {
			c.strength = append(c.strength, read(strength))
		}
	}

	switch h.data {
	case "ascii":
		text := fields{data: h.body}
		values := make([]float64, h.stride)
		for range h.points {
			for i := range h.fields {
				f := &h.fields[i]
				for n := range f.count {
					token := text.next()
					v, ok := parseFloat(token)
					if !ok {
						return nil, fmt.Errorf("%w: PCD point %d of %d is not complete", ErrFormat, len(c.positions)+1, h.points)
					}
					if n == 0 {
						values[f.offset] = v
					}
				}
			}
			add(func(f *pcdField) float64 { return values[f.offset] }, func(f *pcdField) uint32 {
				if f.kind == 'F' { // the four color bytes, printed as a number
					return math.Float32bits(float32(values[f.offset]))
				}
				return uint32(int64(clamp(values[f.offset], math.MinInt32, math.MaxUint32)))
			})
		}
	case "binary":
		if h.points > len(h.body)/h.stride {
			return nil, fmt.Errorf("%w: the PCD file ends early", ErrFormat)
		}
		for i := range h.points {
			point := h.body[i*h.stride:]
			add(func(f *pcdField) float64 { return f.value(point[f.offset:]) }, func(f *pcdField) uint32 { return binary.LittleEndian.Uint32(point[f.offset:]) })
		}
	case "binary_compressed":
		if len(h.body) < 8 {
			return nil, fmt.Errorf("%w: the PCD file ends early", ErrFormat)
		}
		packedSize, size := uint64(binary.LittleEndian.Uint32(h.body)), uint64(binary.LittleEndian.Uint32(h.body[4:]))
		if packedSize > uint64(len(h.body)-8) || size != uint64(h.points)*uint64(h.stride) {
			return nil, fmt.Errorf("%w: the PCD file ends early", ErrFormat)
		}
		if size > 1<<30 {
			return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, size)
		}
		plain, ok := unpackLZF(h.body[8:8+packedSize], int(size))
		if !ok {
			return nil, fmt.Errorf("%w: the compressed PCD points are damaged", ErrFormat)
		}
		// Compressed files keep all values of one field together.
		for i := range h.points {
			value := func(f *pcdField) []byte { return plain[f.offset*h.points+i*f.size*f.count:] }
			add(func(f *pcdField) float64 { return f.value(value(f)) }, func(f *pcdField) uint32 { return binary.LittleEndian.Uint32(value(f)) })
		}
	default:
		return nil, fmt.Errorf("%w: PCD data %q", ErrUnsupported, h.data)
	}
	return c.scene()
}

// unpackLZF expands LZF data, the compression of PCD files, to exactly size
// bytes.
func unpackLZF(in []byte, size int) ([]byte, bool) {
	out := make([]byte, 0, min(size, len(in)*264))
	for i := 0; i < len(in); {
		control := int(in[i])
		i++
		if control < 32 { // the next control+1 bytes are plain
			if i+control+1 > len(in) || len(out)+control+1 > size {
				return nil, false
			}
			out = append(out, in[i:i+control+1]...)
			i += control + 1
			continue
		}
		length := control >> 5
		if length == 7 {
			if i >= len(in) {
				return nil, false
			}
			length += int(in[i])
			i++
		}
		if i >= len(in) {
			return nil, false
		}
		from := len(out) - (control&31)<<8 - int(in[i]) - 1
		i++
		if from < 0 || len(out)+length+2 > size {
			return nil, false
		}
		for range length + 2 { // the copy can overlap itself
			out = append(out, out[from])
			from++
		}
	}
	return out, len(out) == size
}
