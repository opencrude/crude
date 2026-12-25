package scene3d

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"
	"testing"
)

func pcdFile(data string, fields string, body []byte) []byte {
	return append([]byte("# .PCD v0.7 - Point Cloud Data file format\nVERSION 0.7\n"+fields+"WIDTH 3\nHEIGHT 1\nVIEWPOINT 0 0 0 1 0 0 0\nPOINTS 3\nDATA "+data+"\n"), body...)
}

const pcdFields = "FIELDS x y z rgb\nSIZE 4 4 4 4\nTYPE F F F F\nCOUNT 1 1 1 1\n"

var pcdPoints = [3][4]uint32{
	{math.Float32bits(1), math.Float32bits(2), math.Float32bits(3), 0xff0000},
	{math.Float32bits(4), math.Float32bits(5), math.Float32bits(6), 0x00ff00},
	{0x7fc00000, 0x7fc00000, 0x7fc00000, 0}, // a hole in the scan
}

func pcdBinary() []byte {
	var out []byte
	for _, point := range pcdPoints {
		for _, v := range point {
			out = binary.LittleEndian.AppendUint32(out, v)
		}
	}
	return out
}

// pcdCompressed keeps each field together and packs the bytes as LZF: plain
// runs, and one copy that overlaps itself.
func pcdCompressed() []byte {
	var plain []byte
	for field := range 4 {
		for _, point := range pcdPoints {
			plain = binary.LittleEndian.AppendUint32(plain, point[field])
		}
	}
	var packed []byte
	head := len(plain) - 4 // the file ends in four zero bytes, after one more
	for i := 0; i < head; i += 32 {
		run := plain[i:min(i+32, head)]
		packed = append(append(packed, byte(len(run)-1)), run...)
	}
	packed = append(packed, 2<<5, 0) // four bytes, copied from one byte back
	out := binary.LittleEndian.AppendUint32(nil, uint32(len(packed)))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(plain)))
	return append(out, packed...)
}

func lasFile(format byte, size int, points [][3]int32, colors [][3]uint16) []byte {
	h := make([]byte, 227)
	copy(h, "LASF")
	h[24], h[25] = 1, 2
	binary.LittleEndian.PutUint32(h[96:], 227)
	h[104] = format
	binary.LittleEndian.PutUint16(h[105:], uint16(size))
	binary.LittleEndian.PutUint32(h[107:], uint32(len(points)))
	for i, v := range []float64{.01, .01, .01, 500000, 4000000, 100} {
		binary.LittleEndian.PutUint64(h[131+8*i:], math.Float64bits(v))
	}
	for i, p := range points {
		r := make([]byte, size)
		for axis, v := range p {
			binary.LittleEndian.PutUint32(r[axis*4:], uint32(v))
		}
		binary.LittleEndian.PutUint16(r[12:], uint16(i*100))
		if colors != nil {
			for c, v := range colors[i] {
				binary.LittleEndian.PutUint16(r[20+2*c:], v)
			}
		}
		h = append(h, r...)
	}
	return h
}

func file3MF(parts map[string]string) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for name, text := range parts {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write([]byte(text))
		}
		if err != nil {
			panic(err)
		}
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

const model3MF = `<?xml version="1.0" encoding="UTF-8"?>
<model unit="millimeter" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06"><resources>
<basematerials id="5"><base name="red" displaycolor="#FF0000"/><base name="blue" displaycolor="#0000FFFF"/></basematerials>
<object id="1" type="model" pid="5" pindex="0"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/><vertex x="0" y="0" z="1"/></vertices>
<triangles><triangle v1="0" v2="1" v3="2"/><triangle v1="0" v2="1" v3="3" pid="5" p1="1"/></triangles></mesh></object>
<object id="2" type="model"><components><component objectid="1" transform="1 0 0 0 1 0 0 0 1 10 0 0"/><component p:path="/3D/Objects/other.model" objectid="7"/></components></object>
</resources><build><item objectid="2" transform="2 0 0 0 2 0 0 0 2 0 0 5"/></build></model>`

