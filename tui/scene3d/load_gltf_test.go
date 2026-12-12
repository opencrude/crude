package scene3d

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image/color"
	"math"
	"strings"
	"testing"
)

// gltfBuilder makes small glTF files: it packs typed arrays into one buffer
// and writes a buffer view and an accessor for each.
type gltfBuilder struct {
	bin       []byte
	views     []map[string]any
	accessors []map[string]any
}

// add packs data as one buffer view and returns the index of an accessor of
// count elements over it. extra adds or replaces accessor members.
func (b *gltfBuilder) add(data []byte, kind int, typ string, count int, extra map[string]any) int {
	for len(b.bin)%4 != 0 {
		b.bin = append(b.bin, 0)
	}
	b.views = append(b.views, map[string]any{"buffer": 0, "byteOffset": len(b.bin), "byteLength": len(data)})
	b.bin = append(b.bin, data...)
	a := map[string]any{"bufferView": len(b.views) - 1, "componentType": kind, "type": typ, "count": count}
	for k, v := range extra {
		a[k] = v
	}
	b.accessors = append(b.accessors, a)
	return len(b.accessors) - 1
}

// doc returns the glTF JSON. uri names the buffer: "" for the GLB binary
// chunk, "data:" for an embedded base64 buffer, or a relative file name.
func (b *gltfBuilder) doc(uri string, rest map[string]any) []byte {
	buffer := map[string]any{"byteLength": len(b.bin)}
	switch {
	case uri == "data:":
		buffer["uri"] = "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(b.bin)
	case uri != "":
		buffer["uri"] = uri
	}
	doc := map[string]any{"asset": map[string]any{"version": "2.0"}, "buffers": []any{buffer},
		"bufferViews": b.views, "accessors": b.accessors}
	for k, v := range rest {
		doc[k] = v
	}
	out, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return out
}

// glb packs JSON and a binary chunk into a GLB container.
func glb(text, bin []byte) []byte {
	text = append([]byte(nil), text...)
	for len(text)%4 != 0 {
		text = append(text, ' ')
	}
	bin = append([]byte(nil), bin...)
	for len(bin)%4 != 0 {
		bin = append(bin, 0)
	}
	var out bytes.Buffer
	total := 12 + 8 + len(text)
	if len(bin) > 0 {
		total += 8 + len(bin)
	}
	_ = binary.Write(&out, binary.LittleEndian, []uint32{0x46546C67, 2, uint32(total), uint32(len(text)), glbChunkJSON})
	out.Write(text)
	if len(bin) > 0 {
		_ = binary.Write(&out, binary.LittleEndian, []uint32{uint32(len(bin)), glbChunkBIN})
		out.Write(bin)
	}
	return out.Bytes()
}

func f32s(v ...float32) []byte {
	out := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(x))
	}
	return out
}

func u16s(v ...uint16) []byte {
	out := make([]byte, 2*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint16(out[2*i:], x)
	}
	return out
}

func u32s(v ...uint32) []byte {
	out := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(out[4*i:], x)
	}
	return out
}

// squareGLTF is a unit square in z = 0, as two indexed triangles, under a
// node that moves it by (10, 0, 0) and scales it by 2, with a red material.
func squareGLTF(uri string) (*gltfBuilder, []byte) {
	b := &gltfBuilder{}
	pos := b.add(f32s(0, 0, 0, 1, 0, 0, 1, 1, 0, 0, 1, 0), gltfFloat, "VEC3", 4, nil)
	idx := b.add(u16s(0, 1, 2, 0, 2, 3), gltfUnsignedShort, "SCALAR", 6, nil)
	doc := b.doc(uri, map[string]any{
		"scene":  0,
		"scenes": []any{map[string]any{"nodes": []int{0}}},
		"nodes": []any{map[string]any{"mesh": 0, "translation": []float64{10, 0, 0}, "scale": []float64{2, 2, 2},
			"name": "square"}},
		"meshes": []any{map[string]any{"name": "Square", "primitives": []any{map[string]any{
			"attributes": map[string]int{"POSITION": pos}, "indices": idx, "material": 0}}}},
		"materials": []any{map[string]any{"pbrMetallicRoughness": map[string]any{"baseColorFactor": []float64{1, 0, 0, 1}}}},
	})
	return b, doc
}

