package notebookview

import (
	"strings"

	"crude/text/nbformat"
	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/kernelruntime"
)

// Paint draws the toolbar status, the message line and the cells in view.
// It only reads what Layout prepared.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ox, oy = ox+r.X, oy+r.Y
	s.paintToolbar(buf, ox, oy, bg)
	if m := s.messageRow; !m.Empty() {
		role := ui.ColorMuted
		if s.warning || s.confirm {
			role = ui.ColorWarning
		}
		end := buf.WriteString(ox+m.X, oy+m.Y, rendering.TruncateVisual(s.messageText(), m.W, "…"),
			s.tokens.Color(role), bg, 0)
		if room := ox + m.X + m.W - end - 1; s.detail != "" && !s.confirm && room > 3 {
			detail := strings.Join(strings.Fields(s.detail), " ")
			buf.WriteString(end+1, oy+m.Y, rendering.TruncateVisual(detail, room, "…"),
				s.tokens.Color(ui.ColorMuted), bg, 0)
		}
	}
	if s.body.Empty() {
		return
	}
	switch {
	case s.parseErr != nil:
		s.paintLines(buf, ox, oy, bg, ui.ColorError, []string{
			"The notebook file is not valid JSON.",
			usertext.Detail(s.parseErr),
			"Use the Source view to correct the file. The notebook view does not change the file until it is valid.",
		})
		return
	case !s.hasDoc:
		s.paintLines(buf, ox, oy, bg, ui.ColorMuted, []string{"No notebook is open."})
		return
	case s.nb == nil:
		return
	case len(s.nb.Cells) == 0:
		s.paintLines(buf, ox, oy, bg, ui.ColorMuted, []string{"The notebook has no cells. Press B to add a code cell."})
		return
	}
	for _, vc := range s.visible {
		s.paintCell(buf, ox, oy, vc, ctx)
	}
}

func (s *Screen) paintToolbar(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	t := s.toolbarRow
	if t.Empty() {
		return
	}
	room := t.W
	for _, b := range s.buttons {
		if bb := b.Bounds(); !bb.Empty() {
			room = min(room, bb.X-t.X-1)
			break
		}
	}
	if room <= 0 {
		return
	}
	role := ui.ColorMuted
	switch s.kernel.state {
	case kernelruntime.KernelBusy, kernelruntime.KernelStarting, kernelruntime.KernelRestarting:
		role = ui.ColorWarning
	case kernelruntime.KernelIdle:
		role = ui.ColorSuccess
	case kernelruntime.KernelDead:
		role = ui.ColorError
	}
	text := s.status
	x := ox + t.X
	if room >= 4 && panelchrome.NerdFont(s.th) {
		mark := "\uf111"
		if s.kernel.id == "" {
			mark = "\uf10c"
		}
		end := buf.WriteString(x, oy+t.Y, mark+" ", s.tokens.Color(role), bg, 0)
		room -= end - x
		x = end
	}
	buf.WriteString(x, oy+t.Y, rendering.TruncateVisual(text, room, "…"), s.tokens.Color(ui.ColorFg), bg, 0)
}

// paintLines writes wrapped lines at the top of the body.
func (s *Screen) paintLines(buf *surface.CellBuffer, ox, oy int, bg cell.Color, role ui.SemanticColor, lines []string) {
	y := s.body.Y + 1
	x := s.contentX
	w := max(1, s.contentW)
	for _, line := range lines {
		for _, part := range rendering.WrapText(line, w) {
			if y >= s.body.Y+s.body.H {
				return
			}
			buf.WriteString(ox+x, oy+y, part, s.tokens.Color(role), bg, 0)
			y++
		}
		role = ui.ColorMuted
		y++
	}
}

