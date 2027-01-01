package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// A phone has no room for columns. A table is a native list there: the first
// column is the title of a touch row and the other columns are the quiet line
// below it. A tap opens the row and a long press opens its menu, which also
// starts a selection; during a selection a tap adds or removes the row.

// phoneDetail joins the cells after the first one. A cell that repeats the
// title or another cell, such as the service of an account with its name, says
// nothing without its column.
func phoneDetail(row TableRow) string {
	var parts []string
	for _, c := range row.Cells[min(1, len(row.Cells)):] {
		if text := strings.TrimSpace(c.Text); text != "" && text != "-" && text != "—" && text != strings.TrimSpace(row.Cells[0].Text) && !slices.Contains(parts, text) {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, TableSep)
}

// stride is the rows that one table row takes.
func (t *Table) stride() int {
	switch {
	case !t.phone:
		return 1
	case t.phoneTwoLines:
		return PhoneTargetRows + 1
	}
	return PhoneTargetRows
}

// layoutPhone sizes the touch rows. All rows of a list are equally tall.
func (t *Table) layoutPhone(r Rect) {
	t.phoneTwoLines = false
	for _, row := range t.rows {
		if phoneDetail(row) != "" {
			t.phoneTwoLines = true
			break
		}
	}
	t.scroll.SetViewport(max(1, r.H/t.stride()))
	t.scroll.SetStep(t.stride())
	t.recomputeWidths()
}

func (t *Table) paintPhone(buf *surface.CellBuffer, originX, originY int, bg cell.Color) {
	r := t.Bounds()
	stride := t.stride()
	fg, muted := t.color(ColorFg), t.color(ColorMuted)
	nerd := t.tokens != nil && t.tokens.NerdFont()
	for top := 0; top < r.H; top += stride {
		idx := t.scroll.Offset() + top/stride
		if idx >= len(t.rows) {
			return
		}
		row := t.rows[idx]
		x, y := originX+r.X, originY+r.Y+top
		fill := bg
		marked := t.marks.Has(row.ID)
		if marked && top+stride <= r.H {
			fill = t.color(ColorSelection)
			PaintRoundedRect(buf, x, y, Rect{X: -1, W: r.W + 2, H: stride}, fill, bg, t.tokens)
		}
		// Every row of a phone list opens, so none of them says so.
		mark, indent := "", 0
		if len(t.icons) > 0 && t.icons[0] > 0 {
			indent = PhoneLabelCol - PhoneMargin
		}
		room := max(0, r.W-indent)
		if marked {
			mark = CheckIcon.ForFont(nerd)
			room = max(0, room-2)
		}
		line := func(n int, text string, ink cell.Color) {
			if top+n < r.H {
				buf.WriteString(x+indent, y+n, rendering.TruncateVisual(text, room, "…"), ink, fill, 0)
			}
		}
		title := TableCell{}
		if len(row.Cells) > 0 {
			title = row.Cells[0]
		}
		ink := fg
		if title.Role != ColorFg {
			ink = t.color(title.Role)
		}
		if title.Icon != "" && top+1 < r.H {
			PaintIcon(buf, x, y+1, title.Icon, muted, fill, true, t.phoneTwoLines)
		}
		line(1, title.Text, ink)
		if mark != "" && top+1 < r.H {
			buf.WriteString(x+r.W-1, y+1, mark, muted, fill, 0)
		}
		if detail := phoneDetail(row); detail != "" && top+2 < r.H {
			line(2, detail, muted)
			t.tokens.OffsetLine(buf, x+indent, y+1, x+r.W, LeadTitle)
			t.tokens.OffsetLine(buf, x+indent, y+2, x+r.W, LeadNote)
		}
	}
}

// handlePhone gives a tap its phone meaning. It reports false for events
// that a phone handles as a desktop does.
func (t *Table) handlePhone(ctx EventContext, evt Event) (EventResult, bool) {
	switch {
	case evt.Kind == EventMouseWheel:
		t.scroll.ScrollBy(t.wheel.Items(evt, t.stride()))
		return EventResult{Handled: true, Invalidate: InvalidatePaint}, true
	case evt.Kind == EventMouseMotion:
		return EventResult{Handled: true}, true
	case evt.Kind != EventMouseClick || evt.MouseClick.Button != tea.MouseLeft:
		return EventResult{}, false
	}
	idx := t.rowAt(ctx.LocalY)
	if idx < 0 {
		return EventResult{Handled: true}, true
	}
	t.sel.SetIndex(idx)
	result := EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateFocus | InvalidateLayout}
	if t.marks.Count() > 0 {
		t.marks.Toggle(t.rows[idx].ID)
		return result, true
	}
	result.Action = &Action{ID: t.activate, Payload: t.rows[idx]}
	return result, true
}
