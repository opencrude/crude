package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/pdfview"
	"crude/tui/screens/shelleditor"
	"crude/tui/screens/shellterm"
	"crude/tui/ui"
	"crude/tui/wm"
)

// touchPick is text that fingers select (ui.TextPicker). A long press takes a
// word. While that finger stays down it takes more words, and a second finger
// moves the other end. Then the selection has handles, which the viewer draws
// and one or two fingers move by characters, and a bar with its commands.
type touchPick struct {
	picker  ui.TextPicker
	host    *ui.Host
	fingers [2]pickFinger
	// edge is the finger that scrolls the text at its first or last row.
	edge        int
	edgePending bool
	bar         *ui.PickBar
	barRect     ui.Rect
}

// pickFinger is a finger that selects. It moves one end of the selection.
type pickFinger struct {
	down  bool
	known bool // last is known: a finger inside the first word has no end yet
	last  bool
	words bool
	x, y  int // the screen cell
}

// pickReach is how many columns beside a finger still belong to it.
const pickReach = 2

// startPick begins a selection at a long press, or opens the menu there when
// the finger is not on text.
func (m *App) startPick(msg hostterm.GestureMsg) tea.Cmd {
	m.endPick()
	if m.drawerOpen() {
		return m.pressMenu(msg.X, msg.Y)
	}
	host, x, y := m.hostAt(msg.X, msg.Y)
	if host == nil {
		return m.pressMenu(msg.X, msg.Y)
	}
	for reach := range 2*pickReach + 1 {
		beside := (reach + 1) / 2
		if reach%2 == 0 {
			beside = -beside
		}
		picker := host.PickTextAt(x+beside, y)
		if picker == nil {
			continue
		}
		if host == m.rootHost {
			m.activatePaneAt(msg.X, msg.Y)
		}
		if m.pickedField(picker) {
			// Cut and the keys act on the field that has the focus.
			m.tapField(msg.X, msg.Y)
			if picker = host.PickTextAt(x+beside, y); picker == nil {
				return nil
			}
		}
		m.viewer.pick = touchPick{picker: picker, host: host}
		m.viewer.pick.fingers[0] = pickFinger{down: true, words: true, x: msg.X, y: msg.Y}
		m.showPick()
		return nil
	}
	return m.pressMenu(msg.X, msg.Y)
}

// pickedField reports a composer or text field. It takes typed text and is not
// the open document, which has its own commands.
func (m *App) pickedField(picker ui.TextPicker) bool {
	switch owner := ui.TextOwner(picker).(type) {
	case *shelleditor.Screen, *markdownlive.View, *pdfview.Screen, *shellterm.Screen:
		return false
	default:
		return ui.TakesText(owner)
	}
}

// tapField taps in a field to give it the focus, without the keyboard: a long
// press selects, it does not type.
func (m *App) tapField(x, y int) {
	_, press := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if keyboard := &m.viewer.keyboard; !keyboard.Shown() {
		keyboard.Press(false)
	}
	_, release := m.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	m.runDetachedAsyncCmd(tea.Batch(press, release))
}

// adoptPick gives handles and the bar to a word that a double tap selected.
func (m *App) adoptPick(x, y int) {
	if m.viewer.pick.picker != nil || m.drawerOpen() {
		return
	}
	host, x, y := m.hostAt(x, y)
	if picker := host.PickedTextAt(x, y); picker != nil {
		m.viewer.pick = touchPick{picker: picker, host: host}
		m.showPick()
	}
}

// pressMenu is a right click: a long press where there is no text.
func (m *App) pressMenu(x, y int) tea.Cmd {
	_, press := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	_, release := m.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
	return tea.Sequence(press, release)
}

// movePick follows one finger of a selection.
func (m *App) movePick(msg hostterm.GestureMsg) tea.Cmd {
	p := &m.viewer.pick
	if p.picker == nil {
		return nil
	}
	f := &p.fingers[msg.Finger]
	if msg.Name == termstream.GesturePickGrab {
		*f = pickFinger{down: true, known: true, last: msg.Last}
		m.closePickBar()
		return nil
	}
	if !f.down { // a second finger comes to help
		*f = pickFinger{down: true, words: true}
	}
	f.x, f.y = msg.X, msg.Y
	m.projectPick(msg.Finger)
	return m.scrollPick(msg.Finger)
}

