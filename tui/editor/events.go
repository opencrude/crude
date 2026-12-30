package editor

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/ui"
)

// ClipboardPasteMsg asks the shell to read for this exact editor.
type ClipboardPasteMsg struct{ Editor *Editor }

// CloseMsg asks the shell to close the editor of a file path.
type CloseMsg struct {
	FilePath string
}

type InspectChangeMsg struct {
	Editor   *Editor
	Line     int
	Revision uint64
}

func (e *Editor) HandleEvent(msg tea.Msg) tea.Cmd {
	if !e.open {
		return nil
	}
	e.normalizeCarets()
	defer e.reconcileSnippetSelection()
	cursorBefore, revisionBefore := e.captureViewState(), e.Revision()
	defer e.recordCursorChange(cursorBefore, revisionBefore)

	if _, motion := msg.(tea.MouseMotionMsg); !motion {
		e.blameHoverRow = 0
	}
	switch msg := msg.(type) {
	case ActionMsg:
		return e.handleAction(msg)
	case tea.BlurMsg:
		e.DismissGhostText()
	case PointerScrollMsg:
		return e.handlePointerScroll(msg)
	case tea.KeyPressMsg:
		e.review.pending = false
		msg = ui.EditorClipboardKey(msg)
		if e.handleGhostKey(msg) {
			return nil
		}
		if action, ok := ui.MatchEditorAction(msg); ok {
			return e.HandleEvent(ActionMsg{ID: action.ID})
		}
		e.expansion = nil
		e.stopPointerSelection()
		e.landing = nil
		if !e.readOnly && (msg.Text != "" || msg.Code == tea.KeyBackspace || msg.Code == tea.KeyDelete ||
			msg.Code == tea.KeyEnter || msg.Code == tea.KeyTab) &&
			msg.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0 {
			e.wrapBefore = false
			before := e.Revision()
			defer func() {
				if e.Revision() != before && e.onTyping != nil {
					e.onTyping(msg)
				}
			}()
		}
		if e.readOnly {
			if msg.Code == tea.KeyEsc && e.HasMultipleCarets() {
				e.clearSecondary()
				return nil
			}
			if msg.Code == tea.KeyEsc && e.HasSelection() {
				e.ClearSelection()
				return nil
			}
			if ui.IsCopyChord(msg) {
				return e.CopyCommand()
			}
			if msg.Mod.Contains(tea.ModAlt) {
				return nil // Alt+Up/Down are mutating line moves in an editable document.
			}
			if msg.String() == "ctrl+a" {
				line := max(0, e.LineCount()-1)
				e.SetSelection(0, 0, line, e.lineVisualWidth(line))
				return nil
			}
			switch msg.Code {
			case tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown:
			default:
				return nil
			}
		}
		e.cursorBlink.MarkActivity()
		if isHistoryKey(msg) {
			e.CancelSnippet() // retire on intent, before connected history queues
		}
		if !e.readOnly && !isHistoryKey(msg) && msg.Code != tea.KeyEsc && !ui.IsCopyChord(msg) && !ui.IsPasteChord(msg) {
			if e.DeferDocumentEvent(msg) {
				return nil
			}
			stop, revision := e.keyUndoStop(msg), e.Revision()
			e.beginUndoStep(stop)
			defer e.endUndoStep(stop, revision)
		}
		if cmd, handled := e.multipleKey(msg); handled {
			return cmd
		}
		return e.handleKey(msg)
	case tea.PasteMsg:
		e.stopPointerSelection()
		if e.readOnly {
			return nil
		}
		if e.DeferDocumentEvent(msg) {
			return nil
		}
		e.BreakUndoGroup()
		defer e.BreakUndoGroup() // paste pushes undo stops before and after
		e.cursorBlink.MarkActivity()
		text := e.pastedText(msg.Content)
		if e.pasteOnNewLine(msg.Content) {
			e.CancelSnippet()
			e.DismissGhostText()
			e.pasteLineAbove(text)
			return nil
		}
		if e.HasMultipleCarets() {
			return selectionNotice(e.multipleReplace(text))
		}
		e.replacingSelection(func() { e.insertText(text) })
	case tea.MouseWheelMsg:
		e.review.pending = false
		e.cursorBlink.MarkActivity()
		e.handleMouseWheel(msg)
		if e.IsMouseDragging() {
			return e.movePointerSelection(msg.X, msg.Y)
		}
	case tea.MouseClickMsg:
		e.review.pending = false
		defer e.DismissGhostText()
		e.BreakUndoGroup()
		e.landing = nil
		if msg.Button == tea.MouseLeft {
			e.stopPointerSelection()
			e.sbCtrl.CancelPointerCapture()
			e.hSbCtrl.CancelPointerCapture()
		}
		if msg.Button == tea.MouseLeft && len(e.review.comments) != 0 && msg.Y >= 0 && msg.Y < e.bodyHeight() {
			row := e.rowAt(e.scrollRow() + msg.Y)
			if row.reviewRow > 0 {
				right := e.gutterWidth() + e.textColumns()
				if msg.X >= right && e.verticalScrollbarHit(msg.X, msg.Y, right) {
					e.handleScrollbarEvent(msg, msg.Y)
					return nil
				}
				e.ClearHover()
				e.link = nil
				if msg.X >= e.gutterWidth() && msg.X < right {
					id := e.rows.review.lineRows(row.line)[row.reviewRow-1].id
					return func() tea.Msg { return ReviewCommentActivatedMsg{Editor: e, ID: id} }
				}
				return nil // The blank card gutter has no source controls.
			}
		}
		if cmd, ok := e.handleCodeLinkClick(msg); ok {
			e.cursorBlink.MarkActivity()
			e.ClearHover()
			return cmd
		}
		e.link = nil
		if msg.Button == tea.MouseLeft && msg.Y >= 0 && msg.Y < e.bodyHeight() {
			gutter := e.gutterGeometry()
			if msg.X >= 0 && msg.X < gutter.diagX {
				if hit, ok := e.BlameAtPoint(msg.X, msg.Y); ok && hit.Hash != "" {
					return func() tea.Msg { return hit }
				}
				return nil
			}
			line := e.rowAt(e.scrollRow() + msg.Y).line
			if msg.X == gutter.foldX {
				e.toggleFold(line)
				return nil
			}
			if msg.X == gutter.railX || msg.X == gutter.gapX {
				if _, _, ok := e.GitHunkAtLine(line); ok {
					revision := e.Revision()
					return func() tea.Msg { return InspectChangeMsg{Editor: e, Line: line, Revision: revision} }
				}
				return nil
			}
			if msg.X == gutter.diagX {
				e.refreshMouseHover(msg.X, msg.Y)
				return nil
			}
			if msg.X >= gutter.numberX && msg.X < gutter.numberX+gutter.numberW && line < e.LineCount() {
				anchor := Position{Line: line}
				if msg.Mod.Contains(tea.ModShift) {
					anchor = e.cursor
					if e.HasSelection() {
						anchor = e.selAnchor
					}
				}
				start, end := e.pointerUnitRange(pointerLine, anchor)
				e.beginPointerSelection(pointerLine, start, end, msg.X, msg.Y)
				return nil
			}
		}
		e.cursorBlink.MarkActivity()
		e.refreshScrollbarHover(msg.Mouse().X, msg.Mouse().Y)
		e.handleMouseClick(msg)
		e.refreshMouseHover(msg.Mouse().X, msg.Mouse().Y)
	case tea.MouseMotionMsg:
		e.updateCodeLink(msg.X, msg.Y, msg.Mod)
		e.refreshScrollbarHover(msg.Mouse().X, msg.Mouse().Y)
		if e.IsScrollbarDragging() {
			if e.IsHorizontalScrollbarDragging() {
				e.handleHorizontalScrollbarEvent(msg, msg.Mouse().X-e.gutterWidth())
			} else {
				e.handleScrollbarEvent(msg, msg.Mouse().Y)
			}
			e.refreshMouseHover(msg.Mouse().X, msg.Mouse().Y)
			return nil
		}
		if e.IsMouseDragging() {
			e.ClearHover()
			e.pointerOK = false
			return e.movePointerSelection(msg.X, msg.Y)
		}
		e.refreshMouseHover(msg.Mouse().X, msg.Mouse().Y)
	case tea.MouseReleaseMsg:
		if msg.Button != tea.MouseLeft {
			return nil
		}
		if e.IsHorizontalScrollbarDragging() && e.handleHorizontalScrollbarEvent(msg, msg.Mouse().X-e.gutterWidth()) {
			return nil
		}
		if e.handleScrollbarEvent(msg, msg.Mouse().Y) {
			return nil
		}
		if e.IsMouseDragging() {
			e.drag.x, e.drag.y = msg.X, msg.Y
			e.projectPointerSelection()
			e.stopPointerSelection()
			if !e.HasSelection() && !e.HasMultipleCarets() {
				e.ClearSelection()
			}
		}
	}
	return nil
}