func (s *Screen) paintCell(buf *surface.CellBuffer, ox, oy int, vc visibleCell, ctx ui.PaintContext) {
	c := s.nb.Cells[vc.index]
	cr := vc.render
	key := c.Key()
	bodyTop, bodyBottom := s.body.Y, s.body.Y+s.body.H
	bg := s.tokens.Color(ui.ColorBg)
	pad, _ := ui.ContentInset(s.Bounds().W, s.tokens.PadLR())
	selected := key == s.selected
	// Selection bar.
	if selected {
		role := ui.ColorAccent
		if s.mode == editMode {
			role = ui.ColorSuccess
		}
		fg := s.tokens.Color(role)
		for row := range len(cr.rows) {
			y := bodyTop + vc.y + row
			if y >= bodyTop && y < bodyBottom {
				buf.Set(ox+pad, oy+y, cell.NewCell('▌', fg, bg, 0))
			}
		}
	}
	runState := s.cellRunState(key)
	if y := bodyTop + vc.y; y >= bodyTop && y < bodyBottom {
		switch runState {
		case "running":
			buf.WriteString(ox+pad+1, oy+y, ui.ActivityDot(ctx.Frame), s.tokens.Color(ui.ColorSuccess), bg, 0)
		case "queued":
			buf.WriteString(ox+pad+1, oy+y, "·", s.tokens.Color(ui.ColorMuted), bg, 0)
		}
		if c.Type == nbformat.CellCode {
			count := " "
			if runState != "" {
				count = "*"
			} else if c.ExecutionCount != nil {
				count = itoa(*c.ExecutionCount)
			}
			label := "In [" + count + "]:"
			if s.narrow {
				label = "[" + count + "]"
			}
			role := ui.ColorMuted
			if selected {
				role = ui.ColorAccent
			}
			s.paintLabel(buf, ox+pad, oy+y, label, role, bg)
		}
	}
	if cr.outLabel >= 0 {
		if y := bodyTop + vc.y + cr.outLabel; y >= bodyTop && y < bodyBottom {
			n := cr.outCount
			if n == nil {
				n = c.ExecutionCount
			}
			count := " "
			if n != nil {
				count = itoa(*n)
			}
			label := "Out [" + count + "]:"
			if s.narrow {
				label = "[" + count + "]"
			}
			s.paintLabel(buf, ox+pad, oy+y, label, ui.ColorAccent2, bg)
		}
	}
	editorShown := s.mode == editMode && key == s.editKey && !s.editor.Bounds().Empty()
	for row, pr := range cr.rows {
		y := bodyTop + vc.y + row
		if y < bodyTop {
			continue
		}
		if y >= bodyBottom {
			break
		}
		rowBg := bg
		if pr.bgSet {
			rowBg = s.tokens.Color(pr.bg)
			ui.FillRect(buf, ox, oy, ui.Rect{X: s.contentX, Y: y, W: s.contentW, H: 1}, cell.BlankCell(rowBg))
		}
		if editorShown && row < cr.srcRows {
			continue
		}
		if pr.scene != nil {
			if pr.sceneRow == cr.key.sceneRows/2 && !pr.scene.mounted {
				text := rendering.TruncateVisual("3D figure. Scroll it fully into view to turn it.", s.contentW, "…")
				buf.WriteString(ox+s.contentX, oy+y, text, s.tokens.Color(ui.ColorMuted), rowBg, 0)
			}
			continue
		}
		if row == cr.inputRow {
			if s.input != nil && !s.childMounted(s.field) {
				buf.WriteString(ox+s.contentX, oy+y, rendering.TruncateVisual(s.input.prompt, s.contentW, "…"),
					s.tokens.Color(ui.ColorFg), rowBg, 0)
			}
			continue
		}
		x := s.contentX + pr.x
		w := s.contentW - pr.x
		chatprojection.PaintLineAtBackground(buf, ox+x, oy+y, w, pr.line, s.tokens, 0, 0, rowBg)
		if p, prow, px := pr.line.Picture(); p != nil {
			p.PaintRow(buf, ox+x+px, oy+y, prow, max(0, w-px), s.native[p], rowBg)
		}
	}
	if editorShown {
		s.paintEditorNumbers(buf, ox, oy)
	}
}

// paintLabel writes a gutter label, right-aligned before the content.
func (s *Screen) paintLabel(buf *surface.CellBuffer, x, y int, label string, role ui.SemanticColor, bg cell.Color) {
	room := s.gutter - 3
	if room <= 0 {
		return
	}
	label = rendering.TruncateVisual(label, room, "")
	buf.WriteString(x+2+room-rendering.VisibleWidth(label), y, label, s.tokens.Color(role), bg, 0)
}

// childMounted reports that c is in the children of the last layout.
func (s *Screen) childMounted(c ui.Component) bool {
	for _, ch := range s.children {
		if ch == c {
			return true
		}
	}
	return false
}
