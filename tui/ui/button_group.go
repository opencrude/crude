package ui

import "crude/tui/surface"

// TouchButtonRects places touch buttons with the given labels inside a
// region w cells wide, relative to its top-left corner. Buttons fill rows
// in order, as many as fit with one column between them; a row's buttons
// share its whole width, in equal shares when every label fits one. So a
// decision takes as few rows as its labels allow and every row is aligned
// to both margins. ActionBar and ButtonGroup share this geometry, so every
// phone decision looks the same.
func TouchButtonRects(w int, labels []string) []Rect {
	if len(labels) == 0 || w <= 0 {
		return nil
	}
	rects := make([]Rect, len(labels))
	y := 0
	for start := 0; start < len(labels); {
		end, used := start+1, TouchButtonWidth(labels[start])
		for end < len(labels) && used+1+TouchButtonWidth(labels[end]) <= w {
			used += 1 + TouchButtonWidth(labels[end])
			end++
		}
		n := end - start
		share := (w - (n - 1)) / n
		equal := true
		for i := start; i < end; i++ {
			equal = equal && TouchButtonWidth(labels[i]) <= share
		}
		spare := max(0, w-used)
		x := 0
		for i := start; i < end; i++ {
			bw := share
			switch {
			case i == end-1:
				bw = max(1, w-x) // the last button ends on the margin
			case !equal:
				bw = TouchButtonWidth(labels[i]) + spare/n
				if i-start < spare%n {
					bw++
				}
			}
			rects[i] = Rect{X: x, Y: y, W: min(bw, max(1, w-x)), H: PhoneTargetRows}
			x += bw + 1
		}
		y += PhoneTargetRows + 1
		start = end
	}
	return rects
}

// TouchButtonsHeight is the height TouchButtonRects uses at width w.
func TouchButtonsHeight(w int, labels []string) int {
	rects := TouchButtonRects(w, labels)
	if len(rects) == 0 {
		return 0
	}
	last := rects[len(rects)-1]
	return last.Y + last.H
}

// ButtonGroup lays out a decision's buttons. A mouse gets the buttons in
// rows that wrap at the width, sized to their labels; a finger gets touch
// buttons from TouchButtonRects. The buttons stay ordinary Host children,
// so focus and activation keep their owners.
type ButtonGroup struct {
	Base
	buttons []*Button
	gap     int
	// reserve keeps columns clear at the end of a mouse row (SetReserve).
	reserve int
	// alignEnd places the rows of mouse buttons at the end (SetAlignEnd).
	alignEnd bool
}

// SetReserve keeps n columns clear at the end of each row of mouse
// buttons, so a row wraps before it reaches the content edge.
func (g *ButtonGroup) SetReserve(n int) { g.reserve = max(0, n) }

// SetAlignEnd places the buttons of a mouse at the end of the row, where a
// dialog has its answers.
func (g *ButtonGroup) SetAlignEnd(on bool) { g.alignEnd = on }

// NewButtonGroup groups buttons with gap columns between buttons in a row.
func NewButtonGroup(id ComponentID, gap int, buttons ...*Button) *ButtonGroup {
	return &ButtonGroup{Base: NewBase(id), buttons: buttons, gap: gap}
}

// Children returns the buttons in order.
func (g *ButtonGroup) Children() []Component {
	out := make([]Component, len(g.buttons))
	for i, b := range g.buttons {
		out[i] = b
	}
	return out
}

func (g *ButtonGroup) labels() []string {
	labels := make([]string, len(g.buttons))
	for i, b := range g.buttons {
		labels[i] = b.label
	}
	return labels
}

// rows packs the buttons for a mouse; a near miss costs a column of
// spacing before it costs a row.
func (g *ButtonGroup) rows(width int) ([]actionBarRow, int) {
	width = max(1, width-g.reserve)
	widthOf := func(i int) int { return ButtonWidth(g.buttons[i].label) }
	gap := g.gap
	rows := packActionRows(width, gap, len(g.buttons), widthOf, nil)
	if len(rows) > 1 && gap > 1 {
		if compact := packActionRows(width, 1, len(g.buttons), widthOf, nil); len(compact) < len(rows) {
			rows, gap = compact, 1
		}
	}
	return rows, gap
}

// Measure reports the rows the buttons need at the offered width.
func (g *ButtonGroup) Measure(ctx LayoutContext, cs Constraints) Size {
	if len(g.buttons) == 0 {
		return cs.ClampSize(Size{})
	}
	if ctx.Touch {
		return cs.ClampSize(Size{W: cs.MaxW, H: TouchButtonsHeight(cs.MaxW, g.labels())})
	}
	rows, _ := g.rows(cs.MaxW)
	widest := 0
	for _, row := range rows {
		widest = max(widest, row.width)
	}
	return cs.ClampSize(Size{W: widest, H: actionRowsHeight(len(rows), ctx.Short)})
}

// Layout places every button.
func (g *ButtonGroup) Layout(ctx LayoutContext, r Rect) {
	g.SetBounds(r)
	// Child bounds are parent-local.
	if ctx.Touch {
		for i, rect := range TouchButtonRects(r.W, g.labels()) {
			if rect.Y+rect.H > r.H {
				rect = Rect{}
			}
			g.buttons[i].Layout(ctx, rect)
		}
		return
	}
	rows, gap := g.rows(r.W)
	stride := rowStride(len(rows), r.H)
	for index, row := range rows {
		y := index * stride
		x := 0
		if g.alignEnd {
			x = max(0, r.W-row.width)
		}
		for i := row.start; i < row.end; i++ {
			w := min(ButtonWidth(g.buttons[i].label), max(0, r.W-x))
			rect := Rect{X: x, Y: y, W: w, H: 1}
			if y >= r.H {
				rect = Rect{}
			}
			g.buttons[i].Layout(ctx, rect)
			x += w + gap
		}
	}
}

// Paint draws nothing itself; the Host paints the buttons.
func (g *ButtonGroup) Paint(*surface.CellBuffer, int, int, PaintContext) {}

// Semantics describes the group.
func (g *ButtonGroup) Semantics() Semantics { return Semantics{Role: RoleGroup} }
