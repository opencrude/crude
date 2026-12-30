package editor

import (
	tea "charm.land/bubbletea/v2"

	"bytes"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/document"
	"sort"
	"strings"
)

// syncScrollChrome updates the shared ScrollModel and ScrollbarControl layout
// from the current viewport. Paint and mouse drag both use this control.
func (e *Editor) syncScrollChrome(bodyH int) {
	if bodyH < 1 {
		bodyH = 1
	}
	lc := e.visualRowCount()
	if e.scrollModel == nil {
		e.scrollModel = ui.NewScrollModel()
	}
	ui.SyncScrollModel(e.scrollModel, lc, bodyH, e.scrollRow())
	if e.sbCtrl == nil {
		e.sbCtrl = ui.NewScrollbarControl("editor/scrollbar", e.scrollModel, e.tokens)
	} else {
		e.sbCtrl.SetScroll(e.scrollModel)
		e.sbCtrl.SetTokens(e.tokens)
	}
	target := 3
	if e.minimapWidth() > 0 {
		target = 1
	}
	e.sbCtrl.SetPointerTargetSize(target)
	e.sbCtrl.Layout(e.chromeContext(), ui.Rect{X: 0, Y: 0, W: e.scrollbarColWidth(), H: bodyH})
}

func (e *Editor) syncHorizontalScrollChrome(textW, bodyH int) bool {
	if e.wrapsRows() {
		e.hScrollbarVisible = false
		e.scrollX = 0
		if e.hScrollModel != nil {
			ui.SyncScrollModel(e.hScrollModel, 0, max(1, textW), 0)
		}
		return false
	}
	if textW < 1 || bodyH < 1 {
		e.hScrollbarVisible = false
		return false
	}
	maxWidth := e.documentVisualWidth()
	// A block caret on the longest line needs one cell past its final glyph.
	// Do not add an empty scroll column when the caret is elsewhere.
	if maxWidth >= textW {
		maxWidth = max(maxWidth, e.displayColumn(e.cursor.Line, e.cursor.Col)+1)
	}
	if e.hScrollModel == nil {
		e.hScrollModel = ui.NewScrollModel()
	}
	ui.SyncScrollModel(e.hScrollModel, maxWidth, textW, e.scrollX)
	e.scrollX = e.hScrollModel.Offset()
	if e.hSbCtrl == nil {
		e.hSbCtrl = ui.NewScrollbarControl("editor/h-scrollbar", e.hScrollModel, e.tokens)
		e.hSbCtrl.SetDirection(ui.Horizontal)
		e.hSbCtrl.SetPointerTargetSize(1)
	} else {
		e.hSbCtrl.SetScroll(e.hScrollModel)
		e.hSbCtrl.SetTokens(e.tokens)
	}
	e.hScrollbarVisible = e.hScrollModel.MaxOffset() > 0
	return e.hScrollbarVisible
}

func (e *Editor) documentVisualWidth() int {
	width := e.sourceDocumentVisualWidth()
	if inlays := e.currentInlays(); inlays != nil {
		width = max(width, inlays.maxWidth)
	}
	if ghost := e.currentGhost(); ghost != nil {
		if projection := e.inlineLine(ghost.atLine); projection != nil {
			width = max(width, projection.DisplayWidth)
		}
	}
	return width
}

func (e *Editor) sourceDocumentVisualWidth() int {
	if e.buf == nil {
		return 0
	}
	e = e.Primary()
	revision := e.buf.Revision()
	count := e.buf.LineCount()
	if e.hWidthRevision != revision {
		e.hWidthAllDirty = true
		e.hWidthRevision = revision
	}
	if e.hWidthAllDirty || len(e.hLineWidths) != count {
		e.hLineWidths = make([]int, count)
		e.hDocumentWidth = 0
		for line := range count {
			width := e.measureDocumentLineWidth(line)
			e.hLineWidths[line] = width
			e.hDocumentWidth = max(e.hDocumentWidth, width)
		}
		e.hWidthAllDirty = false
		e.hWidthDirty = nil
		return e.hDocumentWidth
	}
	for line := range e.hWidthDirty {
		if line < 0 || line >= count {
			continue
		}
		old := e.hLineWidths[line]
		width := e.measureDocumentLineWidth(line)
		e.hLineWidths[line] = width
		if width > e.hDocumentWidth {
			e.hDocumentWidth = width
		} else if old == e.hDocumentWidth && width < old {
			e.hDocumentWidth = 0
			for _, candidate := range e.hLineWidths {
				e.hDocumentWidth = max(e.hDocumentWidth, candidate)
			}
		}
	}
	e.hWidthDirty = nil
	return e.hDocumentWidth
}

