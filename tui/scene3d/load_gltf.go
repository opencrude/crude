package scene3d

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"path"
	"slices"
	"strings"
)

// ReadResource reads a file that a 3D file refers to, such as the buffer of
// a glTF file. rel is a slash-separated path relative to the folder of the 3D
// file. The loader cleans rel and never asks for a path that leaves that
// folder or names another host. The file viewer can supply a read-only mapping.
type ReadResource func(rel string) ([]byte, error)

// glbMagic starts every binary glTF file.
const glbMagic = "glTF"

// glTF chunk types and component types.
const (
	glbChunkJSON = 0x4E4F534A
	glbChunkBIN  = 0x004E4942

	gltfByte          = 5120
	gltfUnsignedByte  = 5121
	gltfShort         = 5122
	gltfUnsignedShort = 5123
	gltfUnsignedInt   = 5125
	gltfFloat         = 5126
)

// gltfDoc is the part of a glTF 2.0 document that the loader reads.
type gltfDoc struct {
	Asset struct {
		Version    string `json:"version"`
		MinVersion string `json:"minVersion"`
	} `json:"asset"`
	ExtensionsRequired []string          `json:"extensionsRequired"`
	Scene              *int              `json:"scene"`
	Scenes             []gltfScene       `json:"scenes"`
	Nodes              []gltfNode        `json:"nodes"`
	Meshes             []gltfMesh        `json:"meshes"`
	Accessors          []gltfAccessor    `json:"accessors"`
	BufferViews        []gltfBufferView  `json:"bufferViews"`
	Buffers            []gltfBuffer      `json:"buffers"`
	Materials          []gltfMaterial    `json:"materials"`
	Animations         []json.RawMessage `json:"animations"`
}

type gltfScene struct {
	Nodes []int `json:"nodes"`
}

type gltfNode struct {
	Name        string    `json:"name"`
	Mesh        *int      `json:"mesh"`
	Skin        *int      `json:"skin"`
	Children    []int     `json:"children"`
	Matrix      []float64 `json:"matrix"`
	Translation []float64 `json:"translation"`
	Rotation    []float64 `json:"rotation"`
	Scale       []float64 `json:"scale"`
}

type gltfMesh struct {
	Name       string          `json:"name"`
	Primitives []gltfPrimitive `json:"primitives"`
}

type gltfPrimitive struct {
	Attributes map[string]int    `json:"attributes"`
	Indices    *int              `json:"indices"`
	Mode       *int              `json:"mode"`
	Material   *int              `json:"material"`
	Targets    []json.RawMessage `json:"targets"`
}

type gltfAccessor struct {
	BufferView    *int            `json:"bufferView"`
	ByteOffset    int             `json:"byteOffset"`
	ComponentType int             `json:"componentType"`
	Normalized    bool            `json:"normalized"`
	Count         int             `json:"count"`
	Type          string          `json:"type"`
	Sparse        json.RawMessage `json:"sparse"`
}

type gltfBufferView struct {
	Buffer     int `json:"buffer"`
	ByteOffset int `json:"byteOffset"`
	ByteLength int `json:"byteLength"`
	ByteStride int `json:"byteStride"`
}

type gltfBuffer struct {
	URI        string `json:"uri"`
	ByteLength int    `json:"byteLength"`
}

type gltfMaterial struct {
	PBR *struct {
		BaseColorFactor  []float64      `json:"baseColorFactor"`
		BaseColorTexture map[string]any `json:"baseColorTexture"`
	} `json:"pbrMetallicRoughness"`
	NormalTexture    map[string]any `json:"normalTexture"`
	OcclusionTexture map[string]any `json:"occlusionTexture"`
	EmissiveTexture  map[string]any `json:"emissiveTexture"`
}

// LoadGLTF reads a glTF 2.0 file: the JSON form (.gltf) or the binary
// container (.glb), told apart by content. It draws the meshes of the default
// scene with every node transform applied: triangles (also strips and fans),
// lines and points, with indices of any size, normals, the base color factor
// of the material and per-vertex COLOR_0. Buffers come from the GLB binary
// chunk, from base64 data: URIs, or through read for files next to the model;
// with a nil read, a model that needs another file returns ErrResource.
// Textures, skins, morph targets and animations are not drawn and are named
// in Scene.Unsupported. Sparse accessors and required extensions, such as
// Draco or meshopt compression, return ErrUnsupported.
func LoadGLTF(data []byte, read ReadResource) (*Scene, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}
	return loadGLTF(data, read, false)
}

