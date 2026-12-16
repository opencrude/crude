package filepicker

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// FolderMenu addresses the visible folder, not the current keyboard selection.
// Both the startup browser and workspace window use the same picker intents.
func (s *Screen) FolderMenu(host *ui.Host, x, y int, dispatch func(tea.Cmd), copyPath func(string) tea.Cmd) *ui.ContextMenuState {
	ready := func() bool {
		return s.IsOpen() && s.mode == ModeFolder && !s.creating && !s.AsyncDirectoryLoading() && s.fileResultsCurrent() && host.Component(s.ID()) == s
	}
	if !ready() {
		return nil
	}
	rect, ok := host.ScreenRect(ListID)
	if !ok || !rect.Contains(x, y) {
		return nil
	}
	row := y - rect.Y
	target := func() string {
		if node := s.tree.nodeAt(row); node != nil {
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
	epoch, seq := s.openEpoch, s.intentSeq
	action := func(run func() ui.EventResult) func() {
		return func() {
			if s.openEpoch == epoch && s.intentSeq == seq && ready() && target() == path {
				dispatch(run().Cmd)
			}
		}
	}
	items := []ui.ContextMenuItem{{Label: "Open workspace", Action: action(func() ui.EventResult { return s.selectPath(path, nil, true) })}}
	if path != s.current {
		items = append(items, ui.ContextMenuItem{Label: "Browse folder", Action: action(func() ui.EventResult { return s.navigate(path) })})
	}
	items = append(items, ui.ContextMenuItem{Label: "New folder", Action: action(func() ui.EventResult {
		if path == s.current {
			s.ClearSelection()
		} else {
			s.model.SetCursorIndex(s.model.ScrollOffset() + row)
		}
		if s.FocusedPath() != path {
			return ui.EventResult{}
		}
		return s.beginCreateFolder()
	})})
	if copyPath != nil {
		items = append(items, ui.ContextMenuItem{Label: "Copy path", Action: action(func() ui.EventResult { return ui.EventResult{Cmd: copyPath(path)} })})
	}
	return &ui.ContextMenuState{Title: "Folder", Sections: []ui.ContextMenuSection{{Items: items}, {Items: []ui.ContextMenuItem{
		{Label: "Show hidden files", Checked: s.ShowHidden(), Detail: "Ctrl+.", Action: action(s.toggleHiddenAndSearch)},
		{Label: "Refresh", Detail: "Ctrl+R", Action: action(func() ui.EventResult { return s.navigate(s.current) })},
	}}}}
}