// projectPick moves the end that a finger holds to the text under it.
func (m *App) projectPick(finger int) {
	p := &m.viewer.pick
	r, ok := m.touchedRect(p.host, p.picker.ID())
	ends, picked := p.picker.PickedEnds()
	if !ok || !picked {
		m.endPick()
		return
	}
	f, other := &p.fingers[finger], &p.fingers[1-finger]
	x, y := f.x-r.X, f.y-r.Y
	if !f.known {
		before := y < ends.First.Y || y == ends.First.Y && x < ends.First.X
		after := y > ends.Last.Y || y == ends.Last.Y && x >= ends.Last.X
		switch {
		case other.known:
			f.last = !other.last
		case ends.First.Shown && before:
			f.last = false
		case ends.Last.Shown && after:
			f.last = true
		default:
			return // still in the word that the press took
		}
		f.known = true
	}
	if p.picker.MovePicked(x, y, f.last, f.words) {
		f.last, other.last = !f.last, !other.last
	}
	m.showPick()
}

// pickScrollInterval is how often a finger at the edge scrolls a row.
const pickScrollInterval = 70 * time.Millisecond

type pickScrollMsg struct{ picker ui.TextPicker }

// scrollPick scrolls the text while a finger is at its first or last row.
func (m *App) scrollPick(finger int) tea.Cmd {
	p := &m.viewer.pick
	if p.picker == nil || m.pickEdge(finger) == 0 {
		return nil
	}
	p.edge = finger
	if p.edgePending {
		return nil
	}
	p.edgePending = true
	msg := pickScrollMsg{p.picker}
	return tea.Tick(pickScrollInterval, func(time.Time) tea.Msg { return msg })
}

// pickEdge is -1 at the first row of the text, 1 at the last one, else 0.
func (m *App) pickEdge(finger int) int {
	p := &m.viewer.pick
	r, ok := m.touchedRect(p.host, p.picker.ID())
	f := p.fingers[finger]
	switch {
	case !ok || !f.down || !f.known || r.H < 3 || ui.PaintedPick(p.picker):
		return 0
	case f.y <= r.Y:
		return -1
	case f.y >= r.Y+r.H-1:
		return 1
	}
	return 0
}

func (m *App) advancePickScroll(msg pickScrollMsg) tea.Cmd {
	p := &m.viewer.pick
	if p.picker == nil || p.picker != msg.picker {
		return nil
	}
	p.edgePending = false
	edge := m.pickEdge(p.edge)
	r, ok := m.touchedRect(p.host, p.picker.ID())
	if edge == 0 || !ok {
		return nil
	}
	wheel := tea.MouseWheelMsg{X: min(max(p.fingers[p.edge].x, r.X), r.X+r.W-1), Y: r.Y + r.H/2, Button: tea.MouseWheelUp}
	if edge > 0 {
		wheel.Button = tea.MouseWheelDown
	}
	_, cmd := m.Update(wheel)
	if p.picker == nil {
		return cmd // the wheel closed what had the text
	}
	m.projectPick(p.edge)
	return tea.Batch(cmd, m.scrollPick(p.edge))
}

// releasePick lets the fingers go: the selection stays, with its commands.
func (m *App) releasePick() {
	p := &m.viewer.pick
	p.fingers = [2]pickFinger{}
	if p.picker != nil {
		m.showPick()
	}
}

// endPick forgets the selection of the fingers. The text keeps its own.
func (m *App) endPick() {
	m.closePickBar()
	m.viewer.pick = touchPick{}
}

func (m *App) showPick() {
	p := &m.viewer.pick
	p.host.MarkComponentPaint(p.picker.ID())
	m.showHost(p.host)
}

// clearPicked ends a selection that has its bar, as Back does. It reports
// whether there was one.
func (m *App) clearPicked() bool {
	p := &m.viewer.pick
	if p.picker == nil {
		return false
	}
	if _, ok := p.picker.PickedEnds(); !ok {
		return false
	}
	p.picker.ClearPicked()
	m.showPick()
	m.endPick()
	return true
}

// pickShown reports that the selected text is on the surface that takes
// presses now, not under a sheet or the drawer.
func (m *App) pickShown() bool {
	p := &m.viewer.pick
	if m.drawerOpen() || !p.host.Shows(p.picker) {
		return false
	}
	fw := m.focusedPopup()
	return fw == nil || windowContentHost(fw) == p.host
}