func (e *Editor) measureDocumentLineWidth(line int) int {
	e.hWidthMeasures++
	raw, err := e.buf.lineView(line)
	if err != nil {
		return 0
	}
	return rendering.VisibleWidth(ExpandTabs(string(raw), e.TabWidth()))
}

func (e *Editor) markDocumentWidthChanged() {
	if e.buf == nil {
		return
	}
	line := e.cursor.Line
	e = e.Primary()
	revision := e.buf.Revision()
	if len(e.hLineWidths) != e.buf.LineCount() {
		e.hWidthAllDirty = true
	} else {
		if e.hWidthDirty == nil {
			e.hWidthDirty = make(map[int]bool)
		}
		e.hWidthDirty[line] = true
	}
	e.hWidthRevision = revision
}
func (e *Editor) markDocumentWidthAll() {
	e = e.Primary()
	e.hWidthAllDirty = true
	if e.buf != nil {
		e.hWidthRevision = e.buf.Revision()
	}
	e.hWidthDirty = nil
}

func (e *Editor) paintHorizontalScrollbar(buf *surface.CellBuffer, x, y, width int) {
	if !e.hScrollbarVisible || e.hSbCtrl == nil || width < 1 {
		return
	}
	e.hSbCtrl.Layout(ui.LayoutContext{}, ui.Rect{X: x, Y: y, W: width, H: 1})
	e.hSbCtrl.Paint(buf, 0, 0, ui.PaintContext{Hovered: e.hScrollbarHovered})
}

// scrollbarColWidth is the reserved right-column width for shared chrome.
func (e *Editor) scrollbarColWidth() int { return e.scrollbarStrokeWidth() + e.minimapWidth() }

func (e *Editor) scrollbarStrokeWidth() int {
	if e.tokens != nil {
		if w := e.tokens.Metrics().ScrollbarWidth; w > 0 {
			return w
		}
	}
	return ui.ScrollbarWidth
}

// paintScrollbar paints the shared ScrollbarControl into buf at column sbX
// for bodyH rows. Colors come from TokenSet when available.
func (e *Editor) paintScrollbar(buf *surface.CellBuffer, sbX, bodyH int) {
	if buf == nil || bodyH < 1 || e.excerpt {
		return
	}
	e.syncScrollChrome(bodyH)
	overview := e.prepareMinimap(bodyH)
	e.sbCtrl.SetOverview(overview)
	if overview == nil && e.scrollModel.MaxOffset() == 0 {
		return
	} // Render already filled the complete source surface.

	e.sbCtrl.Layout(e.chromeContext(), ui.Rect{X: sbX, Y: 0, W: e.scrollbarColWidth(), H: bodyH})
	e.sbCtrl.Paint(buf, 0, 0, ui.PaintContext{Hovered: e.vScrollbarHovered})
}

func (e *Editor) refreshScrollbarHover(mouseX, mouseY int) {
	e.hScrollbarHovered = e.horizontalScrollbarHit(mouseX, mouseY)
	sw := e.gutterWidth()
	sbX := sw + max(1, e.viewW-sw-e.scrollbarColWidth())
	e.vScrollbarHovered = !e.hScrollbarHovered && e.verticalScrollbarHit(mouseX, mouseY, sbX)
}

func (e *Editor) SetPointerHovered(hovered bool) {
	if !hovered {
		e.blameHoverRow = 0
		e.vScrollbarHovered = false
		e.hScrollbarHovered = false
	}
}

// applyScrollbarOffset projects the shared visual-row offset into source geometry.
func (e *Editor) applyScrollbarOffset() {
	if e.scrollModel == nil {
		return
	}
	e.setScrollRow(e.scrollModel.Offset())
}

