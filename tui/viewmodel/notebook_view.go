package viewmodel

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/tui/editor"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/sceneview"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/docsave"
	"crude/workspace/document"
)

// A Jupyter notebook (.ipynb) opens in an ordinary editor tab. The editor
// owns the file bytes, save, undo and file watching; notebookview shows the
// same bytes as cells, edits them by writing new text into the editor, and
// runs cells in a kernel that the workspace core owns. Alt+V switches the
// tab between the notebook and the JSON source.

// notebookFile reports a file that opens as a notebook.
func notebookFile(file string) bool {
	return catalog.Current().PreviewForPath(file) == catalog.PreviewNotebook
}

// notebookScreen creates the notebook view of an editor tab, or returns nil
// when the tab's file is not a notebook.
func (p *mainPaneLayout) notebookScreen(tab *window.Tab) *notebookview.Screen {
	m := p.app
	if !notebookFile(m.editorPathFromTabTitle(tab.Title)) {
		return nil
	}
	bus := m.eventBus
	screen := notebookview.New(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/notebook-%d", tab.ID)), func(msg tea.Msg) {
		if bus != nil {
			bus.Send(msg)
		}
	})
	if kernels, ok := m.ws.(shellport.NotebookKernels); ok {
		screen.SetKernels(kernels)
		screen.SetKernelActionHandler(func(action notebookview.KernelAction) { m.configureKernel(screen, action) })
	}
	id := tab.ID
	screen.SetChangeHandler(func(text string) { m.applyNotebookEdit(id, text) })
	m.configureNotebookGraphics(screen)
	return screen
}

// applyNotebookEdit writes the notebook view's new text into the tab's
// editor as one undoable change. The editor then owns saving it.
func (m *App) applyNotebookEdit(id window.TabID, text string) {
	ed := m.editorForTab(id)
	if ed == nil || m.panes.layout == nil {
		return
	}
	v := m.panes.layout.views[id]
	if v == nil || v.notebook == nil {
		return
	}
	writeNotebookText(ed, text)
	v.notebookRevision = ed.Revision()
	v.notebook.SetDocument(ed.FilePath(), text, v.notebookRevision)
	m.markNotebookChanged(v.notebook)
}

// writeNotebookText changes only the bytes that differ, so a key typed in a
// cell sends one small edit to the shared document, not the whole file. When
// the editor cannot take a range edit now, it replaces the whole text.
func writeNotebookText(ed *editor.Editor, text string) {
	old := ed.Value()
	if old == text {
		return
	}
	edit := notebookTextEdit(old, text)
	if err := ed.ApplySourceEdits(ed.Revision(), []document.Edit{edit}); err != nil {
		ed.ReplaceDocument(text)
	}
}

