package notebookview

import (
	"bytes"
	"encoding/json"
	"slices"

	"crude/text/nbformat"
	"crude/workspace/kernelruntime"
)

// cellCopy is a cell on the screen's cell clipboard. Its outputs are copies
// owned by the clipboard.
type cellCopy struct {
	typ      nbformat.CellType
	source   string
	metadata json.RawMessage
	count    *int
	outputs  []*nbformat.Output
}

// deletedCell is a deleted cell that z puts back at its index.
type deletedCell struct {
	cell  *nbformat.Cell
	index int
}

// maxDeleted bounds the cells that z can restore.
const maxDeleted = 64

// HasDocument distinguishes an empty unnamed revision zero from an unbound view.
func (s *Screen) HasDocument() bool { return s.hasDoc }

// SetDocument shows the notebook text of an editor revision. The same
// revision changes nothing. A new revision parses the text again, unless it
// is the text this screen gave the change handler, and keeps the selected
// cell and the scroll position. Text that does not parse shows its error; the
// screen then edits nothing, so no bytes are lost.
func (s *Screen) SetDocument(path, text string, revision uint64) {
	if s.hasDoc && revision == s.revision && path == s.path {
		return
	}
	pathChanged := s.hasDoc && path != s.path
	s.path, s.revision, s.hasDoc = path, revision, true
	if pathChanged {
		s.leaveEdit()
		s.closeSources()
		s.choice = kernelruntime.Spec{}
		s.detach()
	}
	if s.nb != nil && text == s.lastText && !pathChanged {
		return
	}
	s.lastText = text
	// A parse replaces the cells even when their keys stay the same.
	clear(s.find.cells)
	clear(s.meta)
	var nb *nbformat.Notebook
	var err error
	if text == "" {
		// Do not change the editor bytes until the first cell edit.
		nb = nbformat.New()
	} else {
		nb, err = nbformat.Parse([]byte(text))
	}
	if err != nil {
		s.parseErr = err
		s.leaveEdit()
		s.nb, s.keyIndex = nil, nil
		s.dirty = true
		s.discover()
		s.refreshStatus()
		return
	}
	old := s.nb
	s.parseErr = nil
	s.adopt(old, nb)
	s.discover()
	s.refreshStatus()
}

// adopt replaces the notebook model with nb and carries the view state over:
// the selection, the editor, hidden outputs, runs and kernel output that is
// not yet in the editor text.
func (s *Screen) adopt(old, nb *nbformat.Notebook) {
	s.nb, s.keyIndex = nb, nil
	s.dirty = true
	s.deleted = nil
	if old == nil {
		if len(nb.Cells) > 0 && s.selected == "" {
			s.selected = nb.Cells[0].Key()
		}
		s.fixSelection(0)
		return
	}
	index := func(key string) int {
		for i, c := range old.Cells {
			if c.Key() == key {
				return i
			}
		}
		return -1
	}
	remap := func(key string) string { return mapKey(old, nb, key, index(key)) }
	oldIndex := index(s.selected)
	// Kernel output that the editor text does not hold yet wins for the
	// cells it changed.
	if s.docDirty {
		for key := range s.touched {
			i := index(key)
			if i < 0 {
				continue
			}
			if c := cellWithKey(nb, remap(key)); c != nil && c.Type == nbformat.CellCode {
				c.Outputs, c.ExecutionCount = old.Cells[i].Outputs, old.Cells[i].ExecutionCount
			}
		}
	}
	s.selected = remap(s.selected)
	s.fixSelection(oldIndex)
	for _, set := range []map[string]bool{s.collapsed, s.stale, s.touched} {
		moved := map[string]bool{}
		for key := range set {
			if k := remap(key); k != "" {
				moved[k] = true
			}
		}
		clear(set)
		for key := range moved {
			set[key] = true
		}
	}
	for id, run := range s.runs {
		if k := remap(run.cellKey); k != "" {
			run.cellKey = k
		} else {
			delete(s.runs, id)
		}
	}
	for _, run := range s.queue {
		run.cellKey = remap(run.cellKey)
	}
	if s.input != nil {
		s.input.cellKey = remap(s.input.cellKey)
	}
	if s.mode == editMode {
		key := remap(s.editKey)
		c := cellWithKey(nb, key)
		if c == nil {
			s.leaveEdit()
		} else {
			s.editKey = key
			if s.editor.source != c.Source() || s.sources[key] != s.editor {
				cursor := s.editor.doc.CursorRunes()
				s.completeSeq++
				s.closeCompletion()
				s.editor = s.sourceFor(c)
				s.editor.doc.SetCursorRunes(cursor)
			}
		}
	}
}

