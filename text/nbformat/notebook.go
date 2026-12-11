package nbformat

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	// ErrUnsupportedVersion reports a notebook whose nbformat major version
	// is not 4.
	ErrUnsupportedVersion = errors.New("unsupported notebook format version")
	// ErrMalformed reports a file that is not a valid nbformat 4 notebook.
	ErrMalformed = errors.New("malformed notebook")
	// ErrTooLarge reports a file larger than MaxSize.
	ErrTooLarge = errors.New("notebook is too large")
	// ErrIndex reports a cell index that is out of range.
	ErrIndex = errors.New("cell index out of range")
)

// Notebook is a Jupyter notebook in nbformat 4. Parse reads it losslessly:
// unknown keys, metadata, attachments and outputs keep their exact JSON
// values, key order and the file's formatting style, so Marshal of an
// unchanged notebook returns the original bytes, and Marshal after an edit
// changes only what the edit changed.
//
// A Notebook is not safe for concurrent use.
type Notebook struct {
	Major, Minor int
	Metadata     Object
	Cells        []*Cell

	input        string // the bytes that were parsed
	root         *node
	st           style
	origMajor    int
	origMinor    int
	origMetadata *node
	origCells    []*Cell
	cellOrder    []string
	outputOrder  []string
	keys         map[string]bool
	nextKey      int
}

var notebookSchema = newSchema("cells", "metadata", "nbformat", "nbformat_minor")

const (
	nfCells = iota
	nfMetadata
	nfMajor
	nfMinor
)

// New returns an empty nbformat 4.5 notebook that is written like Jupyter
// writes notebooks.
func New() *Notebook {
	return &Notebook{
		Major:    4,
		Minor:    5,
		Metadata: objectView(objectNode(nil)),
		Cells:    []*Cell{},
		st:       pythonStyle(),
		keys:     map[string]bool{},
	}
}

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformed, fmt.Sprintf(format, args...))
}

// Parse reads an nbformat 4 notebook. It returns an error that wraps
// ErrUnsupportedVersion for another major version, ErrTooLarge for a file
// larger than MaxSize and ErrMalformed for anything that is not a valid
// notebook.
func Parse(data []byte) (*Notebook, error) {
	if len(data) > MaxSize {
		return nil, fmt.Errorf("%w: %d bytes is more than the limit of %d bytes", ErrTooLarge, len(data), MaxSize)
	}
	if !utf8.Valid(data) {
		return nil, malformed("the file is not valid UTF-8")
	}
	src := string(data)
	p := &parser{src: src, keepRaw: true}
	if strings.HasPrefix(src, "\ufeff") {
		p.pos = len("\ufeff")
	}
	p.skipWS()
	prefix := src[:p.pos]
	root, err := p.value()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	end := p.pos
	p.skipWS()
	if p.pos != len(src) {
		return nil, malformed("unexpected data after the notebook at byte %d", p.pos)
	}
	if root.kind != kindObject {
		return nil, malformed("the file is not a JSON object")
	}
	nb := &Notebook{input: src, root: root, keys: map[string]bool{}}
	if err := nb.readVersion(); err != nil {
		return nil, err
	}
	if v := root.lookup("metadata"); v != nil {
		if v.kind != kindObject {
			return nil, malformed("notebook metadata is not an object")
		}
		nb.Metadata, nb.origMetadata = objectView(v), v
	}
	cells := root.lookup("cells")
	if cells == nil {
		return nil, malformed("the notebook has no cells list")
	}
	if cells.kind != kindArray {
		return nil, malformed("cells is not a list")
	}
	nb.Cells = make([]*Cell, len(cells.items))
	lists, strs := 0, 0
	var sampleOutput *node
	for i, cn := range cells.items {
		c, err := parseCell(cn)
		if err != nil {
			return nil, fmt.Errorf("%w: cell %d: %w", ErrMalformed, i+1, err)
		}
		if src := cn.lookup("source"); src != nil {
			if src.kind == kindString {
				strs++
			} else {
				lists++
			}
		}
		if sampleOutput == nil && len(c.Outputs) > 0 {
			sampleOutput = c.Outputs[0].raw
		}
		nb.Cells[i] = c
	}
	nb.origCells = append([]*Cell(nil), nb.Cells...)
	for _, c := range nb.Cells {
		c.key = nb.claimKey(c.ID)
	}

	nb.st = p.det.style()
	nb.st.prefix, nb.st.suffix = prefix, src[end:]
	nb.st.lineLists = lists >= strs
	var sampleCell *node
	if len(cells.items) > 0 {
		sampleCell = cells.items[0]
	}
	nb.cellOrder = templateOrder(cellSchema, sampleCell, defaultCellOrder)
	nb.outputOrder = templateOrder(outputSchema, sampleOutput, defaultOutputOrder)
	return nb, nil
}

func (nb *Notebook) readVersion() error {
	major := nb.root.lookup("nbformat")
	if major == nil {
		return malformed("the nbformat version is missing")
	}
	maj, ok := intValue(major)
	if !ok {
		return malformed("the nbformat version is not an integer")
	}
	minorNode := nb.root.lookup("nbformat_minor")
	minor, minorOK := 0, false
	if minorNode != nil {
		minor, minorOK = intValue(minorNode)
	}
	if maj != 4 {
		if minorOK {
			return fmt.Errorf("%w: nbformat %d.%d (Crude reads nbformat 4)", ErrUnsupportedVersion, maj, minor)
		}
		return fmt.Errorf("%w: nbformat %d (Crude reads nbformat 4)", ErrUnsupportedVersion, maj)
	}
	if minorNode == nil {
		return malformed("the nbformat_minor version is missing")
	}
	if !minorOK || minor < 0 {
		return malformed("the nbformat_minor version is not a valid integer")
	}
	nb.Major, nb.Minor = maj, minor
	nb.origMajor, nb.origMinor = maj, minor
	return nil
}

