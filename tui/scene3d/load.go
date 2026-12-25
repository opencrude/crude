package scene3d

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Supported reports whether name has the extension of a 3D file that Load
// reads: a mesh (.obj, .stl, .ply, .off, .gltf, .glb, .3mf) or a point cloud
// (.ply, .pcd, .xyz, .xyzrgb, .pts, .las).
func Supported(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".obj", ".stl", ".ply", ".off", ".gltf", ".glb", ".3mf", ".pcd", ".xyz", ".xyzrgb", ".pts", ".las":
		return true
	}
	return false
}

// Load reads a 3D file that holds all of its data. It is
// LoadWithResources with no resource reader, so a glTF file whose buffers
// are in other files returns ErrResource.
func Load(name string, data []byte) (*Scene, error) {
	return LoadWithResources(name, data, nil)
}

// LoadWithResources reads a 3D file. It recognizes binary glTF, PLY, OFF,
// binary STL and Plotly JSON by content, then uses the extension of name,
// and reads anything else as Wavefront OBJ when it looks like one. read
// gives the files that a glTF file refers to; see ReadResource.
func LoadWithResources(name string, data []byte, read ReadResource) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrTooLarge, len(data), MaxBytes)
	}
	return load(name, data, read, false)
}

// LoadFile parses a file snapshot, including mapped geometry and buffers.
// Nothing in the returned scene retains the input. The geometry limits apply
// to the decoded scene, not to padding, comments or unused buffer regions.
func LoadFile(name string, data []byte, read ReadResource) (*Scene, error) {
	s, err := load(name, data, read, true)
	if err == nil {
		s.measureFile()
	}
	return s, err
}

func (s *Scene) measureFile() {
	bounds := s.Bounds()
	s.fileBounds = &bounds
}

func load(name string, data []byte, read ReadResource, file bool) (*Scene, error) {
	var s *Scene
	var err error
	ext := strings.ToLower(filepath.Ext(name))
	head := bytes.TrimLeft(bytes.TrimPrefix(data[:min(len(data), 512)], []byte("\xef\xbb\xbf")), " \t\r\n")
	switch {
	case bytes.HasPrefix(data, []byte(glbMagic)) || ext == ".gltf" || ext == ".glb":
		s, err = loadGLTF(data, read, file)
	case bytes.HasPrefix(data, []byte("ply\n")) || bytes.HasPrefix(data, []byte("ply\r\n")):
		s, err = loadPLY(data)
	case ext == ".pcd":
		s, err = loadPCD(data)
	case ext == ".las":
		s, err = loadLAS(data)
	case ext == ".3mf":
		s, err = load3MF(data)
	case ext == ".xyz" || ext == ".xyzrgb" || ext == ".pts":
		s, err = loadXYZ(data)
	case offHeader(head):
		s, err = loadOFF(data)
	case binarySTLSize(data):
		s, err = loadSTL(data)
	case ext == ".stl":
		s, err = loadSTL(data)
	case ext == ".ply":
		s, err = loadPLY(data)
	case ext == ".off":
		s, err = loadOFF(data)
	case ext == ".obj":
		s, err = loadOBJ(data)
	case len(head) > 0 && head[0] == '{':
		s, err = FromPlotly(data)
	case bytes.HasPrefix(head, []byte("solid")):
		s, err = loadSTL(data)
	case looksLikeOBJ(data):
		s, err = loadOBJ(data)
	default:
		return nil, ErrFormat
	}
	if err != nil {
		return nil, err
	}
	if s.Title == "" {
		s.Title = filepath.Base(name)
	}
	return s, nil
}

func offHeader(head []byte) bool {
	for _, magic := range []string{"OFF", "COFF", "NOFF", "CNOFF"} {
		if bytes.HasPrefix(head, []byte(magic)) {
			rest := head[len(magic):]
			if len(rest) == 0 || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\r' || rest[0] == '\n' {
				return true
			}
		}
	}
	return false
}

func looksLikeOBJ(data []byte) bool {
	for line := range bytes.SplitSeq(data[:min(len(data), 1<<16)], []byte("\n")) {
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, []byte("v ")) || bytes.HasPrefix(line, []byte("f ")) {
			return true
		}
	}
	return false
}

// fields splits text into whitespace-separated tokens without copying.
type fields struct {
	data []byte
	pos  int
	line int
}

// next returns the next token, or nil at the end.
func (f *fields) next() []byte {
	for f.pos < len(f.data) {
		c := f.data[f.pos]
		if c == '\n' {
			f.line++
		}
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != '\f' && c != '\v' {
			break
		}
		f.pos++
	}
	start := f.pos
	for f.pos < len(f.data) {
		c := f.data[f.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v' {
			break
		}
		f.pos++
	}
	if start == f.pos {
		return nil
	}
	return f.data[start:f.pos]
}

func parseFloat(b []byte) (float64, bool) {
	v, err := strconv.ParseFloat(string(b), 64)
	return v, err == nil
}

func parseInt(b []byte) (int64, bool) {
	v, err := strconv.ParseInt(string(b), 10, 64)
	return v, err == nil
}

// counter enforces the shared vertex and triangle limits.
type counter struct{ vertices, triangles, points int }

func (c *counter) addVertices(n int) error {
	c.vertices += n
	if n < 0 || c.vertices > MaxVertices {
		return fmt.Errorf("%w: more than %d vertices", ErrTooLarge, MaxVertices)
	}
	return nil
}

func (c *counter) addTriangles(n int) error {
	c.triangles += n
	if n < 0 || c.triangles > MaxTriangles {
		return fmt.Errorf("%w: more than %d triangles", ErrTooLarge, MaxTriangles)
	}
	return nil
}

func (c *counter) addPoints(n int) error {
	c.points += n
	if n < 0 || c.points > MaxPoints {
		return fmt.Errorf("%w: more than %d points", ErrTooLarge, MaxPoints)
	}
	return nil
}

// fan appends the triangles of a convex polygon, as a fan from its first
// corner.
func fan(m *Mesh, corners []uint32, c *counter) error {
	if len(corners) < 3 {
		return nil
	}
	if err := c.addTriangles(len(corners) - 2); err != nil {
		return err
	}
	for i := 1; i+1 < len(corners); i++ {
		m.Triangles = append(m.Triangles, [3]uint32{corners[0], corners[i], corners[i+1]})
	}
	return nil
}

func finish(s *Scene) (*Scene, error) {
	if !s.Drawable() {
		return nil, ErrEmpty
	}
	return s, nil
}