const other3MF = `<model><resources><object id="7"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="3" y="0" z="0"/><vertex x="0" y="3" z="0"/></vertices><triangles><triangle v1="0" v2="1" v3="2"/></triangles></mesh></object></resources><build/></model>`

func fixture3MF() []byte {
	return file3MF(map[string]string{
		"_rels/.rels":            `<Relationships><Relationship Target="/3D/main.model" Id="r" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`,
		"3D/main.model":          model3MF,
		"3D/Objects/other.model": other3MF,
	})
}

// moreFixtures are the formats that need only the standard library.
func moreFixtures() map[string][]byte {
	return map[string][]byte{
		"p.pcd":    pcdFile("ascii", pcdFields, []byte("1 2 3 2.3418052e-38\n4 5 6 9.1476764e-41\nnan nan nan 0\n")),
		"q.pcd":    pcdFile("binary", pcdFields, pcdBinary()),
		"r.pcd":    pcdFile("binary_compressed", pcdFields, pcdCompressed()),
		"s.las":    lasFile(2, 26, [][3]int32{{0, 0, 0}, {100, 200, 300}}, [][3]uint16{{0xffff, 0, 0}, {0, 0xffff, 0}}),
		"t.xyz":    []byte("1 2 3 255 0 0\n4 5 6 0 255 0\n"),
		"u.pts":    []byte("2\n1 2 3 -5 255 0 0\n4 5 6 7 0 255 0\n"),
		"v.xyzrgb": []byte("1,2,3,1.0,0,0\n4,5,6,0,1.0,0\n"),
		"w.3mf":    fixture3MF(),
	}
}

// Every form of a cloud has the same two points, red and green.
func TestPointCloudFormatsAgree(t *testing.T) {
	want := []Vec3{{1, 2, 3}, {4, 5, 6}}
	colors := []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}}
	for name, data := range moreFixtures() {
		if strings.HasSuffix(name, ".las") || strings.HasSuffix(name, ".3mf") {
			continue
		}
		s, err := Load(name, data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		p := s.Points[0]
		if fmt.Sprint(p.Positions) != fmt.Sprint(want) || fmt.Sprint(p.Colors) != fmt.Sprint(colors) {
			t.Errorf("%s: %v %v", name, p.Positions, p.Colors)
		}
	}
}