// syncPickBar opens, moves or closes the bar for this frame. It stands above
// the bottom bars, in reach of the thumb, or below the app bar when it would
// cover the end of the selection.
func (m *App) syncPickBar() {
	p := &m.viewer.pick
	if p.picker == nil || m.overlayHost == nil {
		return
	}
	ends, ok := p.picker.PickedEnds()
	if !ok || !m.touchViewer() {
		m.endPick()
		return
	}
	if p.fingers[0].down || p.fingers[1].down || !m.pickShown() {
		m.closePickBar()
		return
	}
	bar := p.bar
	if bar == nil {
		bar = ui.NewPickBar(ui.NewID(ui.ComponentID(ui.OverlayPickBar), "bar"), m.pickCommands())
	}
	left := m.activityChromeWidth()
	w := min(bar.Width(), m.width-left)
	bottom := m.height - m.footerRows()
	if r := m.composer.rect; !r.Empty() && r.Y < bottom {
		bottom = r.Y
	}
	rect := ui.Rect{X: left + (m.width-left-w)/2, Y: bottom - 1 - ui.PhoneTargetRows, W: w, H: ui.PhoneTargetRows}
	if at, ok := m.touchedRect(p.host, p.picker.ID()); ok && ends.Last.Shown {
		// The last row, and the handle below it.
		if last := at.Y + ends.Last.Y; last+2 >= rect.Y && last < rect.Y+rect.H {
			rect.Y = m.headerRows() + 1
		}
	}
	if p.bar != nil && m.overlayHost.Window(ui.OverlayPickBar) != nil {
		if rect != p.barRect {
			fw := m.overlayHost.Window(ui.OverlayPickBar)
			fw.SetPosition(rect.X, rect.Y)
			fw.MarkContentDirty()
			p.barRect = rect
		}
		return
	}
	widget := ui.NewComponentWidget(m.Theme, bar, rect.W, rect.H)
	fw := wm.NewFloatingWindow(string(ui.OverlayPickBar), "", widget, rect.W, rect.H,
		wm.WithDecoration(false), wm.WithFocusable(false), wm.WithPresses(), wm.WithMovable(false), wm.WithResizable(false),
		wm.WithClosable(false), wm.WithModal(false), wm.WithClickOutside(wm.ClickOutsideKeepRoute))
	fw.SetPosition(rect.X, rect.Y)
	policy := ui.PopoverPolicy(false)
	policy.Passive = true
	m.overlayHost.Open(ui.OverlayPickBar, fw, policy, func() { m.viewer.pick.bar = nil })
	p.bar, p.barRect = bar, rect
}

func (m *App) closePickBar() {
	if m.viewer.pick.bar == nil || m.overlayHost == nil {
		return
	}
	m.viewer.pick.bar = nil
	m.overlayHost.Close(ui.OverlayPickBar)
	m.forceFrame()
}

// tapPickBar runs the command at a column of the bar.
func (m *App) tapPickBar(x int) {
	if bar := m.viewer.pick.bar; bar != nil {
		if command, ok := bar.CommandAt(x); ok {
			command.Run()
		}
	}
}

// pickCommands are Copy, then Ask Crude for a document and a chat or Cut for a
// field, then the menu that a right click opens.
func (m *App) pickCommands() []ui.PickCommand {
	picker := m.viewer.pick.picker
	commands := []ui.PickCommand{{Label: "Copy", Run: func() { m.copyPicked(picker) }}}
	if m.pickedField(picker) {
		commands = append(commands, ui.PickCommand{Label: "Cut", Run: m.cutPicked})
	} else {
		commands = append(commands, ui.PickCommand{Label: "Ask Crude", Run: func() { m.askPicked(picker) }})
	}
	return append(commands, ui.PickCommand{Label: "More", Icon: ui.MoreIcon, Run: m.morePicked})
}

// cutPicked cuts as Ctrl+X does: the field has the focus (startPick), so a
// search list and an attachment in the text follow the edit.
func (m *App) cutPicked() {
	m.endPick()
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	m.runDetachedAsyncCmd(cmd)
}

// copyPicked copies the text and ends the selection, as phone apps do. A chat,
// a terminal and a draft copy more than their text (CopySelection).
func (m *App) copyPicked(picker ui.TextPicker) {
	if reader, ok := ui.TextOwner(picker).(interface{ CopySelection() tea.Cmd }); ok {
		m.runDetachedAsyncCmd(tea.Batch(reader.CopySelection(), m.drainTerminalCommands()))
	} else {
		m.copyToClipboard(picker.PickedText())
	}
	m.clearPicked()
}

