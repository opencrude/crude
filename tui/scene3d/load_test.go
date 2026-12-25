package scene3d

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/color"
	"maps"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

const objFixture = `# a quad, a triangle with negative indices, a line and colors
o Thing
v 0 0 0 1 0 0
v 1 0 0 0 1 0
v 1 1 0 0 0 1
v 0 1 0
vt 0 0
vn 0 0 1
f 1/1/1 2/1/1 3/1/1 4/1/1
v 2 2 2
f -1 -2//1 -3/1
l 1 2 3
`

func TestOBJPolygonsNegativeIndicesAndColors(t *testing.T) {
	s, err := LoadOBJ([]byte(objFixture))
	if err != nil {
		t.Fatal(err)
	}
	m := s.Meshes[0]
	if m.Name != "Thing" || len(m.Positions) != 5 || len(m.Triangles) != 3 {
		t.Fatalf("name %q, %d positions, %d triangles", m.Name, len(m.Positions), len(m.Triangles))
	}
	if m.Triangles[0] != [3]uint32{0, 1, 2} || m.Triangles[1] != [3]uint32{0, 2, 3} {
		t.Fatalf("quad fan %v", m.Triangles[:2])
	}
	if m.Triangles[2] != [3]uint32{4, 3, 2} {
		t.Fatalf("negative indices %v", m.Triangles[2])
	}
	if len(m.VertexColors) != 5 || m.VertexColors[0] != (color.RGBA{255, 0, 0, 255}) || m.VertexColors[3] != defaultMeshColor {
		t.Fatalf("vertex colors %v", m.VertexColors)
	}
	if len(s.Lines) != 1 || len(s.Lines[0].Segments) != 2 {
		t.Fatal("OBJ line element not read")
	}
	if s.UpAxis() != (Vec3{Y: 1}) {
		t.Fatal("OBJ is Y-up")
	}
}

func TestOBJRejectsBadIndices(t *testing.T) {
	for _, src := range []string{"v 0 0 0\nf 1 2 3\n", "v 0 0 0\nf 0 1 1\n", "v 0 0\n", "f 1 2 3\n", "v a b c\n", "# nothing\n"} {
		if _, err := LoadOBJ([]byte(src)); err == nil {
			t.Fatalf("accepted %q", src)
		}
	}
}

func binarySTL(header string, tris [][3]Vec3) []byte {
	var b bytes.Buffer
	h := make([]byte, 80)
	copy(h, header)
	b.Write(h)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(tris)))
	for _, t := range tris {
		_ = binary.Write(&b, binary.LittleEndian, [3]float32{})
		for _, v := range t {
			_ = binary.Write(&b, binary.LittleEndian, [3]float32{float32(v.X), float32(v.Y), float32(v.Z)})
		}
		_ = binary.Write(&b, binary.LittleEndian, uint16(0))
	}
	return b.Bytes()
}

func TestSTLASCIIAndBinaryIncludingBinaryThatStartsWithSolid(t *testing.T) {
	ascii := `solid cube part
  facet normal 0 0 1
    outer loop
      vertex 0 0 0
      vertex 1 0 0
      vertex 1 1 0
    endloop
  endfacet
  facet normal 0 0 1
    outer loop
      vertex 0 0 0
      vertex 1 1 0
      vertex 0 1 0
    endloop
  endfacet
endsolid cube part
`
	s, err := LoadSTL([]byte(ascii))
	if err != nil {
		t.Fatal(err)
	}
	if s.TriangleCount() != 2 || s.Meshes[0].Name != "cube part" || s.UpAxis() != (Vec3{Z: 1}) {
		t.Fatalf("ascii: %d triangles, name %q", s.TriangleCount(), s.Meshes[0].Name)
	}
	tris := [][3]Vec3{{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}}, {{0, 0, 1}, {1, 0, 1}, {0, 1, 1}}, {{0, 0, 2}, {1, 0, 2}, {0, 1, 2}}}
	for _, header := range []string{"binary", "solid exported by a CAD tool"} {
		data := binarySTL(header, tris)
		for _, load := range []func([]byte) (*Scene, error){LoadSTL, func(d []byte) (*Scene, error) { return Load("part.stl", d) }, func(d []byte) (*Scene, error) { return Load("noext", d) }} {
			s, err := load(data)
			if err != nil {
				t.Fatalf("%q: %v", header, err)
			}
			if s.TriangleCount() != 3 || s.Meshes[0].Positions[6] != (Vec3{0, 0, 2}) {
				t.Fatalf("%q: %d triangles", header, s.TriangleCount())
			}
		}
	}
	// A binary file with "solid" and trailing bytes still reads as binary.
	data := append(binarySTL("solid x", tris), 0, 0, 0)
	if s, err := LoadSTL(data); err != nil || s.TriangleCount() != 3 {
		t.Fatalf("binary with trailing bytes: %v", err)
	}
	// A count larger than the data is an error, not a large allocation.
	short := binarySTL("x", tris)
	binary.LittleEndian.PutUint32(short[80:], 1<<30)
	if _, err := LoadSTL(short); err == nil {
		t.Fatal("accepted a binary STL with a false triangle count")
	}
}

