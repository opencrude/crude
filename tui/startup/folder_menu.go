package startup

import (
	tea "charm.land/bubbletea/v2"

	"crude/internal/clipboard"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/filepicker"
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

// openSortMenu opens the sort choices below the picker's sort control.
func (m *Model) openSortMenu() {
	anchor, ok := m.host.ScreenRect(filepicker.SortID)
	if m.menu != nil || !ok || anchor.Empty() {
		return
	}
	menu := &folderPopup{}
	if state := m.picker.SortMenu(func(cmd tea.Cmd) { menu.cmd = cmd }); state != nil {
		m.openFolderPopup(menu, state, anchor.X, anchor.Y+anchor.H)
	}
}

func (m *Model) openFolderPopup(menu *folderPopup, state *ui.ContextMenuState, x, y int) {
	menu.frame = ui.BuildContextMenuFrame(m.host.Theme(), state)
	w, h := menu.frame.Measure(m.surf.Width(), m.surf.Height())
	menu.surface = surface.NewSurface("folder-menu", w, h, cell.BlankCell(m.host.Tokens().Color(ui.ColorPopupBg)))
	menu.surface.SetPosition(max(0, min(x, m.surf.Width()-w)), max(0, min(y, m.surf.Height()-h)))
	menu.surface.SetZOrder(1)
	menu.frame.Host().Resize(w, h)
	menu.frame.Host().Layout()
	m.menu = menu
}

func (m *Model) folderMenuInput(msg tea.Msg) (tea.Cmd, bool) {
	menu := m.menu
	if menu == nil {
		click, ok := msg.(tea.MouseClickMsg)
		if !ok || click.Button != tea.MouseRight || m.host.HasPointerCapture() {
			return nil, false
		}
		menu = &folderPopup{}
		state := m.picker.FolderMenu(m.host, click.X, click.Y, func(cmd tea.Cmd) { menu.cmd = cmd }, m.copyPath)
		if state == nil {
			return nil, true
		}
		m.openFolderPopup(menu, state, click.X, click.Y)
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

// copyPath copies like the shell does. The chooser has no clipboard worker, so
// the command does the work.
func (m *Model) copyPath(text string) tea.Cmd {
	browser := m.viewer != nil
	return func() tea.Msg {
		if browser {
			return rendering.CopyThroughTerminal(text) // to the person's device
		}
		desktop := !rendering.RemoteTerminalSession() && clipboard.WriteText(text) == nil
		if _, sent := clipboard.CopyToTmux(text); desktop || sent {
			return nil
		}
		return rendering.CopyThroughTerminal(text)
	}
}
