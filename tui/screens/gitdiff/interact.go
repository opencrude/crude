package gitdiff

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/gitrepo"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/screens/diffview"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Text sides of a line row: one stream in unified, two columns in split.
const (
	sideUnified = iota
	sideOld
	sideNew
)

type point struct{ row, column int }

// selection is a half-open character range over source lines on one side.
type selection struct {
	anchor, end point
	side        int
	active      bool
	dragging    bool
}

// ---- hunks ----------------------------------------------------------------

// selectedRows maps a half-open text selection to inclusive display rows.
// A drag to column zero takes the preceding newline, not the next line.
func (document *Document) selectedRows() (int, int, bool) {
	if !document.HasActiveSelection() {
		return 0, 0, false
	}
	start, end := document.ordered()
	if start.row < 0 || end.row >= document.rows.Len() {
		return 0, 0, false
	}
	if end.row > start.row && end.column == 0 {
		end.row--
	}
	return start.row, end.row, true
}

// scopeAction changes only the headers touched by the selection. Check the
// endpoints during layout; resolve the actual line range only on activation.
func (document *Document) scopeAction(action headerAction, file, block int) headerAction {
	switch action.op {
	case OpStage, OpUnstage, OpStageHunk, OpUnstageHunk:
	default:
		return action
	}
	start, end, ok := document.selectedRows()
	if !ok || document.files[file].Change.Area == gitrepo.AreaConflict {
		return action
	}
	first, last := document.rows.At(start), document.rows.At(end)
	if file < first.file || file > last.file {
		return action
	}
	if block >= 0 && (file == first.file && block < first.block || file == last.file && block > last.block) {
		return action
	}
	label := "Stage lines"
	if document.files[file].Change.Area == gitrepo.AreaStaged {
		label = "Unstage lines"
	}
	return headerAction{op: opSelectedLines, label: label}
}

// selectedHunkIntent uses the immutable diff rows as line coordinates. A
// selection must stay within one hunk; it never falls back to the whole hunk.
func (document *Document) selectedHunkIntent() *ui.Action {
	start, end, ok := document.selectedRows()
	if !ok {
		return nil
	}
	first := document.rows.At(start)
	file := &document.files[first.file]
	op := OpStageHunk
	if file.Change.Area == gitrepo.AreaStaged {
		op = OpUnstageHunk
	}
	if !document.hunkAllowed(first.file, op) {
		return nil
	}
	if document.selection.side != sideUnified || first.kind != rowLine || first.inGap {
		return document.intent(OpSelectionHint, first.file, 0)
	}
	block := file.blocks[first.block]
	old, next := block.oldStart, block.newStart
	for i := start - 1; i >= 0; i-- {
		r := document.rows.At(i)
		if r.kind != rowLine || r.file != first.file || r.block != first.block || r.inGap {
			break
		}
		old, next = max(old, r.old), max(next, r.new)
	}
	selected := gitrepo.HunkRange{OldStart: old, OldEnd: old, NewStart: next, NewEnd: next}
	changed := false
	for i := start; i <= end; i++ {
		r := document.rows.At(i)
		if r.kind != rowLine || r.file != first.file || r.block != first.block || r.inGap {
			return document.intent(OpSelectionHint, first.file, 0)
		}
		selected.OldEnd, selected.NewEnd = max(selected.OldEnd, r.old), max(selected.NewEnd, r.new)
		changed = changed || r.lk != lineContext
	}
	if !changed {
		return document.intent(OpSelectionHint, first.file, 0)
	}
	action := document.intent(op, first.file, 0)
	if action != nil {
		intent := action.Payload.(FileIntent)
		intent.Hunk, intent.SelectedLines = selected, true
		action.Payload = intent
	}
	return action
}

