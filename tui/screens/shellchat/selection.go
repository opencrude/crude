package shellchat

import (
	"cmp"
	"iter"
	"math"
	"slices"
	"sort"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/ui"
)

const selScrollInterval = 60 * time.Millisecond

// textSelection owns mouse text selection over flattened message rows.
type textSelection struct {
	selecting               bool
	selAnchorLine           int
	selAnchorCol            int
	pressedWidth            int
	pressedEndSource        chatprojection.CopyAnchor
	selEndLine              int
	selEndCol               int
	selAutoScroll           bool
	selMouseY               int
	dragged                 bool
	sourceID                uint64
	pressAction             *ui.Action
	anchorSource, endSource chatprojection.CopyAnchor
	between                 []string // the rows from the first end to the last
	sourceAnchored          bool
	// Temporarily suspend stream following, not source updates, in the exact
	// viewports containing the pressed text. Capture end restores it in each
	// view the drag did not scroll; a scrolled view stays where it went.
	follow []heldView
	// pane is the thinking pane the drag began in, or "". Its lines are then
	// rows of that pane, which shows only a window of them: the selection
	// keeps its text when the window scrolls, and stays in the pane.
	pane      string
	selMouseX int
	paneEdge  int // -1 or 1 while the pointer is above or below the pane
}

// heldView is a viewport whose stream following a drag holds, and the
// offset it had then.
type heldView struct {
	scroll *ui.ScrollModel
	offset int
}

func (ts *textSelection) Clear() {
	ts.endDrag()
	ts.pane = ""
	ts.selAnchorLine = 0
	ts.selAnchorCol = 0
	ts.pressedWidth = 0
	ts.pressedEndSource = chatprojection.CopyAnchor{}
	ts.selEndLine = 0
	ts.selEndCol = 0
	ts.dragged = false
	ts.sourceAnchored = false
	ts.between = ts.between[:0]
	ts.anchorSource = chatprojection.CopyAnchor{}
	ts.endSource = chatprojection.CopyAnchor{}
}

func (ts *textSelection) endDrag() {
	for _, held := range ts.follow {
		if held.scroll.Offset() == held.offset {
			held.scroll.SetAutoScroll(true)
		}
	}
	// Keep the capacity: a press must not allocate (BenchmarkDenseFileLinkHit).
	clear(ts.follow)
	ts.follow = ts.follow[:0]
	ts.selecting = false
	ts.selAutoScroll = false
	ts.selMouseX, ts.selMouseY, ts.paneEdge = 0, 0, 0
	ts.pressAction = nil
}

func (ts *textSelection) HasActive() bool {
	if !ts.selecting && ts.selAnchorLine == ts.selEndLine && ts.selAnchorCol == ts.selEndCol {
		return false
	}
	return ts.selAnchorLine != ts.selEndLine || ts.selAnchorCol != ts.selEndCol
}

func (ts *textSelection) IsSelecting() bool { return ts.selecting }

func (ts *textSelection) Range() (startLine, startCol, endLine, endCol int) {
	if ts.selAnchorLine < ts.selEndLine ||
		(ts.selAnchorLine == ts.selEndLine && ts.selAnchorCol <= ts.selEndCol) {
		return ts.selAnchorLine, ts.selAnchorCol, ts.selEndLine, ts.selEndCol
	}
	return ts.selEndLine, ts.selEndCol, ts.selAnchorLine, ts.projectedAnchor()
}

func (ts *textSelection) backward() bool {
	return ts.selEndLine < ts.selAnchorLine || ts.selEndLine == ts.selAnchorLine && ts.selEndCol < ts.selAnchorCol
}

// All cells of the pressed grapheme hit the same insertion boundary. A
// click on its continuation is still a click, not a one-column selection.
func (ts *textSelection) headColumn(line, col int) int {
	if line == ts.selAnchorLine && col >= ts.selAnchorCol && col < ts.selAnchorCol+ts.pressedWidth {
		return ts.selAnchorCol
	}
	return col
}

// dragColumn maps a half-open selection endpoint. Only an anchor on the
// same displayed row can disambiguate its bidi run boundary.
func (s *Screen) dragColumn(global, line, col int) int {
	anchor := -1
	if line == s.selection.selAnchorLine {
		anchor = s.selection.selAnchorCol
	}
	return s.selection.headColumn(line, s.logicalColumn(global, col, anchor))
}

