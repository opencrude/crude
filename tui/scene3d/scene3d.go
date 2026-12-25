// Package scene3d holds 3D scenes and draws them into pixels on the CPU.
//
// A Scene is a set of triangle meshes, line sets and point sets. Loaders read
// Wavefront OBJ, STL (ASCII and binary), PLY (ASCII and binary), OFF, 3MF and
// glTF 2.0 (.gltf and .glb) files, the point clouds of PCD, LAS, XYZ and PTS
// files, and Plotly figures as Jupyter carries them. Every loader bounds its input
// and returns an error for malformed data; none panics. Camera is an orbit
// camera, and Renderer draws a Scene through it with a z-buffer on all CPU
// cores. The package has no UI or terminal dependencies.
package scene3d

import (
	"errors"
	"image/color"
	"math"
	"slices"
)

// Input bounds shared by every loader.
const (
	// MaxBytes bounds in-memory input. File snapshots use the decoded limits.
	MaxBytes = 64 << 20
	// MaxVertices is the largest number of vertices in one scene.
	MaxVertices = 16 << 20
	// MaxTriangles is the largest number of triangles in one scene.
	MaxTriangles = 8 << 20
	// MaxPoints is the largest number of points or line vertices in one scene.
	MaxPoints = 8 << 20
)

// Errors that loaders return. Wrapped errors add the position of the problem.
var (
	// ErrTooLarge reports input over MaxBytes or a count over a limit.
	ErrTooLarge = errors.New("scene is too large")
	// ErrEmpty reports input that holds nothing to draw.
	ErrEmpty = errors.New("scene has nothing to draw")
	// ErrFormat reports input that is not in the expected format.
	ErrFormat = errors.New("not a supported 3D format")
	// ErrUnsupported reports a valid file that needs a feature the loaders do
	// not have, such as a compressed glTF mesh.
	ErrUnsupported = errors.New("3D file uses a feature that is not supported")
	// ErrResource reports a file that a 3D file refers to and that cannot be
	// read: it is missing, outside the folder of the 3D file or on another
	// host.
	ErrResource = errors.New("cannot read a file that the 3D file refers to")
)

// Vec3 is a point or direction in 3D space.
type Vec3 struct{ X, Y, Z float64 }

// Add returns v + w.
func (v Vec3) Add(w Vec3) Vec3 { return Vec3{v.X + w.X, v.Y + w.Y, v.Z + w.Z} }

// Sub returns v - w.
func (v Vec3) Sub(w Vec3) Vec3 { return Vec3{v.X - w.X, v.Y - w.Y, v.Z - w.Z} }

// Scale returns v * s.
func (v Vec3) Scale(s float64) Vec3 { return Vec3{v.X * s, v.Y * s, v.Z * s} }

// Mul returns the component-wise product of v and w.
func (v Vec3) Mul(w Vec3) Vec3 { return Vec3{v.X * w.X, v.Y * w.Y, v.Z * w.Z} }

// Dot returns the dot product of v and w.
func (v Vec3) Dot(w Vec3) float64 { return v.X*w.X + v.Y*w.Y + v.Z*w.Z }

// Cross returns the cross product v × w.
func (v Vec3) Cross(w Vec3) Vec3 {
	return Vec3{v.Y*w.Z - v.Z*w.Y, v.Z*w.X - v.X*w.Z, v.X*w.Y - v.Y*w.X}
}

// Len returns the length of v.
func (v Vec3) Len() float64 { return math.Sqrt(v.Dot(v)) }

// Normalize returns v with length 1, or the zero vector for a zero v.
func (v Vec3) Normalize() Vec3 {
	l := v.Len()
	if l == 0 || math.IsNaN(l) || math.IsInf(l, 0) {
		return Vec3{}
	}
	return v.Scale(1 / l)
}

// Lerp returns the point at t on the segment from v to w.
func (v Vec3) Lerp(w Vec3, t float64) Vec3 { return v.Add(w.Sub(v).Scale(t)) }

// Finite reports whether no component is NaN or infinite.
func (v Vec3) Finite() bool {
	return !math.IsNaN(v.X+v.Y+v.Z) && !math.IsInf(v.X, 0) && !math.IsInf(v.Y, 0) && !math.IsInf(v.Z, 0)
}

// Box is an axis-aligned bounding box. The zero Box with Valid false is empty.
type Box struct {
	Min, Max Vec3
	Valid    bool
}

// Extend grows b to hold p. Points that are not finite are ignored.
func (b *Box) Extend(p Vec3) {
	if !p.Finite() {
		return
	}
	if !b.Valid {
		b.Min, b.Max, b.Valid = p, p, true
		return
	}
	b.Min = Vec3{math.Min(b.Min.X, p.X), math.Min(b.Min.Y, p.Y), math.Min(b.Min.Z, p.Z)}
	b.Max = Vec3{math.Max(b.Max.X, p.X), math.Max(b.Max.Y, p.Y), math.Max(b.Max.Z, p.Z)}
}

// Center returns the middle of b.
func (b Box) Center() Vec3 { return b.Min.Add(b.Max).Scale(.5) }

// Size returns the extent of b on each axis.
func (b Box) Size() Vec3 { return b.Max.Sub(b.Min) }