func TestGLTFEmbeddedBufferIndicesTransformAndMaterial(t *testing.T) {
	_, doc := squareGLTF("data:")
	s, err := Load("square.gltf", doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Meshes) != 1 || s.TriangleCount() != 2 || s.Title != "square.gltf" || s.UpAxis() != (Vec3{Y: 1}) {
		t.Fatalf("scene %+v", s)
	}
	m := s.Meshes[0]
	if m.Name != "Square" || m.Positions[2] != (Vec3{12, 2, 0}) || m.Positions[0] != (Vec3{10, 0, 0}) {
		t.Fatalf("transform not applied: %v", m.Positions)
	}
	if m.Triangles[1] != [3]uint32{0, 2, 3} {
		t.Fatalf("indices %v", m.Triangles)
	}
	if m.Color != color3(255, 0, 0) || m.VertexColors != nil {
		t.Fatalf("material color %v %v", m.Color, m.VertexColors)
	}
	if len(s.Unsupported) != 0 {
		t.Fatalf("unsupported %v", s.Unsupported)
	}
}

func TestGLTFExternalBufferReadsOnlyInsideTheFolder(t *testing.T) {
	b, doc := squareGLTF("parts/square%20data.bin")
	var asked []string
	read := func(rel string) ([]byte, error) {
		asked = append(asked, rel)
		return b.bin, nil
	}
	s, err := LoadWithResources("model.gltf", doc, read)
	if err != nil {
		t.Fatal(err)
	}
	if s.TriangleCount() != 2 || len(asked) != 1 || asked[0] != "parts/square data.bin" {
		t.Fatalf("triangles %d, asked %q", s.TriangleCount(), asked)
	}
	if _, err := Load("model.gltf", doc); !errors.Is(err, ErrResource) {
		t.Fatalf("no reader: %v", err)
	}
	failing := func(string) ([]byte, error) { return nil, errors.New("file not found") }
	if _, err := LoadWithResources("model.gltf", doc, failing); !errors.Is(err, ErrResource) || !strings.Contains(err.Error(), "file not found") {
		t.Fatalf("read failure: %v", err)
	}
	short := func(string) ([]byte, error) { return b.bin[:8], nil }
	if _, err := LoadWithResources("model.gltf", doc, short); !errors.Is(err, ErrFormat) {
		t.Fatalf("short buffer: %v", err)
	}

	for _, uri := range []string{"../square.bin", "parts/../../square.bin", "%2e%2e/square.bin", "/etc/square.bin",
		"http://example.com/square.bin", "file:///square.bin", `C:\square.bin`, `parts\square.bin`, "c:square.bin",
		"square.bin?x=1", "%zz", ".", "parts/..", "%00.bin"} {
		asked = nil
		_, doc := squareGLTF(uri)
		_, err := LoadWithResources("model.gltf", doc, read)
		if !errors.Is(err, ErrResource) || len(asked) != 0 {
			t.Fatalf("%q: err %v, asked %q", uri, err, asked)
		}
	}
	// A clean path inside a subfolder is allowed, and ./ is removed.
	asked = nil
	_, doc = squareGLTF("./parts/./x.bin")
	if _, err := LoadWithResources("model.gltf", doc, read); err != nil || len(asked) != 1 || asked[0] != "parts/x.bin" {
		t.Fatalf("clean path: %v %q", err, asked)
	}
}