const plyHeaderText = `ply
format %s 1.0
comment made by a test
element vertex 4
property float x
property float y
property float z
property uchar red
property uchar green
property uchar blue
element face 2
property list uchar int vertex_indices
element extra 1
property list int short stuff
end_header
`

func TestPLYASCIIAndBinaryWithColors(t *testing.T) {
	type vertex struct {
		p   [3]float32
		rgb [3]uint8
	}
	verts := []vertex{{[3]float32{0, 0, 0}, [3]uint8{255, 0, 0}}, {[3]float32{1, 0, 0}, [3]uint8{0, 255, 0}}, {[3]float32{1, 1, 0}, [3]uint8{0, 0, 255}}, {[3]float32{0, 1, 0}, [3]uint8{9, 9, 9}}}
	check := func(name string, s *Scene, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m := s.Meshes[0]
		if len(m.Positions) != 4 || len(m.Triangles) != 3 || m.Positions[2] != (Vec3{1, 1, 0}) {
			t.Fatalf("%s: %d positions, %d triangles", name, len(m.Positions), len(m.Triangles))
		}
		if m.VertexColors[1] != (color.RGBA{0, 255, 0, 255}) {
			t.Fatalf("%s: colors %v", name, m.VertexColors)
		}
		if m.Triangles[1] != [3]uint32{0, 2, 3} || m.Triangles[2] != [3]uint32{3, 2, 1} {
			t.Fatalf("%s: faces %v", name, m.Triangles)
		}
	}
	ascii := strings.Replace(plyHeaderText, "%s", "ascii", 1) + "0 0 0 255 0 0\n1 0 0 0 255 0\n1 1 0 0 0 255\n0 1 0 9 9 9\n4 0 1 2 3\n3 3 2 1\n2 7 8\n"
	s, err := LoadPLY([]byte(ascii))
	check("ascii", s, err)
	for _, order := range []struct {
		name string
		bo   binary.ByteOrder
	}{{"binary_little_endian", binary.LittleEndian}, {"binary_big_endian", binary.BigEndian}} {
		var b bytes.Buffer
		b.WriteString(strings.Replace(plyHeaderText, "%s", order.name, 1))
		for _, v := range verts {
			_ = binary.Write(&b, order.bo, v.p)
			b.Write(v.rgb[:])
		}
		b.WriteByte(4)
		_ = binary.Write(&b, order.bo, [4]int32{0, 1, 2, 3})
		b.WriteByte(3)
		_ = binary.Write(&b, order.bo, [3]int32{3, 2, 1})
		_ = binary.Write(&b, order.bo, int32(2))
		_ = binary.Write(&b, order.bo, [2]int16{7, 8})
		s, err := Load("mesh.ply", b.Bytes())
		check(order.name, s, err)
	}
}

