package scene3d

import (
	"fmt"
	"image/color"
	"math"
	"slices"
)

// glTF primitive modes.
const (
	gltfPoints = iota
	gltfLines
	gltfLineLoop
	gltfLineStrip
	gltfTriangles
	gltfTriangleStrip
	gltfTriangleFan
)

// mat4 is a 4 × 4 matrix in glTF's column-major order: m[col*4+row].
type mat4 [16]float64

func identity() mat4 { return mat4{0: 1, 5: 1, 10: 1, 15: 1} }

func (a mat4) mul(b mat4) mat4 {
	var out mat4
	for col := range 4 {
		for row := range 4 {
			var sum float64
			for k := range 4 {
				sum += a[k*4+row] * b[col*4+k]
			}
			out[col*4+row] = sum
		}
	}
	return out
}

func (a mat4) point(x, y, z float64) Vec3 {
	return Vec3{
		a[0]*x + a[4]*y + a[8]*z + a[12],
		a[1]*x + a[5]*y + a[9]*z + a[13],
		a[2]*x + a[6]*y + a[10]*z + a[14],
	}
}

// normalMatrix returns the cofactor matrix of the upper 3 × 3 part: the
// inverse transpose times the determinant, with its sign removed. It maps
// normals correctly under scale and shear, and normals are made unit length
// after it.
func (a mat4) normalMatrix() [9]float64 {
	m00, m01, m02 := a[0], a[4], a[8]
	m10, m11, m12 := a[1], a[5], a[9]
	m20, m21, m22 := a[2], a[6], a[10]
	c := [9]float64{
		m11*m22 - m12*m21, m12*m20 - m10*m22, m10*m21 - m11*m20,
		m02*m21 - m01*m22, m00*m22 - m02*m20, m01*m20 - m00*m21,
		m01*m12 - m02*m11, m02*m10 - m00*m12, m00*m11 - m01*m10,
	}
	if det := m00*c[0] + m01*c[1] + m02*c[2]; det < 0 {
		for i := range c {
			c[i] = -c[i]
		}
	}
	return c
}

// transform returns the local matrix of n: its matrix, or translation ×
// rotation × scale.
func (n *gltfNode) transform() (mat4, error) {
	for _, v := range [][]float64{n.Matrix, n.Translation, n.Rotation, n.Scale} {
		for _, x := range v {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return mat4{}, fmt.Errorf("%w: a transform value is not a finite number", ErrFormat)
			}
		}
	}
	if n.Matrix != nil {
		if len(n.Matrix) != 16 {
			return mat4{}, fmt.Errorf("%w: a matrix needs 16 values", ErrFormat)
		}
		return mat4(n.Matrix), nil
	}
	t, r, s := []float64{0, 0, 0}, []float64{0, 0, 0, 1}, []float64{1, 1, 1}
	if n.Translation != nil {
		t = n.Translation
	}
	if n.Rotation != nil {
		r = n.Rotation
	}
	if n.Scale != nil {
		s = n.Scale
	}
	if len(t) != 3 || len(r) != 4 || len(s) != 3 {
		return mat4{}, fmt.Errorf("%w: translation and scale need 3 values and rotation 4", ErrFormat)
	}
	x, y, z, w := r[0], r[1], r[2], r[3]
	if l := math.Sqrt(x*x + y*y + z*z + w*w); l > 0 {
		x, y, z, w = x/l, y/l, z/l, w/l
	} else {
		x, y, z, w = 0, 0, 0, 1
	}
	rot := [3][3]float64{
		{1 - 2*(y*y+z*z), 2 * (x*y - z*w), 2 * (x*z + y*w)},
		{2 * (x*y + z*w), 1 - 2*(x*x+z*z), 2 * (y*z - x*w)},
		{2 * (x*z - y*w), 2 * (y*z + x*w), 1 - 2*(x*x+y*y)},
	}
	var m mat4
	for col := range 3 {
		for row := range 3 {
			m[col*4+row] = rot[row][col] * s[col]
		}
	}
	m[12], m[13], m[14], m[15] = t[0], t[1], t[2], 1
	return m, nil
}

// gltfPrimitiveData is one primitive's attributes, checked and ready to read.
type gltfPrimitiveData struct {
	positions, normals, colors, indices *gltfView
	base                                [4]float64 // linear base color factor
	colored                             bool       // base comes from a material
}