// Radius returns half the diagonal of b, at least a small positive value.
func (b Box) Radius() float64 {
	if !b.Valid {
		return 1
	}
	return math.Max(b.Size().Len()/2, 1e-9)
}

// Mesh is a set of triangles. Triangles index Positions. VertexColors, when
// set, has one color for each position and FaceColors one for each triangle;
// FaceColors wins over VertexColors, and Color is used when neither is set.
// Normals, when set, has one unit normal for each position, and the renderer
// shades each corner of a triangle with it; a zero normal, or no Normals,
// shades the corner with the flat normal of the triangle.
type Mesh struct {
	Name         string
	Positions    []Vec3
	Triangles    [][3]uint32
	VertexColors []color.RGBA
	FaceColors   []color.RGBA
	Color        color.RGBA
	Normals      []Vec3
}

// LineSet is a set of straight segments between Vertices. Colors, when set,
// has one color for each vertex; otherwise Color is used. Width is in
// pixels at Options.Scale 1.
type LineSet struct {
	Name     string
	Vertices []Vec3
	Segments [][2]uint32
	Colors   []color.RGBA
	Color    color.RGBA
	Width    float64
}

// AddPolyline appends a connected line through points. A point that is not
// finite breaks the line, as a gap does in a Plotly trace.
func (l *LineSet) AddPolyline(points []Vec3, colors []color.RGBA) {
	prev := -1
	for i, p := range points {
		if !p.Finite() {
			prev = -1
			continue
		}
		index := uint32(len(l.Vertices))
		l.Vertices = append(l.Vertices, p)
		if colors != nil {
			c := l.Color
			if i < len(colors) {
				c = colors[i]
			}
			for len(l.Colors) < len(l.Vertices)-1 {
				l.Colors = append(l.Colors, l.Color)
			}
			l.Colors = append(l.Colors, c)
		}
		if prev >= 0 {
			l.Segments = append(l.Segments, [2]uint32{uint32(prev), index})
		}
		prev = int(index)
	}
}

// PointSet is a set of round markers. Colors and Sizes, when set, have one
// entry for each position; otherwise Color and Size are used. Sizes are
// diameters in pixels at Options.Scale 1.
type PointSet struct {
	Name      string
	Positions []Vec3
	Colors    []color.RGBA
	Color     color.RGBA
	Size      float64
	Sizes     []float64
}

// CameraHint is a view that the source of a scene asked for, in scene
// coordinates.
type CameraHint struct {
	Eye, Target, Up Vec3
}

// Scene is everything one view draws.
type Scene struct {
	Title string
	// Only immutable file scenes have their geometry measured on the loader.
	fileBounds *Box
	// AxisLabels names the X, Y and Z axes.
	AxisLabels [3]string
	Meshes     []*Mesh
	Lines      []*LineSet
	Points     []*PointSet
	// Up is the direction that points up on screen; zero means +Y.
	Up Vec3
	// Camera is the initial view the source asked for, if any.
	Camera *CameraHint
	// Unsupported lists the kinds of content the source holds that the scene
	// does not draw, once each, such as "cone" for a Plotly cone trace.
	Unsupported []string
}

// Bounds returns the box around every finite position in s.
func (s *Scene) Bounds() Box {
	var b Box
	if s == nil {
		return b
	}
	if s.fileBounds != nil {
		return *s.fileBounds
	}
	for _, m := range s.Meshes {
		for _, p := range m.Positions {
			b.Extend(p)
		}
	}
	for _, l := range s.Lines {
		for _, p := range l.Vertices {
			b.Extend(p)
		}
	}
	for _, ps := range s.Points {
		for _, p := range ps.Positions {
			b.Extend(p)
		}
	}
	return b
}

// TriangleCount returns the number of triangles in every mesh of s.
func (s *Scene) TriangleCount() int {
	n := 0
	if s != nil {
		for _, m := range s.Meshes {
			n += len(m.Triangles)
		}
	}
	return n
}

// PointCount returns the number of points in every point set of s.
func (s *Scene) PointCount() int {
	n := 0
	if s != nil {
		for _, p := range s.Points {
			n += len(p.Positions)
		}
	}
	return n
}

// SegmentCount returns the number of segments in every line set of s.
func (s *Scene) SegmentCount() int {
	n := 0
	if s != nil {
		for _, l := range s.Lines {
			n += len(l.Segments)
		}
	}
	return n
}

// Drawable reports whether s holds anything the renderer draws.
func (s *Scene) Drawable() bool {
	return s != nil && (s.TriangleCount() > 0 || s.PointCount() > 0 || s.SegmentCount() > 0)
}

// UpAxis returns the up direction of s with length 1.
func (s *Scene) UpAxis() Vec3 {
	if s == nil {
		return Vec3{Y: 1}
	}
	if up := s.Up.Normalize(); up != (Vec3{}) {
		return up
	}
	return Vec3{Y: 1}
}

func (s *Scene) addUnsupported(kind string) {
	if slices.Contains(s.Unsupported, kind) {
		return
	}
	s.Unsupported = append(s.Unsupported, kind)
}

// defaultMeshColor is a neutral light gray-blue that shades well on dark and
// light backgrounds.
var defaultMeshColor = color.RGBA{R: 0xb4, G: 0xc0, B: 0xd4, A: 0xff}
