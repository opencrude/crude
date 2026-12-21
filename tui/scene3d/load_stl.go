package scene3d

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// binarySTLSize reports whether data has exactly the size of a binary STL
// file with the triangle count in its header. A binary file may start with
// "solid", so this test comes before the ASCII keyword.
func binarySTLSize(data []byte) bool {
	if len(data) < 84 {
		return false
	}
	n := uint64(binary.LittleEndian.Uint32(data[80:84]))
	return 84+50*n == uint64(len(data))
}

// CheckSTLHeader rejects an impossible binary scene before transferring its
// geometry. Ambiguous headers are left to the regular content detector.
func CheckSTLHeader(head []byte, total int64) error {
	if len(head) < 84 {
		return nil
	}
	count := int64(binary.LittleEndian.Uint32(head[80:84]))
	if total == 84+count*50 && count > MaxTriangles {
		return fmt.Errorf("%w: %d triangles", ErrTooLarge, count)
	}
	return nil
}

// LoadSTL reads an ASCII or binary STL file. STL meshes are Z-up.
func LoadSTL(data []byte) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return loadSTL(data)
}

func loadSTL(data []byte) (*Scene, error) {
	head := bytes.TrimLeft(data[:min(len(data), 512)], " \t\r\n")
	var m *Mesh
	var err error
	switch {
	case binarySTLSize(data):
		m, err = loadBinarySTL(data)
	case bytes.HasPrefix(head, []byte("solid")):
		m, err = loadASCIISTL(data)
		// Some binary files start with "solid" and carry extra bytes after
		// the triangles. Read those as binary when no ASCII facet is found.
		if (err != nil || len(m.Triangles) == 0) && len(data) >= 84 {
			if mesh, binaryErr := loadBinarySTL(data); binaryErr == nil {
				m, err = mesh, nil
			}
		}
	case len(data) >= 84:
		m, err = loadBinarySTL(data)
	default:
		return nil, fmt.Errorf("%w: the STL file is too short", ErrFormat)
	}
	if err != nil {
		return nil, err
	}
	return finish(&Scene{Meshes: []*Mesh{m}, Up: Vec3{Z: 1}})
}

func loadBinarySTL(data []byte) (*Mesh, error) {
	n := uint64(binary.LittleEndian.Uint32(data[80:84]))
	if n > MaxTriangles {
		return nil, fmt.Errorf("%w: %d triangles", ErrTooLarge, n)
	}
	if 84+50*n > uint64(len(data)) {
		return nil, fmt.Errorf("%w: the STL file names %d triangles but holds %d", ErrFormat, n, (len(data)-84)/50)
	}
	m := &Mesh{Positions: make([]Vec3, 0, 3*n), Triangles: make([][3]uint32, 0, n)}
	f32 := func(b []byte) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(b))) }
	for i := range n {
		rec := data[84+50*i : 84+50*i+50]
		base := uint32(len(m.Positions))
		for k := range 3 {
			v := rec[12+12*k:]
			m.Positions = append(m.Positions, Vec3{f32(v), f32(v[4:]), f32(v[8:])})
		}
		m.Triangles = append(m.Triangles, [3]uint32{base, base + 1, base + 2})
	}
	return m, nil
}

func loadASCIISTL(data []byte) (*Mesh, error) {
	m := &Mesh{}
	f := fields{data: data}
	var count counter
	var corners [3]Vec3
	k := 0
	for tok := f.next(); tok != nil; tok = f.next() {
		switch string(tok) {
		case "solid":
			if m.Name == "" {
				// The rest of the line is the name.
				end := bytes.IndexByte(data[f.pos:], '\n')
				if end < 0 {
					end = len(data) - f.pos
				}
				m.Name = string(bytes.TrimSpace(data[f.pos : f.pos+end]))
				f.pos += end
			}
		case "vertex":
			var v [3]float64
			for i := range v {
				x, ok := parseFloat(f.next())
				if !ok {
					return nil, fmt.Errorf("%w: line %d: bad STL vertex", ErrFormat, f.line+1)
				}
				v[i] = x
			}
			if k == 3 {
				return nil, fmt.Errorf("%w: line %d: an STL facet has more than three vertices", ErrFormat, f.line+1)
			}
			corners[k] = Vec3{v[0], v[1], v[2]}
			k++
		case "endloop":
			if k != 3 {
				return nil, fmt.Errorf("%w: line %d: an STL facet needs three vertices", ErrFormat, f.line+1)
			}
			if err := count.addTriangles(1); err != nil {
				return nil, err
			}
			if err := count.addVertices(3); err != nil {
				return nil, err
			}
			base := uint32(len(m.Positions))
			m.Positions = append(m.Positions, corners[:]...)
			m.Triangles = append(m.Triangles, [3]uint32{base, base + 1, base + 2})
			k = 0
		}
	}
	return m, nil
}
