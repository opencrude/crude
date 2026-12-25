package scene3d

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image/color"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
)

// A 3MF file is a ZIP archive with XML parts. The root part has the objects
// and a build list that places them. An object is a mesh or a group of other
// objects, which can be in another part of the archive.

// max3MFBytes bounds the XML that one archive expands to.
const max3MFBytes = 1 << 30

// max3MFPlaces bounds how often one file places its objects. Groups of groups
// multiply without adding a byte to the file.
const max3MFPlaces = 1 << 18

type archive3MF struct {
	files  map[string]*zip.File
	parts  map[string]*part3MF
	room   int64
	count  counter
	places int
	scene  *Scene
}

type part3MF struct {
	objects map[string]*object3MF
	colors  map[string][]color.RGBA // by group
	build   []place3MF
}

type object3MF struct {
	mesh   *Mesh
	places []place3MF
}

type place3MF struct {
	part, object string
	matrix       matrix3MF
}

// matrix3MF is a 4 by 3 matrix; a point is a row.
type matrix3MF [12]float64

func (m matrix3MF) apply(p Vec3) Vec3 {
	return Vec3{p.X*m[0] + p.Y*m[3] + p.Z*m[6] + m[9], p.X*m[1] + p.Y*m[4] + p.Z*m[7] + m[10], p.X*m[2] + p.Y*m[5] + p.Z*m[8] + m[11]}
}

func load3MF(data []byte) (*Scene, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: the 3MF archive is damaged: %w", ErrFormat, err)
	}
	a := &archive3MF{files: map[string]*zip.File{}, parts: map[string]*part3MF{}, room: max3MFBytes, scene: &Scene{Up: Vec3{Z: 1}}}
	for _, f := range z.File {
		a.files[strings.ToLower(strings.TrimPrefix(f.Name, "/"))] = f
	}
	name := a.rootPart()
	root, err := a.part(name)
	if err != nil {
		return nil, err
	}
	for _, item := range root.build {
		if err := a.place(name, item, nil); err != nil {
			return nil, err
		}
	}
	return finish(a.scene)
}

// rootPart is the model that the archive starts with.
func (a *archive3MF) rootPart() string {
	name := "3d/3dmodel.model"
	f := a.files["_rels/.rels"]
	if f == nil {
		return name
	}
	r, err := f.Open()
	if err != nil {
		return name
	}
	defer func() { _ = r.Close() }()
	var links struct {
		Relationship []struct {
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		}
	}
	if xml.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&links) == nil {
		for _, link := range links.Relationship {
			if strings.HasSuffix(link.Type, "/3dmodel") {
				return part3MFName(link.Target)
			}
		}
	}
	return name
}

func part3MFName(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Clean("/"+name), "/"))
}

