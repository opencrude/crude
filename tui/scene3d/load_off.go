package scene3d

import (
	"bytes"
	"fmt"
	"image/color"
	"math"
	"strconv"
)

// offLines yields the non-empty lines of an OFF file without comments.
type offLines struct {
	data []byte
	line int
}

func (o *offLines) next() (fields, bool) {
	for len(o.data) > 0 {
		var line []byte
		if i := bytes.IndexByte(o.data, '\n'); i >= 0 {
			line, o.data = o.data[:i], o.data[i+1:]
		} else {
			line, o.data = o.data, nil
		}
		o.line++
		if i := bytes.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		if len(bytes.TrimSpace(line)) > 0 {
			return fields{data: line}, true
		}
	}
	return fields{}, false
}

// LoadOFF reads an Object File Format file (OFF, COFF and NOFF): vertices,
// polygon faces as triangle fans, and optional vertex and face colors.
func LoadOFF(data []byte) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return loadOFF(data)
}

func loadOFF(data []byte) (*Scene, error) {
	lines := offLines{data: bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))}
	f, ok := lines.next()
	if !ok {
		return nil, fmt.Errorf("%w: the OFF file is empty", ErrFormat)
	}
	magic := string(f.next())
	if len(magic) < 3 || magic[len(magic)-3:] != "OFF" {
		return nil, fmt.Errorf("%w: the OFF header is missing", ErrFormat)
	}
	prefix := magic[:len(magic)-3]
	hasColor, hasNormal := bytes.ContainsRune([]byte(prefix), 'C'), bytes.ContainsRune([]byte(prefix), 'N')
	// The counts may follow the keyword on the same line.
	counts := make([]int, 0, 3)
	for len(counts) < 3 {
		tok := f.next()
		if tok == nil {
			if f, ok = lines.next(); !ok {
				return nil, fmt.Errorf("%w: the OFF counts are missing", ErrFormat)
			}
			continue
		}
		n, err := strconv.Atoi(string(tok))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%w: line %d: bad OFF count %q", ErrFormat, lines.line, tok)
		}
		counts = append(counts, n)
	}
	nv, nf := counts[0], counts[1]
	if nv > MaxVertices || nv > len(data)/6 {
		return nil, fmt.Errorf("%w: the OFF file names %d vertices", ErrFormat, nv)
	}
	if nf > MaxTriangles || nf > len(data)/6 {
		return nil, fmt.Errorf("%w: the OFF file names %d faces", ErrFormat, nf)
	}
	m := &Mesh{Positions: make([]Vec3, 0, nv)}
	var values []float64
	for i := range nv {
		f, ok := lines.next()
		if !ok {
			return nil, fmt.Errorf("%w: the OFF file has %d of %d vertices", ErrFormat, i, nv)
		}
		values = values[:0]
		for tok := f.next(); tok != nil && len(values) < 10; tok = f.next() {
			v, ok := parseFloat(tok)
			if !ok {
				return nil, fmt.Errorf("%w: line %d: bad OFF vertex", ErrFormat, lines.line)
			}
			values = append(values, v)
		}
		if len(values) < 3 {
			return nil, fmt.Errorf("%w: line %d: an OFF vertex needs x, y and z", ErrFormat, lines.line)
		}
		m.Positions = append(m.Positions, Vec3{values[0], values[1], values[2]})
		rest := values[3:]
		if hasNormal && len(rest) >= 3 {
			rest = rest[3:]
		}
		if hasColor && len(rest) >= 3 {
			if m.VertexColors == nil {
				m.VertexColors = make([]color.RGBA, i, nv)
				for k := range m.VertexColors {
					m.VertexColors[k] = defaultMeshColor
				}
			}
			m.VertexColors = append(m.VertexColors, unitColor(rest[0], rest[1], rest[2]))
		} else if m.VertexColors != nil {
			m.VertexColors = append(m.VertexColors, defaultMeshColor)
		}
	}
	var count counter
	var corners []uint32
	var faceColors []color.RGBA
	anyFaceColor := false
	for i := range nf {
		f, ok := lines.next()
		if !ok {
			return nil, fmt.Errorf("%w: the OFF file has %d of %d faces", ErrFormat, i, nf)
		}
		n, ok := parseInt(f.next())
		if !ok || n < 0 || n > int64(len(f.data)) {
			return nil, fmt.Errorf("%w: line %d: bad OFF face", ErrFormat, lines.line)
		}
		corners = corners[:0]
		for range n {
			v, ok := parseInt(f.next())
			if !ok || v < 0 || v >= int64(nv) {
				return nil, fmt.Errorf("%w: line %d: bad OFF face index", ErrFormat, lines.line)
			}
			corners = append(corners, uint32(v))
		}
		before := len(m.Triangles)
		if err := fan(m, corners, &count); err != nil {
			return nil, err
		}
		col := defaultMeshColor
		var rgb []float64
		for tok := f.next(); tok != nil && len(rgb) < 4; tok = f.next() {
			v, ok := parseFloat(tok)
			if !ok || math.IsNaN(v) {
				break
			}
			rgb = append(rgb, v)
		}
		if len(rgb) >= 3 {
			col, anyFaceColor = unitColor(rgb[0], rgb[1], rgb[2]), true
		}
		for range len(m.Triangles) - before {
			faceColors = append(faceColors, col)
		}
	}
	if anyFaceColor {
		m.FaceColors = faceColors
	}
	return finish(&Scene{Meshes: []*Mesh{m}, Up: Vec3{Y: 1}})
}
