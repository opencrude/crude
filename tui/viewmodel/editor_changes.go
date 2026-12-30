package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"

	"crude/text/textdiff"
	"crude/tui/editor"
	"crude/tui/screens/editorchanges"
	"crude/tui/ui"
	"crude/tui/wm"
)

const editorChangesOverlay ui.OverlayID = "editor-changes"

type editorChangesView struct {
	source   *editor.Editor
	revision uint64
	index    int
	screen   *editorchanges.Screen
	hunks    []textdiff.Hunk
}

func (m *App) inspectEditorChange(ed *editor.Editor, line int) {
	if ed == nil || m.overlayHost == nil {
		return
	}
	_, index, ok := ed.GitHunkAtLine(line)
	if !ok {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("No current change at this line")
		}
		return
	}
	m.openEditorChanges(ed, ed.GitHunks(), index, "HEAD")
}

func (m *App) openEditorChanges(ed *editor.Editor, hunks []textdiff.Hunk, index int, baseline string) {
	hunk := hunks[index]
	m.overlayHost.Close(editorChangesOverlay)
	screen := editorchanges.New(ui.NewTokenSet(m.Theme), filepath.Base(ed.FilePath()), hunk)
	m.editor.changes = &editorChangesView{source: ed, revision: ed.Revision(), index: index, screen: screen, hunks: append([]textdiff.Hunk(nil), hunks...)}
	w, h := fitFloatingSize(m.width, m.height, 100, min(24, max(9, len(hunk.OldLines)+len(hunk.NewLines)+6)), 40, 9)
	title := fmt.Sprintf("Changes vs %s: %s", baseline, filepath.Base(ed.FilePath()))
	frame := ui.NewWindowFrameWidget(m.Theme, "editor-changes/frame", m.windowRole(), title, screen, nil, true, w, h)
	frame.Focus(editorchanges.DocumentID)
	win := wm.NewFloatingWindow(string(editorChangesOverlay), title, frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithClosable(true), wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute))
	win.SetPosition(m.editorChangesPosition(ed, hunk, w, h))
	m.overlayHost.Open(editorChangesOverlay, win, ui.DefaultOverlayPolicy(), func() { m.editor.changes = nil })
}

// editorChangesPosition puts the window below the changed lines, or above them
// when there is no room, so the new text and the old one are together.
func (m *App) editorChangesPosition(ed *editor.Editor, hunk textdiff.Hunk, w, h int) (int, int) {
	insets := m.frameInsets()
	left, right := insets.Left, m.width-insets.Right-w
	top, bottom := insets.Top, m.height-insets.Bottom-h
	rect, ok := m.screenRectOf(m.editor.screen.ID())
	if !ok || m.phoneChrome() {
		return max(0, (m.width-w)/2), max(0, (m.height-h)/2)
	}
	x := max(left, min(rect.X+ed.GutterWidth(), right))
	last := min(hunk.NewStart+max(0, len(hunk.NewLines)-1), ed.LineCount()-1)
	if _, y, visible := ed.PositionScreenPosition(editor.Position{Line: last}, rect.X, rect.Y); visible && y+1 <= bottom {
		return x, y + 1
	}
	if _, y, visible := ed.PositionScreenPosition(editor.Position{Line: min(hunk.NewStart, ed.LineCount()-1)}, rect.X, rect.Y); visible && y-h >= top {
		return x, y - h
	}
	return x, max(top, bottom)
}

// currentEditorChange is the change on show while its text is still the one
// that the window compared.
func (m *App) currentEditorChange(target *editorchanges.Screen) (*editorChangesView, bool) {
	view := m.editor.changes
	if view == nil || view.screen != target || len(view.hunks) == 0 || !view.source.IsOpen() || view.source.Revision() != view.revision {
		return nil, false
	}
	return view, true
}

// revertEditorChange puts the committed lines back in the editor. Undo takes
// it back, so there is no question before it.
func (m *App) revertEditorChange(target *editorchanges.Screen) {
	view, ok := m.currentEditorChange(target)
	if !ok {
		m.overlayHost.Close(editorChangesOverlay)
		return
	}
	m.revertEditorHunk(view.source, view.hunks[view.index])
	m.overlayHost.Close(editorChangesOverlay)
}

func (m *App) revertEditorHunk(ed *editor.Editor, hunk textdiff.Hunk) {
	if err := ed.RevertChange(ed.Revision(), hunk); err != nil && m.Feedback != nil {
		m.Feedback.NotifyFailure("Could not roll back the change", err)
	}
}

func (m *App) copyEditorChange(target *editorchanges.Screen) {
	if view, ok := m.currentEditorChange(target); ok {
		m.copyToClipboard(strings.Join(view.hunks[view.index].OldLines, ""))
	}
}

func (m *App) navigateEditorChanges(msg editorchanges.NavigateMsg) {
	view := m.editor.changes
	if view == nil || view.screen != msg.Target || !view.source.IsOpen() || view.source.Revision() != view.revision {
		return
	}
	hunks := view.hunks
	if len(hunks) == 0 {
		m.overlayHost.Close(editorChangesOverlay)
		return
	}
	view.index = (view.index + msg.Delta + len(hunks)) % len(hunks)
	view.screen.SetHunk(hunks[view.index])
	if win := m.overlayHost.Window(editorChangesOverlay); win != nil {
		win.MarkContentDirty()
	}
}

func (m *App) jumpEditorChange(direction int) {
	ed := m.EditorState.Editor
	if ed == nil {
		return
	}
	line, ok := ed.NextChange(ed.CursorLine(), direction)
	if !ok {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("No current changes")
		}
		return
	}
	ed.SetCursorPosition(line, 0)
	ed.ScrollToCursor()
	if m.Feedback != nil {
		m.Feedback.NotifyInfo(fmt.Sprintf("Change at line %d (vs HEAD)", line+1))
	}
}
