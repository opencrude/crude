package gitdiff

import (
	"fmt"
	"strings"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The two sides of a split comparison meet at their line numbers. Where only one
// side has lines, a thin line across the other one shows the place that they
// belong to. Between the two, the color runs from that line into the lines: a
// curve, as in a graphical diff. A review of several files keeps equal lines on
// one row, and the curve takes the room of the numbers that are not there. A
// whole file lets each side run on without holes (sides.go).

// insertionLine draws the thin line on the top edge of its row, and
// insertionFoot on the bottom edge.
const (
	insertionLine = "▔"
	insertionFoot = "▁"
)

// splitTextLead is the blank column before the text of the old side. The text
// of the new side stands after its number.
const splitTextLead = 1

// paintSide draws one line of one side: its number, its mark and its text. It
// returns the fill.
func (document *Document) paintSide(buf *surface.CellBuffer, x, y, index, which int) cell.Color {
	r := document.rows.At(index)
	file := &document.files[r.file]
	pane, number, kind := document.newPane, r.new, lineAdded
	shown, _ := file.numbers(r)
	if which == sideOld {
		pane, number, kind = document.oldPane, r.old, lineDeleted
	} else {
		_, shown = file.numbers(r)
	}
	if r.lk == lineContext {
		kind = lineContext
	}
	left := x + pane.X
	fill, role, mark := document.lineColors(kind)
	if number == 0 {
		fill = document.tokens.Color(document.surface)
		buf.FillRect(surface.Rect{X: left, Y: y, W: pane.W, H: 1}, cell.BlankCell(fill))
		return fill
	}
	buf.FillRect(surface.Rect{X: left, Y: y, W: pane.W, H: 1}, cell.BlankCell(fill))
	body := document.sourceRect(which)
	marked := document.splitGutter() > document.numberW+2
	markX, numberX := left+document.numberW+2, left+1
	lines, source, spans := file.after, file.afterSource, file.spans(false)
	if which == sideOld {
		markX, numberX = x+body.X+body.W+1, x+body.X+body.W+1
		if marked {
			numberX += 2
		}
		lines, source, spans = file.before, file.beforeSource, file.spans(true)
	}
	buf.WriteString(numberX, y, fmt.Sprintf("%*d", document.numberW, shown), document.numberInk(fill, role, kind), fill, 0)
	if marked {
		buf.WriteString(markX, y, mark, document.tokens.Color(role), fill, cell.AttrBold)
	}
	from := document.across.Offset()
	document.paintSource(buf, x+body.X, y, lines, source, spans, file.changedWords(r, which == sideOld), number, fill, document.wordFill(fill, role), index, which, from, from+body.W)
	if kind != lineContext {
		document.paintNoNewline(buf, x+body.X, y, lines, source, number, fill, from, from+body.W)
	}
	return fill
}

func (document *Document) paintSplitLine(buf *surface.CellBuffer, x, y, index int) {
	r := document.rows.At(index)
	before := document.paintSide(buf, x, y, index, sideOld)
	after := document.paintSide(buf, x, y, index, sideNew)
	if r.lk == lineContext {
		return // the divider paints itself
	}
	divider := x + document.oldPane.X + document.oldPane.W
	switch {
	case r.old == 0:
		document.paintInsertion(buf, x, y, index, document.oldPane, ui.ColorDiffAddition)
		body := document.sourceRect(sideOld)
		place, height := document.flowPlace(index)
		top := y - place
		document.paintJoin(buf, x+body.X+body.W, document.oldPane.X+document.oldPane.W-body.X-body.W, y, y+1,
			joinRows{old0: top, old1: top, new0: top, new1: top + height}, after, after, cell.NoColor, false)
		buf.Set(divider, y, cell.BlankCell(after))
	case r.new == 0:
		document.paintInsertion(buf, x, y, index, document.newPane, ui.ColorDiffDeletion)
		place, height := document.flowPlace(index)
		top := y - place
		document.paintJoin(buf, x+document.newPane.X, document.sourceRect(sideNew).X-document.newPane.X, y, y+1,
			joinRows{old0: top, old1: top + height, new0: top, new1: top}, before, before, cell.NoColor, false)
		buf.Set(divider, y, cell.BlankCell(before))
	default:
		buf.Set(divider, y, cell.NewCell('▌', before, after, 0))
	}
	if box, ok := document.changeBox(index); ok {
		document.paintChangeBox(buf, x, y, index, box)
	}
}

// paintInsertion marks, on the side without lines, where the lines of the other
// side belong. An edited line has its place already.
func (document *Document) paintInsertion(buf *surface.CellBuffer, x, y, index int, pane ui.Rect, role ui.SemanticColor) {
	if !document.rows.At(index).lone || !document.startsChange(index) {
		return
	}
	base := document.tokens.Color(document.surface)
	buf.WriteString(x+pane.X, y, strings.Repeat(insertionLine, pane.W), base.Blend(document.tokens.Color(role), 0.45), base, 0)
}

// flowRows is the height of the tallest curve. Longer runs end it there, so that
// the curve stays round and a row looks at few neighbors.
const flowRows = 8

// flowPlace is the place of a row in its run of lines that one side does not
// have, and the height of the run, both up to flowRows.
func (document *Document) flowPlace(index int) (place, height int) {
	r := document.rows.At(index)
	same := func(at int) bool {
		if at < 0 || at >= document.rows.Len() {
			return false
		}
		other := document.rows.At(at)
		return other.kind == rowLine && other.lk != lineContext && other.file == r.file && other.block == r.block &&
			(other.old == 0) == (r.old == 0) && (other.new == 0) == (r.new == 0)
	}
	for place < flowRows && same(index-place-1) {
		place++
	}
	height = place + 1
	for height < flowRows && same(index+height-place) {
		height++
	}
	return place, min(height, flowRows)
}

// ---- the check box of a change -----------------------------------------------

// checks reports whether each change has a check box that says whether it is
// staged. A finger uses the menu of the hunk, and plain text the words of its
// row, because the gutter has no room for three characters.
func (document *Document) checks() bool {
	return !document.readOnly && !document.touch && document.tokens.NerdFont()
}

// startsChange reports the first row of a run of changed lines.
func (document *Document) startsChange(index int) bool {
	r := document.rows.At(index)
	if r.kind != rowLine || r.lk == lineContext || r.sub != 0 {
		return false
	}
	if index == 0 {
		return true
	}
	above := document.rows.At(index - 1)
	return above.kind != rowLine || above.lk == lineContext || above.block != r.block || above.file != r.file
}

// changeBox is the check box of the change that starts on a row.
func (document *Document) changeBox(index int) (ui.RowCheckbox, bool) {
	if index < 0 || index >= document.rows.Len() || !document.checks() || !document.startsChange(index) {
		return ui.RowCheckbox{}, false
	}
	r := document.rows.At(index)
	staged := document.files[r.file].Change.Area == gitrepo.AreaStaged
	op := OpStageHunk
	if staged {
		op = OpUnstageHunk
	}
	if !document.hunkAllowed(r.file, op) {
		return ui.RowCheckbox{}, false
	}
	box := ui.RowCheckbox{Checked: staged, X: 1, W: ui.CheckboxWidth(document.tokens), H: 1}
	if document.presented == Split {
		box.X = document.oldPane.X + document.oldPane.W
		if document.flowsSides() && r.new > 0 {
			box.X = document.newPane.X - box.W // beside the new lines
		}
	}
	return box, true
}

func (document *Document) paintChangeBox(buf *surface.CellBuffer, x, y, index int, box ui.RowCheckbox) {
	role := ui.ColorMuted
	if box.Checked {
		role = ui.ColorAccent2
	}
	state := ui.StateDefault
	if document.hovered && document.hoverRow == index && box.Contains(document.hoverX, 0) {
		state, role = ui.StateHovered, ui.ColorAccent2
	}
	box.Paint(buf, x, y, document.tokens, buf.Get(x+box.X, y).BG, role, state)
}

// changeIntent stages or unstages the run of changed lines that starts on a
// row, as its check box shows.
func (document *Document) changeIntent(index int) *ui.Action {
	first := document.rows.At(index)
	file := &document.files[first.file]
	block := file.blocks[first.block]
	old, next := block.oldStart, block.newStart
	for i := index - 1; i >= 0; i-- {
		r := document.rows.At(i)
		if r.kind != rowLine || r.file != first.file || r.block != first.block || r.inGap {
			break
		}
		old, next = max(old, r.old), max(next, r.new)
	}
	change := gitrepo.HunkRange{OldStart: old, OldEnd: old, NewStart: next, NewEnd: next}
	for i := index; i < document.rows.Len(); i++ {
		r := document.rows.At(i)
		if r.kind != rowLine || r.lk == lineContext || r.file != first.file || r.block != first.block {
			break
		}
		change.OldEnd, change.NewEnd = max(change.OldEnd, r.old), max(change.NewEnd, r.new)
	}
	op := OpStageHunk
	if file.Change.Area == gitrepo.AreaStaged {
		op = OpUnstageHunk
	}
	action := document.intent(op, first.file, 0)
	if action != nil {
		intent := action.Payload.(FileIntent)
		intent.Hunk, intent.SelectedLines = change, true
		action.Payload = intent
	}
	return action
}

// boxAt is the change whose check box is at a point of a row.
func (document *Document) boxAt(index, localX int) bool {
	box, ok := document.changeBox(index)
	return ok && box.Contains(localX, 0)
}

// Tooltip says what a press on a check box does (ui.TooltipSource).
func (document *Document) Tooltip() (string, ui.Rect, bool) {
	index := document.hoverRow
	if !document.hovered || !document.boxAt(index, document.hoverX) {
		return "", ui.Rect{}, false
	}
	box, _ := document.changeBox(index)
	box.Y = document.body.Y + index - document.scroll.Offset()
	if document.flowsSides() {
		box.Y = document.rowY(document.sideAt(document.hoverX), index)
	}
	if box.Checked {
		return "Unstage this change", box.Rect, true
	}
	return "Stage this change", box.Rect, true
}
