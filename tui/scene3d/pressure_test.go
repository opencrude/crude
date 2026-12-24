package scene3d

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func instancedTriangles(n int) []byte {
	b := new(gltfBuilder)
	b.add(f32s(0, 0, 0, 1, 0, 0, 0, 1, 0), gltfFloat, "VEC3", 3, nil)
	return b.doc("data:", map[string]any{
		"meshes": json.RawMessage(`[{"primitives":[{"attributes":{"POSITION":0}}]}]`),
		"nodes":  json.RawMessage(`[` + strings.Repeat(`{"mesh":0},`, n-1) + `{"mesh":0}]`),
	})
}

func TestGLTFInstancedTriangles(t *testing.T) {
	const n = 1024
	doc := instancedTriangles(n)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	scene, err := LoadFile("instances.gltf", doc, nil)
	runtime.ReadMemStats(&after)
	if err != nil || scene.TriangleCount() != n || len(scene.Meshes) == 0 || len(scene.Meshes[0].Triangles) < n || scene.Meshes[0].Triangles[n-1] != [3]uint32{3*n - 3, 3*n - 2, 3*n - 1} {
		t.Fatalf("missing or misplaced triangles: %v", err)
	}
	// Reallocating the entire triangle slice per instance takes over 6 MiB.
	if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
		t.Errorf("allocated %d bytes for %d triangle instances", used, n)
	}
}

func TestGLTFIndexedLineBudget(t *testing.T) {
	// A strip can reuse its two positions arbitrarily many times. Exercise
	// the end of the scene budget without allocating a scene of that size.
	const doc = `{"asset":{"version":"2.0"},"accessors":[
		{"componentType":5126,"type":"VEC3","count":2},
		{"componentType":5121,"type":"SCALAR","count":8}],
		"meshes":[{"primitives":[{"mode":3,"attributes":{"POSITION":0},"indices":1}]}],
		"nodes":[{"mesh":0},{"mesh":0}]}`
	for _, room := range []int{15, 16} {
		l := &gltfLoader{count: counter{points: MaxPoints - room}}
		if err := json.Unmarshal([]byte(doc), &l.doc); err != nil {
			t.Fatal(err)
		}
		s, err := l.load()
		if room == 15 && !errors.Is(err, ErrTooLarge) {
			t.Errorf("loaded 16 line vertices with room for 15: %v", err)
		}
		if room == 16 && (err != nil || len(s.Lines) == 0 || len(s.Lines[0].Segments) != 14) {
			t.Errorf("lost segments at the limit: %v", err)
		}
	}
}

func nestedCoordinates() []byte {
	const depth = 256
	x := strings.Repeat("[", depth) + strings.Repeat("0,", 1023) + "1" + strings.Repeat("]", depth)
	return []byte(`{"data":[{"type":"scatter3d","x":` + x + `,"y":[0,1],"z":[0,1]}]}`)
}

