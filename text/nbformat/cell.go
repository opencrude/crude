package nbformat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode/utf8"
)

// CellType is a cell's cell_type. A type other than the three constants is
// an unknown type; it keeps its saved name and all its keys.
type CellType string

// The cell types of nbformat 4.
const (
	CellCode     CellType = "code"
	CellMarkdown CellType = "markdown"
	CellRaw      CellType = "raw"
)

// Known reports whether t is a code, markdown or raw cell type.
func (t CellType) Known() bool { return t == CellCode || t == CellMarkdown || t == CellRaw }

// Cell is one notebook cell. Fields that a cell type does not use are
// ignored: ExecutionCount and Outputs apply to code cells only.
type Cell struct {
	// ID is the saved cell id (nbformat 4.5 and later); empty when absent.
	ID   string
	Type CellType
	// ExecutionCount is nil for a cell that has not run (JSON null).
	ExecutionCount *int
	Outputs        []*Output
	// Attachments are the files a markdown or raw cell embeds; nil when the
	// cell has no attachments key.
	Attachments []*Attachment
	Metadata    Object

	source    string
	key       string
	clearNext bool

	raw             *node
	origType        CellType
	origID          string
	origSource      string
	origEC          *int
	origOutputs     []*Output
	origMetadata    *node
	origAttachments []*Attachment
	origAttachNode  *node
}

// Attachment is one file in a cell's attachments.
type Attachment struct {
	Name string
	Data Bundle

	keyRaw   string
	origName string
	origData *node
}

var cellSchema = newSchema("attachments", "cell_type", "execution_count", "id", "metadata", "outputs", "source")

const (
	cfAttachments = iota
	cfType
	cfCount
	cfID
	cfMetadata
	cfOutputs
	cfSource
)

var defaultCellOrder = []string{"attachments", "cell_type", "execution_count", "id", "metadata", "outputs", "source"}

// Source returns the cell source, joined from its saved lines.
func (c *Cell) Source() string { return c.source }

// SetSource replaces the cell source. Marshal writes it as a list of lines
// or as one string, following the notebook's style.
func (c *Cell) SetSource(source string) { c.source = source }

// Key returns a stable in-memory identity for the cell. It is the saved id
// when that id was unique at parse time or the cell was created with an id,
// otherwise a generated key that starts with "#". The key is never written
// and does not change when ID changes.
func (c *Cell) Key() string { return c.key }