func (document *Document) hunkAllowed(fileIndex int, op Op) bool {
	file := &document.files[fileIndex]
	if document.readOnly || file.Historical || file.Comparison.Fingerprint == "" || file.Comparison.OriginalPath != "" || file.Comparison.Binary || file.Comparison.IsGitlink() {
		return false
	}
	switch op {
	case OpStageHunk:
		return file.Change.Area == gitrepo.AreaWorking || file.Change.Area == gitrepo.AreaUntracked
	case OpUnstageHunk:
		return file.Change.Area == gitrepo.AreaStaged
	case OpDiscardHunk:
		return file.Change.Area == gitrepo.AreaWorking && file.Comparison.BeforePresent && file.Comparison.AfterPresent
	}
	return false
}

func (document *Document) hunkLayout(fileIndex, blockIndex, width int) []headerAction {
	actions, _ := document.layoutTrailingActions(document.hunkActions(fileIndex, blockIndex), width, min(16, width/2))
	return actions
}

// hunkActions are the actions that each hunk of a file allows.
func (document *Document) hunkActions(fileIndex, blockIndex int) []headerAction {
	var actions []headerAction
	for _, candidate := range []headerAction{{op: OpStageHunk, label: "Stage hunk"}, {op: OpUnstageHunk, label: "Unstage hunk"}, {op: OpDiscardHunk, label: "Discard hunk"}} {
		if !document.hunkAllowed(fileIndex, candidate.op) {
			continue
		}
		action := document.scopeAction(candidate, fileIndex, blockIndex)
		// The check boxes of the changes say it; the selected lines have none.
		if document.checks() && (action.op == OpStageHunk || action.op == OpUnstageHunk) {
			continue
		}
		actions = append(actions, action)
	}
	return actions
}

func (document *Document) paintHunk(buf *surface.CellBuffer, x, y, index int) {
	r := document.rows.At(index)
	text := hunkLines(document.files[r.file].blocks[r.block])
	if r.count > 0 {
		text = unchangedLines(r.count)
	}
	hovered := document.hovered && document.hoverRow == index
	actions := document.hunkLayout(r.file, r.block, document.actionEnd())
	end := document.body.W
	if len(actions) > 0 {
		end = actions[0].x
	}
	hides := r.count > 0 && hovered && document.actionAt(index, document.hoverX) == ""
	document.paintBreak(buf, x, y, end-1, text, r.count > 0, hides)
	bg := document.breakFill()
	if hides {
		bg = document.tokens.Color(ui.ColorHover)
	}
	// The hunk that the keys act on shows its actions in full ink.
	file, block, ok := document.currentHunk()
	document.paintActions(buf, x, y, actions, bg, hovered, ok && file == r.file && block == r.block)
}

// button is the action's row button; touch gives it the touch shape.
func (action headerAction) button(touch bool) ui.RowButton {
	variant := ui.VariantSecondary // Commit is the one primary action of Git
	if action.op == OpDiscard || action.op == OpDiscardHunk {
		variant = ui.VariantDanger
	}
	return ui.RowButton{X: action.x, W: action.w, H: 1, Label: action.label, Action: string(action.op), Variant: variant, Touch: touch, Bare: true}
}

func (document *Document) paintActions(buf *surface.CellBuffer, x, y int, actions []headerAction, bg cell.Color, hovered, current bool) {
	for _, action := range actions {
		button := action.button(document.touch)
		button.Current = current
		state := ui.ResolveControlState(false, false, false, false, hovered && button.Contains(document.hoverX, 0))
		button.Paint(buf, x, y, document.tokens, bg, state)
	}
}

// currentHunk is the hunk under the top of the reading position, or the next
// one below it: the target of the hunk keys.
func (document *Document) currentHunk() (int, int, bool) {
	start := document.scroll.Offset()
	if start > 0 {
		start += document.anchorRow()
	}
	if document.stickyFile() >= 0 {
		start += document.controlRows()
	}
	for index := start; index < document.rows.Len() && index < start+max(1, document.body.H); index++ {
		r := document.rows.At(index)
		if r.kind == rowHunk || r.kind == rowLine && !r.inGap {
			return r.file, r.block, true
		}
	}
	return 0, 0, false
}