func loadGLTF(data []byte, read ReadResource, file bool) (*Scene, error) {
	l := &gltfLoader{read: read, file: file}
	text := data
	if bytes.HasPrefix(data, []byte(glbMagic)) {
		var err error
		if text, l.bin, err = splitGLB(data); err != nil {
			return nil, err
		}
		l.glb = true
	}
	text = bytes.TrimPrefix(text, []byte("\xef\xbb\xbf"))
	if err := json.Unmarshal(text, &l.doc); err != nil {
		return nil, fmt.Errorf("%w: glTF JSON: %v", ErrFormat, err)
	}
	if err := l.checkAsset(); err != nil {
		return nil, err
	}
	return l.load()
}

// splitGLB returns the JSON and binary chunks of a GLB container.
func splitGLB(data []byte) (text, bin []byte, err error) {
	if len(data) < 20 {
		return nil, nil, fmt.Errorf("%w: the GLB header is cut short", ErrFormat)
	}
	version := binary.LittleEndian.Uint32(data[4:])
	if version != 2 {
		return nil, nil, fmt.Errorf("%w: GLB version %d; only glTF 2.0 is read", ErrUnsupported, version)
	}
	length := binary.LittleEndian.Uint32(data[8:])
	if length < 20 || uint64(length) > uint64(len(data)) {
		return nil, nil, fmt.Errorf("%w: the GLB length %d does not match the file of %d bytes", ErrFormat, length, len(data))
	}
	data = data[:length]
	pos := 12
	for chunk := 0; pos < len(data); chunk++ {
		if len(data)-pos < 8 {
			return nil, nil, fmt.Errorf("%w: GLB chunk %d is cut short", ErrFormat, chunk)
		}
		size := uint64(binary.LittleEndian.Uint32(data[pos:]))
		kind := binary.LittleEndian.Uint32(data[pos+4:])
		pos += 8
		if size > uint64(len(data)-pos) {
			return nil, nil, fmt.Errorf("%w: GLB chunk %d runs past the end of the file", ErrFormat, chunk)
		}
		body := data[pos : pos+int(size)]
		pos += int(size)
		switch {
		case chunk == 0 && kind != glbChunkJSON:
			return nil, nil, fmt.Errorf("%w: the first GLB chunk is not JSON", ErrFormat)
		case chunk == 0:
			text = body
		case kind == glbChunkBIN && chunk == 1:
			bin = body
		case kind == glbChunkJSON || kind == glbChunkBIN:
			return nil, nil, fmt.Errorf("%w: GLB chunk %d repeats a JSON or binary chunk", ErrFormat, chunk)
		}
	}
	return text, bin, nil
}

// gltfLoader holds the state of one LoadGLTF call.
type gltfLoader struct {
	doc  gltfDoc
	glb  bool
	bin  []byte
	read ReadResource
	file bool

	buffers  [][]byte
	resolved []bool
	external int // bytes read through read

	count  counter
	scene  *Scene
	mesh   *Mesh
	lines  *LineSet
	points *PointSet
}

func (l *gltfLoader) checkAsset() error {
	version := l.doc.Asset.Version
	if version == "" {
		return fmt.Errorf("%w: the glTF file has no asset version", ErrFormat)
	}
	if major, _, _ := strings.Cut(version, "."); major != "2" {
		return fmt.Errorf("%w: glTF version %s; only glTF 2.0 is read", ErrUnsupported, version)
	}
	if v := l.doc.Asset.MinVersion; v != "" && v != "2.0" {
		return fmt.Errorf("%w: the file needs glTF version %s", ErrUnsupported, v)
	}
	if len(l.doc.ExtensionsRequired) > 0 {
		return fmt.Errorf("%w: the file needs the glTF extensions %s", ErrUnsupported, strings.Join(l.doc.ExtensionsRequired, ", "))
	}
	return nil
}

