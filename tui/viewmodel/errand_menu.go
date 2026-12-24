package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	"crude/tui/ui"
	"crude/tui/window"
)

// visibleSuggestionEditor reads the same placements and source rectangles
// that paint the shell. A retained editor behind another selected tab, a
// compacted split, or a preview with no editable source does not qualify.
func (m *App) visibleSuggestionEditor() bool {
	p := m.panes.layout
	if p == nil || m.Win == nil {
		return false
	}
	viewport := ui.Rect{W: m.width, H: m.height}.ToSurfaceRect()
	visible := func(id window.GroupID) bool {
		tab, g := m.Win.GroupActiveTab(id), p.groups[id]
		if tab == nil || g == nil || g.view == nil || p.views[tab.ID] != g.view ||
			g.view.editor == nil || g.editor.ToSurfaceRect().Intersect(viewport).Empty() {
			return false
		}
		ed := g.view.editor.SyntaxEditor()
		return ed != nil && ed.IsOpen() && !ed.ReadOnly()
	}
	for id := range p.placements {
		if visible(id) {
			return true
		}
	}
	for id, pw := range p.windows {
		if pw.fw.Visible() && visible(id) {
			return true
		}
	}
	return false
}

func (m *App) errandStyle() (ui.SpanStyle, bool) {
	if m.ws == nil || m.ws.RootPath() == "" || m.ws.RootPath() == "." {
		return ui.SpanStyle{}, false
	}
	glyphs := m.rootHost.Tokens().Glyphs()
	segment := ui.SpanStyle{Ink: ui.ColorAccent2, Tooltip: "Workspace Errand"}
	if id := m.workspaceErrandAgent(); id != "" {
		activity := m.ws.AgentActivity(id)
		switch {
		case activity.Status.NeedsAction:
			segment.Ink, segment.Tooltip = ui.ColorWarning, "Workspace Errand needs attention."
		case activity.Active:
			segment.ActivityText, segment.Tooltip = " "+glyphs.ErrandWorking+" ", "Workspace Errand is working."
		}
	}
	if segment.ActivityText == "" && m.errand.suggest.request != nil && m.visibleSuggestionEditor() {
		segment.ActivityText, segment.Tooltip = " "+glyphs.ErrandWorking+" ", "Errand is making a suggestion."
	}
	if a := m.errand.usage.selected; a != nil {
		segment.Tooltip += "\n" + a.name + ": " + a.detail
		if a.remaining >= 0 {
			segment.Ring = ui.ProgressRing{Known: true, Percent: a.remaining, Pictures: &m.images.pictures}
		}
	}
	return segment, true
}

func (m *App) errandRect() ui.Rect {
	if m.activity.bar == nil || m.compactShell() {
		return ui.Rect{}
	}
	rail, ok := m.screenRectOf(activitybar.ScreenID)
	if !ok {
		return ui.Rect{}
	}
	r := m.activity.bar.ErrandBounds()
	if r.Empty() {
		return ui.Rect{}
	}
	r.X += rail.X
	r.Y += rail.Y
	return r
}

func (m *App) openErrandMenu() tea.Cmd {
	if _, ok := m.errandStyle(); !ok {
		return nil
	}
	withEditor := m.visibleSuggestionEditor()
	menu := &ui.ContextMenuState{Title: "Errand", Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{{
		Label: "Open workspace Errand", Action: func() { m.runDetachedAsyncCmd(m.openWorkspaceErrand()) },
	}}}}}
	m.loadHeaderUsage()
	if len(m.errand.usage.accounts) > 0 {
		menu.Sections = append(menu.Sections, m.usageSection())
	}
	if withEditor {
		menu.Sections = append(menu.Sections, m.suggestionMenuSections()...)
	}
	if m.phoneChrome() && len(menu.Sections) == 1 {
		return m.openWorkspaceErrand() // a sheet with one row is only one more tap
	}
	open := m.openContextMenuPlaced(menu, func(w, h int) (int, int) {
		// Grow up beside the rail. Never cover Settings, even for a short menu.
		x, bottom := m.frameLeftCol(), m.height-m.chromeBottomRows()
		if band := m.errandRect(); !band.Empty() {
			x, bottom = band.X+band.W+1, band.Y+band.H
		}
		return m.clampShellPopupPosition(x, bottom-h, w, h)
	})
	if m.LastContextMenu == menu {
		m.errand.menu = menu
		m.errand.menuHasEditor = withEditor
		menu.OnClose = func() { m.errand.menu = nil }
		open = tea.Batch(open, m.readHeaderUsage(time.Now()))
	}
	if withEditor {
		return tea.Batch(open, m.refreshSuggestionStatus())
	}
	return open
}

func (m *App) reconcileErrandMenu() {
	if m.errand.menu != nil && m.LastContextMenu == m.errand.menu && m.errand.menuHasEditor != m.visibleSuggestionEditor() {
		m.closeContextMenu()
	}
}