func (ts *textSelection) projectedAnchor() int {
	return rendering.CharacterDragAnchor(ts.selAnchorCol, ts.selAnchorCol+ts.pressedWidth, ts.backward())
}

func (ts *textSelection) selectedText(rows []chatprojection.MessageRow, starts []int) string {
	if !ts.HasActive() {
		return ""
	}
	sLine, sCol, eLine, eCol := ts.Range()
	index := sort.Search(len(starts), func(i int) bool { return starts[i] > sLine }) - 1
	if index >= 0 && index < len(rows) {
		return extractSelectedText(rows[index:], sLine-starts[index], sCol, eLine-starts[index], eCol)
	}
	return extractSelectedText(rows, sLine, sCol, eLine, eCol)
}

func extractSelectedText(rows []chatprojection.MessageRow, startLine, startCol, endLine, endCol int) string {
	return chatprojection.CopySelection(rows, startLine, startCol, endLine, endCol)
}

// mouseToGlobalLine returns the line of text at a viewport row.
func (s *Screen) mouseToGlobalLine(localY int) (globalLine int, ok bool) {
	line, ok := s.list.ContentRowAt(localY)
	return s.textLine(line), ok
}

// textLine is the line of text that a content row shows part of.
func (s *Screen) textLine(globalLine int) int {
	if row, local, ok := s.transcriptRowAt(globalLine); ok {
		return globalLine - local + chatprojection.TextLine(row, local)
	}
	return globalLine
}

func (s *Screen) chatAreaContentBounds() (firstLine, lastLine int) {
	scroll := s.list.Scroll()
	contentH := scroll.Content()
	viewportH := scroll.Viewport()
	if contentH <= 0 {
		return -1, -1
	}
	scrollY := scroll.Offset()
	endLine := min(scrollY+viewportH, contentH)
	startLine := scrollY
	if startLine >= contentH {
		return -1, -1
	}
	return startLine, endLine - 1
}