// addMesh appends every primitive of mesh i, placed by world.
func (l *gltfLoader) addMesh(i int, world mat4) error {
	if i < 0 || i >= len(l.doc.Meshes) {
		return fmt.Errorf("%w: mesh %d does not exist", ErrFormat, i)
	}
	mesh := &l.doc.Meshes[i]
	if l.mesh.Name == "" {
		l.mesh.Name = mesh.Name
	}
	// Empty primitives still need validation and can report unsupported
	// features. Only visit them on the first instance: unlike visible
	// primitives they incur no charge against the scene's geometry budget.
	kept := 0
	for p := range mesh.Primitives {
		nonempty, err := l.addPrimitive(&mesh.Primitives[p], world)
		if err != nil {
			return fmt.Errorf("mesh %d primitive %d: %w", i, p, err)
		}
		if nonempty {
			if p != kept {
				mesh.Primitives[kept] = mesh.Primitives[p]
			}
			kept++
		}
	}
	mesh.Primitives = mesh.Primitives[:kept]
	return nil
}

func (l *gltfLoader) addPrimitive(p *gltfPrimitive, world mat4) (bool, error) {
	mode := gltfTriangles
	if p.Mode != nil {
		mode = *p.Mode
	}
	if mode < gltfPoints || mode > gltfTriangleFan {
		return false, fmt.Errorf("%w: unknown mode %d", ErrFormat, mode)
	}
	if len(p.Targets) > 0 {
		l.scene.addUnsupported("morph targets")
	}
	prim, err := l.primitiveData(p)
	if err != nil {
		return false, err
	}
	n := prim.positions.count
	if prim.indices != nil {
		n = prim.indices.count
	}
	if prim.positions.count == 0 || n == 0 {
		return false, nil
	}
	switch mode {
	case gltfTriangles, gltfTriangleStrip, gltfTriangleFan:
		return true, l.addTriangles(prim, world, mode, n)
	case gltfPoints:
		return true, l.addPoints(prim, world, n)
	default:
		return true, l.addLines(prim, world, mode, n)
	}
}

// primitiveData checks the attributes and material of p.
func (l *gltfLoader) primitiveData(p *gltfPrimitive) (*gltfPrimitiveData, error) {
	position, ok := p.Attributes["POSITION"]
	if !ok {
		return nil, fmt.Errorf("%w: the primitive has no POSITION", ErrFormat)
	}
	prim := &gltfPrimitiveData{base: [4]float64{1, 1, 1, 1}}
	var err error
	if prim.positions, err = l.accessor(position, "VEC3"); err != nil {
		return nil, err
	}
	count := prim.positions.count
	if i, ok := p.Attributes["NORMAL"]; ok {
		if prim.normals, err = l.accessor(i, "VEC3"); err != nil {
			return nil, err
		}
		if prim.normals.count != count {
			return nil, fmt.Errorf("%w: NORMAL has %d values for %d positions", ErrFormat, prim.normals.count, count)
		}
	}
	if i, ok := p.Attributes["COLOR_0"]; ok {
		if prim.colors, err = l.accessor(i, "VEC3", "VEC4"); err != nil {
			return nil, err
		}
		if prim.colors.count != count {
			return nil, fmt.Errorf("%w: COLOR_0 has %d values for %d positions", ErrFormat, prim.colors.count, count)
		}
		if prim.colors.kind != gltfFloat && !prim.colors.normalized {
			return nil, fmt.Errorf("%w: COLOR_0 must be float or normalized", ErrFormat)
		}
	}
	if p.Indices != nil {
		if prim.indices, err = l.accessor(*p.Indices, "SCALAR"); err != nil {
			return nil, err
		}
		switch prim.indices.kind {
		case gltfUnsignedByte, gltfUnsignedShort, gltfUnsignedInt:
		default:
			return nil, fmt.Errorf("%w: indices must be unsigned integers", ErrFormat)
		}
	}
	if p.Material != nil {
		m := *p.Material
		if m < 0 || m >= len(l.doc.Materials) {
			return nil, fmt.Errorf("%w: material %d does not exist", ErrFormat, m)
		}
		mat := &l.doc.Materials[m]
		prim.colored = true
		if mat.PBR != nil {
			if f := mat.PBR.BaseColorFactor; f != nil {
				if len(f) != 4 {
					return nil, fmt.Errorf("%w: material %d: baseColorFactor needs 4 values", ErrFormat, m)
				}
				copy(prim.base[:], f)
			}
			if mat.PBR.BaseColorTexture != nil {
				l.scene.addUnsupported("textures")
			}
		}
		if mat.NormalTexture != nil || mat.OcclusionTexture != nil || mat.EmissiveTexture != nil {
			l.scene.addUnsupported("textures")
		}
	}
	return prim, nil
}

