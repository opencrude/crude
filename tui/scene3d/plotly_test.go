package scene3d

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"
	"testing"
)

func typed(dtype string, values []float64, shape string) string {
	var buf []byte
	for _, v := range values {
		switch dtype {
		case "i1":
			buf = append(buf, byte(int8(v)))
		case "u1":
			buf = append(buf, byte(v))
		case "i2":
			buf = binary.LittleEndian.AppendUint16(buf, uint16(int16(v)))
		case "u2":
			buf = binary.LittleEndian.AppendUint16(buf, uint16(v))
		case "i4":
			buf = binary.LittleEndian.AppendUint32(buf, uint32(int32(v)))
		case "u4":
			buf = binary.LittleEndian.AppendUint32(buf, uint32(v))
		case "f4":
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(float32(v)))
		case "f8":
			buf = binary.LittleEndian.AppendUint64(buf, math.Float64bits(v))
		}
	}
	out := fmt.Sprintf(`{"dtype":%q,"bdata":%q`, dtype, base64.StdEncoding.EncodeToString(buf))
	if shape != "" {
		out += fmt.Sprintf(`,"shape":%q`, shape)
	}
	return out + "}"
}

func TestTypedArraysOfEveryDtype(t *testing.T) {
	cases := map[string][]float64{
		"i1": {-128, 0, 127}, "u1": {0, 200, 255}, "i2": {-30000, 5, 30000}, "u2": {0, 60000, 7},
		"i4": {-2e9, 1, 2e9}, "u4": {0, 4e9, 3}, "f4": {-1.5, 0.25, 1e10}, "f8": {math.Pi, -1e-300, 1e300},
	}
	for dtype, want := range cases {
		got, err := plotlyNumbers(json.RawMessage(typed(dtype, want, "")))
		if err != nil {
			t.Fatalf("%s: %v", dtype, err)
		}
		for i := range want {
			if dtype == "f4" && got[i] != float64(float32(want[i])) || dtype != "f4" && got[i] != want[i] {
				t.Fatalf("%s[%d] = %v, want %v", dtype, i, got[i], want[i])
			}
		}
	}
	m, err := plotlyMatrix(json.RawMessage(typed("f8", []float64{1, 2, 3, 4, 5, 6}, "2, 3")))
	if err != nil || len(m) != 2 || len(m[1]) != 3 || m[1][2] != 6 {
		t.Fatalf("2-D typed array: %v %v", m, err)
	}
	for _, bad := range []string{
		`{"dtype":"f8","bdata":"AAAA"}`, `{"dtype":"c16","bdata":""}`, `{"dtype":"f8","bdata":"!!"}`,
		typed("f8", []float64{1, 2, 3}, "2, 2"), typed("f8", []float64{1}, "1, 1, 1"),
	} {
		if _, err := plotlyMatrix(json.RawMessage(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	plain, err := plotlyNumbers(json.RawMessage(`[1, null, "2.5", "x", -3e2, true]`))
	if err != nil || plain[0] != 1 || !math.IsNaN(plain[1]) || plain[2] != 2.5 || !math.IsNaN(plain[3]) || plain[4] != -300 || plain[5] != 1 {
		t.Fatalf("plain array %v %v", plain, err)
	}
	rows, err := plotlyMatrix(json.RawMessage(`[[1,2],` + typed("i2", []float64{3, 4}, "") + `]`))
	if err != nil || rows[1][1] != 4 {
		t.Fatalf("rows of mixed encodings: %v %v", rows, err)
	}
}

func TestPlotlyMesh3DWithIntensityAndTypedArrays(t *testing.T) {
	fig := `{"data":[{"type":"mesh3d","name":"tetra",
		"x":` + typed("f4", []float64{0, 1, 0, 0}, "") + `,
		"y":` + typed("f8", []float64{0, 0, 1, 0}, "") + `,
		"z":[0,0,0,1],
		"i":` + typed("u1", []float64{0, 0, 0, 1}, "") + `,
		"j":` + typed("i4", []float64{1, 2, 3, 2}, "") + `,
		"k":[2,3,1,3],
		"intensity":[0,1,2,3],"colorscale":"Viridis","reversescale":false}],
		"layout":{"title":{"text":"A tetrahedron"},"scene":{"xaxis":{"title":{"text":"Width"}},"zaxis":{"title":"Height"}}}}`
	s, err := FromPlotly([]byte(fig))
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "A tetrahedron" || s.AxisLabels != [3]string{"Width", "y", "Height"} || s.UpAxis() != (Vec3{Z: 1}) {
		t.Fatalf("title %q labels %v", s.Title, s.AxisLabels)
	}
	m := s.Meshes[0]
	if m.Name != "tetra" || len(m.Triangles) != 4 || m.Triangles[3] != [3]uint32{1, 2, 3} {
		t.Fatalf("mesh %+v", m.Triangles)
	}
	viridis, _ := NamedColorscale("Viridis")
	if m.VertexColors[0] != viridis.At(0) || m.VertexColors[3] != viridis.At(1) || m.VertexColors[0] != (color.RGBA{0x44, 0x01, 0x54, 255}) {
		t.Fatalf("intensity colors %v", m.VertexColors)
	}
}

func TestPlotlyMeshColorSources(t *testing.T) {
	base := `"x":[0,1,0],"y":[0,0,1],"z":[0,0,0],"i":[0],"j":[1],"k":[2]`
	cases := []struct {
		extra string
		check func(m *Mesh) bool
	}{
		{`"color":"rgb(10,20,30)"`, func(m *Mesh) bool { return m.Color == color.RGBA{10, 20, 30, 255} && m.VertexColors == nil }},
		{`"facecolor":["#ff0000"]`, func(m *Mesh) bool { return m.FaceColors[0] == color.RGBA{255, 0, 0, 255} }},
		{`"vertexcolor":["red","lime","blue"]`, func(m *Mesh) bool { return m.VertexColors[1] == color.RGBA{0, 255, 0, 255} }},
		{`"intensity":[5],"intensitymode":"cell","colorscale":[[0,"black"],[1,"white"]]`, func(m *Mesh) bool { return len(m.FaceColors) == 1 }},
		{``, func(m *Mesh) bool { return m.Color == color.RGBA{0x63, 0x6e, 0xfa, 255} }},
	}
	for _, c := range cases {
		extra := c.extra
		if extra != "" {
			extra = "," + extra
		}
		s, err := FromPlotly([]byte(`{"data":[{"type":"mesh3d",` + base + extra + `}],"layout":{}}`))
		if err != nil || !c.check(s.Meshes[0]) {
			t.Fatalf("%s: %v %+v", c.extra, err, s)
		}
	}
	s, err := FromPlotly([]byte(`{"data":[{"type":"mesh3d","x":[0,1,0],"y":[0,0,1],"z":[0,0,0]},{"type":"scatter3d","x":[0],"y":[0],"z":[0]}]}`))
	if err != nil || len(s.Unsupported) != 1 || !strings.Contains(s.Unsupported[0], "mesh3d") {
		t.Fatalf("mesh3d without triangles: %v %v", err, s.Unsupported)
	}
}

func TestPlotlySurfaceGridAndColors(t *testing.T) {
	fig := `{"data":[{"type":"surface","z":` + typed("f8", []float64{0, 1, 2, 3, 4, math.NaN()}, "2, 3") + `,
		"x":[10,20,30],"y":[` + "100,200" + `],"colorscale":"Greys","cmin":0,"cmax":4}],"layout":{"scene":{"aspectmode":"data"}}}`
	s, err := FromPlotly([]byte(fig))
	if err != nil {
		t.Fatal(err)
	}
	m := s.Meshes[0]
	if len(m.Positions) != 6 || m.Positions[4] != (Vec3{20, 200, 4}) {
		t.Fatalf("positions %v", m.Positions)
	}
	// The second cell has a NaN corner, so only the first cell's two
	// triangles remain.
	if len(m.Triangles) != 2 {
		t.Fatalf("%d triangles, want 2", len(m.Triangles))
	}
	if m.VertexColors[0] != (color.RGBA{0, 0, 0, 255}) || m.VertexColors[4] != (color.RGBA{255, 255, 255, 255}) || m.VertexColors[2] != (color.RGBA{128, 128, 128, 255}) {
		t.Fatalf("colors %v", m.VertexColors)
	}
	// 2-D x and y coordinates.
	fig = `{"data":[{"type":"surface","z":[[0,0],[0,0]],"x":[[0,1],[0,1]],"y":[[0,0],[1,1]]}]}`
	if s, err = FromPlotly([]byte(fig)); err != nil || s.Meshes[0].Positions[3] != (Vec3{1, 1, 0}) {
		t.Fatalf("2-D coordinates: %v", err)
	}
}

func TestPlotlyScatter3DModesColorsAndSizes(t *testing.T) {
	fig := `{"data":[
		{"type":"scatter3d","mode":"markers","x":[0,1,2],"y":[0,1,2],"z":[0,null,2],
		 "marker":{"color":[0,5,10],"colorscale":"Hot","size":[3,4,5]}},
		{"type":"scatter3d","mode":"lines","x":[0,1,null,3],"y":[0,1,2,3],"z":[0,1,2,3],"line":{"color":"blue","width":4}},
		{"type":"scatter3d","x":[0,1],"y":[0,1],"z":[0,1],"marker":{"color":"red"}}
	],"layout":{}}`
	s, err := FromPlotly([]byte(fig))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Points) != 2 || len(s.Lines) != 2 {
		t.Fatalf("%d point sets, %d line sets", len(s.Points), len(s.Lines))
	}
	p := s.Points[0]
	hot, _ := NamedColorscale("hot")
	if len(p.Positions) != 2 || p.Colors[1] != hot.At(1) || p.Sizes[1] != 5 {
		t.Fatalf("markers %+v", p)
	}
	if l := s.Lines[0]; len(l.Segments) != 1 || l.Width != 4 || l.Color != (color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("a null breaks the line: %+v", l)
	}
	if s.Points[1].Color != (color.RGBA{255, 0, 0, 255}) {
		t.Fatal("lines+markers default lost the marker color")
	}
}

func TestPlotlyUnsupportedTracesAndCamera(t *testing.T) {
	fig := `{"data":[{"type":"cone"},{"type":"isosurface"},{"type":"cone"},{"type":"volume"},{"x":[1]},
		{"type":"scatter3d","visible":false,"x":[0],"y":[0],"z":[0]},
		{"type":"scatter3d","x":[0,10],"y":[0,1],"z":[0,1]}],
		"layout":{"scene":{"aspectmode":"cube","camera":{"eye":{"x":0,"y":-2,"z":0},"center":{"x":0,"y":0,"z":0},"up":{"x":0,"y":0,"z":1}}}}}`
	s, err := FromPlotly([]byte(fig))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Unsupported, ",") != "cone,isosurface,volume,scatter" {
		t.Fatalf("unsupported %v", s.Unsupported)
	}
	if s.PointCount() != 2 {
		t.Fatal("a hidden trace was drawn")
	}
	b := s.Bounds().Size()
	if !near(b.X, b.Y, 1e-9) || !near(b.X, b.Z, 1e-9) {
		t.Fatalf("cube aspect did not equalize axes: %v", b)
	}
	if s.Camera == nil || s.Camera.Eye.Y >= s.Camera.Target.Y || s.Camera.Up != (Vec3{Z: 1}) {
		t.Fatalf("camera hint %+v", s.Camera)
	}
	c := NewCamera(s)
	if eye := c.Eye().Sub(c.Target); eye.Y >= 0 || math.Abs(eye.X) > 1e-6 {
		t.Fatalf("camera does not look from -y: %v", eye)
	}
	for _, only := range []string{`{"data":[{"type":"cone"}]}`, `{"data":[]}`, `[]`, `{`} {
		if _, err := FromPlotly([]byte(only)); err == nil {
			t.Fatalf("accepted %s", only)
		} else if only == `{"data":[{"type":"cone"}]}` && !errors.Is(err, ErrEmpty) {
			t.Fatalf("unsupported-only figure: %v", err)
		}
	}
}

func TestPlotlyAutoAspectKeepsDataProportionsUnlessExtreme(t *testing.T) {
	even := `{"data":[{"type":"scatter3d","x":[0,2],"y":[0,1],"z":[0,1]}]}`
	s, _ := FromPlotly([]byte(even))
	if b := s.Bounds().Size(); b.X != 2 || b.Y != 1 {
		t.Fatalf("auto changed modest proportions: %v", b)
	}
	extreme := `{"data":[{"type":"scatter3d","x":[0,100],"y":[0,1],"z":[0,1]}]}`
	s, _ = FromPlotly([]byte(extreme))
	if b := s.Bounds().Size(); !near(b.X, b.Y, 1e-9) {
		t.Fatalf("auto kept extreme proportions: %v", b)
	}
}