// SetWheelRows sets how many rows one wheel event scrolls
// (ui.Event.WheelRows). The owner sets it before it forwards the event.
func (e *Editor) SetWheelRows(rows int) { e.wheelRows = rows }

func (e *Editor) handleMouseWheel(msg tea.MouseWheelMsg) {
	scrollLines := ui.WheelNotch
	if e.wheelRows > 0 {
		scrollLines = e.wheelRows
	}
	bodyH := e.bodyHeight()
	horizontal := msg.Button == tea.MouseWheelLeft || msg.Button == tea.MouseWheelRight || msg.Mod.Contains(tea.ModShift) || msg.Mod.Contains(tea.ModAlt)
	if horizontal {
		if e.wrapsRows() {
			return
		}
		e.syncHorizontalScrollChrome(max(1, e.viewW-e.gutterWidth()-e.scrollbarColWidth()), bodyH)
		switch msg.Button {
		case tea.MouseWheelLeft, tea.MouseWheelUp:
			e.scrollX -= scrollLines
		case tea.MouseWheelRight, tea.MouseWheelDown:
			e.scrollX += scrollLines
		}
		if e.scrollX < 0 {
			e.scrollX = 0
		}
		if e.hScrollModel != nil && e.scrollX > e.hScrollModel.MaxOffset() {
			e.scrollX = e.hScrollModel.MaxOffset()
		}
		e.hScrollModel.ScrollTo(e.scrollX)
		return
	}
	row := e.scrollRow()
	switch msg.Button {
	case tea.MouseWheelUp:
		row -= scrollLines
	case tea.MouseWheelDown:
		row += scrollLines
	}
	e.scrollViewport(row - e.scrollRow())
}

