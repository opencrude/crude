package scene3d

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"math"
	"strconv"
)

type plyType uint8

const (
	plyInvalid plyType = iota
	plyInt8
	plyUint8
	plyInt16
	plyUint16
	plyInt32
	plyUint32
	plyFloat32
	plyFloat64
)

func plyTypeNamed(name string) plyType {
	switch name {
	case "char", "int8":
		return plyInt8
	case "uchar", "uint8":
		return plyUint8
	case "short", "int16":
		return plyInt16
	case "ushort", "uint16":
		return plyUint16
	case "int", "int32":
		return plyInt32
	case "uint", "uint32":
		return plyUint32
	case "float", "float32":
		return plyFloat32
	case "double", "float64":
		return plyFloat64
	}
	return plyInvalid
}

func (t plyType) size() int {
	switch t {
	case plyInt8, plyUint8:
		return 1
	case plyInt16, plyUint16:
		return 2
	case plyInt32, plyUint32, plyFloat32:
		return 4
	case plyFloat64:
		return 8
	}
	return 0
}

type plyProperty struct {
	name      string
	typ       plyType
	list      bool
	countType plyType
}

type plyElement struct {
	name  string
	count int
	props []plyProperty
}

// minBytes is the smallest binary size of one record.
func (e *plyElement) minBytes() int {
	n := 0
	for _, p := range e.props {
		if p.list {
			n += p.countType.size()
		} else {
			n += p.typ.size()
		}
	}
	return n
}

type plyFormat uint8

const (
	plyASCII plyFormat = iota
	plyLittle
	plyBig
)

// plyReader reads scalar values from the body of a PLY file.
type plyReader struct {
	format plyFormat
	data   []byte
	pos    int
	text   fields
}

func (r *plyReader) value(t plyType) (float64, error) {
	if r.format == plyASCII {
		tok := r.text.next()
		v, ok := parseFloat(tok)
		if !ok {
			return 0, fmt.Errorf("%w: line %d: bad PLY value %q", ErrFormat, r.text.line+1, tok)
		}
		return v, nil
	}
	n := t.size()
	if r.pos+n > len(r.data) {
		return 0, fmt.Errorf("%w: the PLY file ends early", ErrFormat)
	}
	b := r.data[r.pos : r.pos+n]
	r.pos += n
	var order binary.ByteOrder = binary.LittleEndian
	if r.format == plyBig {
		order = binary.BigEndian
	}
	switch t {
	case plyInt8:
		return float64(int8(b[0])), nil
	case plyUint8:
		return float64(b[0]), nil
	case plyInt16:
		return float64(int16(order.Uint16(b))), nil
	case plyUint16:
		return float64(order.Uint16(b)), nil
	case plyInt32:
		return float64(int32(order.Uint32(b))), nil
	case plyUint32:
		return float64(order.Uint32(b)), nil
	case plyFloat32:
		return float64(math.Float32frombits(order.Uint32(b))), nil
	default:
		return math.Float64frombits(order.Uint64(b)), nil
	}
}

// remaining is a bound on how many more values the body can hold.
func (r *plyReader) remaining() int {
	if r.format == plyASCII {
		return (len(r.text.data) - r.text.pos + 1) / 2
	}
	return len(r.data) - r.pos
}

// LoadPLY reads a PLY file in ASCII, binary little-endian or binary
// big-endian form: vertex x, y, z with optional red, green and blue, and
// faces as vertex_indices lists. Other elements are read and ignored.
func LoadPLY(data []byte) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return loadPLY(data)
}

func loadPLY(data []byte) (*Scene, error) {
	elements, format, body, err := plyHeader(data)
	if err != nil {
		return nil, err
	}
	r := &plyReader{format: format, data: body, text: fields{data: body}}
	m := &Mesh{}
	var count counter
	var corners []uint32
	for ei := range elements {
		e := &elements[ei]
		need := e.minBytes()
		if format == plyASCII {
			need = len(e.props)
		}
		if e.count > 0 && (need == 0 || e.count > r.remaining()/need) {
			return nil, fmt.Errorf("%w: the PLY element %q needs more data than the file holds", ErrFormat, e.name)
		}
		switch e.name {
		case "vertex":
			if err := count.addVertices(e.count); err != nil {
				return nil, err
			}
			if err := plyVertices(r, e, m); err != nil {
				return nil, err
			}
		case "face":
			for range e.count {
				for _, p := range e.props {
					if !p.list {
						if _, err := r.value(p.typ); err != nil {
							return nil, err
						}
						continue
					}
					n, err := r.value(p.countType)
					if err != nil {
						return nil, err
					}
					if n < 0 || n > float64(r.remaining()) || n != math.Trunc(n) {
						return nil, fmt.Errorf("%w: a PLY list has a bad length", ErrFormat)
					}
					corners = corners[:0]
					for range int(n) {
						v, err := r.value(p.typ)
						if err != nil {
							return nil, err
						}
						if v < 0 || v >= float64(len(m.Positions)) || v != math.Trunc(v) {
							if p.name == "vertex_indices" || p.name == "vertex_index" {
								return nil, fmt.Errorf("%w: a PLY face names vertex %v, which does not exist", ErrFormat, v)
							}
							continue
						}
						corners = append(corners, uint32(v))
					}
					if p.name == "vertex_indices" || p.name == "vertex_index" {
						if err := fan(m, corners, &count); err != nil {
							return nil, err
						}
					}
				}
			}
		default:
			if err := plySkip(r, e); err != nil {
				return nil, err
			}
		}
	}
	s := &Scene{Up: Vec3{Y: 1}}
	if len(m.Triangles) > 0 {
		s.Meshes = append(s.Meshes, m)
	} else if len(m.Positions) > 0 {
		// A point cloud.
		s.Points = append(s.Points, &PointSet{Positions: m.Positions, Colors: m.VertexColors,
			Color: color.RGBA{R: 230, G: 230, B: 230, A: 255}, Size: 2})
	}
	return finish(s)
}

