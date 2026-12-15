package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/tui/window"
)

const errandHeaderAction = "workspace-errand"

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

func (m *App) errandHeaderSegment() (shellheader.Segment, bool) {
	if m.ws == nil || m.ws.RootPath() == "" || m.ws.RootPath() == "." {
		return shellheader.Segment{}, false
	}
	glyphs := m.rootHost.Tokens().Glyphs()
	segment := shellheader.Segment{Text: " " + glyphs.Errand + " ", Short: glyphs.Errand, Role: ui.ColorAccent2,
		Action: errandHeaderAction, Priority: -1, Tooltip: "Workspace Errand"}
	if id := m.workspaceErrandAgent(); id != "" {
		activity := m.ws.AgentActivity(id)
		switch {
		case activity.Status.NeedsAction:
			segment.Role, segment.Tooltip = ui.ColorWarning, "Workspace Errand needs attention."
		case activity.Active:
			segment.Activity, segment.Tooltip = glyphs.ErrandWorking, "Workspace Errand is working."
		}
	}
	if segment.Activity == "" && m.errand.suggest.request != nil && m.visibleSuggestionEditor() {
		segment.Activity, segment.Tooltip = glyphs.ErrandWorking, "Errand is making a suggestion."
	}
	if a := m.errand.usage.selected; a != nil {
		segment.Tooltip += "\n" + a.name + ": " + a.detail
		if a.remaining >= 0 {
			segment.Ring = ui.ProgressRing{Known: true, Percent: a.remaining, Pictures: &m.images.pictures}
		}
	}
	return segment, true
}

func (m *App) openErrandMenu() tea.Cmd {
	anchor := m.headerActionRect(errandHeaderAction)
	if anchor.Empty() {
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
	open := m.openMenuFor(anchor, menu)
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
