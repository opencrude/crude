package viewmodel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/tui/largetext"
	"crude/tui/rendering"
	"crude/tui/screens/largeview"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/usertext"
	"crude/workspace/document"
)

// A text file larger than the editor's document limit opens in a "large:"
// tab: the live view over a document that reads the file a part at a time
// and saves it as a list of pieces (largetext). Markdown and Typst show
// rendered; other text shows as numbered source code. The tab
// edits, undoes, finds and saves like an editor tab, on a file of any
// size. One tab shows a file: opening it again selects that tab.

const largeTabPrefix = "large:"

func largeTabTitle(path string) string { return largeTabPrefix + path }

func isLargeTab(tab *window.Tab) bool {
	return tab != nil && tab.Resource.Kind == window.ResourceDocument &&
		strings.HasPrefix(tab.Title, largeTabPrefix)
}

// largeSyntax is how a large file reads, and the name of the lexer that
// colors it when it is source code.
func largeSyntax(path string) (largetext.Syntax, string) {
	switch catalog.Current().PreviewForPath(path) {
	case catalog.PreviewMarkdown:
		return largetext.Markdown, ""
	case catalog.PreviewTypst:
		return largetext.Typst, ""
	}
	if lexer := rendering.MatchLexer(path); lexer != nil {
		return largetext.Plain, lexer.Config().Name
	}
	return largetext.Plain, ""
}

// prepareLargeFile reads the first page of a file that the editor refused.
// It returns the page when the file is text, too large for the editor, and
// the core can read it in parts. A NUL byte in the first page marks a
// binary file, which keeps the editor's error.
func prepareLargeFile(ctx context.Context, ws any, root, path string, openErr error) (*coreprotocol.FileRange, bool, bool) {
	fault, ok := errors.AsType[*coreprotocol.Fault](openErr)
	if !ok || fault.Code != coreprotocol.FaultFileTooLarge {
		return nil, false, false
	}
	files, ok := ws.(shellport.LargeFiles)
	if !ok {
		return nil, false, false
	}
	external := false
	if cf, ok := ws.(shellport.ClientFiles); ok {
		external = !clientPathWithinRoot(cf.CanonicalClientPath(root), cf.CanonicalClientPath(path))
		path = cf.CanonicalClientPath(path)
	}
	first, err := files.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: path, External: external, Limit: largetext.PageSize})
	if err != nil || first.Total <= document.MaxBytes || bytes.IndexByte(first.Data, 0) >= 0 {
		return nil, false, false
	}
	return &first, external, true
}

func (p *panesFeature) largeView(id window.TabID) *largeview.Screen {
	if p.layout == nil {
		return nil
	}
	if view := p.layout.views[id]; view != nil {
		return view.large
	}
	return nil
}

// activeLargeView returns the screen of the focused large tab.
func (m *App) activeLargeView() *largeview.Screen {
	if m.Win == nil || !isLargeTab(m.Win.ActiveTab()) {
		return nil
	}
	return m.panes.largeView(m.Win.ActiveTab().ID)
}

// showPaneLarge selects the tab of a large file, or adds one in group that
// shows it from its first page. It reports whether a tab shows the file.
func (m *App) showPaneLarge(path string, group window.GroupID, activate bool, first *coreprotocol.FileRange, external bool) bool {
	if m.Win == nil || !m.Win.HasGroup(group) {
		return false
	}
	for _, tab := range m.Win.Tabs() {
		if isLargeTab(&tab) && tab.Resource.ID == path {
			if activate {
				m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
				m.unfocus()
				m.handleTabSwitch()
			}
			return true
		}
	}
	files, ok := m.ws.(largeview.Files)
	if first == nil || !ok {
		return false
	}
	tab := m.Win.AddTab(group, window.Resource{Kind: window.ResourceDocument, ID: path}, largeTabTitle(path), activate)
	if tab == nil {
		return false
	}
	tab.DisplayTitle = filepath.Base(path)
	syntax, lexer := largeSyntax(path)
	p := m.ensureMainPanes()
	bus := m.eventBus
	screen := largeview.New(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/large-%d", tab.ID)), files, *first, external, syntax, lexer, func(msg tea.Msg) {
		if bus != nil {
			bus.Send(msg)
		}
	})
	screen.Live().SetLinks(markdownLinks(path))
	p.views[tab.ID] = &mainPaneView{large: screen}
	if activate {
		m.unfocus()
		m.handleTabSwitch()
	}
	return true
}

// configureLarge sets up a large tab's screen for this frame.
func (m *App) configureLarge(g *mainPaneGroup, screen *largeview.Screen, path string, body ui.Rect) {
	screen.SetTokens(m.rootHost.Tokens())
	screen.Live().SetHeadings(m.editor.settings.MarkdownHeadingsOrDefault(), m.terminals.textSizing)
	screen.Live().SetPictures(m.livePictures(path))
	g.add(screen, body)
}