// intValue returns the value of an integral JSON number.
func intValue(n *node) (int, bool) {
	if n.kind != kindNumber {
		return 0, false
	}
	if v, err := strconv.Atoi(n.raw); err == nil {
		return v, true
	}
	f, err := strconv.ParseFloat(n.raw, 64)
	if err != nil || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
		return 0, false
	}
	return int(f), true
}

// claimKey returns a unique in-memory key: the saved id when it is unique,
// otherwise a generated key that no cell id can match.
func (nb *Notebook) claimKey(id string) string {
	if id != "" && !nb.keys[id] {
		nb.keys[id] = true
		return id
	}
	for {
		nb.nextKey++
		k := "#" + strconv.Itoa(nb.nextKey)
		if !nb.keys[k] {
			nb.keys[k] = true
			return k
		}
	}
}

func (nb *Notebook) ctx() *marshalCtx {
	ctx := &marshalCtx{st: &nb.st, cellOrder: nb.cellOrder, outputOrder: nb.outputOrder}
	if ctx.cellOrder == nil {
		ctx.cellOrder = defaultCellOrder
	}
	if ctx.outputOrder == nil {
		ctx.outputOrder = defaultOutputOrder
	}
	return ctx
}

// Marshal returns the notebook file. An unchanged notebook returns the
// parsed bytes exactly. Otherwise unchanged values keep their saved JSON and
// changed values are written in the detected style: indentation, key order,
// escaping, final newline and multiline strings as lists of lines or as
// single strings.
func (nb *Notebook) Marshal() []byte {
	root, changed := nb.toNode(nb.ctx())
	if !changed && nb.input != "" {
		return []byte(nb.input)
	}
	return nb.write(root)
}

// marshalFresh always serializes the model, even when nothing changed.
func (nb *Notebook) marshalFresh() []byte {
	root, _ := nb.toNode(nb.ctx())
	return nb.write(root)
}

func (nb *Notebook) write(root *node) []byte {
	w := writer{st: &nb.st, b: make([]byte, 0, len(nb.input)+len(nb.input)/8+1024)}
	w.b = append(w.b, nb.st.prefix...)
	w.value(root, 0)
	w.b = append(w.b, nb.st.suffix...)
	return w.b
}

func (nb *Notebook) toNode(ctx *marshalCtx) (*node, bool) {
	var res [4]fieldResult
	res[nfCells] = nb.cellsResult(ctx)
	res[nfMetadata] = objectResult(&nb.Metadata, nb.origMetadata)
	res[nfMajor] = intResult(nb.Major, nb.origMajor, nb.root.lookup("nbformat"))
	res[nfMinor] = intResult(nb.Minor, nb.origMinor, nb.root.lookup("nbformat_minor"))
	return notebookSchema.build(nb.root, res[:], notebookSchema.keys)
}

func intResult(v, orig int, origNode *node) fieldResult {
	if origNode != nil && v == orig {
		return keep(origNode, nil)
	}
	return replace(numberNode(strconv.Itoa(v)))
}

func (nb *Notebook) cellsResult(ctx *marshalCtx) fieldResult {
	same := len(nb.Cells) == len(nb.origCells)
	changed := false
	items := make([]*node, len(nb.Cells))
	for i, c := range nb.Cells {
		if same && c != nb.origCells[i] {
			same = false
		}
		n, ch := c.toNode(ctx)
		items[i] = n
		changed = changed || ch
	}
	orig := nb.root.lookup("cells")
	if same && !changed && orig != nil {
		return keep(orig, nil)
	}
	return replace(arrayNode(items))
}

// Kernelspec is the kernel a notebook was saved with.
type Kernelspec struct {
	Name        string
	DisplayName string
	Language    string
}

// Kernelspec returns metadata.kernelspec and reports whether it is present.
func (nb *Notebook) Kernelspec() (Kernelspec, bool) {
	ks, ok := nb.Metadata.Object("kernelspec")
	if !ok {
		return Kernelspec{}, false
	}
	var k Kernelspec
	k.Name, _ = ks.String("name")
	k.DisplayName, _ = ks.String("display_name")
	k.Language, _ = ks.String("language")
	return k, true
}

// SetKernelspec sets metadata.kernelspec. Existing keys keep their position
// and other kernelspec keys are kept. An empty language removes the
// optional language key.
func (nb *Notebook) SetKernelspec(name, displayName, language string) {
	ks, ok := nb.Metadata.Object("kernelspec")
	if !ok {
		nb.Metadata.set("kernelspec", objectNode(nil))
		ks, _ = nb.Metadata.Object("kernelspec")
	}
	ks.SetString("display_name", displayName)
	if language != "" {
		ks.SetString("language", language)
	} else {
		ks.Delete("language")
	}
	ks.SetString("name", name)
}

// LanguageInfoName returns metadata.language_info.name and reports whether
// it is present.
func (nb *Notebook) LanguageInfoName() (string, bool) {
	li, ok := nb.Metadata.Object("language_info")
	if !ok {
		return "", false
	}
	return li.String("name")
}

// Language returns the notebook's programming language:
// metadata.language_info.name, or else metadata.kernelspec.language.
func (nb *Notebook) Language() string {
	if name, ok := nb.LanguageInfoName(); ok && name != "" {
		return name
	}
	ks, _ := nb.Kernelspec()
	return ks.Language
}