// handleScrollbarEvent routes mouse input to ScrollbarControl using track-local Y.
func (e *Editor) handleScrollbarEvent(msg tea.Msg, localY int) bool {
	e.syncScrollChrome(e.bodyHeight())
	if e.sbCtrl == nil {
		return false
	}
	e.sbCtrl.SetOverview(e.prepareMinimap(e.bodyHeight()))
	res := e.sbCtrl.Handle(ui.EventContext{LocalY: localY}, ui.NormalizeEvent(msg))
	if res.Handled {
		e.applyScrollbarOffset()
	}
	return res.Handled
}

func (e *Editor) handleHorizontalScrollbarEvent(msg tea.Msg, localX int) bool {
	if e.hSbCtrl == nil || e.hScrollModel == nil {
		return false
	}
	res := e.hSbCtrl.Handle(ui.EventContext{LocalX: localX}, ui.NormalizeEvent(msg))
	if res.Handled {
		e.scrollX = e.hScrollModel.Offset()
	}
	return res.Handled
}

// SetTokens attaches design-system tokens for chrome paint (scrollbar colors).
func (e *Editor) SetTokens(ts *ui.TokenSet) {
	e.tokens = ts
	if e.sbCtrl != nil {
		e.sbCtrl.SetTokens(ts)
	}
	if e.hSbCtrl != nil {
		e.hSbCtrl.SetTokens(ts)
	}
}

// SetTheme replaces the palette and clears projected colors. Source analysis,
// geometry, cursor and history are independent of theme and remain current.
func (e *Editor) SetTheme(th *theme.Theme) {
	if e == nil || th == nil {
		return
	}
	e.th = th
	e.refreshSyntaxPalette()
	if e.tokens != nil {
		e.tokens.Rebuild(th)
	} else {
		e.tokens = ui.NewTokenSet(th)
	}
	if e.sbCtrl != nil {
		e.sbCtrl.SetTokens(e.tokens)
	}
}

// Theme returns the editor's active theme pointer.
func (e *Editor) Theme() *theme.Theme {
	if e == nil {
		return nil
	}
	return e.th
}

// SetStatusChrome toggles the optional document footline inside the editor
// surface. The main IDE shell keeps this off: title, cursor, diagnostics
// counts, and actions live in top contextual help.
func (e *Editor) SetStatusChrome(on bool) {
	e.statusChrome = on
}

// StatusChrome reports whether the editor paints its own footline.
func (e *Editor) StatusChrome() bool { return e.statusChrome }

// ScrollModel exposes the shared scroll model for tests and adapters.
func (e *Editor) ScrollModel() *ui.ScrollModel {
	e.syncScrollChrome(e.bodyHeight())
	return e.scrollModel
}

// IsScrollbarDragging reports whether the thumb is being dragged.
func (e *Editor) IsScrollbarDragging() bool {
	return (e.sbCtrl != nil && e.sbCtrl.IsDragging()) || (e.hSbCtrl != nil && e.hSbCtrl.IsDragging())
}

func (e *Editor) IsHorizontalScrollbarDragging() bool {
	return e.hSbCtrl != nil && e.hSbCtrl.IsDragging()
}

func (e *Editor) bodyHeight() int {
	h := e.viewH
	if e.statusChrome {
		h--
	}
	if e.hScrollbarVisible {
		h--
	}
	if h < 1 {
		h = 1
	}
	return h
}

func (e *Editor) applySourceOffsets(edits []document.Edit) error {
	if err := e.buf.checkOffsets(edits); err != nil {
		return err
	}
	owner := e.Primary()
	revision := e.Revision()
	complete := owner.hWidthAllDirty || owner.hWidthRevision != revision || len(owner.hLineWidths) != e.LineCount()
	if !complete {
		for _, edit := range edits {
			if bytes.Contains(e.buf.cachedBytes[edit.Start:edit.End], []byte{'\n'}) || strings.Contains(edit.Text, "\n") {
				complete = true
				break
			}
			first := sort.Search(len(e.buf.lineOffsets), func(i int) bool { return e.buf.lineOffsets[i] > edit.Start }) - 1
			if owner.hWidthDirty == nil {
				owner.hWidthDirty = make(map[int]bool)
			}
			owner.hWidthDirty[first] = true
		}
	}
	changed, err := e.buf.applyOffsets(edits)
	if err != nil {
		return err
	}
	if e.Revision() != revision {
		e.acceptSemanticEdits(revision, changed)
		owner.hWidthRevision = e.Revision()
		owner.hWidthAllDirty = complete
	}
	return nil
}