// scrollViewport moves the view by rows without moving a caret, as the mouse
// wheel and VS Code's scrollPageUp/scrollPageDown (Alt+PgUp/PgDn) do.
func (e *Editor) scrollViewport(rows int) {
	bodyH := e.bodyHeight()
	e.setScrollRow(min(max(0, e.scrollRow()+rows), max(0, e.visualRowCount()-bodyH)))
	e.syncScrollChrome(bodyH)
}

func (e *Editor) mouseToPosition(mouseX, mouseY int) (Position, bool) {
	sw := e.gutterWidth()
	sbW := e.scrollbarColWidth()
	textW := max(e.viewW-sw-sbW, 1)
	sbX := sw + textW
	if e.horizontalScrollbarHit(mouseX, mouseY) {
		return Position{}, false
	}
	if e.verticalScrollbarHit(mouseX, mouseY, sbX) {
		return Position{}, false
	}
	row := e.scrollRow() + mouseY
	if e.rows.review != nil && e.rowAt(row).reviewRow > 0 {
		return Position{}, false
	}
	pos, _ := e.positionOnRow(row, max(0, mouseX-sw))
	return pos, true
}

func (e *Editor) PositionAt(mouseX, mouseY int) (Position, bool) {
	return e.mouseToPosition(mouseX, mouseY)
}