// mapKey finds the cell of the new notebook that is old's cell key, which
// was at index i: the same key with the same source, the cell at the same
// index with the same source, the first cell with the same source, or the
// same key. Keys of notebooks without cell ids are generated in order, so a
// key alone can name another cell after an edit.
func mapKey(old, nb *nbformat.Notebook, key string, i int) string {
	if key == "" || i < 0 || i >= len(old.Cells) {
		return ""
	}
	src := old.Cells[i].Source()
	if c := cellWithKey(nb, key); c != nil && c.Source() == src {
		return key
	}
	if i < len(nb.Cells) && nb.Cells[i].Source() == src {
		return nb.Cells[i].Key()
	}
	for _, c := range nb.Cells {
		if c.Source() == src {
			return c.Key()
		}
	}
	if c := cellWithKey(nb, key); c != nil {
		return key
	}
	return ""
}

func cellWithKey(nb *nbformat.Notebook, key string) *nbformat.Cell {
	if nb == nil || key == "" {
		return nil
	}
	if i := nb.CellIndex(key); i >= 0 {
		return nb.Cells[i]
	}
	return nil
}

// fixSelection selects a cell near index when the selected cell is gone.
func (s *Screen) fixSelection(index int) {
	if s.nb == nil || len(s.nb.Cells) == 0 {
		s.selected = ""
		return
	}
	if s.cellIndex(s.selected) >= 0 {
		return
	}
	index = max(0, min(index, len(s.nb.Cells)-1))
	s.selected = s.nb.Cells[index].Key()
}

// cellIndex returns the index of the cell with key, or -1.
func (s *Screen) cellIndex(key string) int {
	if s.nb == nil || key == "" {
		return -1
	}
	if s.keyIndex == nil {
		s.keyIndex = make(map[string]int, len(s.nb.Cells))
		for i, c := range s.nb.Cells {
			s.keyIndex[c.Key()] = i
		}
	}
	if i, ok := s.keyIndex[key]; ok {
		return i
	}
	return -1
}

// cellByKey returns the cell with key and its index.
func (s *Screen) cellByKey(key string) (*nbformat.Cell, int) {
	i := s.cellIndex(key)
	if i < 0 {
		return nil, -1
	}
	return s.nb.Cells[i], i
}

// selectedCell returns the selected cell and its index.
func (s *Screen) selectedCell() (*nbformat.Cell, int) { return s.cellByKey(s.selected) }

// emit writes the notebook text to the change handler when it changed.
func (s *Screen) emit() {
	if s.nb == nil {
		return
	}
	text := string(s.nb.Marshal())
	if text == s.lastText {
		return
	}
	s.lastText = text
	if s.onChange != nil {
		s.onChange(text)
	}
}

// edited records a user edit: kernel output waiting for the coalesced write
// goes with it, and the change handler gets the new text at once.
func (s *Screen) edited() {
	s.keyIndex = nil
	s.dirty = true
	s.docDirty = false
	s.flushPending = false
	s.flushSeq++
	clear(s.touched)
	s.emit()
}

// structureChanged records an edit of the cell list.
func (s *Screen) structureChanged() {
	s.keyIndex = nil
	s.edited()
}

