package filepicker

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// FolderMenu is the list menu at a pointer position. In the folder window it
// addresses the visible folder, not the current keyboard selection; every
// file window offers the view choices: sort order, hidden files and refresh.
// Both the startup browser and workspace window use the same picker intents.
func (s *Screen) FolderMenu(host *ui.Host, x, y int, dispatch func(tea.Cmd), copyPath func(string) tea.Cmd) *ui.ContextMenuState {
	ready := func() bool {
		return s.IsOpen() && !s.creating && !s.savePending && !s.AsyncDirectoryLoading() && s.fileResultsCurrent() && host.Component(s.ID()) == s
	}
	if !ready() {
		return nil
	}
	rect, ok := host.ScreenRect(ListID)
	if !ok || !rect.Contains(x, y) {
		return nil
	}
	epoch, seq := s.openEpoch, s.intentSeq
	action := func(run func() ui.EventResult, still func() bool) func() {
		return func() {
			if s.openEpoch == epoch && s.intentSeq == seq && ready() && still() {
				dispatch(run().Cmd)
			}
		}
	}
	view := make([]ui.ContextMenuItem, 0, 3)
	if sort, ok := s.sortSubmenu(dispatch); ok {
		view = append(view, sort)
	}
	always := func() bool { return true }
	view = append(view,
		ui.ContextMenuItem{Label: "Show hidden files", Checked: s.ShowHidden(), Detail: "Ctrl+.", Action: action(s.toggleHiddenAndSearch, always)},
		ui.ContextMenuItem{Label: "Refresh", Detail: "Ctrl+R", Action: action(func() ui.EventResult { return s.navigate(s.current) }, always)},
	)
	if s.mode != ModeFolder {
		return &ui.ContextMenuState{Title: "View", Sections: []ui.ContextMenuSection{{Items: view}}}
	}
	row := y - rect.Y
	target := func() string {
		if node := s.model.VisibleNodeAt(s.tree.tree.RowAt(row)); node != nil {
			if node.IsDir {
				return node.Path
			}
			return ""
		}
		return s.current
	}
	path := target()
	if path == "" {
		return nil
	}
	same := func() bool { return target() == path }
	items := []ui.ContextMenuItem{{Label: "Open workspace", Action: action(func() ui.EventResult { return s.selectPath(path, nil, true) }, same)}}
	if path != s.current {
		items = append(items, ui.ContextMenuItem{Label: "Browse folder", Action: action(func() ui.EventResult { return s.navigate(path) }, same)})
	}
	items = append(items, ui.ContextMenuItem{Label: "New folder", Action: action(func() ui.EventResult {
		if path == s.current {
			s.ClearSelection()
		} else {
			s.model.SetCursorIndex(s.model.ScrollOffset() + row/s.tree.tree.Pitch())
		}
		if s.FocusedPath() != path {
			return ui.EventResult{}
		}
		return s.beginCreateFolder()
	}, same)})
	if copyPath != nil {
		items = append(items, ui.ContextMenuItem{Label: "Copy path", Action: action(func() ui.EventResult { return ui.EventResult{Cmd: copyPath(path)} }, same)})
	}
	return &ui.ContextMenuState{Title: "Folder", Sections: []ui.ContextMenuSection{{Items: items}, {Items: view}}}
}