// ---- selection --------------------------------------------------------------

func (document *Document) lineText(rowIndex, side int) (string, bool) {
	if rowIndex < 0 || rowIndex >= document.rows.Len() || document.rows.At(rowIndex).kind != rowLine {
		return "", false
	}
	r := document.rows.At(rowIndex)
	file := &document.files[r.file]
	switch {
	case side == sideOld || side == sideUnified && r.lk == lineDeleted:
		if r.old > 0 && r.old <= len(file.before) {
			return file.before[r.old-1], true
		}
	case r.new > 0 && r.new <= len(file.after):
		return file.after[r.new-1], true
	}
	return "", false
}

func (document *Document) sourceLine(rowIndex, side int) (diffview.SourceLines, int) {
	if rowIndex < 0 || rowIndex >= document.rows.Len() || document.rows.At(rowIndex).kind != rowLine {
		return diffview.SourceLines{}, 0
	}
	r := document.rows.At(rowIndex)
	file := &document.files[r.file]
	if side == sideOld || side == sideUnified && r.lk == lineDeleted {
		return file.beforeSource, r.old
	}
	return file.afterSource, r.new
}

func (document *Document) sideAt(localX int) int {
	if document.presented != Split {
		return sideUnified
	}
	// Between two sides that flow apart, each has the half next to it.
	if localX < (document.oldPane.X+document.oldPane.W+document.newPane.X)/2+1 && localX < document.newPane.X {
		return sideOld
	}
	return sideNew
}

func (document *Document) columnAt(rowIndex, localX, side int) int {
	x := localX - document.sourceRect(side).X
	// A right-to-left run is arranged on screen; the pointer addresses the
	// source column painted under it.
	width := document.sourceRect(side).W
	from, to := document.across.Offset(), document.across.Offset()+width
	if rowIndex >= 0 && rowIndex < document.rows.Len() {
		from, to = document.columnsOf(document.rows.At(rowIndex), width)
	}
	if source, number := document.sourceLine(rowIndex, side); x >= 0 && x < to-from {
		x = source.Window(number, from, to-from).Logical(x)
	}
	return max(0, min(x+from, to))
}

// pointAt is the source position under a screen row: a wrapped line is one
// row of a selection, however many screen rows it takes.
func (document *Document) pointAt(rowIndex, localX, side int) point {
	at := point{row: rowIndex, column: document.columnAt(rowIndex, localX, side)}
	if rowIndex >= 0 && rowIndex < document.rows.Len() {
		at.row -= document.rows.At(rowIndex).sub
	}
	return at
}

func (document *Document) beginDrag(ctx ui.EventContext, rowIndex int) {
	side := document.sideAt(ctx.LocalX)
	at := document.pointAt(rowIndex, ctx.LocalX, side)
	document.selection = selection{anchor: at, end: at, side: side, active: true, dragging: true}
}

func (document *Document) dragTo(ctx ui.EventContext) {
	y := ctx.LocalY - document.body.Y
	if y <= 0 {
		document.scroll.ScrollBy(-1)
	} else if y >= document.body.H-1 {
		document.scroll.ScrollBy(1)
	}
	rowIndex := max(0, min(document.rows.Len()-1, document.scroll.Offset()+max(0, y)))
	if document.flowsSides() {
		rowIndex = document.rows.of(document.selection.side, document.lineOn(document.selection.side, y))
	}
	document.selection.end = document.pointAt(rowIndex, ctx.LocalX, document.selection.side)
}

func (document *Document) clearSelection() { document.selection = selection{} }

// CancelPointerCapture drops an interrupted drag without copying.
func (document *Document) CancelPointerCapture() { document.clearSelection() }

func (document *Document) ordered() (point, point) {
	a, b := document.selection.anchor, document.selection.end
	if a.row > b.row || a.row == b.row && a.column > b.column {
		a, b = b, a
	}
	return a, b
}