func (s *Screen) handleSelectionClick(ctx ui.EventContext, msg tea.MouseClickMsg) ui.EventResult {
	if msg.Button != tea.MouseLeft {
		s.selection.Clear()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	lineIdx, ok := s.mouseToGlobalLine(ctx.LocalY)
	if !ok {
		s.selection.Clear()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	padLR := s.layout.padLR
	s.selection.Clear()
	s.selection.selecting = true
	s.selection.selAnchorLine = lineIdx
	hit := s.logicalColumn(lineIdx, rendering.Max(0, ctx.LocalX-padLR), -1)
	start, end := s.pressedUnit(lineIdx, hit)
	s.selection.selAnchorCol, s.selection.pressedWidth = start, end-start
	s.selection.selEndLine = lineIdx
	s.selection.selEndCol = s.selection.selAnchorCol
	s.selection.selMouseX, s.selection.selMouseY = ctx.LocalX, ctx.LocalY
	s.selection.selAutoScroll = false
	s.selection.dragged = msg.Mod != 0
	s.selection.sourceID = s.rowsSourceID
	s.selection.pressAction = s.inlineActionAt(lineIdx, s.selection.selAnchorCol)
	if pane, line, ok := s.paneLineAt(ctx.LocalY); ok {
		// A pane row shows the same spans as the pane's own row: only the
		// line changes to the pane's coordinates.
		s.selection.pane = pane
		s.selection.selAnchorLine, s.selection.selEndLine = line, line
	}
	if s.selection.pressAction == nil {
		s.captureSelectionSource()
	}
	s.holdSelectionView(ctx.LocalY)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// paneLineAt maps a viewport row to the row of a thinking pane it shows. Only
// a pane embedded directly in this chat is a selection scope.
func (s *Screen) paneLineAt(localY int) (string, int, bool) {
	if s.paneRows == nil {
		return "", 0, false
	}
	info, ok := s.viewportPaneInfo(localY)
	if !ok || info.LineIdx < 0 || len(info.Ancestors) > 0 {
		return "", 0, false
	}
	if _, ok := s.paneRows(info.PaneID); !ok {
		return "", 0, false
	}
	return info.PaneID, s.paneOffset(info.PaneID) + info.LineIdx, true
}

// paneOffset is the first pane row the pane's window shows.
func (s *Screen) paneOffset(paneID string) int {
	if st, ok := s.paintState.compose.PaneGutters[paneID]; ok && st.Scroll != nil {
		return st.Scroll.Offset()
	}
	return 0
}

// paneWindow returns the viewport rows that show rows of the pane.
func (s *Screen) paneWindow(paneID string) (first, last int, ok bool) {
	first = -1
	for y := range s.list.Scroll().Viewport() {
		info, ok := s.viewportPaneInfo(y)
		if !ok || info.PaneID != paneID || info.LineIdx < 0 || len(info.Ancestors) > 0 {
			continue
		}
		if first < 0 {
			first = y
		}
		last = y
	}
	return first, last, first >= 0
}

// selectionRows returns the rows the selection's lines index and their
// starts: the chat's rows, or every row of the pane the drag began in.
func (s *Screen) selectionRows() ([]chatprojection.MessageRow, []int, bool) {
	if s.selection.pane == "" {
		return s.rows, s.paintState.globalStart, true
	}
	if s.paneRows == nil {
		return nil, nil, false
	}
	rows, ok := s.paneRows(s.selection.pane)
	if !ok {
		return nil, nil, false
	}
	starts := make([]int, len(rows))
	global := 0
	for i, row := range rows {
		starts[i] = global
		global += max(1, len(row.Lines))
	}
	return rows, starts, true
}

func (s *Screen) selectedText() string {
	if source, ok := s.selection.sourceRange(); ok {
		return source.String()
	}
	rows, starts, ok := s.selectionRows()
	if !ok {
		return ""
	}
	return s.selection.selectedText(rows, starts)
}

// showsPane reports whether a row of this chat embeds the pane.
func (s *Screen) showsPane(paneID string) (int, bool) {
	for i := range s.rows {
		if s.rows[i].SubPaneID == paneID || slices.Contains(s.rows[i].EmbeddedPanes, paneID) {
			return i, true
		}
	}
	return 0, false
}

// reflowSelection keeps the selection on its text after the rows change.
func (s *Screen) reflowSelection() {
	if s.selection.pane == "" {
		s.selection.reflow(s.rows, s.paintState.globalStart)
		return
	}
	rows, starts, ok := s.selectionRows()
	if _, shown := s.showsPane(s.selection.pane); !ok || !shown {
		s.selection.Clear()
		return
	}
	s.selection.reflow(rows, starts)
}

// paintSelection publishes the painted rows of the selection. A selection in
// a pane paints the part its window shows now.
func (s *Screen) paintSelection(paint PaintParams) {
	st := &s.paintState
	if s.selection.pane == "" || !s.selection.HasActive() {
		st.hasSel = paint.HasSelection || s.selection.HasActive()
		st.selSL, st.selSC, st.selEL, st.selEC = paint.SelStartLine, paint.SelStartCol, paint.SelEndLine, paint.SelEndCol
		if st.hasSel && !paint.HasSelection {
			st.selSL, st.selSC, st.selEL, st.selEC = s.selection.Range()
		}
		return
	}
	st.hasSel = false
	index, ok := s.showsPane(s.selection.pane)
	if !ok || index >= len(st.globalStart) {
		return
	}
	a, ac, b, bc := s.selection.Range()
	offset, start := s.paneOffset(s.selection.pane), st.globalStart[index]
	for y := range s.rows[index].Lines {
		global := start + y
		if global >= len(st.paneLineMap) {
			break
		}
		info := st.paneLineMap[global]
		if info.PaneID != s.selection.pane || info.LineIdx < 0 || len(info.Ancestors) > 0 {
			continue
		}
		line := offset + info.LineIdx
		if line < a || line > b {
			continue
		}
		if !st.hasSel {
			st.hasSel, st.selSL, st.selSC = true, global, 0
			if line == a {
				st.selSC = ac
			}
		}
		st.selEL, st.selEC = global, 1<<30
		if line == b {
			st.selEC = bc
		}
	}
}

func (s *Screen) holdSelectionView(localY int) {
	hold := func(scroll *ui.ScrollModel) {
		if scroll != nil && scroll.AutoScroll() {
			s.selection.follow = append(s.selection.follow, heldView{scroll: scroll, offset: scroll.Offset()})
			scroll.SetAutoScroll(false)
		}
	}
	hold(s.list.Scroll())
	if info, ok := s.viewportPaneInfo(localY); ok {
		for _, target := range info.Ancestors {
			hold(s.paintState.compose.PaneGutters[target.PaneID].Scroll)
		}
		hold(s.paintState.compose.PaneGutters[info.PaneID].Scroll)
	}
}

func (s *Screen) handleSelectionMotion(ctx ui.EventContext) ui.EventResult {
	if !s.selection.selecting {
		return ui.EventResult{}
	}
	if s.selection.pane != "" {
		s.selection.selMouseX, s.selection.selMouseY = ctx.LocalX, ctx.LocalY
		s.extendPaneSelection()
		if !s.selection.selAutoScroll && s.selection.paneEdge != 0 {
			s.selection.selAutoScroll = true
			return ui.EventResult{Handled: true, Cmd: selectionTickCmd(), Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	scroll := s.list.Scroll()
	viewportH := scroll.Viewport()
	padLR := s.layout.padLR

	lineIdx, ok := s.mouseToGlobalLine(ctx.LocalY)
	col := rendering.Max(0, ctx.LocalX-padLR)
	if ok {
		col = s.dragColumn(lineIdx, lineIdx, col)
	}
	if !ok || lineIdx != s.selection.selAnchorLine || col != s.selection.selAnchorCol {
		s.selection.dragged = true
	}
	if ok {
		s.selection.selEndLine = lineIdx
		s.selection.selEndCol = col
	} else if ctx.LocalY < 0 {
		firstLine, _ := s.chatAreaContentBounds()
		if firstLine >= 0 {
			s.selection.selEndLine = s.textLine(firstLine)
			s.selection.selEndCol = 0
		}
	} else if ctx.LocalY >= viewportH {
		_, lastLine := s.chatAreaContentBounds()
		if lastLine >= 0 {
			s.selection.selEndLine = s.textLine(lastLine)
			s.selection.selEndCol = 1 << 30
		}
	}
	s.selection.selMouseY = ctx.LocalY
	s.captureSelectionSource()

	if !s.selection.selAutoScroll && (s.selection.selMouseY <= -1 || s.selection.selMouseY >= viewportH) {
		s.selection.selAutoScroll = true
		return ui.EventResult{
			Handled:    true,
			Cmd:        selectionTickCmd(),
			Invalidate: ui.InvalidatePaint,
		}
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

func (s *Screen) handleSelectionRelease(ctx ui.EventContext, msg tea.MouseReleaseMsg) ui.EventResult {
	if !s.selection.selecting || msg.Button != tea.MouseLeft {
		return ui.EventResult{}
	}
	lineIdx, ok := s.mouseToGlobalLine(ctx.LocalY)
	if s.selection.pane != "" {
		s.selection.selMouseX, s.selection.selMouseY = ctx.LocalX, ctx.LocalY
		s.extendPaneSelection()
	} else if ok {
		s.selection.selEndLine = lineIdx
		s.selection.selEndCol = s.dragColumn(lineIdx, lineIdx, rendering.Max(0, ctx.LocalX-s.layout.padLR))
	}
	if s.selection.HasActive() {
		s.captureSelectionSource()
	}
	// A click without drag on a disclosure row toggles the block instead of
	// copying an empty selection. Drags (anchor != end) always select.
	clickNoDrag := !s.selection.dragged && s.selection.sourceID == s.rowsSourceID && s.selection.selAnchorLine == s.selection.selEndLine &&
		s.selection.selAnchorCol == s.selection.selEndCol
	toggleMsgID := ""
	var inlineAction *ui.Action
	if clickNoDrag && ok {
		inlineAction = s.inlineActionAt(lineIdx, s.selection.selEndCol)
		if inlineAction != s.selection.pressAction {
			inlineAction = nil
		}
		if inlineAction == nil {
			toggleMsgID = s.disclosureRowAt(lineIdx)
		}
	}
	if inlineAction == nil && toggleMsgID == "" && s.selection.HasActive() {
		s.selection.endDrag()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	s.selection.Clear()
	if inlineAction != nil {
		if link, ok := s.fileLink(inlineAction, lineIdx); ok && link.ExecutionID != "" {
			inlineAction = &ui.Action{ID: inlineAction.ID, Payload: link}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint, Action: inlineAction}
	}
	if toggleMsgID != "" {
		return ui.EventResult{
			Handled:    true,
			Invalidate: ui.InvalidatePaint,
			Action: &ui.Action{
				ID:      chatprojection.ChatToggleActionID,
				Payload: chatprojection.ChatTogglePayload{AgentID: s.agentID, MessageID: toggleMsgID},
			},
		}
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// fileLink is the file that an action of a line opens, with the checkout that
// its message speaks about.
func (s *Screen) fileLink(action *ui.Action, line int) (chatprojection.FileReference, bool) {
	if action == nil || action.ID != ui.FileLinkActionID {
		return chatprojection.FileReference{}, false
	}
	target, ok := action.Payload.(string)
	link := chatprojection.FileReference{Target: target}
	index := sort.Search(len(s.paintState.globalStart), func(i int) bool { return s.paintState.globalStart[i] > line }) - 1
	if index >= 0 && index < len(s.rows) {
		link.ExecutionID = s.rows[index].ExecutionID
	}
	return link, ok
}

// FileLinkAt is the file link under a point of the transcript.
func (s *Screen) FileLinkAt(localX, localY int) (chatprojection.FileReference, bool) {
	line, ok := s.mouseToGlobalLine(localY)
	if !ok {
		return chatprojection.FileReference{}, false
	}
	return s.fileLink(s.inlineActionAt(line, max(0, localX-s.layout.padLR)), line)
}

// inlineActionAt is the action under a press. A finger can miss a small icon by
// as much as it can miss any control (ui.TouchReachX and TouchReachY); a press
// on another action or on a row that opens keeps its exact target.
func (s *Screen) inlineActionAt(globalLine, col int) *ui.Action {
	row, line, ok := s.transcriptRowAt(globalLine)
	if ok && line < len(row.Native) {
		if action := inlineActionAt(row.Native[line], col); action != nil {
			return action
		}
	}
	if !s.touch || ok && transcriptDisclosure(row, line) != "" {
		return nil
	}
	return s.inlineActionNear(globalLine, col, ui.TouchReachY)
}

// touchLastRow moves a finger press just below the transcript to its last row,
// when the press is within reach of an action there.
func (s *Screen) touchLastRow(ctx ui.EventContext) ui.EventContext {
	if _, inside := s.mouseToGlobalLine(ctx.LocalY); inside || !s.touch {
		return ctx
	}
	line, ok := s.mouseToGlobalLine(ctx.LocalY - ui.TouchReachY)
	if ok && s.inlineActionNear(line, max(0, ctx.LocalX-s.layout.padLR), 0) != nil {
		ctx.LocalY -= ui.TouchReachY
	}
	return ctx
}

func (s *Screen) inlineActionNear(globalLine, col, reachY int) *ui.Action {
	var best *ui.Action
	nearest := -1
	for dy := -reachY; dy <= reachY; dy++ {
		row, line, ok := s.transcriptRowAt(globalLine + dy)
		if !ok || line >= len(row.Native) {
			continue
		}
		for dx := -ui.TouchReachX; dx <= ui.TouchReachX; dx++ {
			distance := dx*dx + 4*dy*dy
			if nearest >= 0 && distance >= nearest {
				continue
			}
			if action := inlineActionAt(row.Native[line], col+dx); action != nil {
				best, nearest = action, distance
			}
		}
	}
	return best
}

func inlineActionAt(line chatprojection.PaintLine, col int) *ui.Action {
	x := 0
	for _, span := range line.Spans {
		width := rendering.VisibleWidth(span.Text)
		if col >= x && col < x+width {
			return span.Action
		}
		x += width
	}
	return nil
}

func (s *Screen) transcriptRowAt(globalLine int) (chatprojection.MessageRow, int, bool) {
	starts := s.paintState.globalStart
	index := sort.Search(len(starts), func(i int) bool { return starts[i] > globalLine }) - 1
	if index < 0 || index >= len(s.rows) {
		return chatprojection.MessageRow{}, 0, false
	}
	row, line := s.rows[index], globalLine-starts[index]
	return row, line, line < max(1, len(row.Lines))
}

func transcriptDisclosure(row chatprojection.MessageRow, line int) string {
	if leafID := row.LeafToggles[line]; leafID != "" {
		return leafID
	}
	if row.Toggle && (row.ToggleAny || row.ToggleLine >= 0 && line >= row.ToggleLine) {
		return row.ID
	}
	return ""
}

func (s *Screen) disclosureRowAt(globalLine int) string {
	if row, local, ok := s.transcriptRowAt(globalLine); ok {
		return transcriptDisclosure(row, local)
	}
	return ""
}

// extendPaneSelection ends a pane drag at the pane row under the pointer. A
// pointer above or below the pane's window ends it at the window's first or
// last row and sets paneEdge, so the tick scrolls the pane toward it.
func (s *Screen) extendPaneSelection() {
	ts := &s.selection
	first, last, ok := s.paneWindow(ts.pane)
	if !ok {
		ts.paneEdge = 0
		return
	}
	y, col := ts.selMouseY, rendering.Max(0, ts.selMouseX-s.layout.padLR)
	ts.paneEdge = 0
	switch {
	case y < first:
		y, col, ts.paneEdge = first, 0, -1
	case y > last:
		y, col, ts.paneEdge = last, 1<<30, 1
	}
	_, line, ok := s.paneLineAt(y)
	if !ok {
		return
	}
	if ts.paneEdge == 0 {
		if global, ok := s.mouseToGlobalLine(y); ok {
			col = s.dragColumn(global, line, col)
		}
	}
	if ts.paneEdge != 0 || line != ts.selAnchorLine || col != ts.selAnchorCol {
		ts.dragged = true
	}
	ts.selEndLine, ts.selEndCol = line, col
	s.captureSelectionSource()
}

// paneSelectionTick scrolls the pane of a drag one row toward the pointer
// above or below it. At the pane's end, the chat scrolls when the pointer is
// outside the chat, so a pane cut off by the chat edge comes into view.
func (s *Screen) paneSelectionTick() ui.EventResult {
	ts := &s.selection
	moved := false
	if st, ok := s.paneGutterState(ts.pane); ok && ts.paneEdge != 0 {
		before := st.Scroll.Offset()
		st.Scroll.ScrollBy(ts.paneEdge)
		if moved = st.Scroll.Offset() != before; moved {
			s.syncPaneScrollAfterUser(ts.pane)
		}
	}
	scroll := s.list.Scroll()
	if !moved && (ts.selMouseY < 0 || ts.selMouseY >= scroll.Viewport()) {
		before := scroll.Offset()
		if ts.selMouseY < 0 {
			scroll.ScrollBy(-1)
		} else {
			scroll.ScrollBy(1)
		}
		scroll.SetAutoScroll(false)
		moved = scroll.Offset() != before
	}
	s.extendPaneSelection()
	res := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if moved {
		res.Invalidate |= ui.InvalidateLayout
	}
	if ts.paneEdge != 0 || ts.selMouseY < 0 || ts.selMouseY >= scroll.Viewport() {
		res.Cmd = selectionTickCmd()
		return res
	}
	ts.selAutoScroll = false
	return res
}

func (s *Screen) handleSelectionTick() ui.EventResult {
	if !s.selection.selecting || !s.selection.selAutoScroll {
		return ui.EventResult{}
	}
	if s.selection.pane != "" {
		return s.paneSelectionTick()
	}
	scroll := s.list.Scroll()
	viewportH := scroll.Viewport()

	if s.selection.selMouseY <= -1 {
		scroll.ScrollBy(-1)
		scroll.SetAutoScroll(false)
		if lineIdx, ok := s.mouseToGlobalLine(0); ok {
			s.selection.selEndLine = lineIdx
			s.selection.selEndCol = 0
		}
	} else if s.selection.selMouseY >= viewportH {
		scroll.ScrollBy(1)
		scroll.SetAutoScroll(false)
		if lineIdx, ok := s.mouseToGlobalLine(viewportH - 1); ok {
			s.selection.selEndLine = lineIdx
			s.selection.selEndCol = 1 << 30
		}
	}

	s.captureSelectionSource()
	if s.selection.selMouseY <= -1 || s.selection.selMouseY >= viewportH {
		return ui.EventResult{
			Handled:    true,
			Cmd:        selectionTickCmd(),
			Invalidate: ui.InvalidatePaint,
		}
	}
	s.selection.selAutoScroll = false
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

func selectionTickCmd() tea.Cmd {
	return tea.Tick(selScrollInterval, func(t time.Time) tea.Msg {
		return SelectionTickMsg(t)
	})
}

// SelectAll selects every row of a document reader. A conversation selects
// with the pointer only.
func (s *Screen) SelectAll() bool {
	starts := s.paintState.globalStart
	if !s.document || len(s.rows) == 0 || len(starts) != len(s.rows) {
		return false
	}
	lastRow := s.rows[len(s.rows)-1]
	if len(lastRow.Lines) == 0 {
		return false
	}
	ts := &s.selection
	ts.Clear()
	ts.sourceID = s.rowsSourceID
	ts.selEndLine = starts[len(starts)-1] + len(lastRow.Lines) - 1
	ts.selEndCol = rendering.VisibleWidth(lastRow.Lines[len(lastRow.Lines)-1])
	s.syncDocumentSelection()
	return true
}

func (s *Screen) syncDocumentSelection() {
	s.captureSelectionSource()
	s.paintState.hasSel = s.selection.HasActive()
	s.paintState.selSL, s.paintState.selSC, s.paintState.selEL, s.paintState.selEC = s.selection.Range()
}

// IsSelectAllKey reports Ctrl+A (Cmd+A), which selects a whole document.
func IsSelectAllKey(key tea.KeyPressMsg) bool {
	return len(key.Text) == 0 && key.Code == 'a' && (key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModSuper))
}

// captureSelectionSource ties both ends of the selection to their text, so that
// it stays there while the chat changes. Pointer input addresses two rows, not
// the whole transcript. The projection's retained row starts are also used by
// painting and bidi hit testing.
func (s *Screen) captureSelectionSource() {
	rows, starts, _ := s.selectionRows()
	s.selection.capture(rows, starts)
}

func rowOfLine(starts []int, line int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > line }) - 1
}

func (ts *textSelection) capture(rows []chatprojection.MessageRow, starts []int) {
	place := func(line, col int, end, trailing bool) (chatprojection.CopyAnchor, bool) {
		index := rowOfLine(starts, line)
		if index < 0 || index >= len(rows) {
			return chatprojection.CopyAnchor{}, false
		}
		return chatprojection.PlaceAnchor(rows, index, line-starts[index], col, end, trailing)
	}
	// An end on a row without text, such as the space between two messages,
	// belongs to the closest text inside the selection.
	inside := func(line, col, other int, end bool) (chatprojection.CopyAnchor, bool) {
		at, ok := place(line, col, end, false)
		for step := cmp.Compare(other, line); !ok && line != other; {
			line, col = line+step, 0
			if step < 0 {
				col = math.MaxInt32
			}
			at, ok = place(line, col, end, false)
		}
		return at, ok
	}
	back := ts.backward()
	a, aok := inside(ts.selAnchorLine, ts.selAnchorCol, ts.selEndLine, back)
	b, bok := inside(ts.selEndLine, ts.selEndCol, ts.selAnchorLine, !back)
	trailing := a
	if ts.pressedWidth > 0 {
		if e, ok := place(ts.selAnchorLine, ts.selAnchorCol+ts.pressedWidth, true, true); ok && e.Source == a.Source {
			trailing = e
		}
	}
	ts.anchorSource, ts.pressedEndSource, ts.endSource, ts.sourceAnchored = a, trailing, b, aok && bok
	ts.keepBetween(rows, rowOfLine(starts, ts.selAnchorLine), rowOfLine(starts, ts.selEndLine))
}

// keepBetween remembers the rows of the selection, first to last. If the chat
// drops the row of an end, the selection shrinks to the next row that is left.
func (ts *textSelection) keepBetween(rows []chatprojection.MessageRow, a, b int) {
	ts.between = ts.between[:0]
	for i := max(0, min(a, b)); i <= max(a, b) && i < len(rows); i++ {
		ts.between = append(ts.between, rows[i].ID)
	}
}

// SelectedRows names the rows of the chat with selected text, none without a
// selection. The renderer keeps them on the screen (Renderer.KeepSelected).
func (s *Screen) SelectedRows() []string {
	switch {
	case !s.selection.HasActive():
		return nil
	case s.selection.pane == "":
		return s.selection.between
	}
	index, ok := s.showsPane(s.selection.pane)
	if !ok {
		return nil
	}
	return []string{s.rows[index].ID}
}

// reflow keeps the selection on its text after the rows changed.
func (ts *textSelection) reflow(rows []chatprojection.MessageRow, starts []int) {
	if !ts.HasActive() && !ts.selecting {
		return
	}
	if !ts.sourceAnchored {
		if !ts.selecting {
			ts.Clear()
		}
		return
	}
	back := ts.backward()
	a, aLine, aCol, aok := ts.followEnd(rows, starts, ts.anchorSource, back)
	b, bLine, bCol, bok := ts.followEnd(rows, starts, ts.endSource, !back)
	first, last := textPlace{aLine, aCol}, textPlace{bLine, bCol}
	if back {
		first, last = last, first
	}
	if !aok || !bok || placeBefore(last, first) {
		ts.Clear()
		return
	}
	ts.anchorSource, ts.selAnchorLine, ts.selAnchorCol = a, aLine, aCol
	ts.endSource, ts.selEndLine, ts.selEndCol = b, bLine, bCol
	ts.pressedWidth = 0
	if pressed, line, col, state := ts.pressedEndSource.Follow(rows); state == chatprojection.AnchorFound && starts[pressed.Row()]+line == aLine {
		ts.pressedWidth, ts.pressedEndSource = max(0, col-aCol), pressed
	} else {
		ts.pressedEndSource = a
	}
	ts.keepBetween(rows, rowOfLine(starts, aLine), rowOfLine(starts, bLine))
}

// followEnd finds one end of the selection. When its text is gone, the closest
// row of the selection that is left takes its place.
func (ts *textSelection) followEnd(rows []chatprojection.MessageRow, starts []int, anchor chatprojection.CopyAnchor, end bool) (chatprojection.CopyAnchor, int, int, bool) {
	next, line, col, state := anchor.Follow(rows)
	if state != chatprojection.AnchorGone {
		return next, starts[next.Row()] + line, col, true
	}
	left := make(map[string]int, len(ts.between))
	for i := range rows {
		left[rows[i].ID] = i
	}
	for i := range ts.between {
		id := ts.between[i]
		if end {
			id = ts.between[len(ts.between)-1-i]
		}
		index, ok := left[id]
		if !ok || id == anchor.MessageID {
			continue
		}
		for i := range rows[index].Lines {
			line, col := i, 0
			if end {
				line, col = len(rows[index].Lines)-1-i, math.MaxInt32
			}
			if next, ok := chatprojection.PlaceAnchor(rows, index, line, col, end, end); ok {
				return next, starts[index] + line, col, true
			}
		}
	}
	return anchor, 0, 0, false
}

// One semantic text owns its logical order even when table layout interleaves
// neighboring cells between its wrapped rows. Copy and highlight use this same
// range; mixed-source selections still collect the selected mapped runs.
func (ts *textSelection) sourceRange() (rendering.CopyRange, bool) {
	a, b := ts.anchorSource, ts.endSource
	if !ts.HasActive() || !ts.sourceAnchored || a.Source != b.Source || a.Offset == b.Offset {
		return rendering.CopyRange{}, false
	}
	// Table cells and bidi runs need not appear in source order. Choose the
	// edge by source offsets once both endpoints identify the same source.
	a = rendering.CharacterDragAnchor(a, ts.pressedEndSource, b.Offset < a.Offset)
	source := rendering.CopyRange{Text: a.Source, Start: min(a.Offset, b.Offset), End: max(a.Offset, b.Offset)}
	return source, source.Valid()
}

// pressedUnit finds both edges of the pressed grapheme once, in logical row
// coordinates. Copied source units expanded by the renderer (such as tabs)
// stay atomic. Layout padding and EOL carry no trailing source character.
func (s *Screen) pressedUnit(line, col int) (int, int) {
	for start, unit := range s.lineUnits(line) {
		if end := start + unit.width; col < end {
			if col < start {
				break
			}
			return start, end
		}
	}
	return col, col
}

// lineUnit is a character of a line that can be selected.
type lineUnit struct {
	text  string
	width int
}

// lineUnits yields the characters of a line by the column where each starts.
// What the layout adds, such as a border or an indent, is not one of them.
func (s *Screen) lineUnits(line int) iter.Seq2[int, lineUnit] {
	return func(yield func(int, lineUnit) bool) {
		starts := s.paintState.globalStart
		i := sort.Search(len(starts), func(i int) bool { return starts[i] > line }) - 1
		if i < 0 || i >= len(s.rows) {
			return
		}
		row, y := s.rows[i], line-starts[i]
		var pl chatprojection.PaintLine
		if y < len(row.Native) {
			pl = row.Native[y]
		} else if y < len(row.Lines) {
			pl.Spans = []chatprojection.RowSpan{{Text: rendering.StripAnsi(row.Lines[y])}}
		}
		x := 0
		for _, span := range pl.Spans {
			w := rendering.VisibleWidth(span.Text)
			switch {
			case pl.SourceAware && !span.Copy.Valid():
				x += w
				continue
			case span.Copy.Valid() && span.Copy.End-span.Copy.Start != len(span.Text):
				if !yield(x, lineUnit{span.Text, w}) {
					return
				}
				x += w
				continue
			}
			for text := span.Text; text != ""; {
				g, n := rendering.FirstGrapheme(text)
				if g == "" {
					break
				}
				if !yield(x, lineUnit{g, n}) {
					return
				}
				x += n
				text = text[len(g):]
			}
		}
	}
}