func TestPLYPointCloudAndErrors(t *testing.T) {
	cloud := "ply\nformat ascii 1.0\nelement vertex 2\nproperty double x\nproperty double y\nproperty double z\nend_header\n1 2 3\n4 5 6\n"
	s, err := LoadPLY([]byte(cloud))
	if err != nil || s.PointCount() != 2 {
		t.Fatalf("point cloud: %v", err)
	}
	for _, bad := range []string{
		"ply\nformat ascii 1.0\nelement vertex 1000000000\nproperty float x\nproperty float y\nproperty float z\nend_header\n0 0 0\n",
		"ply\nformat ascii 1.0\nelement vertex 1\nproperty float x\nend_header\n0\n",
		"ply\nformat binary_little_endian 1.0\nelement vertex 1\nproperty float x\nproperty float y\nproperty float z\nend_header\n\x00",
		"ply\nformat ascii 1.0\nelement vertex 3\nproperty float x\nproperty float y\nproperty float z\nelement face 1\nproperty list uchar int vertex_indices\nend_header\n0 0 0\n1 0 0\n0 1 0\n3 0 1 9\n",
		"ply\nformat weird 1.0\nend_header\n",
		"ply\nproperty float x\nend_header\n",
	} {
		if _, err := LoadPLY([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestOFFWithVertexAndFaceColors(t *testing.T) {
	src := `COFF
# a square and a triangle
5 2 0
0 0 0 255 0 0 255
1 0 0 0 255 0 255
1 1 0 0 0 255 255
0 1 0 255 255 255 255
2 2 0 0.5 0.5 0.5 1
4 0 1 2 3 0 0 255
3 2 4 1
`
	s, err := Load("shape.off", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	m := s.Meshes[0]
	if len(m.Positions) != 5 || len(m.Triangles) != 3 {
		t.Fatalf("%d positions, %d triangles", len(m.Positions), len(m.Triangles))
	}
	if m.VertexColors[1] != (color.RGBA{0, 255, 0, 255}) || m.VertexColors[4] != (color.RGBA{127, 127, 127, 255}) {
		t.Fatalf("vertex colors %v", m.VertexColors)
	}
	if len(m.FaceColors) != 3 || m.FaceColors[0] != (color.RGBA{0, 0, 255, 255}) || m.FaceColors[2] != defaultMeshColor {
		t.Fatalf("face colors %v", m.FaceColors)
	}
	inline := "OFF 3 1 0\n0 0 0\n1 0 0\n0 1 0\n3 0 1 2\n"
	if s, err := LoadOFF([]byte(inline)); err != nil || s.TriangleCount() != 1 {
		t.Fatalf("counts on the header line: %v", err)
	}
	for _, bad := range []string{"OFF\n3 1 0\n0 0 0\n1 0 0\n", "OFF\n1 1 0\n0 0 0\n3 0 0 5\n", "OFF\n-1 0 0\n", "OFF\n99999999 1 0\n"} {
		if _, err := LoadOFF([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestLoadPicksParserByContentAndExtension(t *testing.T) {
	if !Supported("A.OBJ") || !Supported("x.stl") || !Supported("x.ply") || !Supported("x.off") || Supported("x.json") || Supported("obj") {
		t.Fatal("Supported is wrong")
	}
	s, err := Load("model.txt", []byte(objFixture))
	if err != nil || s.Title != "model.txt" || s.TriangleCount() != 3 {
		t.Fatalf("OBJ by content: %v", err)
	}
	if _, err := Load("x.obj", []byte("hello")); err == nil {
		t.Fatal("empty OBJ accepted")
	}
	if _, err := Load("x.bin", []byte{1, 2, 3}); !errors.Is(err, ErrFormat) {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := Load("x.obj", make([]byte, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the byte limit: %v", err)
	}
	fig := `{"data":[{"type":"scatter3d","x":[0,1],"y":[0,1],"z":[0,1]}],"layout":{}}`
	if s, err := Load("fig.json", []byte(fig)); err != nil || s.PointCount() != 2 {
		t.Fatalf("Plotly by content: %v", err)
	}
}

// fixtures are valid inputs of every format, used to make malformed ones.
func fixtures() map[string][]byte {
	tris := [][3]Vec3{{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}}}
	square, squareText := squareGLTF("")
	_, embedded := squareGLTF("data:")
	all := map[string][]byte{
		"g.glb":  glb(squareText, square.bin),
		"h.gltf": embedded,
		"a.obj":  []byte(objFixture),
		"b.stl":  binarySTL("solid b", tris),
		"c.stl":  []byte("solid c\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid\n"),
		"d.ply":  []byte(strings.Replace(plyHeaderText, "%s", "ascii", 1) + "0 0 0 255 0 0\n1 0 0 0 255 0\n1 1 0 0 0 255\n0 1 0 9 9 9\n4 0 1 2 3\n3 3 2 1\n2 7 8\n"),
		"e.off":  []byte("COFF\n3 1 0\n0 0 0 1 0 0 1\n1 0 0 0 1 0 1\n0 1 0 0 0 1 1\n3 0 1 2 255 0 0\n"),
		"f.json": []byte(`{"data":[{"type":"mesh3d","x":{"dtype":"f8","bdata":"AAAAAAAAAAAAAAAAAADwPwAAAAAAAAAA"},"y":[0,0,1],"z":[0,0,0],"i":[0],"j":[1],"k":[2],` +
			`"intensity":[0,1,2],"colorscale":"Viridis"},{"type":"surface","z":[[1,2],[3,4]]},{"type":"cone"}],"layout":{"scene":{"camera":{"eye":{"x":1,"y":1,"z":1}}}}}`),
	}
	maps.Copy(all, moreFixtures())
	return all
}

func TestMalformedInputNeverPanics(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for name, data := range fixtures() {
		if _, err := Load(name, data); err != nil {
			t.Fatalf("fixture %s: %v", name, err)
		}
		for cut := 0; cut <= len(data); cut++ {
			_, _ = Load(name, data[:cut])
		}
		for range 300 {
			mutated := append([]byte(nil), data...)
			for range 1 + rng.IntN(6) {
				i := rng.IntN(len(mutated))
				switch rng.IntN(3) {
				case 0:
					mutated[i] = byte(rng.IntN(256))
				case 1:
					mutated = append(mutated[:i], mutated[i+1:]...)
				default:
					mutated = append(mutated[:i], append([]byte("-9e999 "), mutated[i:]...)...)
				}
				if len(mutated) == 0 {
					break
				}
			}
			if s, err := Load(name, mutated); err == nil {
				// Whatever loads must also render.
				NewRenderer().Render(s, NewCamera(s), Options{Width: 16, Height: 16, Style: SolidAndWireframe, Axes: true})
			}
		}
	}
	garbage := make([]byte, 4096)
	for range 50 {
		for i := range garbage {
			garbage[i] = byte(rng.IntN(256))
		}
		for _, name := range []string{"x.obj", "x.stl", "x.ply", "x.off", "x.gltf", "x.glb", "x.pcd", "x.las", "x.xyz", "x.3mf", "x"} {
			_, _ = Load(name, garbage)
		}
		_, _ = FromPlotly(garbage)
	}
}

func FuzzLoad(f *testing.F) {
	for name, data := range fixtures() {
		f.Add(name, data)
	}
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		s, err := Load(name, data)
		if err != nil {
			return
		}
		if !s.Drawable() {
			t.Fatal("Load returned a scene with nothing to draw")
		}
		NewRenderer().Render(s, NewCamera(s), Options{Width: 8, Height: 8})
	})
}

func TestNonFinitePositionsDoNotBreakBounds(t *testing.T) {
	s := &Scene{Points: []*PointSet{{Positions: []Vec3{{math.NaN(), 0, 0}, {1, 2, 3}, {math.Inf(1), 0, 0}}}}}
	b := s.Bounds()
	if !b.Valid || b.Min != (Vec3{1, 2, 3}) || b.Max != (Vec3{1, 2, 3}) {
		t.Fatalf("bounds %+v", b)
	}
}
