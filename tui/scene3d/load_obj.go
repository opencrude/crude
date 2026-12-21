package scene3d

import (
	"bytes"
	"fmt"
	"image/color"
)

// LoadOBJ reads a Wavefront OBJ file: vertices (with optional colors after
// x y z), faces as triangle fans, lines and points. Texture coordinates,
// normals and materials are ignored.
func LoadOBJ(data []byte) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return loadOBJ(data)
}

func loadOBJ(data []byte) (*Scene, error) {
	mesh := &Mesh{}
	lines := &LineSet{Color: color.RGBA{R: 230, G: 230, B: 230, A: 255}, Width: 1}
	points := &PointSet{Color: color.RGBA{R: 230, G: 230, B: 230, A: 255}, Size: 4}
	var count counter
	var positions []Vec3
	var colors []color.RGBA
	var corners []uint32
	var values [7]float64
	lineNo := 0
	for len(data) > 0 {
		lineNo++
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			line, data = data, nil
		}
		if i := bytes.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := fields{data: line}
		keyword := f.next()
		switch string(keyword) {
		case "v":
			n := 0
			for tok := f.next(); tok != nil && n < len(values); tok = f.next() {
				v, ok := parseFloat(tok)
				if !ok {
					return nil, fmt.Errorf("%w: line %d: bad vertex coordinate %q", ErrFormat, lineNo, tok)
				}
				values[n] = v
				n++
			}
			if n < 3 {
				return nil, fmt.Errorf("%w: line %d: a vertex needs x, y and z", ErrFormat, lineNo)
			}
			if err := count.addVertices(1); err != nil {
				return nil, err
			}
			positions = append(positions, Vec3{values[0], values[1], values[2]})
			if n >= 6 {
				if colors == nil {
					colors = make([]color.RGBA, len(positions)-1, cap(positions))
					for i := range colors {
						colors[i] = defaultMeshColor
					}
				}
				colors = append(colors, unitColor(values[3], values[4], values[5]))
			} else if colors != nil {
				colors = append(colors, defaultMeshColor)
			}
		case "f", "l", "p":
			corners = corners[:0]
			for tok := f.next(); tok != nil; tok = f.next() {
				if i := bytes.IndexByte(tok, '/'); i >= 0 {
					tok = tok[:i]
				}
				index, ok := parseInt(tok)
				if !ok || index == 0 {
					return nil, fmt.Errorf("%w: line %d: bad vertex index %q", ErrFormat, lineNo, tok)
				}
				if index < 0 {
					index += int64(len(positions))
				} else {
					index--
				}
				if index < 0 || index >= int64(len(positions)) {
					return nil, fmt.Errorf("%w: line %d: vertex index %d is out of range", ErrFormat, lineNo, index+1)
				}
				corners = append(corners, uint32(index))
			}
			switch keyword[0] {
			case 'f':
				if err := fan(mesh, corners, &count); err != nil {
					return nil, err
				}
			case 'l':
				if err := count.addPoints(len(corners)); err != nil {
					return nil, err
				}
				for i := 0; i+1 < len(corners); i++ {
					lines.Segments = append(lines.Segments, [2]uint32{corners[i], corners[i+1]})
				}
			case 'p':
				if err := count.addPoints(len(corners)); err != nil {
					return nil, err
				}
				for _, c := range corners {
					points.Positions = append(points.Positions, positions[c])
				}
			}
		case "o":
			if mesh.Name == "" {
				mesh.Name = string(bytes.TrimSpace(line[len(keyword):]))
			}
		}
	}
	s := &Scene{Up: Vec3{Y: 1}}
	if len(mesh.Triangles) > 0 {
		mesh.Positions, mesh.VertexColors = positions, colors
		s.Meshes = append(s.Meshes, mesh)
	}
	if len(lines.Segments) > 0 {
		lines.Vertices, lines.Colors = positions, colors
		s.Lines = append(s.Lines, lines)
	}
	if len(points.Positions) > 0 {
		s.Points = append(s.Points, points)
	}
	return finish(s)
}

// unitColor converts channels in 0..1, or in 0..255 when any is above 1.
func unitColor(r, g, b float64) color.RGBA {
	scale := 255.0
	if r > 1 || g > 1 || b > 1 {
		scale = 1
	}
	return color.RGBA{R: uint8(clamp(r*scale, 0, 255)), G: uint8(clamp(g*scale, 0, 255)), B: uint8(clamp(b*scale, 0, 255)), A: 255}
}
