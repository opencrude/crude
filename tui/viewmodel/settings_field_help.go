package viewmodel

import (
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
	"crude/tui/wm"
)

const settingsFieldHelpAction = "settings.field.help"

// openSettingsFieldHelp reads the description the user activated, not the
// field under the pointer after the footer took the click. No session is needed.
func (m *App) openSettingsFieldHelp(text string) {
	if text == "" || m.rootHost == nil || m.overlayHost == nil {
		return
	}
	footer, ok := m.rootHost.ScreenRect(shellfooter.ScreenID)
	if !ok || footer.W < 8 || footer.Y < 3 {
		return
	}
	id := ui.OverlaySettingsFieldHelp
	tokens := m.rootHost.Tokens()
	reader := ui.NewTextReader(ui.NewID(ui.ComponentID(id), "reader"), tokens)
	reader.TextArea().SetLinkedValue(text, m.fileLabels().Paths)
	reader.TextArea().SetCursorFlat(0)
	left, right := ui.ShellContentRail(tokens, footer.W)
	w := min(72, ui.TooltipFrameWidth(reader.TextArea().Value(), right-left))
	h := min(footer.Y, reader.TextArea().VisualLineCount(max(1, w-ui.TooltipChrome))+2)
	frame := ui.NewWindowFrameWidget(m.Theme, ui.NewID(ui.ComponentID(id), "frame"),
		ui.FramePopover, "Field help", reader, nil, false, w, h)
	frame.Focus(reader.TextArea().ID())
	win := wm.NewFloatingWindow(string(id), "", frame, w, h, wm.WithViewportFit(true), wm.WithDecoration(false), wm.WithMovable(false), wm.WithResizable(false), wm.WithClosable(false))
	win.SetPosition(footer.X+left, footer.Y-h)
	m.overlayHost.Open(id, win, ui.PopoverPolicy(true), nil)
	m.forceFrame()
}
