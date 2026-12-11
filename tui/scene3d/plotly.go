package scene3d

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
)

// PlotlyMIME is the MIME type of a Plotly figure in a Jupyter output.
const PlotlyMIME = "application/vnd.plotly.v1+json"

type plotlyObject map[string]json.RawMessage

func (o plotlyObject) object(key string) plotlyObject {
	var out plotlyObject
	if raw, ok := o[key]; ok {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (o plotlyObject) str(key string) string {
	var s string
	if raw, ok := o[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func (o plotlyObject) number(key string) (float64, bool) {
	var v float64
	raw, ok := o[key]
	if !ok || json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	return v, !math.IsNaN(v) && !math.IsInf(v, 0)
}

func (o plotlyObject) boolean(key string) bool {
	var v bool
	if raw, ok := o[key]; ok {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

func (o plotlyObject) has(key string) bool {
	raw, ok := o[key]
	return ok && string(bytes.TrimSpace(raw)) != "null"
}

// text reads a title that is either a string or an object with "text".
func (o plotlyObject) text(key string) string {
	if s := o.str(key); s != "" {
		return s
	}
	return o.object(key).str("text")
}

func (o plotlyObject) vec(key string) (Vec3, bool) {
	v := o.object(key)
	x, okX := v.number("x")
	y, okY := v.number("y")
	z, okZ := v.number("z")
	return Vec3{x, y, z}, okX && okY && okZ
}

// plotlyDefaults are figure-wide values that traces fall back to.
type plotlyDefaults struct {
	colorway   []color.RGBA
	sequential Colorscale
	next       int
}

func (d *plotlyDefaults) color() color.RGBA {
	c := d.colorway[d.next%len(d.colorway)]
	d.next++
	return c
}

// plotlyColorway is plotly.py's default template colorway.
var plotlyColorway = []string{"#636efa", "#EF553B", "#00cc96", "#ab63fa", "#FFA15A", "#19d3f3", "#FF6692", "#B6E880", "#FF97FF", "#FECB52"}

// FromPlotly reads a Plotly figure: a JSON object with "data" and "layout",
// as Jupyter carries it under PlotlyMIME. It draws mesh3d, surface and
// scatter3d traces; other trace types are listed in Scene.Unsupported. It
// fails only when nothing in the figure can be drawn.
func FromPlotly(fig []byte) (*Scene, error) {
	if len(fig) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(fig))
	}
	var doc struct {
		Data   []plotlyObject `json:"data"`
		Layout plotlyObject   `json:"layout"`
	}
	if err := json.Unmarshal(fig, &doc); err != nil {
		return nil, fmt.Errorf("%w: the Plotly figure is not valid JSON: %v", ErrFormat, err)
	}
	s := &Scene{Up: Vec3{Z: 1}, AxisLabels: [3]string{"x", "y", "z"}}
	s.Title = doc.Layout.text("title")
	scene := doc.Layout.object("scene")
	for i, axis := range []string{"xaxis", "yaxis", "zaxis"} {
		if t := scene.object(axis).text("title"); t != "" {
			s.AxisLabels[i] = t
		}
	}
	defaults := plotlyDefaults{}
	template := doc.Layout.object("template").object("layout")
	for _, raw := range [][]string{plotlyStrings(doc.Layout["colorway"]), plotlyStrings(template["colorway"]), plotlyColorway} {
		for _, c := range raw {
			if col, ok := ParseColor(c); ok {
				defaults.colorway = append(defaults.colorway, col)
			}
		}
		if len(defaults.colorway) > 0 {
			break
		}
	}
	defaults.sequential = parseColorscale(template.object("colorscale")["sequential"], nil)
	if defaults.sequential == nil {
		defaults.sequential, _ = NamedColorscale("viridis")
	}
	var count counter
	for _, trace := range doc.Data {
		if v := bytes.TrimSpace(trace["visible"]); string(v) == "false" || string(v) == `"legendonly"` {
			continue
		}
		kind := trace.str("type")
		if kind == "" {
			kind = "scatter"
		}
		var err error
		switch kind {
		case "mesh3d":
			err = plotlyMesh(s, trace, &defaults, &count)
		case "surface":
			err = plotlySurface(s, trace, &defaults, &count)
		case "scatter3d":
			err = plotlyScatter(s, trace, &defaults, &count)
		default:
			s.addUnsupported(kind)
		}
		if err != nil {
			return nil, fmt.Errorf("%s trace: %w", kind, err)
		}
	}
	if !s.Drawable() {
		if len(s.Unsupported) > 0 {
			return nil, fmt.Errorf("%w: the figure has no 3D traces that can be drawn", ErrEmpty)
		}
		return nil, ErrEmpty
	}
	plotlyAspect(s, scene)
	return s, nil
}

// parseColorscale reads a named or explicit [[pos, color], ...] colorscale.
func parseColorscale(raw json.RawMessage, fallback Colorscale) Colorscale {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return fallback
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		if scale, ok := NamedColorscale(name); ok {
			return scale
		}
		return fallback
	}
	var stops [][2]json.RawMessage
	if json.Unmarshal(raw, &stops) != nil || len(stops) == 0 {
		return fallback
	}
	scale := make(Colorscale, 0, len(stops))
	for _, stop := range stops {
		var pos float64
		var text string
		if json.Unmarshal(stop[0], &pos) != nil || json.Unmarshal(stop[1], &text) != nil {
			return fallback
		}
		c, ok := ParseColor(text)
		if !ok || math.IsNaN(pos) {
			return fallback
		}
		scale = append(scale, ColorStop{Pos: pos, Color: c})
	}
	for i := 1; i < len(scale); i++ {
		if scale[i].Pos < scale[i-1].Pos {
			return fallback
		}
	}
	return scale
}

// traceColorscale returns the colorscale of o (a trace or its marker) and
// the value range it maps.
func traceColorscale(o plotlyObject, values []float64, d *plotlyDefaults) (scale Colorscale, lo, hi float64) {
	scale = parseColorscale(o["colorscale"], d.sequential)
	if o.boolean("reversescale") {
		scale = scale.Reversed()
	}
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, v := range values {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	if v, ok := o.number("cmin"); ok {
		lo = v
	}
	if v, ok := o.number("cmax"); ok {
		hi = v
	}
	return scale, lo, hi
}

func plotlyPositions(trace plotlyObject) ([]Vec3, error) {
	xs, err := plotlyNumbers(trace["x"])
	if err != nil {
		return nil, err
	}
	ys, err := plotlyNumbers(trace["y"])
	if err != nil {
		return nil, err
	}
	zs, err := plotlyNumbers(trace["z"])
	if err != nil {
		return nil, err
	}
	n := min(len(xs), len(ys), len(zs))
	out := make([]Vec3, n)
	for i := range out {
		out[i] = Vec3{xs[i], ys[i], zs[i]}
	}
	return out, nil
}

// colorArray reads per-item colors: CSS strings, or numbers through the
// colorscale of o. It returns nil when raw is a single color or absent.
func colorArray(raw json.RawMessage, o plotlyObject, d *plotlyDefaults) ([]color.RGBA, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' && raw[0] != '{' {
		return nil, nil
	}
	if inner := bytes.TrimSpace(raw[1:]); raw[0] == '[' && len(inner) > 0 && inner[0] == '"' {
		strs := plotlyStrings(raw)
		out := make([]color.RGBA, len(strs))
		for i, s := range strs {
			c, ok := ParseColor(s)
			if !ok {
				c = defaultMeshColor
			}
			out[i] = c
		}
		return out, nil
	}
	values, err := plotlyNumbers(raw)
	if err != nil {
		return nil, err
	}
	scale, lo, hi := traceColorscale(o, values, d)
	out := make([]color.RGBA, len(values))
	for i, v := range values {
		out[i] = scale.Map(v, lo, hi)
	}
	return out, nil
}

func singleColor(raw json.RawMessage, fallback color.RGBA) color.RGBA {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if c, ok := ParseColor(s); ok {
			return c
		}
	}
	return fallback
}

func plotlyMesh(s *Scene, trace plotlyObject, d *plotlyDefaults, count *counter) error {
	positions, err := plotlyPositions(trace)
	if err != nil {
		return err
	}
	is, err := plotlyNumbers(trace["i"])
	if err != nil {
		return err
	}
	js, err := plotlyNumbers(trace["j"])
	if err != nil {
		return err
	}
	ks, err := plotlyNumbers(trace["k"])
	if err != nil {
		return err
	}
	if len(is) == 0 || len(js) == 0 || len(ks) == 0 {
		// Plotly computes triangles itself (alphahull); that is not drawn.
		s.addUnsupported("mesh3d without i, j and k")
		return nil
	}
	if err := count.addVertices(len(positions)); err != nil {
		return err
	}
	m := &Mesh{Name: trace.str("name"), Positions: positions}
	n := min(len(is), len(js), len(ks))
	m.Triangles = make([][3]uint32, 0, n)
	kept := make([]int, 0, n)
	for t := range n {
		var tri [3]uint32
		ok := true
		for c, v := range [3]float64{is[t], js[t], ks[t]} {
			if !(v >= 0 && v < float64(len(positions))) || v != math.Trunc(v) {
				ok = false
				break
			}
			tri[c] = uint32(v)
		}
		if ok {
			m.Triangles = append(m.Triangles, tri)
			kept = append(kept, t)
		}
	}
	if err := count.addTriangles(len(m.Triangles)); err != nil {
		return err
	}
	switch {
	case trace.has("facecolor"):
		colors, err := colorArray(trace["facecolor"], trace, d)
		if err != nil {
			return err
		}
		m.FaceColors = make([]color.RGBA, len(kept))
		for i, t := range kept {
			m.FaceColors[i] = defaultMeshColor
			if t < len(colors) {
				m.FaceColors[i] = colors[t]
			}
		}
	case trace.has("vertexcolor"):
		colors, err := colorArray(trace["vertexcolor"], trace, d)
		if err != nil {
			return err
		}
		m.VertexColors = fitColors(colors, len(positions))
	case trace.has("intensity"):
		values, err := plotlyNumbers(trace["intensity"])
		if err != nil {
			return err
		}
		scale, lo, hi := traceColorscale(trace, values, d)
		colors := make([]color.RGBA, len(values))
		for i, v := range values {
			colors[i] = scale.Map(v, lo, hi)
		}
		if trace.str("intensitymode") == "cell" {
			m.FaceColors = make([]color.RGBA, len(kept))
			for i, t := range kept {
				m.FaceColors[i] = defaultMeshColor
				if t < len(colors) {
					m.FaceColors[i] = colors[t]
				}
			}
		} else {
			m.VertexColors = fitColors(colors, len(positions))
		}
	}
	m.Color = singleColor(trace["color"], color.RGBA{})
	if m.Color == (color.RGBA{}) {
		m.Color = d.color()
	}
	s.Meshes = append(s.Meshes, m)
	return nil
}

func fitColors(colors []color.RGBA, n int) []color.RGBA {
	out := make([]color.RGBA, n)
	for i := range out {
		out[i] = defaultMeshColor
		if i < len(colors) {
			out[i] = colors[i]
		}
	}
	return out
}

func plotlySurface(s *Scene, trace plotlyObject, d *plotlyDefaults, count *counter) error {
	z, err := plotlyMatrix(trace["z"])
	if err != nil {
		return err
	}
	rows := len(z)
	if rows < 2 {
		s.addUnsupported("surface with fewer than two rows")
		return nil
	}
	cols := len(z[0])
	for _, r := range z {
		cols = min(cols, len(r))
	}
	if cols < 2 {
		s.addUnsupported("surface with fewer than two columns")
		return nil
	}
	if err := count.addVertices(rows * cols); err != nil {
		return err
	}
	coord := func(key string, along func(r, c int) int) (func(r, c int) float64, error) {
		raw := trace[key]
		m, err := plotlyMatrix(raw)
		if err != nil {
			return nil, err
		}
		if len(m) > 1 { // 2-D
			return func(r, c int) float64 {
				if r < len(m) && c < len(m[r]) {
					return m[r][c]
				}
				return math.NaN()
			}, nil
		}
		var line []float64
		if len(m) == 1 {
			line = m[0]
		}
		return func(r, c int) float64 {
			i := along(r, c)
			if line == nil {
				return float64(i)
			}
			if i < len(line) {
				return line[i]
			}
			return math.NaN()
		}, nil
	}
	xAt, err := coord("x", func(_, c int) int { return c })
	if err != nil {
		return err
	}
	yAt, err := coord("y", func(r, _ int) int { return r })
	if err != nil {
		return err
	}
	colorSource := z
	if trace.has("surfacecolor") {
		if sc, err := plotlyMatrix(trace["surfacecolor"]); err == nil && len(sc) == rows {
			colorSource = sc
		}
	}
	var flat []float64
	for _, r := range colorSource {
		flat = append(flat, r...)
	}
	scale, lo, hi := traceColorscale(trace, flat, d)
	m := &Mesh{Name: trace.str("name"), Positions: make([]Vec3, 0, rows*cols), VertexColors: make([]color.RGBA, 0, rows*cols)}
	for r := range rows {
		for c := range cols {
			m.Positions = append(m.Positions, Vec3{xAt(r, c), yAt(r, c), z[r][c]})
			v := math.NaN()
			if r < len(colorSource) && c < len(colorSource[r]) {
				v = colorSource[r][c]
			}
			m.VertexColors = append(m.VertexColors, scale.Map(v, lo, hi))
		}
	}
	if err := count.addTriangles(2 * (rows - 1) * (cols - 1)); err != nil {
		return err
	}
	for r := 0; r+1 < rows; r++ {
		for c := 0; c+1 < cols; c++ {
			a := uint32(r*cols + c)
			b, cc, dd := a+1, a+uint32(cols), a+uint32(cols)+1
			corners := [4]uint32{a, b, cc, dd}
			ok := true
			for _, i := range corners {
				if !m.Positions[i].Finite() {
					ok = false
				}
			}
			if ok {
				m.Triangles = append(m.Triangles, [3]uint32{a, b, dd}, [3]uint32{a, dd, cc})
			}
		}
	}
	s.Meshes = append(s.Meshes, m)
	return nil
}

func plotlyScatter(s *Scene, trace plotlyObject, d *plotlyDefaults, count *counter) error {
	positions, err := plotlyPositions(trace)
	if err != nil {
		return err
	}
	if err := count.addPoints(len(positions)); err != nil {
		return err
	}
	mode := trace.str("mode")
	if mode == "" {
		mode = "lines+markers"
	}
	base := d.color()
	marker, line := trace.object("marker"), trace.object("line")
	name := trace.str("name")
	if bytes.Contains([]byte(mode), []byte("markers")) {
		ps := &PointSet{Name: name, Color: singleColor(marker["color"], base), Size: 8}
		if v, ok := marker.number("size"); ok && v > 0 {
			ps.Size = v
		}
		sizes, _ := plotlyNumbers(marker["size"])
		colors, err := colorArray(marker["color"], marker, d)
		if err != nil {
			return err
		}
		for i, p := range positions {
			if !p.Finite() {
				continue
			}
			ps.Positions = append(ps.Positions, p)
			if colors != nil {
				c := ps.Color
				if i < len(colors) {
					c = colors[i]
				}
				ps.Colors = append(ps.Colors, c)
			}
			if len(sizes) > 0 {
				size := ps.Size
				if i < len(sizes) && sizes[i] > 0 {
					size = sizes[i]
				}
				ps.Sizes = append(ps.Sizes, size)
			}
		}
		if len(ps.Positions) > 0 {
			s.Points = append(s.Points, ps)
		}
	}
	if bytes.Contains([]byte(mode), []byte("lines")) {
		ls := &LineSet{Name: name, Color: singleColor(line["color"], base), Width: 2}
		if v, ok := line.number("width"); ok && v > 0 {
			ls.Width = v
		}
		colors, err := colorArray(line["color"], line, d)
		if err != nil {
			return err
		}
		ls.AddPolyline(positions, colors)
		if len(ls.Segments) > 0 {
			s.Lines = append(s.Lines, ls)
		}
	}
	return nil
}

// plotlyAspect applies layout.scene.aspectmode and turns the Plotly camera,
// which is in units of the scene box, into a CameraHint.
func plotlyAspect(s *Scene, scene plotlyObject) {
	b := s.Bounds()
	if !b.Valid {
		return
	}
	size := b.Size()
	longest := max(size.X, size.Y, size.Z)
	if longest <= 0 {
		longest = 1
	}
	axis := func(v float64) float64 { return max(v, longest*1e-6) }
	size = Vec3{axis(size.X), axis(size.Y), axis(size.Z)}
	scale := Vec3{1, 1, 1}
	cube := Vec3{longest / size.X, longest / size.Y, longest / size.Z}
	switch scene.str("aspectmode") {
	case "cube":
		scale = cube
	case "manual":
		if r, ok := scene.vec("aspectratio"); ok && r.X > 0 && r.Y > 0 && r.Z > 0 {
			top := max(r.X, r.Y, r.Z)
			scale = Vec3{cube.X * r.X / top, cube.Y * r.Y / top, cube.Z * r.Z / top}
		}
	case "data":
	default: // "auto": true proportions unless one axis is over four times another.
		if longest/min(size.X, size.Y, size.Z) > 4 {
			scale = cube
		}
	}
	center := b.Center()
	apply := func(p Vec3) Vec3 { return center.Add(p.Sub(center).Mul(scale)) }
	if scale != (Vec3{1, 1, 1}) {
		for _, m := range s.Meshes {
			for i, p := range m.Positions {
				m.Positions[i] = apply(p)
			}
		}
		for _, l := range s.Lines {
			for i, p := range l.Vertices {
				l.Vertices[i] = apply(p)
			}
		}
		for _, ps := range s.Points {
			for i, p := range ps.Positions {
				ps.Positions[i] = apply(p)
			}
		}
	}
	camera := scene.object("camera")
	eye, ok := camera.vec("eye")
	if !ok {
		return
	}
	// The scene box is about one unit across on its longest axis.
	unit := max(size.X*scale.X, size.Y*scale.Y, size.Z*scale.Z)
	target, _ := camera.vec("center")
	up, okUp := camera.vec("up")
	if !okUp {
		up = Vec3{Z: 1}
	}
	s.Camera = &CameraHint{Eye: center.Add(eye.Scale(unit)), Target: center.Add(target.Scale(unit)), Up: up}
	if up.Normalize() != (Vec3{}) {
		s.Up = up
	}
}
