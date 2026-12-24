package notebookview

import (
	"crude/text/nbformat"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// A code cell has its own Run where it shows its count, as in every notebook
// app. A mouse gets it in place of the count under the pointer. A phone has no
// pointer and no gutter: the count stands on the row above the cell, and Run
// ends that row on the margin. While the cell runs, the mark is Stop.

var (
	runMark  = ui.ActionIcon{Text: "▶", Nerd: "\uf04b"}
	stopMark = ui.ActionIcon{Text: "■", Nerd: "\uf04d"}
)

// runMarkAt is the code cell whose Run is at (x, y).
func (s *Screen) runMarkAt(x, y int) (visibleCell, bool) {
	if s.nb == nil || s.kernels == nil || s.chooserOpen || y < s.body.Y || y >= s.body.Y+s.body.H {
		return visibleCell{}, false
	}
	for _, vc := range s.visible {
		if s.nb.Cells[vc.index].Type != nbformat.CellCode {
			continue
		}
		row := y - s.body.Y - vc.y
		if s.phone {
			// A target of three rows around the row of the count.
			if right := s.contentX + s.contentW; row >= -2 && row <= 0 && x >= right-ui.PhoneIconCols && x < right+ui.PhoneMargin {
				return vc, true
			}
			continue
		}
		if row == 0 && x >= s.contentX-s.gutter && x < s.contentX {
			return vc, true
		}
	}
	return visibleCell{}, false
}

// headRows is the row for the head of cell i of a phone.
func (s *Screen) headRows(i int) int {
	if s.phone && i < len(s.nb.Cells) && s.nb.Cells[i].Type == nbformat.CellCode {
		return 1
	}
	return 0
}

// clickRunMark runs or stops the cell.
func (s *Screen) clickRunMark(vc visibleCell) ui.EventResult {
	c := s.nb.Cells[vc.index]
	s.leaveEdit()
	s.selected, s.dirty = c.Key(), true
	if s.cellRunState(c.Key()) == "running" {
		s.interrupt()
	} else {
		s.queueRun(c)
		s.pump()
	}
	return focusResult(s.ID())
}

// hoverRunMark follows the pointer to the mark of another cell.
func (s *Screen) hoverRunMark(x, y int) ui.EventResult {
	key := ""
	if vc, ok := s.runMarkAt(x, y); ok && !s.phone {
		key = s.nb.Cells[vc.index].Key()
	}
	if key == s.hovered {
		return ui.EventResult{}
	}
	s.hovered = key
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// Tooltip names the mark under the pointer (ui.TooltipSource).
func (s *Screen) Tooltip() (string, ui.Rect, bool) {
	for _, vc := range s.visible {
		if s.hovered == "" || s.nb == nil || vc.index >= len(s.nb.Cells) || s.nb.Cells[vc.index].Key() != s.hovered {
			continue
		}
		text := "Run this cell"
		if s.cellRunState(s.hovered) == "running" {
			text = "Stop"
		}
		return text, ui.Rect{X: s.contentX - s.gutter, Y: s.body.Y + vc.y, W: s.gutter, H: 1}, true
	}
	return "", ui.Rect{}, false
}

// paintHead writes the count of a code cell and its Run.
func (s *Screen) paintHead(buf *surface.CellBuffer, ox, oy int, vc visibleCell, state string, hovered bool, bg cell.Color) {
	c := s.nb.Cells[vc.index]
	y := s.body.Y + vc.y
	count, mark := " ", runMark
	switch {
	case state != "":
		count = "*"
	case c.ExecutionCount != nil:
		count = itoa(*c.ExecutionCount)
	}
	if state == "running" {
		mark = stopMark
	}
	icon := mark.ForFont(s.tokens.NerdFont())
	ink := s.tokens.Color(ui.ColorMuted)
	if c.Key() == s.selected {
		ink = s.tokens.Color(ui.ColorAccent)
	}
	label := "[" + count + "]"
	if !s.phone {
		if hovered && c.Key() == s.hovered {
			label, ink = icon, s.tokens.Color(ui.ColorAccent)
		}
		if y >= s.body.Y && y < s.body.Y+s.body.H {
			s.paintLabel(buf, ox+s.contentX-s.gutter, oy+y, label, ink, bg)
		}
		return
	}
	if y--; y < s.body.Y || y >= s.body.Y+s.body.H {
		return
	}
	end := buf.WriteString(ox+s.contentX, oy+y, label, ink, bg, 0)
	if word := map[string]string{"running": "Running", "queued": "Waiting"}[state]; word != "" {
		buf.WriteString(end+1, oy+y, word, s.tokens.Color(ui.ColorMuted), bg, 0)
	}
	if s.kernels != nil {
		ui.PaintEndIcon(buf, ox+s.contentX+s.contentW, oy+y, icon, ink, bg, false)
	}
}
