package startup

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// The detached chooser has no workspace or window manager. Mount the same
// context frame over its host and give it exclusive input until dismissal.
type folderPopup struct {
	frame   *ui.ComponentWidget
	surface *surface.Surface
	cmd     tea.Cmd
}

func (m *Model) folderMenuInput(msg tea.Msg) (tea.Cmd, bool) {
	menu := m.menu
	if menu == nil {
		click, ok := msg.(tea.MouseClickMsg)
		if !ok || click.Button != tea.MouseRight || m.host.HasPointerCapture() {
			return nil, false
		}
		menu = &folderPopup{}
		state := m.picker.FolderMenu(m.host, click.X, click.Y, func(cmd tea.Cmd) { menu.cmd = cmd }, tea.SetClipboard)
		if state == nil {
			return nil, true
		}
		menu.frame = ui.BuildContextMenuFrame(m.host.Theme(), state)
		w, h := menu.frame.Measure(m.surf.Width(), m.surf.Height())
		menu.surface = surface.NewSurface("folder-menu", w, h, cell.BlankCell(m.host.Tokens().Color(ui.ColorPopupBg)))
		menu.surface.SetPosition(min(click.X, m.surf.Width()-w), min(click.Y, m.surf.Height()-h))
		menu.surface.SetZOrder(1)
		menu.frame.Host().Resize(w, h)
		menu.frame.Host().Layout()
		m.menu = menu
		return nil, true
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg, tea.BlurMsg:
		m.menu = nil
		return nil, false
	case tea.KeyPressMsg:
		if v.Code == tea.KeyEsc {
			m.menu = nil
			return nil, true
		}
	case tea.MouseMsg:
		x, y := menu.surface.Position()
		p := v.Mouse()
		p.X -= x
		p.Y -= y
		if _, ok := v.(tea.MouseClickMsg); ok && (p.Button != tea.MouseLeft || p.X < 0 || p.Y < 0 || p.X >= menu.surface.Width() || p.Y >= menu.surface.Height()) {
			m.menu = nil
			return nil, true
		}
		switch v.(type) {
		case tea.MouseClickMsg:
			msg = tea.MouseClickMsg(p)
		case tea.MouseMotionMsg:
			msg = tea.MouseMotionMsg(p)
		case tea.MouseWheelMsg:
			msg = tea.MouseWheelMsg(p)
		case tea.MouseReleaseMsg:
			msg = tea.MouseReleaseMsg(p)
		}
	case tea.PasteMsg:
		return nil, true
	default:
		return nil, false
	}
	res := menu.frame.Host().Handle(msg)
	if res.Action != nil && res.Action.ID == ui.ContextMenuActivate {
		if row, _, ok := ui.ContextMenuSelection(menu.frame); ok {
			if item, ok := row.Item(); ok && !item.Disabled && item.Action != nil {
				m.menu = nil
				item.Action()
				m.layout()
			}
		}
	}
	return tea.Batch(res.Cmd, menu.cmd), true
}