// insertCell inserts an empty cell of type t at index at and selects it.
func (s *Screen) insertCell(at int, t nbformat.CellType) *nbformat.Cell {
	if s.nb == nil {
		return nil
	}
	at = max(0, min(at, len(s.nb.Cells)))
	c, err := s.nb.InsertCell(at, t, "")
	if err != nil {
		return nil
	}
	s.selected = c.Key()
	s.structureChanged()
	s.revealSelected()
	return c
}

// deleteSelected deletes the selected cell; z puts it back.
func (s *Screen) deleteSelected() {
	c, i := s.selectedCell()
	if c == nil {
		return
	}
	if err := s.nb.DeleteCell(i); err != nil {
		return
	}
	delete(s.meta, c)
	delete(s.find.cells, c)
	s.deleted = append(s.deleted, deletedCell{cell: c, index: i})
	if len(s.deleted) > maxDeleted {
		s.deleted = slices.Delete(s.deleted, 0, len(s.deleted)-maxDeleted)
	}
	s.keyIndex = nil
	s.selected = ""
	s.fixSelection(i)
	s.structureChanged()
	s.revealSelected()
}

// undoDelete puts the most recently deleted cell back.
func (s *Screen) undoDelete() bool {
	if s.nb == nil || len(s.deleted) == 0 {
		return false
	}
	d := s.deleted[len(s.deleted)-1]
	s.deleted = s.deleted[:len(s.deleted)-1]
	at := max(0, min(d.index, len(s.nb.Cells)))
	s.nb.Cells = slices.Insert(s.nb.Cells, at, d.cell)
	s.selected = d.cell.Key()
	s.structureChanged()
	s.revealSelected()
	return true
}

// moveSelected moves the selected cell up (delta -1) or down (delta 1).
func (s *Screen) moveSelected(delta int) {
	c, i := s.selectedCell()
	if c == nil || i+delta < 0 || i+delta >= len(s.nb.Cells) {
		return
	}
	if err := s.nb.MoveCell(i, i+delta); err != nil {
		return
	}
	s.structureChanged()
	s.revealSelected()
}

// mergeBelow merges the cell below into the selected cell.
func (s *Screen) mergeBelow() {
	c, i := s.selectedCell()
	if c == nil || i+1 >= len(s.nb.Cells) {
		return
	}
	below := s.nb.Cells[i+1]
	if err := s.nb.MergeCells(i); err != nil {
		return
	}
	delete(s.stale, c.Key())
	delete(s.collapsed, below.Key())
	delete(s.meta, below)
	delete(s.find.cells, below)
	m := s.metaFor(c)
	m.srcVer++
	m.invalidateOutput(nil)
	s.structureChanged()
}

// splitAt splits the cell with key at a rune offset of its source. The second
// half becomes the selected cell.
func (s *Screen) splitAt(key string, runeOffset int) *nbformat.Cell {
	c, i := s.cellByKey(key)
	if c == nil {
		return nil
	}
	second, err := s.nb.SplitCell(i, byteOffset(c.Source(), runeOffset))
	if err != nil {
		return nil
	}
	s.metaFor(c).srcVer++
	s.selected = second.Key()
	s.structureChanged()
	return second
}

// byteOffset converts a rune offset of text to a byte offset.
func byteOffset(text string, runes int) int {
	if runes <= 0 {
		return 0
	}
	n := 0
	for i := range text {
		if n == runes {
			return i
		}
		n++
	}
	return len(text)
}

// setType changes the selected cell's type.
func (s *Screen) setType(t nbformat.CellType) {
	c, i := s.selectedCell()
	if c == nil || c.Type == t {
		return
	}
	if err := s.nb.SetCellType(i, t); err != nil {
		return
	}
	delete(s.stale, c.Key())
	m := s.metaFor(c)
	m.srcVer++
	m.invalidateOutput(nil)
	s.edited()
}