// vertexColor returns the display color of vertex i: the base color factor
// times COLOR_0, converted from linear to sRGB.
func (prim *gltfPrimitiveData) vertexColor(i int) color.RGBA {
	r, g, b := prim.base[0], prim.base[1], prim.base[2]
	if c := prim.colors; c != nil {
		r, g, b = r*c.float(i, 0), g*c.float(i, 1), b*c.float(i, 2)
	}
	return color.RGBA{R: linearToSRGB(r), G: linearToSRGB(g), B: linearToSRGB(b), A: 255}
}

// flatColor returns the color of a primitive without COLOR_0: the material
// base color, or fallback when the primitive has no material.
func (prim *gltfPrimitiveData) flatColor(fallback color.RGBA) color.RGBA {
	if !prim.colored {
		return fallback
	}
	b := prim.base
	return color.RGBA{R: linearToSRGB(b[0]), G: linearToSRGB(b[1]), B: linearToSRGB(b[2]), A: 255}
}

// corner returns index k of the primitive and checks it against the
// positions.
func (prim *gltfPrimitiveData) corner(k int) (uint32, error) {
	if prim.indices == nil {
		return uint32(k), nil
	}
	v := prim.indices.index(k)
	if int64(v) >= int64(prim.positions.count) {
		return 0, fmt.Errorf("%w: index %d is out of range for %d positions", ErrFormat, v, prim.positions.count)
	}
	return v, nil
}

// appendPositions appends every position of prim, placed by world.
func appendPositions(dst []Vec3, prim *gltfPrimitiveData, world mat4) []Vec3 {
	v := prim.positions
	for i := range v.count {
		dst = append(dst, world.point(v.float(i, 0), v.float(i, 1), v.float(i, 2)))
	}
	return dst
}

func (l *gltfLoader) addTriangles(prim *gltfPrimitiveData, world mat4, mode, n int) error {
	count := prim.positions.count
	tris := n / 3
	if mode != gltfTriangles {
		tris = max(0, n-2)
	}
	if err := l.count.addVertices(count); err != nil {
		return err
	}
	if err := l.count.addTriangles(tris); err != nil {
		return err
	}
	m := l.mesh
	base := uint32(len(m.Positions))
	first := len(m.Positions) == 0
	m.Positions = appendPositions(m.Positions, prim, world)

	// Colors: one color for the whole mesh while every primitive has the
	// same flat color; per-vertex colors from the first primitive that
	// differs.
	flat := prim.flatColor(defaultMeshColor)
	switch {
	case m.VertexColors == nil && prim.colors == nil && (first || flat == m.Color):
		m.Color = flat
	default:
		if m.VertexColors == nil {
			m.VertexColors = make([]color.RGBA, base, len(m.Positions))
			for i := range m.VertexColors {
				m.VertexColors[i] = m.Color
			}
		}
		for i := range count {
			if prim.colors != nil {
				m.VertexColors = append(m.VertexColors, prim.vertexColor(i))
			} else {
				m.VertexColors = append(m.VertexColors, flat)
			}
		}
	}
	if prim.normals != nil || m.Normals != nil {
		if m.Normals == nil {
			m.Normals = make([]Vec3, base, len(m.Positions))
		}
		nm := world.normalMatrix()
		for i := range count {
			if prim.normals == nil {
				m.Normals = append(m.Normals, Vec3{})
				continue
			}
			x, y, z := prim.normals.float(i, 0), prim.normals.float(i, 1), prim.normals.float(i, 2)
			m.Normals = append(m.Normals, Vec3{
				nm[0]*x + nm[3]*y + nm[6]*z,
				nm[1]*x + nm[4]*y + nm[7]*z,
				nm[2]*x + nm[5]*y + nm[8]*z,
			}.Normalize())
		}
	}

	m.Triangles = slices.Grow(m.Triangles, tris)
	for t := range tris {
		var k [3]int
		switch mode {
		case gltfTriangles:
			k = [3]int{3 * t, 3*t + 1, 3*t + 2}
		case gltfTriangleStrip:
			if t%2 == 0 {
				k = [3]int{t, t + 1, t + 2}
			} else {
				k = [3]int{t + 1, t, t + 2}
			}
		default:
			k = [3]int{0, t + 1, t + 2}
		}
		var tri [3]uint32
		for c := range 3 {
			v, err := prim.corner(k[c])
			if err != nil {
				return err
			}
			tri[c] = base + v
		}
		m.Triangles = append(m.Triangles, tri)
	}
	return nil
}

