package viewmodel

import (
	"context"
	"fmt"
	"path"
	"strings"

	"crude/workspace/docsave"

	tea "charm.land/bubbletea/v2"

	"crude/insight/catalog"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/tui/window"
)

// A Markdown, Typst or SVG file opens in an ordinary editor tab with viewer
// controls: Preview, Side by side or Source. The editor owns the text, save,
// undo and language features. A Markdown or Typst file's preview is the live
// view (markdownlive): the rendered document, edited in place, with the caret
// and the text shared with the editor. An SVG's preview is drawn off the UI
// goroutine by the image pipeline that draws every picture. The mode is per
// tab; new tabs take the Editor › Markdown, Typst and SVG files setting.

// previewKind maps the catalog's file preview to the tab's renderer.
func previewKind(format catalog.Preview) (markdownview.Kind, bool) {
	switch format {
	case catalog.PreviewSVG:
		return markdownview.SVG, true
	case catalog.PreviewMarkdown:
		return markdownview.Markdown, true
	case catalog.PreviewTypst:
		return markdownview.Typst, true
	default:
		return 0, false
	}
}

// markdownLinks resolves a document's relative links against its folder.
func markdownLinks(file string) rendering.MarkdownLinks {
	self := strings.ReplaceAll(file, `\`, "/")
	return rendering.MarkdownLinks{Base: path.Dir(self), Self: self}
}

// markdownScreen creates the rendered view of an editor tab for a Markdown
// or SVG file, or returns nil. writing marks text the user is writing: a tab
// that just became such a file. It and a file that does not exist yet keep
// an SVG's source on screen, so a Preview setting shows side by side. A
// Markdown file's live view is editable, so it keeps the setting.
func (p *mainPaneLayout) markdownScreen(tab *window.Tab, kind markdownview.Kind, writing bool) *markdownview.Screen {
	m := p.app
	file := m.editorPathFromTabTitle(tab.Title)
	mode := markdownview.Preview
	if m.ws != nil {
		mode = markdownview.ModeFromSetting(m.ws.LoadAppSettings().Editor)
	}
	if ed := m.editorForTab(tab.ID); ed != nil && !ed.FileExists() {
		writing = true
	}
	switch {
	case planFilePath(file):
		// A proposed plan opens to be reviewed: its comments and review bar
		// belong to the source. The strip still shows its preview.
		mode = markdownview.Source
	case writing && mode == markdownview.Preview && kind == markdownview.SVG:
		// An SVG preview alone ignores typing; keys would be lost. The live
		// Markdown view takes typing itself.
		mode = markdownview.Split
	}
	screen := markdownview.New(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/markdown-%d", tab.ID)), kind, mode, m.documentDelivery())
	if reader := screen.Preview(); reader != nil {
		reader.SetClipboardCopy(m.clipboardCopyCommand)
	}
	return screen
}

// Ordinary and paged documents use the same picture workers. A replaced
// drawing generation must release a worker already waiting for Update.
func (m *App) documentDelivery() func(tea.Msg) {
	bus := m.eventBus
	return func(msg tea.Msg) {
		if bus == nil {
			return
		}
		if result, ok := msg.(interface{ Context() context.Context }); ok {
			bus.SendContext(result.Context(), msg)
		} else {
			bus.Send(msg)
		}
	}
}

// followFileType keeps the views of a file's tabs in step with its file type
// after it gets a new name: its first Save or a rename. The tabs show what a
// fresh open would show, without closing them. A rename between two Markdown
// names keeps the view the user chose. Called after the tabs are re-keyed.
func (m *App) followFileType(path string, ed *editor.Editor) {
	if m.ws == nil {
		return
	}
	if lsp := m.ws.LSPMgr(); lsp != nil {
		// Problems found under the old name do not describe this file.
		facts, _ := lsp.FileDiagnostics(path)
		ed.SetDiagnosticsVisible(lsp.ShowDiagnosticsInEditor())
		ed.SetDiagnostics(facts)
	}
	m.followDocumentPreview(ed)
}

func (m *App) followDocumentPreview(ed *editor.Editor) {
	p := m.panes.layout
	if p == nil {
		return
	}
	changed := false
	for _, view := range m.documentViews(editorDocumentKey(ed)) {
		if v := p.views[view.Tab]; v != nil && v.editor != nil {
			if p.syncDocumentPreview(m.Win.TabByID(view.Tab), v, view.Editor, true) {
				changed = true
			}
		}
	}
	if changed {
		m.markdownModeChanged()
	}
}

// A viewer belongs to a tab, not a filename. Preserve its mode, worker and
// scroll position when a rename or a settings refresh keeps the same format.
func (p *mainPaneLayout) syncDocumentPreview(tab *window.Tab, v *mainPaneView, ed *editor.Editor, writing bool) bool {
	if ed == nil || tab == nil {
		return false
	}
	format := ed.DocumentPreview()
	kind, rendered := previewKind(format)
	notebook := format == catalog.PreviewNotebook
	changed := false
	if v.markdown != nil && (!rendered || v.markdown.Kind() != kind) {
		v.markdown.Close()
		v.markdown = nil
		changed = true
	}
	if v.notebook != nil && !notebook {
		v.notebook.Close()
		v.notebook, v.notebookSource, v.notebookRevision = nil, false, 0
		changed = true
	}
	if rendered && v.markdown == nil {
		v.markdown = p.markdownScreen(tab, kind, writing || ed.FilePath() == "")
		changed = true
	}
	if notebook && v.notebook == nil {
		v.notebook = p.notebookScreen(tab)
		changed = true
	}
	return changed
}

// closeRenderingViews stops the render workers of Markdown previews and 3D
// model tabs when the workspace or the shell closes.
func (p *panesFeature) closeRenderingViews() {
	if p.layout != nil {
		for _, view := range p.layout.views {
			if view.large != nil {
				view.large.Close()
			}
			if view.markdown != nil {
				view.markdown.Close()
			}
			if view.scene != nil {
				view.scene.Close()
			}
			if view.pdf != nil {
				view.pdf.Close()
			}
			if view.notebook != nil {
				view.notebook.Close()
			}
		}
	}
}

// configureMarkdown publishes a Markdown tab's geometry inside body and
// returns the editor's area, empty when the editor is not on screen.
func (m *App) configureMarkdown(g *mainPaneGroup, md *markdownview.Screen, ed *editor.Editor, body ui.Rect) {
	var links rendering.MarkdownLinks
	if ed != nil {
		links = markdownLinks(ed.FilePath())
		links.Project = m.fileLabels().Paths
	}
	md.Bind(g.view.editor, ed, links)
	if ed != nil {
		if md.Live() != nil {
			md.Live().FollowSource(md.Mode() == markdownview.Split && m.mainHost().Focused() != md.Live().ID())
			md.Live().SetHeadings(m.editor.settings.MarkdownHeadingsOrDefault(), m.terminals.textSizing)
			md.SetLivePictures(m.livePictures(ed.FilePath()))
		} else {
			md.SetPictures(m.previewPictures(ed.FilePath()))
		}
	}
	md.SetTokens(m.rootHost.Tokens())
	host := m.paneWindowHost(g.id) // a floating pane has its own host
	if host == nil {
		host = m.rootHost
	}
	md.Arrange(host.LayoutContext(), body)
	g.add(md, body)
	if source := md.SourceRect(); !source.Empty() {
		g.editor = g.screen(source)
	}
	md.Configure(m.mainViewResizeActive())
	if viewer := md.Viewer(); viewer != nil {
		m.configureImageGraphics(viewer)
	}
}

// applyMarkdownRendered installs a finished rendering in the tab that asked
// for it. A closed tab's rendering finds no owner and is dropped.
func (m *App) applyMarkdownRendered(msg markdownview.RenderedMsg) {
	if m.panes.layout == nil {
		return
	}
	for _, v := range m.panes.layout.views {
		if v.markdown != nil && v.markdown.Apply(msg) {
			if m.rootHost != nil {
				if v.markdown.Kind() == markdownview.SVG {
					m.rootHost.MarkLayout()
				}
				m.rootHost.MarkComponentPaint(v.markdown.ID())
			}
			m.forceFrame()
			return
		}
	}
}

// applyLivePicture installs a picture in the live Markdown view that asked
// for it. A closed tab's picture finds no owner and is dropped.
func (m *App) applyLivePicture(msg markdownlive.PictureMsg) {
	if m.panes.layout == nil {
		return
	}
	for _, v := range m.panes.layout.views {
		if v.large != nil && v.large.Live().Apply(msg) {
			m.markScenePaint(v.large.Live().ID())
			return
		}
		if v.markdown != nil && v.markdown.ApplyPicture(msg) {
			m.markScenePaint(v.markdown.Live().ID())
			return
		}
	}
}

// activeMarkdown returns the Markdown screen of the focused editor tab.
func (m *App) activeMarkdown() *markdownview.Screen {
	if m.panes.layout == nil || m.Win == nil || m.EditorState == nil || m.EditorState.Editor == nil {
		return nil
	}
	tab := m.Win.ActiveTab()
	if tab == nil || !m.isEditorTabTitle(tab.Title) {
		return nil
	}
	if v := m.panes.layout.views[tab.ID]; v != nil {
		return v.markdown
	}
	return nil
}

// activeLive returns the live view of the focused Markdown tab when it has
// the keyboard.
func (m *App) activeLive() *markdownlive.View {
	md := m.activeMarkdown()
	if md == nil || !md.LiveOwnsKeys(m.mainHost().Focused()) {
		return nil
	}
	return md.Live()
}

// markdownPreviewOwnsKeys reports a focused Markdown tab that shows only its
// rendered document. Its keys scroll, find and copy in the document; the
// hidden editor receives no edits.
func (m *App) markdownPreviewOwnsKeys() bool {
	md := m.activeMarkdown()
	return md != nil && md.PreviewOwnsKeys()
}

// setMarkdownMode switches the focused Markdown tab. It reports false when
// the focused tab is not a Markdown file.
func (m *App) setMarkdownMode(mode markdownview.Mode) bool {
	md := m.activeMarkdown()
	if md == nil {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Open a Markdown, Typst or SVG file to change how it shows.")
		}
		return false
	}
	md.SetMode(mode)
	m.markdownModeChanged()
	return true
}

func (m *App) markdownModeChanged() {
	m.syncRootFocus()
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	m.forceFrame()
}

// handleMarkdownCommand runs the Markdown view commands from the palette and
// the editor's key bindings.
func (m *App) handleMarkdownCommand(id string) bool {
	switch id {
	case "markdown.preview":
		m.setMarkdownMode(markdownview.Preview)
	case "markdown.split":
		m.setMarkdownMode(markdownview.Split)
	case "markdown.source":
		m.setMarkdownMode(markdownview.Source)
	case "markdown.cycle":
		if m.toggleNotebookSource() {
			return true
		}
		if md := m.activeMarkdown(); md != nil {
			m.setMarkdownMode(md.Mode().Next())
		}
	default:
		return false
	}
	return true
}

// dispatchMarkdownPreviewKey handles a key while the rendered document is the
// only view of its file. Save, find, Go to Line and the view commands keep
// working; keys that would edit the hidden buffer do nothing.
func (m *App) dispatchMarkdownPreviewKey(md *markdownview.Screen, msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	preview := md.Preview()
	if ui.IsCopyChord(ui.EditorClipboardKey(msg)) {
		// The focused Preview selection is handled before editor dispatch.
		return m, nil
	}
	if shellchat.IsSelectAllKey(msg) {
		// Select all selects the rendered document, not the hidden source.
		preview.SelectAll()
		m.forceFrame()
		return m, nil
	}
	if m.findKey(msg) {
		return m, nil
	}
	if m.actionRegistry != nil {
		if match := m.actionRegistry.MatchContext("editor", msg); match != nil {
			switch match.ID {
			case "file.save":
				return m, m.requestActiveEditorSave(docsave.Manual)
			case "edit.gotoLine":
				m.openGoToLine()
				return m, nil
			case "markdown.cycle":
				m.handleMarkdownCommand(string(match.ID))
				return m, nil
			}
			return m, nil
		}
	}
	if msg.Code == tea.KeyEsc && preview.HasActiveSelection() {
		preview.ClearSelection()
		m.forceFrame()
		return m, nil
	}
	host := m.mainHost()
	if msg.Code == tea.KeyTab && msg.Mod&^tea.ModShift == 0 {
		host.Focus(md.NextPreviewFocus(host.Focused(), msg.Mod.Contains(tea.ModShift)))
		return m, nil
	}
	if !md.ToolbarOwnsFocus(host.Focused()) {
		host.Focus(md.PreviewFocus())
	}
	result := host.Handle(msg)
	return m, tea.Batch(result.Cmd, m.handleHostAction(result.Action))
}

// openPreviewFind searches the rendered document with the same find window
// the editor and the chat use.
// mainScreenRect converts a rect in the focused group's coordinates to the
// screen.
func (m *App) mainScreenRect(r ui.Rect) ui.Rect {
	if m.panes.layout == nil || m.Win == nil {
		return r
	}
	if g := m.panes.layout.groups[m.Win.ActiveGroup()]; g != nil {
		return g.screen(r)
	}
	return r
}