// notebookTextEdit returns the one edit that turns old into text: the bytes
// between their common prefix and common suffix. Both ends fall on UTF-8
// character starts.
func notebookTextEdit(old, text string) document.Edit {
	prefix := 0
	for prefix < len(old) && prefix < len(text) && old[prefix] == text[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < len(old) && !utf8.RuneStart(old[prefix]) {
		prefix--
	}
	suffix := 0
	for suffix < len(old)-prefix && suffix < len(text)-prefix && old[len(old)-1-suffix] == text[len(text)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(old[len(old)-suffix]) {
		suffix--
	}
	return document.Edit{Start: prefix, End: len(old) - suffix, Text: text[prefix : len(text)-suffix]}
}

// configureNotebook gives a notebook view its document and geometry. The
// editor text is copied only when its revision changed, so a large notebook
// costs nothing on an ordinary layout.
func (m *App) configureNotebook(g *mainPaneGroup, nb *notebookview.Screen, ed *editor.Editor, body ui.Rect) {
	if ed != nil {
		if revision := ed.Revision(); revision != g.view.notebookRevision || nb.Path() != ed.FilePath() {
			g.view.notebookRevision = revision
			nb.SetDocument(ed.FilePath(), ed.Value(), revision)
		}
		nb.SetPictures(m.previewPictures(ed.FilePath()))
	}
	nb.SetTokens(m.rootHost.Tokens())
	g.add(nb, body)
}

// configureNotebookGraphics gives a notebook view the terminal's image
// protocol and cell size, for its pictures and 3D figures.
func (m *App) configureNotebookGraphics(nb *notebookview.Screen) bool {
	graphics := m.terminalGraphics()
	return nb.SetImageGraphics(graphics.Protocol, graphics.CellWidth, graphics.CellHeight)
}

// activeNotebook returns the notebook view of the focused editor tab when it
// shows the notebook, not the JSON source.
func (m *App) activeNotebook() *notebookview.Screen {
	if m.panes.layout == nil || m.Win == nil {
		return nil
	}
	tab := m.Win.ActiveTab()
	if tab == nil || !m.isEditorTabTitle(tab.Title) {
		return nil
	}
	if v := m.panes.layout.views[tab.ID]; v != nil && !v.notebookSource {
		return v.notebook
	}
	return nil
}

// notebookOwnsKeys reports a focused notebook tab that shows its cells. Its
// keys go to the notebook; the hidden editor receives no edits.
func (m *App) notebookOwnsKeys() bool {
	return m.activeNotebook() != nil
}

// toggleNotebookSource switches the focused notebook tab between its cells
// and its JSON source. It reports false when the tab is not a notebook.
func (m *App) toggleNotebookSource() bool {
	if m.panes.layout == nil || m.Win == nil {
		return false
	}
	tab := m.Win.ActiveTab()
	if tab == nil {
		return false
	}
	v := m.panes.layout.views[tab.ID]
	if v == nil || v.notebook == nil {
		return false
	}
	v.notebookSource = !v.notebookSource
	m.markdownModeChanged()
	return true
}

// dispatchNotebookKey handles a key while a notebook tab shows its cells.
// Save and the view switch keep their editor bindings; every other key goes
// to the notebook, which runs Jupyter's command and edit modes.
func (m *App) dispatchNotebookKey(nb *notebookview.Screen, msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.actionRegistry != nil && nb.Mode() != "edit" {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil {
			switch match.ID {
			case "file.save":
				return m, m.requestActiveEditorSave(docsave.Manual)
			case "markdown.cycle":
				m.toggleNotebookSource()
				return m, nil
			}
		}
	} else if m.actionRegistry != nil {
		// While a cell is edited, only Save leaves the notebook: every other
		// chord edits the cell text.
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil && match.ID == "file.save" {
			return m, m.requestActiveEditorSave(docsave.Manual)
		}
	}
	host := m.mainHost()
	if !notebookOwnsFocus(nb, host.Focused()) {
		host.Focus(nb.ID())
	}
	result := host.Handle(msg)
	m.afterNotebookInput(nb)
	return m, tea.Batch(result.Cmd, m.handleHostAction(result.Action))
}

// notebookOwnsFocus reports focus on the notebook or on one of its parts:
// a toolbar button or an embedded 3D figure.
func notebookOwnsFocus(nb *notebookview.Screen, focused ui.ComponentID) bool {
	return focused == nb.ID() || strings.HasPrefix(string(focused), string(nb.ID())+"/")
}

// afterNotebookInput lays the notebook out again when its rows changed.
func (m *App) afterNotebookInput(nb *notebookview.Screen) {
	m.markNotebookChanged(nb)
}

// markNotebookChanged repaints a notebook, and lays it out again when its
// rows changed, in the host that mounts it.
func (m *App) markNotebookChanged(nb *notebookview.Screen) {
	if nb.NeedsLayout() {
		if m.rootHost != nil {
			m.rootHost.MarkLayout()
		}
		if m.panes.layout != nil {
			for _, pane := range m.panes.layout.windows {
				pane.fw.MarkContentDirty()
			}
		}
	}
	if m.panes.layout != nil {
		m.markScenePaint(nb.ID())
	}
	m.forceFrame()
}

// applyNotebookMessage gives a notebook worker result to the screen that
// asked for it. A result of a closed tab finds no owner and is dropped.
func (m *App) applyNotebookMessage(msg tea.Msg) {
	if m.panes.layout == nil {
		return
	}
	for _, v := range m.panes.layout.views {
		if v.notebook != nil && v.notebook.Apply(msg) {
			m.markNotebookChanged(v.notebook)
			return
		}
	}
}

// applyNotebookFrame gives a 3D figure frame to the notebook that shows the
// figure. It reports false when no notebook owns the frame.
func (m *App) applyNotebookFrame(msg sceneview.FrameMsg) bool {
	if m.panes.layout == nil {
		return false
	}
	for _, v := range m.panes.layout.views {
		if v.notebook != nil && v.notebook.Apply(msg) {
			m.markNotebookChanged(v.notebook)
			return true
		}
	}
	return false
}

// followNotebookType keeps a file's tabs in step with its file type after it
// gets a new name: a file saved as .ipynb shows its cells, and a notebook
// renamed to another type shows its text.
func (m *App) followNotebookType(path string) bool {
	p := m.panes.layout
	if p == nil {
		return false
	}
	notebook := notebookFile(path)
	changed := false
	for _, view := range m.documentViews(path) {
		tab, v := m.Win.TabByID(view.Tab), p.views[view.Tab]
		if tab == nil || v == nil || v.editor == nil {
			continue
		}
		if v.notebook != nil && !notebook {
			v.notebook.Close()
			v.notebook, v.notebookSource, v.notebookRevision = nil, false, 0
			changed = true
		}
		if notebook && v.notebook == nil {
			v.notebook = p.notebookScreen(tab)
			changed = true
		}
	}
	return changed
}

// notebookHints are the footer hints of a notebook tab.
func (m *App) notebookHints(nb *notebookview.Screen) []ui.HintSegment {
	if nb.Mode() == "edit" {
		return []ui.HintSegment{ui.ChordSeg(ui.FormatShortcut(ui.RunCellChord), "run"), ui.ChordSeg("Esc", "cells"), ui.ActionSeg("file.save")}
	}
	return []ui.HintSegment{ui.ChordSeg("Enter", "edit"), ui.ChordSeg(ui.FormatShortcut(ui.RunCellChord), "run"), ui.ChordSeg("a/b", "add"), ui.ActionSeg("markdown.cycle"), ui.ActionSeg("tabs.next")}
}