// applyLargeMsg gives a worker's result to the large tab that asked for it.
func (m *App) applyLargeMsg(msg largeview.Msg) tea.Cmd {
	if m.panes.layout == nil {
		return nil
	}
	for id, v := range m.panes.layout.views {
		if v.large == nil || v.large.ID() != msg.ID {
			continue
		}
		paint, action := v.large.Apply(msg)
		if paint {
			if m.rootHost != nil {
				m.rootHost.MarkComponentPaint(v.large.ID())
				m.rootHost.MarkComponentPaint(v.large.Live().ID())
			}
			m.forceFrame()
		}
		if action != nil && action.ID == largeview.SavedAction {
			return m.largeSaved(id, action.Payload)
		}
		return nil
	}
	return nil
}

// largeFilePending protects local edits that have no shared document or
// recovery copy. Iterate in tab order so the user always sees the same file.
func (m *App) largeFilePending() string {
	if m.Win != nil && m.panes.layout != nil {
		for _, tab := range m.Win.Tabs() {
			if v := m.panes.largeView(tab.ID); v != nil && (v.Dirty() || v.Doc().Saving()) {
				return m.largeName(tab.ID)
			}
		}
	}
	return ""
}

// largeSaved closes a tab that waited for its save, or tells the user why
// the save failed.
func (m *App) largeSaved(id window.TabID, payload any) tea.Cmd {
	err, _ := payload.(error)
	if err != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not save "+m.largeName(id), usertext.ReasonOr(err, "Check the file and try again")), usertext.Detail(err))
		delete(m.panes.largeCloseAfterSave, id)
		m.panes.abortTabClose()
		return nil
	}
	if m.panes.largeCloseAfterSave[id] {
		delete(m.panes.largeCloseAfterSave, id)
		m.closeLargeTab(id)
	}
	return nil
}

func (m *App) largeName(id window.TabID) string {
	if tab := m.Win.TabByID(id); tab != nil {
		return filepath.Base(tab.Resource.ID)
	}
	return "the file"
}

// applyLargePicture installs a picture in the large tab that asked for it.
func (m *App) applyLargePicture(msg markdownlive.PictureMsg) bool {
	if m.panes.layout == nil {
		return false
	}
	for _, v := range m.panes.layout.views {
		if v.large != nil && v.large.Live().Apply(msg) {
			if m.rootHost != nil {
				m.rootHost.MarkComponentPaint(v.large.Live().ID())
			}
			m.forceFrame()
			return true
		}
	}
	return false
}

// requestCloseLargeTab closes a large tab, and asks first when it has
// unsaved changes: Save closes the tab when the save ends.
func (m *App) requestCloseLargeTab(id window.TabID) tea.Cmd {
	screen := m.panes.largeView(id)
	if screen == nil || !screen.Dirty() {
		m.closeLargeTab(id)
		return nil
	}
	if screen.Doc().Saving() {
		m.panes.closeAfterLargeSave(id)
		return nil
	}
	name := m.largeName(id)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Close File", Question: "Save the changes to " + name + "?",
		Detail:   "Discard closes the file without the changes. Undo cannot restore them.",
		Severity: ui.ConfirmPromptWarning, Width: 66, FocusedIndex: 2,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Save", ActionID: ui.ConfirmActionSave}, {Label: "Discard", ActionID: ui.ConfirmActionDiscard}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	// Hold the remaining closes only in the pending decision. Esc or
	// closing the dialog cancels the batch without a second input path.
	batch := m.panes.tabClose
	m.panes.abortTabClose()
	m.openOneShotConfirm(largeCloseOverlay, frame, func(index int) tea.Cmd {
		if index == 2 {
			return nil
		}
		m.panes.tabClose = batch
		screen := m.panes.largeView(id)
		if screen == nil {
			return nil
		}
		switch index {
		case 0:
			m.panes.closeAfterLargeSave(id)
			screen.Save()
			switch {
			case !screen.Dirty():
				m.closeLargeTab(id)
			case !screen.Doc().Saving():
				// The save did not start; the tab shows why and stays open.
				delete(m.panes.largeCloseAfterSave, id)
				m.panes.abortTabClose()
			}
		case 1:
			m.closeLargeTab(id)
		}
		return nil
	})
	return nil
}

func (p *panesFeature) closeAfterLargeSave(id window.TabID) {
	if p.largeCloseAfterSave == nil {
		p.largeCloseAfterSave = make(map[window.TabID]bool)
	}
	p.largeCloseAfterSave[id] = true
}

const largeCloseOverlay ui.OverlayID = "large-file-close"

// releaseLargeTab stops the tab's workers and forgets its view.
func (m *App) releaseLargeTab(id window.TabID) {
	if m.panes.layout == nil {
		return
	}
	if v := m.panes.layout.views[id]; v != nil && v.large != nil {
		v.large.Close()
		delete(m.panes.layout.views, id)
	}
}

func (m *App) closeLargeTab(id window.TabID) {
	delete(m.panes.largeCloseAfterSave, id)
	m.releaseLargeTab(id)
	m.Win.CloseTabByID(id)
	m.handleTabSwitch()
	if m.Win.TabCount() == 0 && m.AgentView.VisibleCount() == 0 {
		m.openLauncher()
	}
	m.forceFrame()
	if batch := m.panes.tabClose; batch != nil && batch.waitingLarge == id {
		batch.waitingLarge = 0
		m.continuePendingTabClose()
	}
}

// largeHelpSegments are the footer hints of a focused large tab.
func largeHelpSegments() []ui.HintSegment { return largeview.HelpSegments() }