func TestGLTFBinaryContainerWithHierarchyModesAndIndexSizes(t *testing.T) {
	b := &gltfBuilder{}
	// Four corners of a unit square.
	pos := b.add(f32s(0, 0, 0, 1, 0, 0, 1, 1, 0, 0, 1, 0), gltfFloat, "VEC3", 4, nil)
	u8 := b.add([]byte{0, 1, 2}, gltfUnsignedByte, "SCALAR", 3, nil)
	u32 := b.add(u32s(0, 1, 2, 3), gltfUnsignedInt, "SCALAR", 4, nil)
	// The parent moves by (0, 0, 5); the child, by a column-major matrix,
	// scales X by 3 and moves by (1, 0, 0). The parent also turns 90° around
	// Z, so the child's X axis points along +Y.
	half := math.Sqrt(.5)
	doc := b.doc("", map[string]any{
		"scenes": []any{map[string]any{"nodes": []int{0}}},
		"nodes": []any{
			map[string]any{"translation": []float64{0, 0, 5}, "rotation": []float64{0, 0, half, half}, "children": []int{1}},
			map[string]any{"mesh": 0, "matrix": []float64{3, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 1}},
		},
		"meshes": []any{map[string]any{"primitives": []any{
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "indices": u8},
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "indices": u32, "mode": gltfTriangleStrip},
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "mode": gltfTriangleFan},
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "indices": u32, "mode": gltfLineLoop},
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "mode": gltfPoints},
		}}},
	})
	s, err := Load("model", glb(doc, b.bin))
	if err != nil {
		t.Fatal(err)
	}
	// 1 triangle + 2 from the strip + 2 from the fan.
	if s.TriangleCount() != 5 || s.SegmentCount() != 4 || s.PointCount() != 4 {
		t.Fatalf("%d triangles, %d segments, %d points", s.TriangleCount(), s.SegmentCount(), s.PointCount())
	}
	m := s.Meshes[0]
	if len(m.Positions) != 12 {
		t.Fatalf("%d positions", len(m.Positions))
	}
	// Corner (1, 0, 0): child → (4, 0, 0); parent turns it to (0, 4, 0) and
	// moves it to (0, 4, 5).
	if p := m.Positions[1]; math.Abs(p.X) > 1e-9 || math.Abs(p.Y-4) > 1e-9 || math.Abs(p.Z-5) > 1e-9 {
		t.Fatalf("corner 1 at %v", p)
	}
	if m.Triangles[0] != [3]uint32{0, 1, 2} || m.Triangles[1] != [3]uint32{4, 5, 6} || m.Triangles[2] != [3]uint32{6, 5, 7} {
		t.Fatalf("strip %v", m.Triangles[:3])
	}
	if m.Triangles[3] != [3]uint32{8, 9, 10} || m.Triangles[4] != [3]uint32{8, 10, 11} {
		t.Fatalf("fan %v", m.Triangles[3:])
	}
	if got := s.Lines[0].Segments; got[3] != [2]uint32{3, 0} {
		t.Fatalf("line loop %v", got)
	}
	if m.Color != defaultMeshColor {
		t.Fatalf("a primitive without a material uses %v", m.Color)
	}
}

func TestGLTFInterleavedColorsNormalsAndTextures(t *testing.T) {
	b := &gltfBuilder{}
	// One interleaved view: position (12 bytes) + RGBA8 color (4 bytes),
	// stride 16.
	var data []byte
	corners := [][3]float32{{0, 0, 0}, {1, 0, 0}, {0, 1, 0}}
	colors := [][4]byte{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}}
	for i := range corners {
		data = append(data, f32s(corners[i][0], corners[i][1], corners[i][2])...)
		data = append(data, colors[i][:]...)
	}
	pos := b.add(data, gltfFloat, "VEC3", 3, nil)
	b.views[len(b.views)-1]["byteStride"] = 16
	b.accessors = append(b.accessors, map[string]any{"bufferView": len(b.views) - 1, "byteOffset": 12,
		"componentType": gltfUnsignedByte, "normalized": true, "type": "VEC4", "count": 3})
	col := len(b.accessors) - 1
	nrm := b.add(f32s(0, 0, 1, 0, 0, 1, 0, 0, 1), gltfFloat, "VEC3", 3, nil)
	doc := b.doc("data:", map[string]any{
		"nodes": []any{map[string]any{"mesh": 0, "scale": []float64{1, 1, -4}}},
		"meshes": []any{map[string]any{"primitives": []any{map[string]any{
			"attributes": map[string]int{"POSITION": pos, "COLOR_0": col, "NORMAL": nrm, "TEXCOORD_0": nrm},
			"material":   0, "targets": []any{map[string]int{"POSITION": pos}}}}}},
		"materials":  []any{map[string]any{"pbrMetallicRoughness": map[string]any{"baseColorTexture": map[string]any{"index": 0}}}},
		"animations": []any{map[string]any{}},
	})
	s, err := Load("colors.gltf", doc)
	if err != nil {
		t.Fatal(err)
	}
	m := s.Meshes[0]
	want := []color.RGBA{color3(255, 0, 0), color3(0, 255, 0), color3(0, 0, 255)}
	for i, c := range want {
		if m.VertexColors[i] != c {
			t.Fatalf("color %d = %v, want %v", i, m.VertexColors[i], c)
		}
	}
	if m.Positions[2] != (Vec3{0, 1, 0}) {
		t.Fatalf("stride or offset ignored: %v", m.Positions)
	}
	// A negative scale flips the normal matrix; the normal stays unit length
	// and along Z.
	if len(m.Normals) != 3 || math.Abs(math.Abs(m.Normals[0].Z)-1) > 1e-9 {
		t.Fatalf("normals %v", m.Normals)
	}
	if got := strings.Join(s.Unsupported, ","); got != "morph targets,textures,animations" {
		t.Fatalf("unsupported %q", got)
	}
}