// askPicked gives the text to a chat. An editor gives the lines of its file,
// which an agent can edit.
func (m *App) askPicked(picker ui.TextPicker) {
	switch p := ui.TextOwner(picker).(type) {
	case *shelleditor.Screen:
		m.runAskCrude(askAttach, false, "")
	case *markdownlive.View:
		if p.Editor() != nil {
			m.runAskCrude(askAttach, false, "")
			break
		}
		m.askPickedText(picker)
	case *pdfview.Screen:
		if action := p.Ask(pdfview.AskChat).Action; action != nil {
			m.runDetachedAsyncCmd(m.handleHostAction(action))
		}
	default:
		m.askPickedText(picker)
	}
	m.clearPicked()
}

func (m *App) askPickedText(picker ui.TextPicker) {
	name, path := m.pickedSource()
	m.runDetachedAsyncCmd(m.askText(textPick{picker.PickedText(), name, path}, askAttach))
}

// pickedSource names what the selected text is from.
func (m *App) pickedSource() (name, path string) {
	p := &m.viewer.pick
	if fw := m.windowOfHost(p.host); fw != nil {
		return fw.Title, ""
	}
	if r, ok := m.touchedRect(p.host, p.picker.ID()); ok {
		return m.readerSource(r.X+r.W/2, r.Y+r.H/2)
	}
	return "", ""
}

// morePicked opens the menu of the selected text, as a right click on it does.
func (m *App) morePicked() {
	p := &m.viewer.pick
	r, ok := m.touchedRect(p.host, p.picker.ID())
	if !ok {
		return
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	if ends, picked := p.picker.PickedEnds(); picked {
		if ends.First.Shown {
			x, y = r.X+ends.First.X, r.Y+ends.First.Y
		} else if ends.Last.Shown {
			x, y = r.X+ends.Last.X-1, r.Y+ends.Last.Y
		}
	}
	m.closePickBar()
	m.runDetachedAsyncCmd(m.pressMenu(x, y))
}

// publishTouch tells a touch viewer what fingers can do on the frame that is
// shown now.
func (m *App) publishTouch() {
	hosted := m.viewer.hosted
	if hosted == nil || !m.viewer.touch {
		return
	}
	var state termstream.Touch
	if !m.drawerOpen() {
		host := m.rootHost
		if fw := m.focusedPopup(); fw != nil {
			host = windowContentHost(fw)
		}
		dx, dy := m.hostOrigin(host)
		host.TouchSurfaces(func(area ui.Rect, s ui.TouchSurface, columns, rows, draws bool) {
			t := m.viewer.move
			coasting := t.surface != nil && !t.held && t.host == host && t.surface.ID() == s.ID()
			state.Areas = append(state.Areas, termstream.TouchArea{X: area.X + dx, Y: area.Y + dy, W: area.W, H: area.H, Columns: columns, Rows: rows, Draws: draws, Coasting: coasting,
				Plane: m.touchPlane(host, area, s, dx, dy)})
		})
		host.SetViewer(true)
		state.Thumb = hexColor(host.Tokens().Color(ui.ColorBorder))
		host.ScrollAreas(func(s ui.ScrollArea) {
			below := max(0, s.Content-s.Offset-s.Area.H)
			state.Scrolls = append(state.Scrolls, termstream.TouchScroll{X: s.Area.X + dx, Y: s.Area.Y + dy, W: s.Area.W, H: s.Area.H,
				Above: min(s.Offset, termstream.ScrollRows), Below: min(below, termstream.ScrollRows), Step: s.Step,
				Offset: s.Offset, Content: s.Content, Bar: s.Bar + dx})
		})
	}
	if m.pickShown() {
		p := m.viewer.pick.picker
		if ends, ok := p.PickedEnds(); ok {
			r, _ := m.touchedRect(m.viewer.pick.host, p.ID())
			cell := func(end ui.PickedEnd) *termstream.Cell {
				if !end.Shown {
					return nil
				}
				return &termstream.Cell{X: r.X + end.X, Y: r.Y + end.Y}
			}
			state.Picked = &termstream.Picked{First: cell(ends.First), Last: cell(ends.Last)}
		}
	}
	if key := string(termstream.EncodeTouch(state)); key != m.viewer.touchShown {
		m.viewer.touchShown = key
		m.viewer.touchOut.add(state)
	}
}