func (e *Editor) handleMouseClick(msg tea.MouseClickMsg) {
	if msg.Button != tea.MouseLeft {
		return
	}
	e.clearGoal()
	mouse := msg.Mouse()
	sw := e.gutterWidth()
	sbW := e.scrollbarColWidth()
	textW := max(e.viewW-sw-sbW, 1)

	sbX := sw + textW
	if e.horizontalScrollbarHit(mouse.X, mouse.Y) {
		e.handleHorizontalScrollbarEvent(msg, mouse.X-sw)
		return
	}
	if e.verticalScrollbarHit(mouse.X, mouse.Y, sbX) {
		e.handleScrollbarEvent(msg, mouse.Y)
		return
	}

	pos, ok := e.mouseToPosition(mouse.X, mouse.Y)
	if !ok {
		return
	}
	if mouse.Mod == tea.ModAlt {
		row, col := min(e.visualRowCount()-1, max(0, e.scrollRow()+mouse.Y)), e.scrollX+max(0, mouse.X-sw)
		e.CancelSnippet()
		e.DismissGhostText()
		e.toggleCaretAt(pos)
		// Shift bypasses mouse reporting in common terminals. One delivered
		// Alt gesture adds/removes a caret on click and forms a rectangle on drag.
		e.drag = pointerSelection{kind: pointerRectangle, rectangleRow: row, rectangleCol: col, start: pos, end: pos, x: mouse.X, y: mouse.Y, pressX: mouse.X, pressY: mouse.Y}
		e.dragEpoch++
		e.clickCount = 0
		return
	}
	e.clearSecondary()
	now := time.Now()
	if now.Sub(e.lastClickAt) <= multiClickWindow && pos.Line == e.lastClickPos.Line &&
		max(pos.Col-e.lastClickPos.Col, e.lastClickPos.Col-pos.Col) <= 1 {
		e.clickCount++
	} else {
		e.clickCount = 1
	}
	e.lastClickAt, e.lastClickPos = now, pos
	kind := pointerCharacter
	start, end := pos, pos
	switch {
	case e.clickCount >= 3:
		kind = pointerLine
		e.clickCount = 0
	case e.clickCount == 2:
		kind = pointerWord
	case msg.Mod.Contains(tea.ModShift):
		// Shift+click extends the existing selection (or one anchored at
		// the caret) to the pressed position; dragging keeps extending it.
		if !e.HasSelection() {
			e.selAnchor = e.cursor
		}
		start = e.selAnchor
	}
	if kind != pointerCharacter {
		start, end = e.pointerUnitRange(kind, pos)
	} else if msg.Mod.Contains(tea.ModShift) {
		end = start // Extending a caret/selection is not a new source-unit hit.
	} else if !e.inlineInsertionAt(mouse.X, mouse.Y) && pos.Col < e.lineVisualWidth(pos.Line) {
		// A label/padding cell is a zero-length source anchor. Backward
		// dragging from it must not include the following source grapheme.
		end = e.buf.nextPosition(pos)
	}
	e.beginPointerSelection(kind, start, end, mouse.X, mouse.Y)
}

// multiClickWindow is the press interval that counts as a double/triple click,
// matching the shared text controls.
const multiClickWindow = 500 * time.Millisecond

func (e *Editor) verticalScrollbarHit(mouseX, mouseY, sbX int) bool {
	if e.sbCtrl == nil || e.scrollModel == nil || e.scrollModel.MaxOffset() <= 0 {
		return false
	}
	e.sbCtrl.Layout(e.chromeContext(), ui.Rect{X: sbX, W: e.scrollbarColWidth(), H: e.bodyHeight()})
	return e.sbCtrl.PointerHitBounds(e.sbCtrl.Bounds()).Contains(mouseX, mouseY)
}

func (e *Editor) horizontalScrollbarHit(mouseX, mouseY int) bool {
	if !e.hScrollbarVisible || e.hSbCtrl == nil || e.hScrollModel == nil || e.hScrollModel.MaxOffset() <= 0 {
		return false
	}
	return e.hSbCtrl.PointerHitBounds(e.hSbCtrl.Bounds()).Contains(mouseX, mouseY)
}

