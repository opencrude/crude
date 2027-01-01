package gitdiff

import (
	"sort"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// A whole file in a split comparison has no holes: each side runs on with its own
// lines, and a band between the two joins what changed. The scroll position
// counts the rows of the aligned comparison. Equal lines stand on one row at the
// anchor, a third down the view. While the lines of one side only pass the
// anchor, the other side waits.

// joinWidth is the band between two sides that flow apart. The divider is its
// middle column.
const joinWidth = 7

// join is one change: its lines on each side, from 0, without the end.
type join struct{ old0, old1, new0, new1 int }

func appendJoins(joins []join, file *File) []join {
	for i := range file.blocks {
		b := &file.blocks[i]
		for at := 0; at < len(b.pairs); {
			if !b.pairs[at].changed {
				at++
				continue
			}
			j := join{old0: b.pairs[at].oldAt, new0: b.pairs[at].newAt}
			for at < len(b.pairs) && b.pairs[at].changed {
				at++
			}
			j.old1, j.new1 = b.oldEnd, b.newEnd
			if at < len(b.pairs) {
				j.old1, j.new1 = b.pairs[at].oldAt, b.pairs[at].newAt
			}
			joins = append(joins, j)
		}
	}
	return joins
}

// flowsSides reports a whole file whose sides run apart.
func (document *Document) flowsSides() bool {
	if document.presented != Split || !document.untitled() || !document.flowing() || document.fileCollapsed(0) {
		return false
	}
	file := &document.files[0]
	// A part of a file, as a patch has it, does not know the lines between.
	return file.Note == "" && len(file.blocks) > 0 && file.blocks[0].oldBase+file.blocks[0].newBase == 0
}

// partSides makes the room of the band between the two panes.
func (document *Document) partSides() {
	if !document.flowsSides() {
		return
	}
	const half = joinWidth / 2
	document.oldPane.W = max(0, document.oldPane.W-half)
	document.newPane.X += half
	document.newPane.W = max(0, document.newPane.W-half)
}

// anchorRow is the row of the view where both sides agree.
func (document *Document) anchorRow() int {
	if !document.flowsSides() {
		return 0
	}
	return document.scroll.Viewport() / 3
}

// sideLines is the number of lines of a side.
func (document *Document) sideLines(side int) int {
	if side == sideOld {
		return len(document.files[0].before)
	}
	return len(document.files[0].after)
}

// sideTop is the line of a side on the first row of the view.
func (document *Document) sideTop(side int) int {
	anchor := document.anchorRow()
	before, after := document.rows.above(document.scroll.Offset() + anchor)
	line := after
	if side == sideOld {
		line = before
	}
	return max(0, min(line-anchor, document.sideLines(side)-document.scroll.Viewport()))
}

// lineOn is the line of a side on a row of the view, or the nearest one.
func (document *Document) lineOn(side, row int) int {
	return max(0, min(document.sideTop(side)+row, document.sideLines(side)-1))
}

// rowOn is rowAt for a side. Sides that flow apart have other lines on a row.
func (document *Document) rowOn(side, localY int) (index int, sticky bool) {
	if !document.flowsSides() {
		return document.rowAt(localY)
	}
	row := localY - document.body.Y
	if row < 0 || row >= document.body.H {
		return -1, false
	}
	line := document.sideTop(side) + row
	if line >= document.sideLines(side) {
		return -1, false
	}
	return document.rows.of(side, line), false
}

// rowY is the local row of the screen that shows a line of a side.
func (document *Document) rowY(side, index int) int {
	before, after := document.rows.above(index)
	if side == sideNew {
		before = after
	}
	return document.body.Y + before - document.sideTop(side)
}

func (document *Document) paintSides(buf *surface.CellBuffer, x, y int) {
	height := document.body.H
	base := document.tokens.Color(document.surface)
	buf.FillRect(surface.Rect{X: x, Y: y, W: document.body.W, H: height}, cell.BlankCell(base))
	top := [2]int{document.sideTop(sideOld), document.sideTop(sideNew)}
	for i, side := range [2]int{sideOld, sideNew} {
		for row := range min(height, document.sideLines(side)-top[i]) {
			document.paintSide(buf, x, y+row, document.rows.of(side, top[i]+row), side)
		}
	}
	deleted, _, _ := document.lineColors(lineDeleted)
	added, _, _ := document.lineColors(lineAdded)
	first := sort.Search(len(document.joins), func(i int) bool {
		return max(document.joins[i].old1-top[0], document.joins[i].new1-top[1]) >= 0
	})
	for _, j := range document.joins[first:] {
		at := joinRows{old0: y + j.old0 - top[0], old1: y + j.old1 - top[0], new0: y + j.new0 - top[1], new1: y + j.new1 - top[1]}
		if min(at.old0, at.new0) > y+height {
			break
		}
		left, right, line, foot := deleted, added, cell.NoColor, false
		switch {
		case j.old0 == j.old1:
			left = added
			line = base.Blend(document.tokens.Color(ui.ColorDiffAddition), 0.45)
			foot = paintBetween(buf, x+document.oldPane.X, document.oldPane.W, y, y+height, at.old0, line, base)
		case j.new0 == j.new1:
			right = deleted
			line = base.Blend(document.tokens.Color(ui.ColorDiffDeletion), 0.45)
			foot = paintBetween(buf, x+document.newPane.X, document.newPane.W, y, y+height, at.new0, line, base)
		}
		document.paintJoin(buf, x+document.oldPane.X+document.oldPane.W, joinWidth, y, y+height, at, left, right, line, foot)
		// The first row of the change has its check box.
		index, row := document.rows.of(sideNew, j.new0), at.new0
		if old := document.rows.of(sideOld, j.old0); j.new0 == j.new1 || j.old0 < j.old1 && old < index {
			index = old
			if document.rows.At(index).new == 0 {
				row = at.old0
			}
		}
		if box, ok := document.changeBox(index); ok && row >= y && row < y+height {
			document.paintChangeBox(buf, x, row, index, box)
		}
	}
}

// paintBetween draws the thin line between two lines of a side, behind their
// text. It takes the edge of the emptier one of the two and reports whether that
// is the one above.
func paintBetween(buf *surface.CellBuffer, x, width, top, bottom, at int, line, base cell.Color) bool {
	blank := func(row int) (n int) {
		for col := x; col < x+width; col++ {
			if c := buf.Get(col, row); c.Char == ' ' && c.BG == base {
				n++
			}
		}
		return n
	}
	foot := at > top && (at >= bottom || blank(at-1) > blank(at))
	row, mark := at, []rune(insertionLine)[0]
	if foot {
		row, mark = at-1, []rune(insertionFoot)[0]
	}
	if row < top || row >= bottom {
		return foot
	}
	for col := x; col < x+width; col++ {
		if c := buf.Get(col, row); c.Char == ' ' && c.BG == base {
			buf.Set(col, row, cell.NewCell(mark, line, base, 0))
		}
	}
	return foot
}

// ---- the band -----------------------------------------------------------------

// joinRows are the rows of a change on the screen, without the end.
type joinRows struct{ old0, old1, new0, new1 int }

// The parts of the band where its edge crosses a cell. A Nerd Font has cells cut
// from corner to corner, so that the edge has no steps.
const (
	cutLowerLeft  = '\ue0b8'
	cutLowerRight = '\ue0ba'
	cutUpperLeft  = '\ue0bc'
	cutUpperRight = '\ue0be'
	lineDown      = '\ue0b9'
	lineUp        = '\ue0bb'
)

// edgeRows is an edge of the band: its row at the left and at the right of each
// column. They differ by one at most.
type edgeRows struct{ from, to [joinWidth + 16]int }

// edgePath goes from one row to another. It leaves and arrives level if the way
// is short. A long way goes straight down in the middle.
func edgePath(from, to, width int) (path edgeRows, jump int) {
	rows, step := to-from, 1
	if rows < 0 {
		rows, step = -rows, -1
	}
	slanted := min(rows, width)
	lead := (width - slanted) / 2
	jump = (rows - slanted) * step
	at := from
	for col := range width {
		if col == width/2 {
			at += jump
		}
		path.from[col] = at
		if col >= lead && col < lead+slanted {
			at += step
		}
		path.to[col] = at
	}
	return path, jump
}

// paintJoin draws the band of a change in width columns at x, between the rows
// top and bottom of the view. Its color runs from left to right. line draws the
// band where it has no height; foot puts it on the edge of the row above.
func (document *Document) paintJoin(buf *surface.CellBuffer, x, width, top, bottom int, at joinRows, left, right, line cell.Color, foot bool) {
	if width <= 0 || width > joinWidth+16 {
		return
	}
	above, jump := edgePath(at.old0, at.new0, width)
	below, _ := edgePath(at.old1, at.new1, width)
	nerd := document.tokens.NerdFont()
	glyph := func(cut, plain rune) rune {
		if nerd {
			return cut
		}
		return plain
	}
	put := func(col, row int, mark rune, ink cell.Color) {
		if row >= top && row < bottom {
			buf.Set(x+col, row, cell.NewCell(mark, ink, buf.Get(x+col, row).BG, 0))
		}
	}
	for col := range width {
		fill := left.Blend(right, (float32(col)+0.5)/float32(width))
		a0, a1, b0, b1 := above.from[col], above.to[col], below.from[col], below.to[col]
		if a0 == b0 && a1 == b1 {
			if line == cell.NoColor {
				continue
			}
			switch {
			case a1 > a0:
				put(col, a0, glyph(lineDown, '\\'), line)
			case a1 < a0:
				put(col, a1, glyph(lineUp, '/'), line)
			case foot:
				put(col, a0-1, []rune(insertionFoot)[0], line)
			default:
				put(col, a0, []rune(insertionLine)[0], line)
			}
			if col == width/2 && jump != 0 {
				for row := max(top, min(a0, a0-jump)); row < min(bottom, max(a0, a0-jump)); row++ {
					put(col, row, '▏', line)
				}
			}
			continue
		}
		for row := max(top, min(a0, a1)); row < min(bottom, max(b0, b1)); row++ {
			cutAbove, cutBelow := a0 != a1 && row == min(a0, a1), b0 != b1 && row == min(b0, b1)
			switch {
			case cutAbove && cutBelow: // both edges cross here, side by side
			case cutAbove && a1 > a0:
				put(col, row, glyph(cutLowerLeft, '▄'), fill)
			case cutAbove:
				put(col, row, glyph(cutLowerRight, '▄'), fill)
			case cutBelow && b1 > b0:
				put(col, row, glyph(cutUpperRight, '▀'), fill)
			case cutBelow:
				put(col, row, glyph(cutUpperLeft, '▀'), fill)
			default:
				if row >= top && row < bottom {
					buf.Set(x+col, row, cell.BlankCell(fill))
				}
			}
		}
	}
}
