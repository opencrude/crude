package viewmodel

import (
	"fmt"
	"path/filepath"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/tui/window"
)

// dragGhost describes the drag in progress for the pointer ghost. It is
// derived each frame from the gesture owners (the file tree press, the tab
// strip) and the proposed pane drop, so a finished or cancelled drag never
// leaves a ghost behind.
func (m *App) dragGhost() ui.DragGhost {
	if m.viewer.offerGhost.Active() {
		return m.viewer.offerGhost
	}
	if state, ok := m.tree.screen.DragState(); ok {
		return m.treeDragGhost(state)
	}
	p := m.panes.layout
	if p == nil {
		return ui.DragGhost{}
	}
	for _, g := range p.groups {
		item, ok := g.tabs.TabsControl().DraggedItem()
		if !ok {
			continue
		}
		ghost := ui.DragGhost{Label: item.Label, X: p.dragAt[0], Y: p.dragAt[1]}
		ghost.Icon, ghost.IconColor = item.Icon, item.IconColor
		switch d := p.drop; {
		case p.drag != nil && p.drag.window:
			ghost.Intent = m.windowIntent(p.drag.owner.tab, "")
		case d == nil:
			ghost.Intent, ghost.Blocked = "Drop on a pane", true
		case d.edge == "":
			ghost.Intent = "Move tab here"
		case d.scope != "":
			ghost.Intent = "Split " + d.edge + " · " + d.scope
		default:
			ghost.Intent = "Split " + d.edge
		}
		return ghost
	}
	return ui.DragGhost{}
}

// tabIcon gives a file tab (text or image) the icon the file tree and Find in
// Files show for that file, and gives each Settings page its own icon.
func (m *App) tabIcon(tab window.Tab) (string, cell.Color) {
	if m.rootHost == nil {
		return "", cell.NoColor
	}
	switch tab.Resource.Kind {
	case window.ResourceDocument:
		return m.rootHost.Tokens().FileIcon(tab.Resource.ID)
	case window.ResourceSettings:
		return settingsui.Page(tab.Resource.ID).Icon(panelchrome.NerdFont(m.Theme)), m.rootHost.Tokens().Color(ui.ColorMuted)
	case window.ResourceGitReview:
		// The tab has the name of a file or commit; the icon says that it
		// shows changes (nf-cod-git_compare, nf-cod-git_commit).
		icon := ui.ActionIcon{Text: "±", Nerd: "\ueafd"}
		if view := m.git.reviews[tab.ID]; view != nil && view.commit != "" {
			icon = ui.ActionIcon{Text: "#", Nerd: ui.CommitIcon.Nerd}
		}
		tokens := m.rootHost.Tokens()
		return icon.ForFont(tokens.NerdFont()), tokens.Color(ui.ColorMuted)
	case window.ResourcePanel:
		if id, ok := terminalIDFromPanel(tab.Resource.ID); ok && m.terminals.screens[id] != nil {
			return m.terminals.screens[id].TabIcon(m.rootHost.Tokens())
		}
	}
	return "", cell.NoColor
}

func (m *App) treeDragGhost(state shelltree.TreeDrop) ui.DragGhost {
	icon := m.tree.screen.DragIcon()
	ghost := ui.DragGhost{
		Inline: true, Icon: icon.Icon, IconColor: rendering.ThemeColorToCell(icon.Color),
		Label: filepath.Base(state.Source), X: state.X, Y: state.Y,
	}
	if len(state.Entries) > 1 {
		ghost.Label = fmt.Sprintf("%d files", len(state.Entries))
		if len(state.Files) < len(state.Entries) {
			ghost.Label = fmt.Sprintf("%d items", len(state.Entries)) // a folder is among them
		}
		ghost.Icon = ""
	}
	files := state.Files
	switch {
	case len(files) > 0 && !state.InTree && m.windowDropAt(state.X, state.Y):
		ghost.Intent = m.windowIntent(0, files[0])
	case state.InTree && state.TargetDir != "":
		folder := m.treeRel(state.TargetDir)
		if state.TargetDir == m.Tree.Model.RootPath() {
			folder = "the workspace root"
		}
		ghost.Intent = "Move to " + folder
	case state.InTree:
		ghost.Blocked = true
	case len(files) == 0:
		ghost.Blocked = true
	default:
		d := m.panes.treeFileDrop(state.Source)
		if d == nil {
			ghost.Blocked = true
			break
		}
		ghost.Intent = fileDropIntents[d.edge]
	}
	return ghost
}

// fileDropIntents names what a file drop does for each pane zone.
var fileDropIntents = map[string]string{
	"": "Open here", "left": "Open to the left", "right": "Open to the right",
	"top": "Open above", "bottom": "Open below",
}

// treeFileDrop is the pane drop proposed for a file dragged from the tree.
func (p *panesFeature) treeFileDrop(path string) *paneDrop {
	if layout := p.layout; layout != nil && layout.drop != nil && layout.drop.path == path {
		return layout.drop
	}
	return nil
}

// trackTreeDrag follows a tree drag over the main area: a file proposes the
// pane it would open in, which paintPaneDropPreview shows.
func (m *App) trackTreeDrag(state shelltree.TreeDrop) {
	p := m.ensureMainPanes()
	p.drop = nil
	if !state.InTree && len(state.Files) > 0 {
		if m.windowDropAt(state.X, state.Y) {
			p.drop = &paneDrop{path: state.Source}
		} else {
			p.drop = m.fileDropAt(state.Source, state.X, state.Y)
		}
	}
}

// paintDragGhost draws the ghost on the composited frame, above every
// surface and floating window. It reports whether a ghost was drawn.
func (m *App) paintDragGhost(ghost ui.DragGhost) bool {
	if !ghost.Active() || m.compositor == nil || m.rootHost == nil {
		return false
	}
	ui.PaintDragGhost(m.compositor.Composited(), ghost, m.rootHost.Tokens())
	return true
}