// clearOutputs clears the outputs and execution count of one code cell.
func (s *Screen) clearOutputs(c *nbformat.Cell) {
	if c == nil || c.Type != nbformat.CellCode || len(c.Outputs) == 0 && c.ExecutionCount == nil {
		return
	}
	c.ClearOutputs()
	c.ExecutionCount = nil
	delete(s.stale, c.Key())
	s.metaFor(c).invalidateOutput(nil)
	s.edited()
}

// clearAllOutputs clears every code cell's outputs and execution count.
func (s *Screen) clearAllOutputs() {
	if s.nb == nil {
		return
	}
	s.nb.ClearAllOutputs()
	for _, c := range s.nb.Cells {
		s.metaFor(c).invalidateOutput(nil)
	}
	clear(s.stale)
	s.edited()
}

// copySelected puts a copy of the selected cell on the cell clipboard and
// returns its source.
func (s *Screen) copySelected() (string, bool) {
	c, _ := s.selectedCell()
	if c == nil {
		return "", false
	}
	cp := cellCopy{typ: c.Type, source: c.Source(), count: c.ExecutionCount}
	if raw, err := c.Metadata.MarshalJSON(); err == nil {
		cp.metadata = raw
	}
	for _, o := range c.Outputs {
		if clone := cloneOutput(o); clone != nil {
			cp.outputs = append(cp.outputs, clone)
		}
	}
	s.clipboard = []cellCopy{cp}
	return cp.source, true
}

// paste inserts the clipboard cells below (or above) the selected cell.
func (s *Screen) paste(above bool) bool {
	if s.nb == nil || len(s.clipboard) == 0 {
		return false
	}
	_, i := s.selectedCell()
	at := i + 1
	if above || i < 0 {
		at = max(0, i)
	}
	for _, cp := range s.clipboard {
		t := cp.typ
		if !t.Known() {
			t = nbformat.CellRaw
		}
		c, err := s.nb.InsertCell(at, t, cp.source)
		if err != nil {
			return false
		}
		copyObject(&c.Metadata, cp.metadata)
		if t == nbformat.CellCode {
			for _, o := range cp.outputs {
				if clone := cloneOutput(o); clone != nil {
					c.Outputs = append(c.Outputs, clone)
				}
			}
			if cp.count != nil {
				n := *cp.count
				c.ExecutionCount = &n
			}
		}
		s.selected = c.Key()
		at++
	}
	s.structureChanged()
	s.revealSelected()
	return true
}

// copyObject sets the keys of raw, a JSON object, on dst in their order.
func copyObject(dst *nbformat.Object, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return
		}
		_ = dst.Set(key, value)
	}
}

// cloneOutput copies an output through its message form, so the copy shares
// nothing with the original.
func cloneOutput(o *nbformat.Output) *nbformat.Output {
	content := map[string]any{}
	msgType := string(o.Type)
	switch o.Type {
	case nbformat.OutputStream:
		content["name"], content["text"] = o.Name, o.Text
	case nbformat.OutputError:
		content["ename"], content["evalue"], content["traceback"] = o.EName, o.EValue, o.Traceback
	case nbformat.OutputDisplayData, nbformat.OutputExecuteResult:
		data := map[string]any{}
		for _, mime := range o.MIMETypes() {
			if text, ok := o.DataText(mime); ok {
				data[mime] = text
			} else if raw, ok := o.JSON(mime); ok {
				data[mime] = raw
			}
		}
		content["data"] = data
		if raw, err := o.Metadata.MarshalJSON(); err == nil && len(raw) > 0 {
			content["metadata"] = json.RawMessage(raw)
		}
		if o.Type == nbformat.OutputExecuteResult {
			content["execution_count"] = o.ExecutionCount
		}
	default:
		return nil
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return nil
	}
	clone, err := nbformat.OutputFromMessage(msgType, raw)
	if err != nil {
		return nil
	}
	return clone
}