func TestPointCloudsWithoutColorAndDamagedOnes(t *testing.T) {
	load := func(name, text string) *PointSet {
		t.Helper()
		s, err := Load(name, []byte(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return s.Points[0]
	}
	// The strength of a scan shows as gray, and directions are not colors.
	if p := load("a.xyz", "0 0 0 10\n1 0 0 20\n"); p.Colors[0] != (color.RGBA{40, 40, 40, 255}) || p.Colors[1] != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("strength: %v", p.Colors)
	}
	if p := load("n.xyz", "0 0 0 0 0 -1\n1 0 0 0 1 0\n"); p.Colors != nil || len(p.Positions) != 2 {
		t.Fatalf("directions: %v", p.Colors)
	}
	// A molecule, and a file with a heading.
	if p := load("water.xyz", "3\nwater\nO 0.0 0.0 0.1\nH 0.7 0.0 -0.4\nH -0.7 0.0 -0.4\n"); len(p.Positions) != 3 || p.Positions[1] != (Vec3{.7, 0, -.4}) {
		t.Fatalf("molecule: %v", p.Positions)
	}
	if p := load("h.xyz", "// scan\nX;Y;Z\n1;2;3\n"); len(p.Positions) != 1 {
		t.Fatalf("heading: %v", p.Positions)
	}
	intensity := pcdFile("ascii", "FIELDS x y z intensity\nSIZE 4 4 4 4\nTYPE F F F F\nCOUNT 1 1 1 1\n", []byte("0 0 0 0\n1 0 0 1\n2 0 0 2\n"))
	if s, err := Load("i.pcd", intensity); err != nil || len(s.Points[0].Colors) != 3 {
		t.Fatalf("intensity: %v", err)
	}

	las, err := Load("s.las", moreFixtures()["s.las"])
	if err != nil {
		t.Fatal(err)
	}
	if p := las.Points[0]; p.Positions[1] != (Vec3{500001, 4000002, 103}) || p.Colors[1] != (color.RGBA{G: 255, A: 255}) || las.Up != (Vec3{Z: 1}) {
		t.Fatalf("LAS: %v %v", p.Positions, p.Colors)
	}

	for name, test := range map[string]struct {
		data []byte
		want error
	}{
		"words.xyz":  {[]byte("this is\nnot a cloud\n"), ErrFormat},
		"short.pcd":  {pcdFile("binary", pcdFields, pcdBinary()[:20]), ErrFormat},
		"broken.pcd": {pcdFile("binary_compressed", pcdFields, append(pcdCompressed()[:12], make([]byte, 60)...)), ErrFormat},
		"future.pcd": {pcdFile("zstd", pcdFields, nil), ErrUnsupported},
		"huge.pcd":   {[]byte("FIELDS x y z\nPOINTS 90000000\nDATA binary\n"), ErrTooLarge},
		"laz.las":    {lasFile(2|0x80, 26, [][3]int32{{1, 1, 1}}, nil), ErrUnsupported},
		"text.3mf":   {[]byte("not a zip"), ErrFormat},
		"empty.3mf":  {file3MF(map[string]string{"3D/3dmodel.model": "<model><resources/><build/></model>"}), ErrEmpty},
	} {
		if _, err := Load(name, test.data); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
}

func TestLoad3MFPlacesObjectsFromEveryPart(t *testing.T) {
	s, err := Load("w.3mf", fixture3MF())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Meshes) != 2 || s.TriangleCount() != 3 || s.Up != (Vec3{Z: 1}) {
		t.Fatalf("%d meshes, %d triangles", len(s.Meshes), s.TriangleCount())
	}
	// The component moves by 10, then the item doubles and lifts it.
	if got := s.Meshes[0].Positions[1]; got != (Vec3{22, 0, 5}) {
		t.Fatalf("placed at %v", got)
	}
	if got := s.Meshes[1].Positions[1]; got != (Vec3{6, 0, 5}) {
		t.Fatalf("the object of the other part is at %v", got)
	}
	if got := s.Meshes[0].FaceColors; len(got) != 2 || got[0] != (color.RGBA{R: 255, A: 255}) || got[1] != (color.RGBA{B: 255, A: 255}) {
		t.Fatalf("colors %v", got)
	}

	// An object that contains itself, and one that multiplies, end with an error.
	loop := `<model><resources><object id="1"><components><component objectid="1"/></components></object></resources><build><item objectid="1"/></build></model>`
	if _, err := Load("loop.3mf", file3MF(map[string]string{"3D/3dmodel.model": loop})); !errors.Is(err, ErrFormat) {
		t.Fatalf("loop: %v", err)
	}
	var many strings.Builder
	many.WriteString(`<model><resources><object id="0"><mesh><vertices/><triangles/></mesh></object>`)
	for i := 1; i < 30; i++ {
		fmt.Fprintf(&many, `<object id="%d"><components>%s</components></object>`, i, strings.Repeat(fmt.Sprintf(`<component objectid="%d"/>`, i-1), 8))
	}
	many.WriteString(`</resources><build><item objectid="29"/></build></model>`)
	if _, err := Load("many.3mf", file3MF(map[string]string{"3D/3dmodel.model": many.String()})); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("many: %v", err)
	}
}

func BenchmarkLoadXYZ(b *testing.B) {
	data := bytes.Repeat([]byte("123.456 -78.9012 3.14159 200 100 50\n"), 200_000)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := Load("a.xyz", data); err != nil {
			b.Fatal(err)
		}
	}
}
