package remotes

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Align labels, facts and actions with the section title. The title starts
// at the list's one-cell inset; its chevron is at the end of the header.
const bodyInset = 1

func contentWidth(width int) int { return max(1, width-bodyInset-1) }

// bodyBlock is one part of a section body, in order from the top.
type bodyBlock struct {
	rect *ui.Rect
	h    int
	form bool // it gives up its rows last, and scrolls
	gap  bool
}

// Leave a gap between blocks, never between a title and its first field.
// Tight layouts give up gaps before they scroll the form. Keep the action
// bar reachable even when the remaining content exceeds the viewport.
func bodyStack(blocks []bodyBlock) int {
	h := 0
	for _, b := range blocks {
		if b.h > 0 {
			if h > 0 {
				h++
			}
			h += b.h
		}
	}
	return h
}

// placeAfterTitle places blocks that begin with a title of their own. A blank
// row sets that title off from the one of the section, when there is room.
func placeAfterTitle(blocks []bodyBlock, width, height int) {
	lead := 0
	if bodyStack(blocks) < height {
		lead = 1
	}
	placeBlocks(blocks, width, height-lead)
	for _, b := range blocks {
		b.rect.Y += lead
	}
}

func placeBlocks(blocks []bodyBlock, width, height int) {
	w := contentWidth(width)
	// Spend spare rows next to the controls first, then at the edges.
	gaps := height
	for _, b := range blocks {
		gaps -= b.h
	}
	for i := len(blocks) - 1; i >= 0 && gaps > 0; i-- {
		if blocks[i].h > 0 {
			blocks[i].gap = true
			gaps--
		}
	}
	// The last block holds the actions. Reserve their rows and the editable
	// fields before fitting optional instructions, even for long errors.
	left := height
	for _, priority := range []bool{true, false} {
		for i := len(blocks) - 1; i >= 0; i-- {
			b := &blocks[i]
			if (i == len(blocks)-1 || b.form) != priority {
				continue
			}
			b.h = min(b.h, left)
			left -= b.h
		}
	}
	y := 0
	for _, b := range blocks {
		if b.gap && y > 0 {
			y++
		}
		h := b.h
		*b.rect = ui.Rect{X: bodyInset, Y: min(y, height), W: min(w, max(0, width-bodyInset)), H: h}
		if h > 0 {
			y += h
		}
	}
}

func paintLines(buf *surface.CellBuffer, x, y int, r ui.Rect, lines []string, fg, bg cell.Color) {
	for i, line := range lines {
		if i >= r.H {
			return
		}
		buf.WriteString(x, y+i, rendering.TruncateVisual(line, r.W, "…"), fg, bg, 0)
	}
}

// formHeight is the rows of a body form at content width w.
func formHeight(form *ui.Form, model *ui.FormModel, w int) int {
	if model == nil || len(model.Fields()) == 0 {
		return 0
	}
	return form.PreferredHeightAtWidth(w+1, 1<<16)
}

func focusTarget(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}
