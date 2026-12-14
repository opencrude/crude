package notebookview

import (
	"strings"
	"unicode/utf8"

	"crude/text/nbformat"
)

// Selection identifies cell-local text, never the serialized notebook or stdin.
type Selection struct {
	Key                  string
	Number, Line, Column int
	Text                 string
}

// AskSelection captures a selection or the whole cell. Flush pending output
// before the shell starts the normal save-before-ask path.
func (s *Screen) AskSelection() (Selection, bool) {
	c, i := s.selectedCell()
	if c == nil || s.input != nil || s.confirm || s.chooserOpen || s.commandsOpen {
		return Selection{}, false
	}
	s.flushOutputs()
	sel := Selection{Key: referenceKey(c), Number: i + 1, Line: 1, Column: 1, Text: c.Source()}
	if s.mode == editMode && s.editor.HasActiveSelection() {
		a, _ := s.editor.doc.SelectionOffsets()
		prefix := s.editor.source[:a]
		sel.Line = strings.Count(prefix, "\n") + 1
		sel.Column = utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:]) + 1
		sel.Text = s.editor.doc.SelectedText()
	}
	return sel, true
}

// Generated keys are positional in older notebooks. Do not silently jump
// to a different cell if another editor inserted one before the reference.
func referenceKey(c *nbformat.Cell) string {
	if strings.HasPrefix(c.Key(), "#") {
		return c.Key() + ":" + nbformat.SourceDigest(c.Source())
	}
	return c.Key()
}

// RevealReference returns to the referenced cell without changing its text.
func (s *Screen) RevealReference(key string) bool {
	if s.nb == nil {
		return false
	}
	for i, c := range s.nb.Cells {
		if referenceKey(c) == key {
			s.leaveEdit()
			s.selectIndex(i)
			return true
		}
	}
	return false
}
