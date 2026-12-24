package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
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

func (p *mainPaneLayout) notebookScreen(tab *window.Tab) *notebookview.Screen {
	m := p.app
	bus := m.eventBus
	var screen *notebookview.Screen
	screen = notebookview.New(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/notebook-%d", tab.ID)), func(msg tea.Msg) {
		if bus != nil {
			bus.SendContext(screen.Context(), msg)
		}
	})
	if _, ok := m.ws.(shellport.NotebookKernels); ok {
		screen.SetKernelActionHandler(func(action notebookview.KernelAction) { m.configureKernel(screen, action) })
	}
	screen.SetRestartHandler(func(runAll bool, restart func()) { m.confirmKernelRestart(screen, runAll, restart) })
	id := tab.ID
	screen.SetAskHandler(func() {
		if screen == m.activeNotebook() {
			m.runAskCrude(askAttach, false, "")
		}
	})
	screen.SetEditorClipboard(m.bindEditorClipboard)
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
	edit := document.MinimalEdit(old, text)
	if err := ed.ApplySourceEdits(ed.Revision(), []document.Edit{edit}); err != nil {
		ed.ReplaceDocument(text)
	}
}

// configureNotebook gives a notebook view its document and geometry. The
// editor text is copied only when its revision changed, so a large notebook
// costs nothing on an ordinary layout.
func (m *App) configureNotebook(g *mainPaneGroup, nb *notebookview.Screen, ed *editor.Editor, body ui.Rect) {
	nb.SetProjectPaths(m.fileLabels().Paths)
	nb.SetEditorSettings(m.editor.settings)
	m.syncNotebookDocument(g.view, ed)
	if ed != nil {
		nb.SetPictures(m.previewPictures(ed.FilePath()))
		nb.SetMarkdownPictures(m.documentPicturesFor(ed.FilePath(), false), m.editor.settings.MarkdownHeadingsOrDefault(), m.terminals.textSizing)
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

// notebookMenu binds the menu of a notebook to the tab that shows it.
func (m *App) notebookMenu(nb *notebookview.Screen, open func(deliver func(tea.Msg)) (*ui.ContextMenuState, bool)) (*ui.ContextMenuState, bool) {
	owner := m.paneOwner(m.Win.ActiveTab().ID, m.Win.ActiveGroup())
	menu, ok := open(func(command tea.Msg) {
		owner.action(m, func() {
			host := m.hostFor(nb.ID())
			if m.activeNotebook() != nb || host == nil {
				return
			}
			host.Focus(nb.ID())
			result := host.Deliver(nb.ID(), command)
			m.menus.command = tea.Batch(result.Cmd, m.handleHostAction(result.Action))
			m.afterNotebookInput(nb)
		})()
	})
	if ok && m.touchViewer() {
		dropMenuKeys(menu)
	}
	return menu, ok
}

// dropMenuKeys takes the keys out of a menu for a finger.
func dropMenuKeys(menu *ui.ContextMenuState) {
	if menu == nil {
		return
	}
	for _, section := range menu.Sections {
		for i := range section.Items {
			section.Items[i].Detail = ""
			dropMenuKeys(section.Items[i].Submenu)
		}
	}
}

// notebookMenuAt is the menu of a press on the cells of a notebook that a host
// shows.
func (m *App) notebookMenuAt(host *ui.Host, x, y int) (*ui.ContextMenuState, bool) {
	nb := m.activeNotebook()
	if nb == nil || host == nil || host.Component(nb.ID()) != ui.Component(nb) {
		return nil, false
	}
	r, _ := host.ScreenRect(nb.ID())
	if !r.Contains(x, y) {
		return nil, false
	}
	menu, ok := m.notebookMenu(nb, func(deliver func(tea.Msg)) (*ui.ContextMenuState, bool) { return nb.MenuAt(x-r.X, y-r.Y, deliver) })
	m.markNotebookChanged(nb)
	return menu, ok
}

// openNotebookMenu opens the menu at the notebook's Commands button.
func (m *App) openNotebookMenu(nb *notebookview.Screen) tea.Cmd {
	at, ok := m.screenRectOf(nb.ID())
	if !ok || m.activeNotebook() != nb {
		return nil
	}
	menu, _ := m.notebookMenu(nb, func(deliver func(tea.Msg)) (*ui.ContextMenuState, bool) { return nb.Menu(deliver), true })
	anchor := nb.MenuAnchor()
	anchor.X, anchor.Y = anchor.X+at.X, anchor.Y+at.Y
	return m.openMenuFor(anchor, menu)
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
	if m.findKey(msg) {
		return m, nil
	}
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil {
			switch match.ID {
			case "file.save":
				return m, m.requestActiveEditorSave(docsave.Manual)
			case "edit.undo", "edit.redo":
				// An open cell has its own history. Outside of one, the keys
				// go through the changes of the notebook.
				if nb.Mode() == "command" {
					cmd, _ := m.runEditorContextAction(match.ID)
					m.rootHost.MarkLayout()
					return m, cmd
				}
			case "ai.ask":
				return m, tea.Batch(m.askCrude(askAttach, false, "")...)
			case "markdown.cycle":
				m.toggleNotebookSource()
				return m, nil
			}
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

// notebookHints are the footer hints of a notebook tab.
func (m *App) notebookHints(nb *notebookview.Screen) []ui.HintSegment {
	if nb.Mode() == "edit" {
		return []ui.HintSegment{ui.ChordSeg(ui.FormatShortcut(ui.RunCellChord), "run"), ui.ChordSeg("Esc", "cells"), ui.ActionSeg("ai.ask"), ui.ActionSeg("file.save")}
	}
	return []ui.HintSegment{ui.ChordSeg("Enter", "edit"), ui.ChordSeg(ui.FormatShortcut(ui.RunCellChord), "run"), ui.ChordSeg("a/b", "add"), ui.ActionSeg("ai.ask"), ui.ActionSeg("markdown.cycle"), ui.ActionSeg("tabs.next")}
}

// syncNotebookDocument also runs before landing on a cell in a reopened tab.
func (m *App) syncNotebookDocument(view *mainPaneView, ed *editor.Editor) {
	nb := view.notebook
	if ed != nil {
		if revision := ed.Revision(); !nb.HasDocument() || revision != view.notebookRevision || nb.Path() != ed.FilePath() {
			view.notebookRevision = revision
			nb.SetDocument(ed.FilePath(), ed.Value(), revision)
			if ed.FilePath() != "" {
				if kernels, ok := m.ws.(shellport.NotebookKernels); ok {
					nb.SetKernels(kernels)
				}
			} else {
				nb.SetKernels(nil)
			}
		}
	}
}