func TestPlotlyNestedCoordinates(t *testing.T) {
	fig := nestedCoordinates()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s, err := FromPlotly(fig)
	runtime.ReadMemStats(&after)
	if err != nil || s.PointCount() != 2 || len(s.Points) == 0 || len(s.Points[0].Positions) < 2 || s.Points[0].Positions[1] != (Vec3{0, 1, 1}) {
		t.Fatalf("lost flattened coordinates: %v", err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 {
		t.Errorf("allocated %d bytes to flatten %d bytes of coordinates", used, len(fig))
	}
	mixed := `[[[],["1"]],` + typed("u1", []float64{2}, "") + `,[3]]`
	if got, err := plotlyNumbers([]byte(mixed)); err != nil || len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Errorf("nested and typed rows: got %v, %v", got, err)
	}
	for _, invalid := range []string{`[1,[2]]`, `[[1],2]`, `[{"unknown":true}]`} {
		if _, err := plotlyNumbers([]byte(invalid)); !errors.Is(err, ErrFormat) {
			t.Errorf("accepted malformed row %s", invalid)
		}
	}
}

func TestPlotlyFlatSurfaceAxis(t *testing.T) {
	x := `[0,1` + strings.Repeat(",2", 16384) + `]`
	fig := []byte(`{"data":[{"type":"surface","x":` + x + `,"z":[[0,0],[0,0]]}]}`)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s, err := FromPlotly(fig)
	runtime.ReadMemStats(&after)
	if err != nil || len(s.Meshes) == 0 || len(s.Meshes[0].Positions) < 4 || s.Meshes[0].Positions[3] != (Vec3{1, 1, 0}) {
		t.Fatalf("lost flat surface axis: %v", err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 {
		t.Errorf("allocated %d bytes for a flat axis of %d bytes", used, len(x))
	}
}

func TestPlotlyLargeStrokes(t *testing.T) {
	for _, trace := range []string{
		`"mode":"markers","x":[0],"y":[0],"z":[0],"marker":{"color":"red","size":1e100}`,
		`"mode":"lines","x":[-2,2],"y":[0,0],"z":[0,0],"line":{"color":"red","width":256}`,
		`"mode":"lines","x":[0,0],"y":[-2,2],"z":[0,0],"line":{"color":"red","width":256}`,
	} {
		s, err := FromPlotly([]byte(`{"data":[{"type":"scatter3d",` + trace + `}]}`))
		if err != nil {
			t.Fatal(err)
		}
		img := NewRenderer().Render(s, frontCamera(1), Options{Width: 32, Height: 32})
		for _, k := range []int{0, 16, 31} {
			if got := pixel(img, k, k); got != red {
				t.Errorf("%s: pixel %d,%d = %v, want red", trace, k, k, got)
			}
		}
	}
}

func BenchmarkPlotlyLineWidth(b *testing.B) {
	for _, width := range []int{2, 16384} {
		b.Run(fmt.Sprint(width), func(b *testing.B) {
			s, err := FromPlotly(fmt.Appendf(nil, `{"data":[{"type":"scatter3d","mode":"lines","x":[-2,2],"y":[0,0],"z":[0,0],"line":{"width":%d}}]}`, width))
			if err != nil {
				b.Fatal(err)
			}
			r, cam := NewRenderer(), frontCamera(1)
			for b.Loop() {
				r.Render(s, cam, Options{Width: 32, Height: 32})
			}
		})
	}
}

func BenchmarkPlotlyNestedCoordinates(b *testing.B) {
	fig := nestedCoordinates()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := FromPlotly(fig); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGLTFInstancedTriangles(b *testing.B) {
	doc := instancedTriangles(1024)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := LoadFile("instances.gltf", doc, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func mixedInstances(n int) []byte {
	b := new(gltfBuilder)
	b.add(f32s(0, 0, 0, 1, 0, 0, 0, 1, 0), gltfFloat, "VEC3", 3, nil)
	b.add(nil, gltfUnsignedByte, "SCALAR", 0, nil)
	return b.doc("data:", map[string]any{
		"meshes": json.RawMessage(`[{"primitives":[` + strings.Repeat(`{"attributes":{"POSITION":0},"indices":1},`, n) + `{"attributes":{"POSITION":0}}]}]`),
		"nodes":  json.RawMessage(`[` + strings.Repeat(`{"mesh":0},`, n-1) + `{"mesh":0}]`),
	})
}

func TestGLTFInstancedEmptyPrimitives(t *testing.T) {
	const n = 256
	doc := mixedInstances(n)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s, err := LoadFile("mixed.gltf", doc, nil)
	runtime.ReadMemStats(&after)
	if err != nil || s.TriangleCount() != n {
		t.Fatalf("lost non-empty primitives: %v", err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 2<<20 {
		t.Errorf("allocated %d bytes for %d instances with %d empty primitives", used, n, n)
	}
}

func BenchmarkGLTFInstancedEmptyPrimitives(b *testing.B) {
	doc := mixedInstances(256)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := LoadFile("mixed.gltf", doc, nil); err != nil {
			b.Fatal(err)
		}
	}
}