func (e *Editor) handleKey(key tea.KeyPressMsg) tea.Cmd {
	extend := key.Mod&tea.ModShift != 0
	ctrl := key.Mod&tea.ModCtrl != 0

	switch key.String() {
	case "ctrl+z", "super+z":
		e.Undo()
		return nil
	case "ctrl+y", "ctrl+shift+z", "ctrl+shift+Z", "super+shift+z", "super+shift+Z":
		e.Redo()
		return nil

	}

	switch key.Code {
	case tea.KeyUp:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		e.moveUp()
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyDown:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		e.moveDown()
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyLeft, tea.KeyRight:
		screenRight := key.Code == tea.KeyRight
		if !extend && !ctrl && e.HasSelection() {
			line, col, endLine, endCol := e.SelectionRange()
			takeEnd := screenRight
			if bidi.VisualCaret() && line == endLine {
				startRow, startX := e.visualPosition(Position{line, col}, false)
				endRow, endX := e.visualPosition(Position{endLine, endCol}, false)
				if startRow == endRow && startX > endX {
					takeEnd = !takeEnd
				}
			}
			if takeEnd {
				line, col = endLine, endCol
			}
			e.cursor = Position{Line: line, Col: col}
			e.ClearSelection()
			e.clearGoal()
			e.ensureCursorVisible()
			break
		}
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		switch {
		case ctrl && e.arrowForward(screenRight):
			e.moveWordRight()
		case ctrl:
			e.moveWordLeft()
		case e.stepOnScreen(screenRight):
		case screenRight:
			e.moveRight()
		default:
			e.moveLeft()
		}
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyHome:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		if ctrl {
			e.goToDocStart()
		} else {
			e.moveToLineStart()
		}
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyEnd:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		if ctrl {
			e.goToDocEnd()
		} else {
			e.moveToLineEnd()
		}
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyPgUp:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		e.pageUp()
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyPgDown:
		e.clearSelectionIfNotExtending(extend)
		if extend {
			e.startSelection()
		}
		e.pageDown()
		if extend && e.selecting {
			e.selEnd = e.cursor
		}
	case tea.KeyBackspace:
		if ctrl && !e.HasSelection() {
			end := e.cursor
			e.moveWordLeft()
			start := e.cursor
			e.deleteRecorded(start, end, end)
			e.finishEdit()
		} else {
			e.deleteBackwardSmart()
		}
	case tea.KeyDelete:
		if e.HasSelection() {
			e.DeleteSelection()
		} else if ctrl {
			start := e.cursor
			e.moveWordRight()
			end := e.cursor
			e.deleteRecorded(start, end, start)
			e.cursor = start
			e.finishEdit()
		} else {
			e.deleteForward()
		}
	case tea.KeyEnter:
		e.replacingSelection(e.insertNewline)
	case tea.KeyTab:
		if e.navigateSnippet(extend) {
			return nil
		} else if extend {
			e.outdentLines()
		} else if e.HasSelection() {
			e.indentLines()
		} else {
			e.insertTab()
		}
	case tea.KeyEsc:
		if e.SnippetActive() {
			e.CancelSnippet()
			e.ClearSelection()
			return nil
		}
		// Esc dismisses a selection before it means Back.
		if e.HasSelection() {
			e.ClearSelection()
			return nil
		}
		return e.closeCmd()
	default:
		if ui.IsPasteChord(key) {
			return func() tea.Msg { return ClipboardPasteMsg{Editor: e} }
		}
		if ui.IsCopyChord(key) {
			return e.CopyCommand()
		}
		if ui.ClipboardChordFor(key) == ui.ClipboardChordCut {
			return e.cutCmd()
		}
		switch key.String() {
		case "ctrl+a":
			e.selectAll()
		default:
			if len(key.Text) > 0 {
				for _, r := range key.Text {
					if r < 32 {
						continue
					}
					e.typeRune(r)
				}
			}
		}
	}
	return nil
}

func isHistoryKey(key tea.KeyPressMsg) bool {
	switch key.String() {
	case "ctrl+z", "super+z", "ctrl+y", "ctrl+shift+z", "ctrl+shift+Z", "super+shift+z", "super+shift+Z":
		return true
	}
	return false
}

func (e *Editor) closeCmd() tea.Cmd {
	return func() tea.Msg {
		return CloseMsg{FilePath: e.filePath}
	}
}