func (document *Document) selected(rowIndex, side, start, end int) bool {
	if !document.selection.active || side != document.selection.side {
		return false
	}
	a, b := document.ordered()
	return rowIndex >= a.row && rowIndex <= b.row && (rowIndex > a.row || end > a.column) && (rowIndex < b.row || start < b.column)
}

// HasActiveSelection reports a nonempty range in the review document.
func (document *Document) HasActiveSelection() bool {
	return document.selection.active && document.selection.anchor != document.selection.end
}

// ClearCopySelection dismisses the highlight without moving the review position.
func (document *Document) ClearCopySelection() { document.clearSelection() }

// SelectionForCopy uses the review's source range, not its gutters or headers.
func (document *Document) SelectionForCopy(x, y int) string {
	if !document.sourceRect(document.selection.side).Contains(x, y) {
		return ""
	}
	row, sticky := document.rowOn(document.selection.side, y)
	if row < 0 || sticky || row >= document.rows.Len() || document.rows.At(row).kind != rowLine {
		return ""
	}
	return document.SelectedText()
}

// SelectedText is the selected source text, one line per selected row, with
// gutters, markers and absent alignment rows excluded.
func (document *Document) SelectedText() string {
	if !document.selection.active {
		return ""
	}
	a, b := document.ordered()
	var parts []string
	for rowIndex := a.row; rowIndex <= b.row && rowIndex < document.rows.Len(); rowIndex++ {
		_, ok := document.lineText(rowIndex, document.selection.side)
		if !ok || document.rows.At(rowIndex).sub > 0 {
			continue
		}
		from, to := 0, 1<<30
		if rowIndex == a.row {
			from = a.column
		}
		if rowIndex == b.row {
			to = b.column
		}
		var line strings.Builder
		source, number := document.sourceLine(rowIndex, document.selection.side)
		for unit := range source.Range(number, from, to) {
			if unit.Column+unit.Width > from && unit.Column < to {
				line.WriteString(unit.Raw)
			}
		}
		parts = append(parts, line.String())
	}
	if len(parts) == 1 && parts[0] == "" {
		return ""
	}
	return strings.Join(parts, "\n")
}

func (document *Document) nextLineRow(from, direction int) int {
	for index := from; index >= 0 && index < document.rows.Len(); index += direction {
		if r := document.rows.At(index); r.kind == rowLine && r.sub == 0 {
			return index
		}
	}
	return -1
}

// extendSelection grows a whole-line selection with Shift+Up/Down.
func (document *Document) extendSelection(direction int) {
	side := sideUnified
	if document.presented == Split {
		side = sideNew
	}
	if !document.selection.active {
		first := document.nextLineRow(document.scroll.Offset()+1, 1)
		if first < 0 {
			return
		}
		document.selection = selection{anchor: point{row: first}, end: point{row: first, column: 1 << 30}, side: side, active: true}
		return
	}
	next := document.nextLineRow(document.selection.end.row+direction, direction)
	if next < 0 {
		return
	}
	document.selection.end = point{row: next, column: 1 << 30}
	if next < document.selection.anchor.row {
		document.selection.end.column = 0
		document.selection.anchor.column = 1 << 30
	} else {
		document.selection.anchor.column = 0
	}
	document.scroll.EnsureVisible(next)
}

