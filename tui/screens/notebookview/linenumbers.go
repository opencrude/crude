package notebookview

import (
	"strings"

	"crude/text/nbformat"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// numberWidth is the columns that the line numbers of a cell with n lines
// take: the digits and one space.
func numberWidth(n int) int { return len(itoa(max(1, n))) + 1 }

// lineNumber is the number column of one row: the number on the first row
// of a source line, spaces on its wrapped rows.
func lineNumber(n int, first bool, width int) string {
	if !first {
		return strings.Repeat(" ", width)
	}
	text := itoa(n)
	return strings.Repeat(" ", max(0, width-1-len(text))) + text + " "
}

// editorNumberWidth is the columns of line numbers before the editor, or 0
// when the edited cell shows none.
func (s *Screen) editorNumberWidth() int {
	if !s.lineNumbers || s.mode != editMode {
		return 0
	}
	c, _ := s.cellByKey(s.editKey)
	if c == nil || c.Type != nbformat.CellCode {
		return 0
	}
	return numberWidth(len(s.editor.Lines()))
}

// paintEditorNumbers writes the line numbers beside the editor rows that
// start a source line.
func (s *Screen) paintEditorNumbers(buf *surface.CellBuffer, ox, oy int) {
	numW := s.editorNumberWidth()
	r := s.editor.Bounds()
	if numW == 0 || r.Empty() {
		return
	}
	fg, bg := s.tokens.Color(ui.ColorMuted), s.tokens.Color(ui.ColorSubPaneBg)
	total, off := s.editor.TotalVisualLines(), s.editor.ScrollOffset()
	for y := 0; y < r.H && off+y < total; y++ {
		line, col := s.editor.FlatToLineCol(s.editor.MouseToFlatPos(0, y))
		if col != 0 {
			continue
		}
		buf.WriteString(ox+r.X-numW, oy+r.Y+y, lineNumber(line+1, true, numW), fg, bg, 0)
	}
}

// truncate cuts text to width cells with an ellipsis.
func truncate(text string, width int) string {
	return rendering.TruncateVisual(text, max(1, width), "…")
}