// load walks the default scene and collects its primitives.
func (l *gltfLoader) load() (*Scene, error) {
	d := &l.doc
	l.buffers, l.resolved = make([][]byte, len(d.Buffers)), make([]bool, len(d.Buffers))
	l.scene = &Scene{Up: Vec3{Y: 1}}
	l.mesh = &Mesh{}
	l.lines = &LineSet{Color: color3(230, 230, 230), Width: 1}
	l.points = &PointSet{Color: color3(230, 230, 230), Size: 4}
	roots, err := l.roots()
	if err != nil {
		return nil, err
	}
	if roots == nil && len(d.Nodes) == 0 {
		// A file with meshes and no nodes: draw each mesh once.
		for i := range d.Meshes {
			if err := l.addMesh(i, identity()); err != nil {
				return nil, err
			}
		}
	} else if err := l.walk(roots); err != nil {
		return nil, err
	}
	if len(d.Animations) > 0 {
		l.scene.addUnsupported("animations")
	}
	s := l.scene
	if len(l.mesh.Triangles) > 0 {
		s.Meshes = append(s.Meshes, l.mesh)
	}
	if len(l.lines.Segments) > 0 {
		s.Lines = append(s.Lines, l.lines)
	}
	if len(l.points.Positions) > 0 {
		s.Points = append(s.Points, l.points)
	}
	return finish(s)
}

// roots returns the root nodes of the default scene: the scene the file
// names, else the first scene, else every node that has no parent.
func (l *gltfLoader) roots() ([]int, error) {
	d := &l.doc
	switch {
	case d.Scene != nil:
		if *d.Scene < 0 || *d.Scene >= len(d.Scenes) {
			return nil, fmt.Errorf("%w: the default scene %d does not exist", ErrFormat, *d.Scene)
		}
		return d.Scenes[*d.Scene].Nodes, nil
	case len(d.Scenes) > 0:
		return d.Scenes[0].Nodes, nil
	}
	child := make([]bool, len(d.Nodes))
	for _, n := range d.Nodes {
		for _, c := range n.Children {
			if c >= 0 && c < len(child) {
				child[c] = true
			}
		}
	}
	var roots []int
	for i, isChild := range child {
		if !isChild {
			roots = append(roots, i)
		}
	}
	return roots, nil
}

// walk visits the node trees under roots without recursion, so a deep file
// cannot exhaust the stack. A node that appears twice is an error: glTF
// nodes have at most one parent and form no loops.
func (l *gltfLoader) walk(roots []int) error {
	type item struct {
		node   int
		parent mat4
	}
	seen := make([]bool, len(l.doc.Nodes))
	stack := make([]item, 0, len(roots))
	for _, root := range slices.Backward(roots) {
		stack = append(stack, item{root, identity()})
	}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.node < 0 || it.node >= len(l.doc.Nodes) {
			return fmt.Errorf("%w: node %d does not exist", ErrFormat, it.node)
		}
		if seen[it.node] {
			return fmt.Errorf("%w: node %d has more than one parent or is in a loop", ErrFormat, it.node)
		}
		seen[it.node] = true
		n := &l.doc.Nodes[it.node]
		local, err := n.transform()
		if err != nil {
			return fmt.Errorf("node %d: %w", it.node, err)
		}
		world := it.parent.mul(local)
		if n.Mesh != nil {
			if n.Skin != nil {
				l.scene.addUnsupported("skins")
			}
			if err := l.addMesh(*n.Mesh, world); err != nil {
				return fmt.Errorf("node %d: %w", it.node, err)
			}
		}
		for _, v := range slices.Backward(n.Children) {
			stack = append(stack, item{v, world})
		}
	}
	return nil
}