func TestGLTFMixedMaterialsGiveVertexColors(t *testing.T) {
	b := &gltfBuilder{}
	pos := b.add(f32s(0, 0, 0, 1, 0, 0, 0, 1, 0), gltfFloat, "VEC3", 3, nil)
	nrm := b.add(f32s(0, 0, 1, 0, 0, 1, 0, 0, 1), gltfFloat, "VEC3", 3, nil)
	doc := b.doc("data:", map[string]any{
		"meshes": []any{map[string]any{"primitives": []any{
			map[string]any{"attributes": map[string]int{"POSITION": pos}, "material": 0},
			map[string]any{"attributes": map[string]int{"POSITION": pos, "NORMAL": nrm}, "material": 1},
		}}},
		"materials": []any{
			map[string]any{"pbrMetallicRoughness": map[string]any{"baseColorFactor": []float64{0, 0, 1, 1}}},
			map[string]any{"pbrMetallicRoughness": map[string]any{"baseColorFactor": []float64{0.21404114, 0.21404114, 0.21404114, 1}}},
		},
	})
	s, err := Load("mixed.gltf", doc)
	if err != nil {
		t.Fatal(err)
	}
	m := s.Meshes[0]
	if len(m.VertexColors) != 6 || m.VertexColors[0] != color3(0, 0, 255) || m.VertexColors[5] != color3(128, 128, 128) {
		t.Fatalf("vertex colors %v", m.VertexColors)
	}
	if len(m.Normals) != 6 || m.Normals[0] != (Vec3{}) || m.Normals[3] != (Vec3{Z: 1}) {
		t.Fatalf("normals %v", m.Normals)
	}
}