func (l *gltfLoader) addPoints(prim *gltfPrimitiveData, world mat4, n int) error {
	if err := l.count.addPoints(n); err != nil {
		return err
	}
	ps := l.points
	flat := prim.flatColor(ps.Color)
	colored := prim.colors != nil || ps.Colors != nil || flat != ps.Color
	if colored && ps.Colors == nil {
		ps.Colors = make([]color.RGBA, len(ps.Positions), len(ps.Positions)+n)
		for i := range ps.Colors {
			ps.Colors[i] = ps.Color
		}
	}
	v := prim.positions
	for k := range n {
		i, err := prim.corner(k)
		if err != nil {
			return err
		}
		ps.Positions = append(ps.Positions, world.point(v.float(int(i), 0), v.float(int(i), 1), v.float(int(i), 2)))
		if !colored {
			continue
		}
		if prim.colors != nil {
			ps.Colors = append(ps.Colors, prim.vertexColor(int(i)))
		} else {
			ps.Colors = append(ps.Colors, flat)
		}
	}
	return nil
}

func (l *gltfLoader) addLines(prim *gltfPrimitiveData, world mat4, mode, n int) error {
	count := prim.positions.count
	// An indexed line can revisit the same positions many times. Charge
	// the line vertices as well as covering the retained position array.
	if err := l.count.addPoints(max(count, n)); err != nil {
		return err
	}
	ls := l.lines
	base := uint32(len(ls.Vertices))
	ls.Vertices = appendPositions(ls.Vertices, prim, world)
	flat := prim.flatColor(ls.Color)
	if prim.colors != nil || ls.Colors != nil || flat != ls.Color {
		if ls.Colors == nil {
			ls.Colors = make([]color.RGBA, base, len(ls.Vertices))
			for i := range ls.Colors {
				ls.Colors[i] = ls.Color
			}
		}
		for i := range count {
			if prim.colors != nil {
				ls.Colors = append(ls.Colors, prim.vertexColor(i))
			} else {
				ls.Colors = append(ls.Colors, flat)
			}
		}
	}
	segments := n - 1
	switch {
	case mode == gltfLines:
		segments = n / 2
	case mode == gltfLineLoop && n > 2:
		segments = n
	}
	for k := range segments {
		from, to := k, k+1
		if mode == gltfLines {
			from, to = 2*k, 2*k+1
		} else if to == n {
			to = 0
		}
		a, err := prim.corner(from)
		if err != nil {
			return err
		}
		b, err := prim.corner(to)
		if err != nil {
			return err
		}
		ls.Segments = append(ls.Segments, [2]uint32{base + a, base + b})
	}
	return nil
}

// srgbTable maps a linear channel in steps of 1/4096 to 8-bit sRGB.
var srgbTable = func() (t [4097]uint8) {
	for i := range t {
		v := float64(i) / 4096
		if v <= 0.0031308 {
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		t[i] = uint8(math.Round(clamp(v, 0, 1) * 255))
	}
	return t
}()

// linearToSRGB converts a linear channel in 0..1 to 8-bit sRGB.
func linearToSRGB(v float64) uint8 {
	if !(v > 0) {
		return 0
	}
	return srgbTable[int(math.Round(math.Min(v, 1)*4096))]
}

func color3(r, g, b uint8) color.RGBA { return color.RGBA{R: r, G: g, B: b, A: 255} }