func plyHeader(data []byte) ([]plyElement, plyFormat, []byte, error) {
	end := bytes.Index(data, []byte("end_header"))
	if !bytes.HasPrefix(data, []byte("ply")) || end < 0 {
		return nil, 0, nil, fmt.Errorf("%w: the PLY header is missing", ErrFormat)
	}
	bodyStart := end + len("end_header")
	if bodyStart < len(data) && data[bodyStart] == '\r' {
		bodyStart++
	}
	if bodyStart < len(data) && data[bodyStart] == '\n' {
		bodyStart++
	}
	var elements []plyElement
	format := plyFormat(255)
	for line := range bytes.SplitSeq(data[:end], []byte("\n")) {
		f := fields{data: line}
		switch string(f.next()) {
		case "format":
			switch string(f.next()) {
			case "ascii":
				format = plyASCII
			case "binary_little_endian":
				format = plyLittle
			case "binary_big_endian":
				format = plyBig
			default:
				return nil, 0, nil, fmt.Errorf("%w: unknown PLY format", ErrFormat)
			}
		case "element":
			name := string(f.next())
			n, err := strconv.Atoi(string(f.next()))
			if err != nil || n < 0 {
				return nil, 0, nil, fmt.Errorf("%w: the PLY element %q has a bad count", ErrFormat, name)
			}
			if len(elements) >= 64 {
				return nil, 0, nil, fmt.Errorf("%w: too many PLY elements", ErrFormat)
			}
			elements = append(elements, plyElement{name: name, count: n})
		case "property":
			if len(elements) == 0 {
				return nil, 0, nil, fmt.Errorf("%w: a PLY property comes before its element", ErrFormat)
			}
			e := &elements[len(elements)-1]
			if len(e.props) >= 256 {
				return nil, 0, nil, fmt.Errorf("%w: too many PLY properties", ErrFormat)
			}
			kind := string(f.next())
			p := plyProperty{}
			if kind == "list" {
				p.list = true
				p.countType = plyTypeNamed(string(f.next()))
				p.typ = plyTypeNamed(string(f.next()))
				if p.countType == plyInvalid || p.countType == plyFloat32 || p.countType == plyFloat64 {
					return nil, 0, nil, fmt.Errorf("%w: bad PLY list count type", ErrFormat)
				}
			} else {
				p.typ = plyTypeNamed(kind)
			}
			if p.typ == plyInvalid {
				return nil, 0, nil, fmt.Errorf("%w: unknown PLY property type", ErrFormat)
			}
			p.name = string(f.next())
			e.props = append(e.props, p)
		}
	}
	if format == 255 {
		return nil, 0, nil, fmt.Errorf("%w: the PLY format line is missing", ErrFormat)
	}
	return elements, format, data[bodyStart:], nil
}

func plyVertices(r *plyReader, e *plyElement, m *Mesh) error {
	x, y, z, red, green, blue := -1, -1, -1, -1, -1, -1
	for i, p := range e.props {
		if p.list {
			continue
		}
		switch p.name {
		case "x":
			x = i
		case "y":
			y = i
		case "z":
			z = i
		case "red", "r", "diffuse_red":
			red = i
		case "green", "g", "diffuse_green":
			green = i
		case "blue", "b", "diffuse_blue":
			blue = i
		}
	}
	if x < 0 || y < 0 || z < 0 {
		return fmt.Errorf("%w: PLY vertices have no x, y and z", ErrFormat)
	}
	colored := red >= 0 && green >= 0 && blue >= 0
	m.Positions = make([]Vec3, 0, e.count)
	if colored {
		m.VertexColors = make([]color.RGBA, 0, e.count)
	}
	values := make([]float64, len(e.props))
	for range e.count {
		for i, p := range e.props {
			if p.list {
				if err := plySkipList(r, p); err != nil {
					return err
				}
				continue
			}
			v, err := r.value(p.typ)
			if err != nil {
				return err
			}
			values[i] = v
		}
		m.Positions = append(m.Positions, Vec3{values[x], values[y], values[z]})
		if colored {
			scale := 1.0
			if t := e.props[red].typ; t == plyFloat32 || t == plyFloat64 {
				scale = 255
			} else if t == plyUint16 {
				scale = 255.0 / 65535
			}
			m.VertexColors = append(m.VertexColors, color.RGBA{R: uint8(clamp(values[red]*scale, 0, 255)),
				G: uint8(clamp(values[green]*scale, 0, 255)), B: uint8(clamp(values[blue]*scale, 0, 255)), A: 255})
		}
	}
	return nil
}

func plySkipList(r *plyReader, p plyProperty) error {
	n, err := r.value(p.countType)
	if err != nil {
		return err
	}
	if n < 0 || n > float64(r.remaining()) {
		return fmt.Errorf("%w: a PLY list has a bad length", ErrFormat)
	}
	for range int(n) {
		if _, err := r.value(p.typ); err != nil {
			return err
		}
	}
	return nil
}

func plySkip(r *plyReader, e *plyElement) error {
	for range e.count {
		for _, p := range e.props {
			if p.list {
				if err := plySkipList(r, p); err != nil {
					return err
				}
			} else if _, err := r.value(p.typ); err != nil {
				return err
			}
		}
	}
	return nil
}