func TestGLTFRefusesBrokenAndUnsupportedFiles(t *testing.T) {
	square := func(edit func(doc map[string]any)) []byte {
		_, text := squareGLTF("data:")
		var doc map[string]any
		if err := json.Unmarshal(text, &doc); err != nil {
			t.Fatal(err)
		}
		edit(doc)
		out, _ := json.Marshal(doc)
		return out
	}
	accessor := func(doc map[string]any, i int) map[string]any {
		return doc["accessors"].([]any)[i].(map[string]any)
	}
	primitive := func(doc map[string]any) map[string]any {
		return doc["meshes"].([]any)[0].(map[string]any)["primitives"].([]any)[0].(map[string]any)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"not JSON", []byte("{nope"), ErrFormat},
		{"no version", square(func(d map[string]any) { d["asset"] = map[string]any{} }), ErrFormat},
		{"glTF 1", square(func(d map[string]any) { d["asset"] = map[string]any{"version": "1.0"} }), ErrUnsupported},
		{"min version", square(func(d map[string]any) { d["asset"] = map[string]any{"version": "2.1", "minVersion": "2.1"} }), ErrUnsupported},
		{"draco", square(func(d map[string]any) { d["extensionsRequired"] = []string{"KHR_draco_mesh_compression"} }), ErrUnsupported},
		{"meshopt", square(func(d map[string]any) { d["extensionsRequired"] = []string{"EXT_meshopt_compression"} }), ErrUnsupported},
		{"sparse", square(func(d map[string]any) { accessor(d, 0)["sparse"] = map[string]any{"count": 1} }), ErrUnsupported},
		{"index out of range", square(func(d map[string]any) { accessor(d, 1)["count"] = 6; accessor(d, 0)["count"] = 2 }), ErrFormat},
		{"accessor past view", square(func(d map[string]any) { accessor(d, 0)["count"] = 5 }), ErrFormat},
		{"huge offset", square(func(d map[string]any) { accessor(d, 0)["byteOffset"] = int64(1) << 62 }), ErrFormat},
		{"bad stride", square(func(d map[string]any) { d["bufferViews"].([]any)[0].(map[string]any)["byteStride"] = 6 }), ErrFormat},
		{"view past buffer", square(func(d map[string]any) { d["bufferViews"].([]any)[0].(map[string]any)["byteLength"] = 999 }), ErrFormat},
		{"float indices", square(func(d map[string]any) { accessor(d, 1)["componentType"] = gltfFloat }), ErrFormat},
		{"no position", square(func(d map[string]any) { primitive(d)["attributes"] = map[string]int{} }), ErrFormat},
		{"bad mode", square(func(d map[string]any) { primitive(d)["mode"] = 9 }), ErrFormat},
		{"missing material", square(func(d map[string]any) { primitive(d)["material"] = 7 }), ErrFormat},
		{"node loop", square(func(d map[string]any) {
			d["nodes"] = []any{map[string]any{"children": []int{1}}, map[string]any{"mesh": 0, "children": []int{0}}}
		}), ErrFormat},
		{"missing scene", square(func(d map[string]any) { d["scene"] = 4 }), ErrFormat},
		{"bad matrix", square(func(d map[string]any) {
			d["nodes"] = []any{map[string]any{"mesh": 0, "matrix": []float64{1, 2, 3}}}
		}), ErrFormat},
		{"bad base64", square(func(d map[string]any) {
			d["buffers"] = []any{map[string]any{"uri": "data:application/octet-stream;base64,@@@", "byteLength": 4}}
		}), ErrFormat},
		{"empty scene", square(func(d map[string]any) { d["scenes"] = []any{map[string]any{}} }), ErrEmpty},
		{"GLB cut short", glb([]byte(`{}`), nil)[:16], ErrFormat},
		{"GLB version 1", func() []byte { g := glb([]byte(`{}`), nil); g[4] = 1; return g }(), ErrUnsupported},
		{"GLB long length", func() []byte { g := glb([]byte(`{}`), nil); g[8] = 200; return g }(), ErrFormat},
		{"GLB chunk past end", func() []byte { g := glb([]byte(`{}`), nil); g[12] = 200; return g }(), ErrFormat},
		{"GLB without binary chunk", func() []byte { _, text := squareGLTF(""); return glb(text, nil) }(), ErrFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load("x.gltf", tc.data); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGLTFPicksTheLoaderByExtensionAndMagic(t *testing.T) {
	for _, name := range []string{"a.gltf", "a.GLB", "a.glb"} {
		if !Supported(name) {
			t.Fatalf("%s is not supported", name)
		}
	}
	b, doc := squareGLTF("")
	for _, name := range []string{"a.glb", "a.bin", "a"} {
		if s, err := Load(name, glb(doc, b.bin)); err != nil || s.TriangleCount() != 2 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// A .gltf file is JSON; without the extension it is not a Plotly figure.
	_, doc = squareGLTF("data:")
	if _, err := Load("a.gltf", doc); err != nil {
		t.Fatal(err)
	}
}

func TestGLTFSmoothNormalsShadeCornersApart(t *testing.T) {
	// A flat quad facing the camera: with flat shading every pixel has the
	// same color; with normals that lean apart, the corners differ.
	light := Light{Direction: Vec3{Z: -1}, Ambient: .2, Diffuse: .8}
	flat := quad(0, 2.5, color3(200, 200, 200))
	smooth := quad(0, 2.5, color3(200, 200, 200))
	smooth.Normals = []Vec3{{Z: 1}, Vec3{X: 1, Z: 1}.Normalize(), {X: 1}, {}}
	opts := Options{Width: 64, Height: 64, Background: bg, Light: light}
	a := NewRenderer().Render(&Scene{Meshes: []*Mesh{flat}}, frontCamera(3), opts)
	if pixel(a, 16, 44) != pixel(a, 48, 44) || pixel(a, 16, 44) == bg {
		t.Fatal("flat shading varies across a flat face")
	}
	img := NewRenderer().Render(&Scene{Meshes: []*Mesh{smooth}}, frontCamera(3), opts)
	left, right := pixel(img, 16, 44), pixel(img, 48, 44)
	if left.R <= right.R {
		t.Fatalf("smooth shading did not darken toward the side normal: left %v right %v", left, right)
	}
}
