package filepicker

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/ui"
)

// MenuMsg binds a picker menu to the control and navigation that requested it.
type MenuMsg struct {
	Screen     *Screen
	control    ui.ComponentID
	hidden     []string
	x          int
	epoch, seq uint64
}

func (s *Screen) menuRequest(control ui.ComponentID, hidden []string, x int) ui.EventResult {
	msg := MenuMsg{s, control, hidden, x, s.openEpoch, s.intentSeq}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

// Menu resolves the current anchor and menu for both picker hosts.
func (m MenuMsg) Menu(h *ui.Host, dispatch func(tea.Cmd)) (ui.Rect, *ui.ContextMenuState) {
	s := m.Screen
	current := func() bool {
		return s != nil && s.IsOpen() && s.openEpoch == m.epoch && s.intentSeq == m.seq && h.Component(s.ID()) == s
	}
	r, ok := h.ScreenRect(m.control)
	if !ok || r.Empty() || !current() {
		return ui.Rect{}, nil
	}
	if m.control == SortID {
		return r, s.SortMenu(dispatch)
	}
	r.X += m.x
	r.W = 1
	paths, _ := breadcrumbPathParts(s.current)
	return r, filetree.FolderMenu(paths[0], m.hidden, s.tokens, func(path string) {
		if current() && !s.creating && !s.AsyncDirectoryLoading() {
			dispatch(s.navigate(path).Cmd)
		}
	})
}