func (a *archive3MF) part(name string) (*part3MF, error) {
	if p := a.parts[name]; p != nil {
		return p, nil
	}
	f := a.files[name]
	if f == nil {
		return nil, fmt.Errorf("%w: the 3MF archive has no part %q", ErrFormat, name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: 3MF part %q: %w", ErrFormat, name, err)
	}
	defer func() { _ = r.Close() }()
	limited := &io.LimitedReader{R: r, N: a.room}
	p, err := a.read(xml.NewDecoder(limited))
	if limited.N <= 0 {
		return nil, fmt.Errorf("%w: the 3MF parts expand to more than %d bytes", ErrTooLarge, int64(max3MFBytes))
	}
	a.room = limited.N
	if err != nil {
		return nil, err
	}
	a.parts[name] = p
	return p, nil
}

func (a *archive3MF) read(d *xml.Decoder) (*part3MF, error) {
	p := &part3MF{objects: map[string]*object3MF{}, colors: map[string][]color.RGBA{}}
	var object *object3MF
	var group, objectGroup, objectIndex string
	bad := func(what string) (*part3MF, error) {
		return nil, fmt.Errorf("%w: 3MF line %d: %s", ErrFormat, line3MF(d), what)
	}
	for {
		token, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return p, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: 3MF model: %w", ErrFormat, err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		attr := func(name string) string {
			for _, a := range start.Attr {
				if a.Name.Local == name {
					return a.Value
				}
			}
			return ""
		}
		switch start.Name.Local {
		case "basematerials", "colorgroup":
			group = attr("id")
		case "base", "color":
			value := attr("displaycolor")
			if start.Name.Local == "color" {
				value = attr("color")
			}
			p.colors[group] = append(p.colors[group], color3MF(value))
		case "object":
			object = &object3MF{}
			p.objects[attr("id")] = object
			objectGroup, objectIndex = attr("pid"), attr("pindex")
		case "mesh":
			if object != nil {
				object.mesh = &Mesh{Color: p.color(objectGroup, objectIndex, defaultMeshColor)}
			}
		case "vertex":
			if object == nil || object.mesh == nil {
				return bad("a vertex is outside a mesh")
			}
			if err := a.count.addVertices(1); err != nil {
				return nil, err
			}
			var v [3]float64
			for i, name := range []string{"x", "y", "z"} {
				if v[i], ok = parseFloat([]byte(attr(name))); !ok {
					return bad("a vertex needs x, y and z")
				}
			}
			object.mesh.Positions = append(object.mesh.Positions, Vec3{v[0], v[1], v[2]})
		case "triangle":
			if object == nil || object.mesh == nil {
				return bad("a triangle is outside a mesh")
			}
			m := object.mesh
			var corners [3]uint32
			for i, name := range []string{"v1", "v2", "v3"} {
				v, ok := parseInt([]byte(attr(name)))
				if !ok || v < 0 || v >= int64(len(m.Positions)) {
					return bad("a triangle names a vertex that does not exist")
				}
				corners[i] = uint32(v)
			}
			if err := a.count.addTriangles(1); err != nil {
				return nil, err
			}
			m.Triangles = append(m.Triangles, corners)
			face := m.Color
			if index := attr("p1"); index != "" {
				id := attr("pid")
				if id == "" {
					id = objectGroup
				}
				face = p.color(id, index, m.Color)
			}
			if face != m.Color && m.FaceColors == nil {
				m.FaceColors = make([]color.RGBA, len(m.Triangles)-1, cap(m.Triangles))
				for i := range m.FaceColors {
					m.FaceColors[i] = m.Color
				}
			}
			if m.FaceColors != nil {
				m.FaceColors = append(m.FaceColors, face)
			}
		case "component", "item":
			place := place3MF{object: attr("objectid"), matrix: matrix3MF{0: 1, 4: 1, 8: 1}}
			if name := attr("path"); name != "" {
				place.part = part3MFName(name)
			}
			if text := strings.Fields(attr("transform")); len(text) == len(place.matrix) {
				for i, value := range text {
					if place.matrix[i], ok = parseFloat([]byte(value)); !ok {
						return bad("bad transform")
					}
				}
			}
			if start.Name.Local == "item" {
				p.build = append(p.build, place)
			} else if object != nil {
				object.places = append(object.places, place)
			}
		}
	}
}

func line3MF(d *xml.Decoder) int {
	line, _ := d.InputPos()
	return line
}

func (p *part3MF) color(group, index string, fallback color.RGBA) color.RGBA {
	if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(p.colors[group]) {
		return p.colors[group][i]
	}
	return fallback
}

// color3MF reads #RRGGBB or #RRGGBBAA. The renderer draws every face solid.
func color3MF(text string) color.RGBA {
	if len(text) >= 7 && text[0] == '#' {
		if v, err := strconv.ParseUint(text[1:7], 16, 32); err == nil {
			return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
		}
	}
	return defaultMeshColor
}

// place adds an object, and the objects that it groups, to the scene. outer
// has the placements around it, the nearest last.
func (a *archive3MF) place(part string, at place3MF, outer []place3MF) error {
	if at.part != "" {
		part = at.part
	}
	if len(outer) >= 32 {
		return fmt.Errorf("%w: the 3MF objects contain each other", ErrFormat)
	}
	p, err := a.part(part)
	if err != nil {
		return err
	}
	object := p.objects[at.object]
	if object == nil {
		return fmt.Errorf("%w: the 3MF object %q does not exist", ErrFormat, at.object)
	}
	chain := append(slices.Clip(outer), at)
	if object.mesh != nil && len(object.mesh.Triangles) > 0 {
		// The file's own mesh is already counted; each place shows a copy.
		if err := a.count.addVertices(len(object.mesh.Positions)); err != nil {
			return err
		}
		if err := a.count.addTriangles(len(object.mesh.Triangles)); err != nil {
			return err
		}
		m := *object.mesh
		m.Positions = make([]Vec3, len(object.mesh.Positions))
		for i, v := range object.mesh.Positions {
			for _, step := range slices.Backward(chain) {
				v = step.matrix.apply(v)
			}
			m.Positions[i] = v
		}
		a.scene.Meshes = append(a.scene.Meshes, &m)
	}
	for _, child := range object.places {
		if a.places++; a.places > max3MFPlaces {
			return fmt.Errorf("%w: more than %d placed objects", ErrTooLarge, max3MFPlaces)
		}
		if err := a.place(part, child, chain); err != nil {
			return err
		}
	}
	return nil
}
