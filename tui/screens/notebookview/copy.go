package notebookview

import (
	"strings"

	"crude/tui/chatprojection"
	"crude/tui/ui"
)

// A drag or a long press selects what the cells show: source, rendered
// Markdown and outputs. The host owns the gesture and its highlight; the text
// comes from here, so that a copy has the source and not the painted rows. The
// cell that is edited has the selection of its editor.
var (
	_ ui.PaintedTextPicker = (*Screen)(nil)
	_ ui.PointerTextArea   = (*Screen)(nil)
	_ ui.PointerTextCopier = (*Screen)(nil)
)

// PicksPaintedText implements ui.PaintedTextPicker.
func (s *Screen) PicksPaintedText() {}

// PointerTextArea implements ui.PointerTextArea: the column of the cells.
func (s *Screen) PointerTextArea() ui.Rect {
	return ui.Rect{X: s.contentX, Y: s.body.Y, W: s.contentW, H: s.body.H}
}

// PointerTextSelectable implements ui.PointerTextSource. A picture and a 3D
// figure have no text.
func (s *Screen) PointerTextSelectable(_, y int) bool {
	if s.nb == nil || s.chooserOpen {
		return false
	}
	for _, vc := range s.visible {
		if row := y - s.body.Y - vc.y; row >= 0 && row < len(vc.render.rows) {
			pr := vc.render.rows[row]
			picture, _, _ := pr.line.Picture()
			return pr.scene == nil && picture == nil && row != vc.render.inputRow
		}
	}
	return true
}

// PointerText implements ui.PointerTextCopier.
func (s *Screen) PointerText(firstX, firstY, lastX, lastY int) string {
	var parts []string
	for _, vc := range s.visible {
		top := s.body.Y + vc.y
		from, to := max(firstY-top, 0), min(lastY-top, len(vc.render.rows)-1)
		if from > to {
			continue
		}
		// The selection reaches the ends of every row but its first and last.
		x0, x1 := s.contentX, s.contentX+s.contentW-1
		if from == firstY-top {
			x0 = firstX
		}
		if to == lastY-top {
			x1 = lastX
		}
		var text []string
		if view := s.sources[s.nb.Cells[vc.index].Key()]; from < vc.render.srcRows && view != nil && !vc.render.key.inputHidden {
			end, right := min(to, vc.render.srcRows-1), x1
			if end < to {
				right = s.contentX + s.contentW - 1
			}
			b := view.Bounds()
			text = append(text, view.doc.InlineText(x0-b.X, top+from-b.Y, right-b.X, top+end-b.Y))
			from, x0 = end+1, s.contentX
		}
		if from <= to {
			text = append(text, s.rowsText(vc.render.rows, from, to, x0-s.contentX, x1-s.contentX))
		}
		parts = append(parts, strings.Join(text, "\n"))
	}
	return strings.Trim(strings.Join(parts, "\n"), "\n")
}

// rowsText is the text of rows from column first of row from to column last of
// row to.
func (s *Screen) rowsText(rows []paintRow, from, to, first, last int) string {
	native := make([]chatprojection.PaintLine, 0, to-from+1)
	for _, pr := range rows[from : to+1] {
		native = append(native, pr.line)
	}
	column := func(pr paintRow, x int) int {
		return chatprojection.ArrangedLine(pr.line, s.contentW-pr.x).Logical(max(0, x-pr.x))
	}
	block := chatprojection.MessageRow{Lines: make([]string, len(native)), Native: native}
	return chatprojection.CopySelection([]chatprojection.MessageRow{block}, 0, column(rows[from], first), to-from, column(rows[to], last)+1)
}
