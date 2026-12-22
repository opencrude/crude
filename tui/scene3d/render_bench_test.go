package scene3d

import (
	"image/color"
	"math"
	"testing"
)

// sphereMesh returns a UV sphere of radius 1 with about 2·rings·segments
// triangles and a color gradient over its vertices.
func sphereMesh(rings, segments int, colored bool) *Mesh {
	m := &Mesh{Name: "sphere", Color: color.RGBA{R: 180, G: 190, B: 210, A: 255}}
	for r := 0; r <= rings; r++ {
		theta := math.Pi * float64(r) / float64(rings)
		for s := 0; s <= segments; s++ {
			phi := 2 * math.Pi * float64(s) / float64(segments)
			p := Vec3{math.Sin(theta) * math.Cos(phi), math.Cos(theta), math.Sin(theta) * math.Sin(phi)}
			m.Positions = append(m.Positions, p)
			if colored {
				m.VertexColors = append(m.VertexColors, color.RGBA{R: uint8(127 + 127*p.X), G: uint8(127 + 127*p.Y), B: uint8(127 + 127*p.Z), A: 255})
			}
		}
	}
	stride := uint32(segments + 1)
	for r := range rings {
		for s := range segments {
			a := uint32(r)*stride + uint32(s)
			b, c, d := a+1, a+stride, a+stride+1
			m.Triangles = append(m.Triangles, [3]uint32{a, c, b}, [3]uint32{b, c, d})
		}
	}
	return m
}

func benchmarkRender(b *testing.B, rings, segments int, style Style, colored bool) {
	s := &Scene{Meshes: []*Mesh{sphereMesh(rings, segments, colored)}}
	cam := NewCamera(s)
	r := NewRenderer()
	opt := Options{Width: 1280, Height: 800, Background: color.RGBA{20, 20, 24, 255}, Style: style, Axes: true}
	b.ReportMetric(float64(s.TriangleCount()), "triangles")
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		cam.Orbit(0.01, 0)
		r.Render(s, cam, opt)
	}
}

func BenchmarkRender200kSolid(b *testing.B)       { benchmarkRender(b, 316, 316, Solid, false) }
func BenchmarkRender200kVertexColor(b *testing.B) { benchmarkRender(b, 316, 316, Solid, true) }
func BenchmarkRender200kBoth(b *testing.B)        { benchmarkRender(b, 316, 316, SolidAndWireframe, false) }
func BenchmarkRender1MSolid(b *testing.B)         { benchmarkRender(b, 707, 707, Solid, false) }

func BenchmarkRender200kMotionFrame(b *testing.B) {
	s := &Scene{Meshes: []*Mesh{sphereMesh(316, 316, false)}}
	cam := NewCamera(s)
	r := NewRenderer()
	opt := Options{Width: 1280, Height: 800, MaxPixels: 1280 * 800 / 4}
	for b.Loop() {
		cam.Orbit(0.01, 0)
		r.Render(s, cam, opt)
	}
}

func BenchmarkMillionTriangleCamera(b *testing.B) {
	scene := &Scene{Meshes: []*Mesh{sphereMesh(707, 707, false)}}
	scene.measureFile()
	for b.Loop() {
		_ = NewCamera(scene)
	}
}

func BenchmarkMillionTriangleMotion(b *testing.B) {
	scene := &Scene{Meshes: []*Mesh{sphereMesh(707, 707, false)}}
	r := NewRenderer()
	cam := NewCamera(scene)
	opt := Options{Width: 1280, Height: 800, MaxPixels: 320 * 200}
	for b.Loop() {
		cam.Orbit(.01, 0)
		r.Render(scene, cam, opt)
	}
}
