package gitdiff

import (
	"sort"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A whole file in a split comparison has no holes: each side runs on with its own
// lines, and a band between the two joins what changed. The scroll position
// counts the rows of the aligned comparison. Equal lines stand on one row at the
// anchor, a third down the view. While the lines of one side only pass the
// anchor, the other side waits.

// A narrow change needs a central handle and one column on either side.
// A steep change uses the usual seven columns, or spare space up to 17.
const (
	minJoinWidth = 3
	joinWidth    = 7
	maxJoinWidth = 17
	maxEdgeWidth = 23
)

// flowsSides reports a whole file whose sides run apart.
func (document *Document) flowsSides() bool {
	if document.presented != Split || !document.untitled() || !document.flowing() || document.fileCollapsed(0) {
		return false
	}
	file := &document.files[0]
	// A part of a file, as a patch has it, does not know the lines between.
	return file.Note == "" && len(file.changes) > 0
}

// partSides makes the room of the band between the two panes.
func (document *Document) partSides() {
	if !document.flowsSides() {
		return
	}
	// Spread a steep fan into spare columns. Reserve the source first,
	// including a readable measure for short lines. Compute this per file,
	// never from the visible edits: scrolling must not move either column.
	const sourceReserve = 37
	room := min(document.oldPane.W, document.newPane.W) - document.splitGutter() - splitTextLead - max(sourceReserve, document.maxWidth)
	drift := document.files[0].drift
	half := max(minJoinWidth/2, min(joinWidth/2, (drift+1)/2), min(maxJoinWidth/2, drift/2, room))
	if document.checks() {
		half = max(half, ui.CheckboxWidth(document.tokens))
	}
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
	tops := document.sideTops(document.scroll.Offset())
	if side == sideOld {
		return tops[0]
	}
	return tops[1]
}

// sideTops projects an aligned scroll position without moving either pane.
func (document *Document) sideTops(offset int) [2]int {
	anchor, height := document.anchorRow(), document.scroll.Viewport()
	before, after := document.rows.above(offset + anchor)
	return [2]int{max(0, min(before-anchor, document.sideLines(sideOld)-height)), max(0, min(after-anchor, document.sideLines(sideNew)-height))}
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

func (document *Document) visibleBands(top [2]int, dst []joinRows) ([]gitrepo.HunkRange, []joinRows) {
	height := document.body.H
	changes := document.files[0].changes
	first := sort.Search(len(changes), func(i int) bool {
		return max(changes[i].OldEnd-top[0], changes[i].NewEnd-top[1]) >= 0
	})
	changes = changes[first:]
	last := sort.Search(len(changes), func(i int) bool { return min(changes[i].OldStart-top[0], changes[i].NewStart-top[1]) > height })
	changes = changes[:last]
	dst = dst[:0]
	for _, j := range changes {
		dst = append(dst, joinRows{j.OldStart - top[0], j.OldEnd - top[0], j.NewStart - top[1], j.NewEnd - top[1]})
	}
	return changes, dst
}

func (document *Document) paintSides(buf *surface.CellBuffer, x, y int, graphics ui.ImageGraphics) {
	height := document.body.H
	base := document.tokens.Color(document.surface)
	top := document.sideTops(document.scroll.Offset())
	for i, side := range [2]int{sideOld, sideNew} {
		for row := range min(height, document.sideLines(side)-top[i]) {
			document.paintSide(buf, x, y+row, document.rows.of(side, top[i]+row), side)
		}
	}
	deleted, _, _ := document.lineColors(lineDeleted)
	added, _, _ := document.lineColors(lineAdded)
	bands := &document.bands
	changes, visible := document.visibleBands(top, bands.visible)
	bands.visible = visible
	bandX := x + document.oldPane.X + document.oldPane.W
	bandWidth := x + document.newPane.X - bandX
	native := document.tokens.Curves() && document.paintBands(buf, bandX, y, BandStrip{Graphics: graphics, Cols: bandWidth, Rows: height, base: base, deleted: deleted, added: added})
	for i, j := range changes {
		at := bands.visible[i]
		at.old0 += y
		at.old1 += y
		at.new0 += y
		at.new1 += y
		left, right, line, foot := deleted, added, cell.NoColor, false
		switch {
		case j.OldStart == j.OldEnd:
			left = added
			line = base.Blend(document.tokens.Color(ui.ColorDiffAddition), 0.45)
			foot = paintBetween(buf, x+document.oldPane.X, document.oldPane.W, y, y+height, at.old0, line, base)
		case j.NewStart == j.NewEnd:
			right = deleted
			line = base.Blend(document.tokens.Color(ui.ColorDiffDeletion), 0.45)
			foot = paintBetween(buf, x+document.newPane.X, document.newPane.W, y, y+height, at.new0, line, base)
		}
		if !native {
			document.paintJoin(buf, bandX, bandWidth, y, y+height, at, left, right, line, foot)
		}
		// The first row of the change has its check box.
		if !document.checks() {
			continue
		}
		index, row := document.rows.of(sideNew, j.NewStart), at.new0
		if old := document.rows.of(sideOld, j.OldStart); j.NewStart == j.NewEnd || j.OldStart < j.OldEnd && old < index {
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

// edgePath follows a short diagonal or distributes a steeper slope across
// the gutter. Consecutive columns always share an endpoint. There is no
// vertical jump where a later change could appear to join an earlier one.
func edgePath(from, to, width int) (path [maxEdgeWidth + 1]int) {
	rows, step := to-from, 1
	if rows < 0 {
		rows, step = -rows, -1
	}
	lead := (width - rows) / 2
	for col := 0; col <= width; col++ {
		delta := min(rows, max(0, col-lead))
		if rows > width {
			delta = (rows*col + width/2) / width
		}
		path[col] = from + step*delta
	}
	return path
}

// paintJoin draws the band of a change in width columns at x, between the rows
// top and bottom of the view. Its color runs from left to right. line draws the
// band where it has no height; foot puts it on the edge of the row above.
func (document *Document) paintJoin(buf *surface.CellBuffer, x, width, top, bottom int, at joinRows, left, right, line cell.Color, foot bool) {
	if width <= 0 || width > maxEdgeWidth {
		return
	}
	above := edgePath(at.old0, at.new0, width)
	below := edgePath(at.old1, at.new1, width)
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
		a0, a1, b0, b1 := above[col], above[col+1], below[col], below[col+1]
		if a0 == b0 && a1 == b1 {
			if line == cell.NoColor {
				continue
			}
			switch {
			case max(a1-a0, a0-a1) > 1:
				for row := max(top, min(a0, a1)); row < min(bottom, max(a0, a1)); row++ {
					put(col, row, '│', line)
				}
			case a1 > a0:
				put(col, a0, glyph(lineDown, '\\'), line)
			case a1 < a0:
				put(col, a1, glyph(lineUp, '/'), line)
			case foot:
				put(col, a0-1, []rune(insertionFoot)[0], line)
			default:
				put(col, a0, []rune(insertionLine)[0], line)
			}
			continue
		}
		for row := max(top, min(a0, a1)); row < min(bottom, max(b0, b1)); row++ {
			cutAbove, cutBelow := row < max(a0, a1), row >= min(b0, b1)
			switch {
			case cutAbove && cutBelow:
				put(col, row, '│', fill)
			case cutAbove && a1-a0 > 1 || cutBelow && b0-b1 > 1:
				put(col, row, '▌', fill)
			case cutAbove && a0-a1 > 1 || cutBelow && b1-b0 > 1:
				put(col, row, '▐', fill)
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