// buffer returns the bytes of buffer i, reading it on first use.
func (l *gltfLoader) buffer(i int) ([]byte, error) {
	if i < 0 || i >= len(l.doc.Buffers) {
		return nil, fmt.Errorf("%w: buffer %d does not exist", ErrFormat, i)
	}
	if l.resolved[i] {
		return l.buffers[i], nil
	}
	b := l.doc.Buffers[i]
	var data []byte
	switch {
	case b.URI == "" && i == 0 && l.glb:
		data = l.bin
	case b.URI == "":
		return nil, fmt.Errorf("%w: buffer %d has no data", ErrFormat, i)
	case len(b.URI) >= 5 && strings.EqualFold(b.URI[:5], "data:"):
		var err error
		if data, err = decodeDataURI(b.URI); err != nil {
			return nil, fmt.Errorf("buffer %d: %w", i, err)
		}
	default:
		rel, err := resourcePath(b.URI)
		if err != nil {
			return nil, fmt.Errorf("buffer %d: %w", i, err)
		}
		if l.read == nil {
			return nil, fmt.Errorf("%w: buffer %d is in the file %q, and no file can be read here", ErrResource, i, rel)
		}
		data, err = l.read(rel)
		if err != nil {
			return nil, fmt.Errorf("%w: buffer %d in %q: %w", ErrResource, i, rel, err)
		}
		l.external += len(data)
		if !l.file && (len(data) > MaxBytes || l.external > MaxBytes) {
			return nil, fmt.Errorf("%w: the files that the model uses are larger than %d bytes", ErrTooLarge, MaxBytes)
		}
	}
	if b.ByteLength < 1 || b.ByteLength > len(data) {
		return nil, fmt.Errorf("%w: buffer %d has %d bytes, not the %d it declares", ErrFormat, i, len(data), b.ByteLength)
	}
	l.buffers[i], l.resolved[i] = data[:b.ByteLength], true
	return l.buffers[i], nil
}

// decodeDataURI decodes a base64 data: URI.
func decodeDataURI(uri string) ([]byte, error) {
	header, payload, ok := strings.Cut(uri[5:], ",")
	if !ok || !strings.HasSuffix(strings.ToLower(header), ";base64") {
		return nil, fmt.Errorf("%w: a data URI that is not base64", ErrFormat)
	}
	if len(payload) > MaxBytes/3*4+4 {
		return nil, fmt.Errorf("%w: a data URI over %d bytes", ErrTooLarge, MaxBytes)
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: a data URI with bad base64", ErrFormat)
	}
	return data, nil
}

// resourcePath turns a relative URI into a clean slash-separated path inside
// the folder of the model. It refuses any URI with a scheme, a host, an
// absolute path, a backslash or a path that leaves the folder.
func resourcePath(uri string) (string, error) {
	if strings.ContainsAny(uri, `\?#`) {
		return "", fmt.Errorf("%w: %q is not a plain relative path", ErrResource, uri)
	}
	rel, err := url.PathUnescape(uri)
	if err != nil {
		return "", fmt.Errorf("%w: %q is not a valid URI", ErrResource, uri)
	}
	if strings.Contains(rel, ":") {
		return "", fmt.Errorf("%w: %q is not a file next to the model; files on other hosts are never read", ErrResource, uri)
	}
	if rel == "" || strings.ContainsAny(rel, "\\\x00") || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("%w: %q is not a relative path", ErrResource, uri)
	}
	rel = path.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%w: %q is outside the folder of the model", ErrResource, uri)
	}
	return rel, nil
}

// gltfView reads the elements of one accessor.
type gltfView struct {
	data       []byte // nil: every element is zero
	stride     int
	size       int // bytes in one component
	comps      int
	kind       int // component type
	normalized bool
	count      int
}

var gltfComponents = map[string]int{"SCALAR": 1, "VEC2": 2, "VEC3": 3, "VEC4": 4}

func gltfComponentSize(kind int) int {
	switch kind {
	case gltfByte, gltfUnsignedByte:
		return 1
	case gltfShort, gltfUnsignedShort:
		return 2
	case gltfUnsignedInt, gltfFloat:
		return 4
	}
	return 0
}