// SourceDigest returns the hex SHA-256 digest of a cell source, which binds a
// run and its outputs to the exact source that produced them.
func SourceDigest(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

func parseCell(n *node) (*Cell, error) {
	if n.kind != kindObject {
		return nil, errors.New("the cell is not a JSON object")
	}
	c := &Cell{raw: n}
	t := n.lookup("cell_type")
	if t == nil {
		return nil, errors.New("cell_type is missing")
	}
	if t.kind != kindString {
		return nil, errors.New("cell_type is not a string")
	}
	c.Type = CellType(t.text())
	if v := n.lookup("id"); v != nil {
		if v.kind != kindString {
			return nil, errors.New("id is not a string")
		}
		c.ID = v.text()
	}
	if v := n.lookup("source"); v != nil {
		if v.kind != kindString && !v.stringList() {
			return nil, errors.New("source is not a string or a list of strings")
		}
		c.source = v.joined()
	}
	if v := n.lookup("metadata"); v != nil {
		if v.kind != kindObject {
			return nil, errors.New("metadata is not an object")
		}
		c.Metadata, c.origMetadata = objectView(v), v
	}
	if v := n.lookup("attachments"); v != nil {
		if v.kind != kindObject {
			return nil, errors.New("attachments is not an object")
		}
		c.Attachments = make([]*Attachment, len(v.pairs))
		for i, p := range v.pairs {
			if p.val.kind != kindObject {
				return nil, fmt.Errorf("attachment %q is not a MIME bundle", p.key)
			}
			c.Attachments[i] = &Attachment{
				Name: p.key, Data: bundleFromNode(p.val),
				keyRaw: p.keyRaw, origName: p.key, origData: p.val,
			}
		}
		c.origAttachNode = v
		c.origAttachments = append([]*Attachment(nil), c.Attachments...)
	}
	if c.Type == CellCode {
		if v := n.lookup("execution_count"); v != nil && v.kind != kindNull {
			ec, ok := intValue(v)
			if !ok {
				return nil, errors.New("execution_count is not an integer or null")
			}
			c.ExecutionCount = &ec
		}
		if v := n.lookup("outputs"); v != nil {
			if v.kind != kindArray {
				return nil, errors.New("outputs is not a list")
			}
			c.Outputs = make([]*Output, len(v.items))
			for i, on := range v.items {
				o, err := parseOutput(on)
				if err != nil {
					return nil, fmt.Errorf("output %d: %w", i+1, err)
				}
				c.Outputs[i] = o
			}
			c.origOutputs = append([]*Output(nil), c.Outputs...)
		}
	}
	c.origType, c.origID, c.origSource = c.Type, c.ID, c.source
	if c.ExecutionCount != nil {
		ec := *c.ExecutionCount
		c.origEC = &ec
	}
	return c, nil
}

func eqInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (c *Cell) toNode(ctx *marshalCtx) (*node, bool) {
	raw := c.raw
	var res [7]fieldResult
	if c.Type == c.origType {
		res[cfType] = keep(raw.lookup("cell_type"), stringNode(string(c.Type)))
	} else {
		res[cfType] = replace(stringNode(string(c.Type)))
	}
	switch c.ID {
	case c.origID:
		res[cfID] = keep(raw.lookup("id"), nil)
	case "":
		res[cfID] = replace(nil)
	default:
		res[cfID] = replace(stringNode(c.ID))
	}
	if c.source == c.origSource {
		res[cfSource] = keep(raw.lookup("source"), ctx.textNode("", true))
	} else {
		res[cfSource] = replace(ctx.textNode(c.source, true))
	}
	res[cfMetadata] = objectResult(&c.Metadata, c.origMetadata)
	res[cfAttachments] = c.attachmentsResult(ctx)
	if c.Type == CellCode || c.origType == CellCode {
		if c.Type != CellCode {
			res[cfCount], res[cfOutputs] = replace(nil), replace(nil)
		} else {
			if eqInt(c.ExecutionCount, c.origEC) {
				res[cfCount] = keep(raw.lookup("execution_count"), nullNode)
			} else {
				res[cfCount] = replace(intNode(c.ExecutionCount))
			}
			res[cfOutputs] = c.outputsResult(ctx)
		}
	}
	return cellSchema.build(raw, res[:], ctx.cellOrder)
}

func (c *Cell) outputsResult(ctx *marshalCtx) fieldResult {
	same := len(c.Outputs) == len(c.origOutputs)
	changed := false
	items := make([]*node, len(c.Outputs))
	for i, o := range c.Outputs {
		if same && o != c.origOutputs[i] {
			same = false
		}
		n, ch := o.toNode(ctx)
		items[i] = n
		changed = changed || ch
	}
	orig := c.raw.lookup("outputs")
	if same && !changed {
		return keep(orig, arrayNode(nil))
	}
	return replace(arrayNode(items))
}

func (c *Cell) attachmentsResult(ctx *marshalCtx) fieldResult {
	orig := c.origAttachNode
	if c.Attachments == nil {
		if orig == nil {
			return keep(nil, nil)
		}
		return replace(nil)
	}
	same := orig != nil && len(c.Attachments) == len(c.origAttachments)
	changed := false
	pairs := make([]pair, len(c.Attachments))
	for i, a := range c.Attachments {
		if same && (a != c.origAttachments[i] || a.Name != a.origName) {
			same = false
		}
		v, ch := a.Data.toNode(ctx, a.origData)
		changed = changed || ch
		keyRaw := ""
		if a.Name == a.origName {
			keyRaw = a.keyRaw
		}
		pairs[i] = pair{key: a.Name, keyRaw: keyRaw, val: v}
	}
	if same && !changed {
		return keep(orig, nil)
	}
	return replace(objectNode(pairs))
}

// newCell returns an empty cell of type t, with an id when the notebook
// saves ids (nbformat 4.5 and later).
func (nb *Notebook) newCell(t CellType, source string) *Cell {
	c := &Cell{Type: t, source: source, Metadata: objectView(objectNode(nil))}
	if t == CellCode {
		c.Outputs = []*Output{}
	}
	if nb.Major == 4 && nb.Minor >= 5 {
		c.ID = nb.newID()
	}
	c.key = nb.claimKey(c.ID)
	return c
}

// newID returns a random cell id like nbformat's random_cell_id
// (uuid4().hex[:8]: eight lower-case hex digits) that no cell uses.
func (nb *Notebook) newID() string {
	for {
		id := fmt.Sprintf("%08x", rand.Uint32())
		if nb.keys[id] {
			continue
		}
		used := false
		for _, c := range nb.Cells {
			if c.ID == id {
				used = true
				break
			}
		}
		if !used {
			return id
		}
	}
}

func (nb *Notebook) checkIndex(at, limit int) error {
	if at < 0 || at >= limit {
		return fmt.Errorf("%w: %d (the notebook has %d cells)", ErrIndex, at, len(nb.Cells))
	}
	return nil
}

func checkType(t CellType) error {
	if !t.Known() {
		return fmt.Errorf("cell type %q is not code, markdown or raw", string(t))
	}
	return nil
}

// InsertCell inserts a new empty-output cell of type t at index at (0 to
// len(Cells)) and returns it.
func (nb *Notebook) InsertCell(at int, t CellType, source string) (*Cell, error) {
	if err := nb.checkIndex(at, len(nb.Cells)+1); err != nil {
		return nil, err
	}
	if err := checkType(t); err != nil {
		return nil, err
	}
	c := nb.newCell(t, source)
	nb.Cells = append(nb.Cells, nil)
	copy(nb.Cells[at+1:], nb.Cells[at:])
	nb.Cells[at] = c
	return c, nil
}

// DeleteCell removes the cell at index at.
func (nb *Notebook) DeleteCell(at int) error {
	if err := nb.checkIndex(at, len(nb.Cells)); err != nil {
		return err
	}
	nb.Cells = append(nb.Cells[:at:at], nb.Cells[at+1:]...)
	return nil
}

// MoveCell moves the cell at index from so that it ends at index to.
func (nb *Notebook) MoveCell(from, to int) error {
	if err := nb.checkIndex(from, len(nb.Cells)); err != nil {
		return err
	}
	if err := nb.checkIndex(to, len(nb.Cells)); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	cells := make([]*Cell, 0, len(nb.Cells))
	c := nb.Cells[from]
	for i, x := range nb.Cells {
		if i != from {
			cells = append(cells, x)
		}
	}
	cells = append(cells, nil)
	copy(cells[to+1:], cells[to:])
	cells[to] = c
	nb.Cells = cells
	return nil
}

// SetCellType changes the type of the cell at index at, as the nbformat
// schema requires: a cell that stops being code loses its outputs and
// execution count; a cell that becomes code loses its attachments and gets
// empty outputs and a null execution count.
func (nb *Notebook) SetCellType(at int, t CellType) error {
	if err := nb.checkIndex(at, len(nb.Cells)); err != nil {
		return err
	}
	if err := checkType(t); err != nil {
		return err
	}
	c := nb.Cells[at]
	if c.Type == t {
		return nil
	}
	if t == CellCode {
		c.Attachments = nil
		c.Outputs, c.ExecutionCount = []*Output{}, nil
	} else {
		c.Outputs, c.ExecutionCount, c.clearNext = nil, nil, false
	}
	c.Type = t
	return nil
}

// SplitCell splits the cell at index at at a byte offset in its source,
// like JupyterLab: newlines at the split point are removed from both
// halves. The first half keeps the cell, its id and outputs; the second half
// is a new cell of the same type with a copy of the metadata and a new id.
// It returns the new cell.
func (nb *Notebook) SplitCell(at, offset int) (*Cell, error) {
	if err := nb.checkIndex(at, len(nb.Cells)); err != nil {
		return nil, err
	}
	c := nb.Cells[at]
	src := c.source
	if offset < 0 || offset > len(src) {
		return nil, fmt.Errorf("split offset %d is outside the cell source (%d bytes)", offset, len(src))
	}
	if offset < len(src) && !utf8.RuneStart(src[offset]) {
		return nil, fmt.Errorf("split offset %d is inside a character", offset)
	}
	t := c.Type
	if !t.Known() {
		t = CellRaw
	}
	second := nb.newCell(t, strings.TrimLeft(src[offset:], "\r\n"))
	if !c.Type.Known() {
		second.Type = c.Type
	}
	second.Metadata = c.Metadata.clone()
	c.source = strings.TrimRight(src[:offset], "\r\n")
	nb.Cells = append(nb.Cells, nil)
	copy(nb.Cells[at+2:], nb.Cells[at+1:])
	nb.Cells[at+1] = second
	return second, nil
}

// MergeCells merges the cell at index at+1 into the cell at index at, like
// JupyterLab: the sources are joined with a newline, attachments are
// combined (the later cell wins a name clash) and a merged code cell loses
// its outputs and execution count, which belonged to the old source.
func (nb *Notebook) MergeCells(at int) error {
	if err := nb.checkIndex(at, len(nb.Cells)-1); err != nil {
		return err
	}
	a, b := nb.Cells[at], nb.Cells[at+1]
	a.source = a.source + "\n" + b.source
	if a.Type != CellCode && len(b.Attachments) > 0 {
		for _, ba := range b.Attachments {
			replaced := false
			for i, aa := range a.Attachments {
				if aa.Name == ba.Name {
					a.Attachments[i] = &Attachment{Name: ba.Name, Data: ba.Data.clone()}
					replaced = true
				}
			}
			if !replaced {
				a.Attachments = append(a.Attachments, &Attachment{Name: ba.Name, Data: ba.Data.clone()})
			}
		}
	}
	if a.Type == CellCode {
		a.Outputs, a.ExecutionCount, a.clearNext = []*Output{}, nil, false
	}
	return nb.DeleteCell(at + 1)
}

// ClearAllOutputs clears the outputs and execution counts of every code
// cell, like JupyterLab's Clear All Outputs.
func (nb *Notebook) ClearAllOutputs() {
	for _, c := range nb.Cells {
		if c.Type == CellCode {
			c.ClearOutputs()
			c.ExecutionCount = nil
		}
	}
}

// CellIndex returns the index of the cell with the given Key, or -1.
func (nb *Notebook) CellIndex(key string) int {
	for i, c := range nb.Cells {
		if c.key == key {
			return i
		}
	}
	return -1
}