// selectCurrentFile selects every shown line of the current file (Ctrl+A).
func (document *Document) selectCurrentFile() {
	current := document.currentFileIndex()
	if current < 0 {
		return
	}
	first, last := -1, -1
	for index, r := range document.rows.All() {
		if r.file == current && r.kind == rowLine && r.sub == 0 {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	if first < 0 {
		return
	}
	side := sideUnified
	if document.presented == Split {
		side = sideNew
	}
	document.selection = selection{anchor: point{row: first}, end: point{row: last, column: 1 << 30}, side: side, active: true}
}

// ---- find -------------------------------------------------------------------

// SetQuery finds every case-insensitive occurrence in the shown lines and
// reveals the first.
func (document *Document) SetQuery(query string) { document.SetFind(ui.FindQuery{Text: query}) }

// SetFind marks the matches of a search in the shown lines and reveals the
// first.
func (document *Document) SetFind(q ui.FindQuery) {
	document.search.Query = q.Text
	document.search.Options = textsearch.Options{CaseSensitive: q.CaseSensitive, WholeWord: q.WholeWord, Regex: q.Regex}
	document.rebuildMatches()
	if len(document.search.Matches) > 0 {
		document.search.Active = 0
		document.revealMatch()
	}
}

// FindQuery is the search that marks the document.
func (document *Document) FindQuery() ui.FindQuery {
	o := document.search.Options
	return ui.FindQuery{Text: document.search.Query, CaseSensitive: o.CaseSensitive, WholeWord: o.WholeWord, Regex: o.Regex}
}

func (document *Document) rebuildMatches() {
	if document.geometryState != "" {
		document.search.Suspend()
		return
	}
	if document.search.Query == "" {
		document.search.Reset("", nil)
		return
	}
	rows := document.rows
	rows.spans = append([]rowSpan(nil), rows.spans...)
	files := document.files
	sides := []int{sideUnified}
	if document.presented == Split {
		sides = []int{sideOld, sideNew}
	}
	document.search.Reset(document.search.Query, func(yield func(diffview.SearchLine) bool) {
		for rowIndex, r := range rows.All() {
			if r.kind != rowLine || r.sub > 0 {
				continue
			}
			for _, side := range sides {
				file := &files[r.file]
				text, ok := "", false
				if side == sideOld || side == sideUnified && r.lk == lineDeleted {
					if r.old > 0 && r.old <= len(file.before) {
						text, ok = file.before[r.old-1], true
					}
				} else if r.new > 0 && r.new <= len(file.after) {
					text, ok = file.after[r.new-1], true
				}
				if !ok {
					continue
				}
				if !yield(diffview.SearchLine{Row: rowIndex, Side: side, Text: text}) {
					return
				}
			}
		}
	})
}

func (document *Document) matchAt(rowIndex, side, start, end int) (cell.Color, bool, bool) {
	for _, index := range document.search.ByRow[rowIndex] {
		m := document.search.Matches[index]
		if m.Side == side && start < m.End && end > m.Start {
			current := index == document.search.Active
			return document.tokens.FindMatchFill(current), current, true
		}
	}
	return cell.NoColor, false, false
}

// NextMatch cycles through matches and reveals the active one.
func (document *Document) NextMatch(previous bool) bool {
	count := len(document.search.Matches)
	if count == 0 {
		return false
	}
	step := 1
	if previous {
		step = -1
	}
	document.search.Active = (document.search.Active + step + count) % count
	document.revealMatch()
	return true
}

func (document *Document) revealMatch() {
	if document.search.Active < 0 || document.search.Active >= len(document.search.Matches) {
		return
	}
	m := document.search.Matches[document.search.Active]
	offset, target := document.scroll.Offset(), m.Row
	for target+1 < document.rows.Len() {
		// The part of a wrapped line that shows the match.
		if r := document.rows.At(target); r.to == 0 || r.to > m.Start {
			break
		}
		target++
	}
	if target < offset+document.controlRows() || target >= offset+document.body.H {
		document.scroll.ScrollTo(max(0, target-document.controlRows()-1))
	}
	if width := document.sourceRect(m.Side).W; m.Start < document.across.Offset() || m.End > document.across.Offset()+width {
		document.syncAcross()
		document.across.ScrollTo(m.Start - ui.WheelColumns)
	}
}

// FindState is the count of the matches.
func (document *Document) FindState() ui.FindState { return document.search.FindState() }

func (document *Document) SearchCommand() tea.Cmd {
	return document.search.Command(document.revealMatch)
}
func (document *Document) SearchDone() <-chan struct{} { return document.search.Done() }
func (document *Document) StopSearch()                 { document.search.Cancel() }
func (document *Document) WaitSearch()                 { document.search.Wait() }