// accessor checks accessor i against its buffer view and returns a reader
// for it. types lists the element types the caller accepts.
func (l *gltfLoader) accessor(i int, types ...string) (*gltfView, error) {
	d := &l.doc
	if i < 0 || i >= len(d.Accessors) {
		return nil, fmt.Errorf("%w: accessor %d does not exist", ErrFormat, i)
	}
	a := &d.Accessors[i]
	if len(a.Sparse) > 0 && string(a.Sparse) != "null" {
		return nil, fmt.Errorf("%w: accessor %d is sparse, and sparse accessors are not read", ErrUnsupported, i)
	}
	comps := gltfComponents[a.Type]
	size := gltfComponentSize(a.ComponentType)
	if comps == 0 || size == 0 || !contains(types, a.Type) {
		return nil, fmt.Errorf("%w: accessor %d has the type %s of %d, which is not used here", ErrFormat, i, a.Type, a.ComponentType)
	}
	if a.Count < 0 || a.ByteOffset < 0 {
		return nil, fmt.Errorf("%w: accessor %d has a negative count or offset", ErrFormat, i)
	}
	v := &gltfView{size: size, comps: comps, kind: a.ComponentType, normalized: a.Normalized, count: a.Count, stride: size * comps}
	if a.Count > MaxVertices {
		return nil, fmt.Errorf("%w: accessor %d has more than %d elements", ErrTooLarge, i, MaxVertices)
	}
	if a.BufferView == nil || a.Count == 0 {
		return v, nil
	}
	if *a.BufferView < 0 || *a.BufferView >= len(d.BufferViews) {
		return nil, fmt.Errorf("%w: accessor %d uses buffer view %d, which does not exist", ErrFormat, i, *a.BufferView)
	}
	bv := &d.BufferViews[*a.BufferView]
	buf, err := l.buffer(bv.Buffer)
	if err != nil {
		return nil, err
	}
	if bv.ByteOffset < 0 || bv.ByteLength < 1 || bv.ByteOffset > len(buf) || bv.ByteLength > len(buf)-bv.ByteOffset {
		return nil, fmt.Errorf("%w: buffer view %d is outside its buffer", ErrFormat, *a.BufferView)
	}
	if bv.ByteStride != 0 {
		if bv.ByteStride < v.stride || bv.ByteStride > 252 || bv.ByteStride%4 != 0 {
			return nil, fmt.Errorf("%w: buffer view %d has a bad byte stride %d", ErrFormat, *a.BufferView, bv.ByteStride)
		}
		v.stride = bv.ByteStride
	}
	if a.Count > bv.ByteLength || a.ByteOffset > bv.ByteLength {
		return nil, fmt.Errorf("%w: accessor %d runs past the end of buffer view %d", ErrFormat, i, *a.BufferView)
	}
	end := int64(a.ByteOffset) + int64(v.stride)*int64(a.Count-1) + int64(size*comps)
	if end > int64(bv.ByteLength) {
		return nil, fmt.Errorf("%w: accessor %d runs past the end of buffer view %d", ErrFormat, i, *a.BufferView)
	}
	v.data = buf[bv.ByteOffset+a.ByteOffset : bv.ByteOffset+int(end)]
	return v, nil
}

func contains(list []string, s string) bool {
	return slices.Contains(list, s)
}

// float returns component c of element i, mapped to -1..1 or 0..1 when the
// accessor is normalized.
func (v *gltfView) float(i, c int) float64 {
	if v.data == nil {
		return 0
	}
	at := i*v.stride + c*v.size
	b := v.data[at:]
	switch v.kind {
	case gltfFloat:
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
	case gltfByte:
		x := float64(int8(b[0]))
		if v.normalized {
			return math.Max(x/127, -1)
		}
		return x
	case gltfUnsignedByte:
		x := float64(b[0])
		if v.normalized {
			return x / 255
		}
		return x
	case gltfShort:
		x := float64(int16(binary.LittleEndian.Uint16(b)))
		if v.normalized {
			return math.Max(x/32767, -1)
		}
		return x
	case gltfUnsignedShort:
		x := float64(binary.LittleEndian.Uint16(b))
		if v.normalized {
			return x / 65535
		}
		return x
	default:
		return float64(binary.LittleEndian.Uint32(b))
	}
}

// index returns element i of an index accessor.
func (v *gltfView) index(i int) uint32 {
	if v.data == nil {
		return 0
	}
	b := v.data[i*v.stride:]
	switch v.kind {
	case gltfUnsignedByte:
		return uint32(b[0])
	case gltfUnsignedShort:
		return uint32(binary.LittleEndian.Uint16(b))
	default:
		return binary.LittleEndian.Uint32(b)
	}
}
