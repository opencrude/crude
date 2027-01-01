package viewmodel

import (
	"crude/tui/screens/settingspages"
	"crude/tui/theme"
	"crude/tui/ui"
)

type LayoutInfo struct {
	SidebarW    int
	ContentW    int
	InnerW      int
	EditorW     int // width of the editor pane (ContentW - PadLR*2)
	ChatAreaTop int
	ChatH       int
	PadLR       int
}

// frameInsets returns the effective blank inset around the whole shell: the
// persisted theme frame or, while the settings overlay previews unsaved
// edits (FramePreviewMsg), the overlay's own complete frame in its place.
// Everything the viewmodel positions is measured inside this frame: the
// header/status/activity/tab bar and the content column all start at its
// inner edge, and the frame itself stays background-painted. Values are
// clamped non-negative so a stale overlay can never invert the geometry.
//
// The overlay REPLACES the persisted frame rather than adding to it: the
// settings form seeds its rows with the effective (persisted) values, so the
// preview message already carries the full frame; adding would double every
// untouched side on each edit.
func (m *App) frameInsets() theme.Insets {
	if m == nil || m.Theme == nil || m.phoneChrome() {
		// A phone has no cell to spare: its margins are automatic and zero.
		return theme.Insets{}
	}
	if m.frameOverlay != nil {
		ov := *m.frameOverlay
		return theme.Insets{
			Top:    clampFramePad(ov.Top),
			Right:  clampFramePad(ov.Right),
			Bottom: clampFramePad(ov.Bottom),
			Left:   clampFramePad(ov.Left),
		}
	}
	insets := m.Theme.Spacing.Frame
	return theme.Insets{
		Top:    clampFramePad(insets.Top),
		Right:  clampFramePad(insets.Right),
		Bottom: clampFramePad(insets.Bottom),
		Left:   clampFramePad(insets.Left),
	}
}

// applyFramePreview installs the live shell-frame overlay from the settings
// preview. The message carries the complete save-faithful frame (the settings
// model resolves blank fields to what save would produce), so the overlay
// wholesale replaces the persisted frame until save or cancel.
func (m *App) applyFramePreview(frame settingspages.FramePreviewMsg) {
	if m == nil {
		return
	}
	if frame.Top == nil && frame.Right == nil && frame.Bottom == nil && frame.Left == nil {
		// Zero-value message: no preview to apply.
		m.frameOverlay = nil
		return
	}
	m.frameOverlay = &theme.Insets{
		Top:    clampFramePad(derefPad(frame.Top)),
		Right:  clampFramePad(derefPad(frame.Right)),
		Bottom: clampFramePad(derefPad(frame.Bottom)),
		Left:   clampFramePad(derefPad(frame.Left)),
	}
}

// derefPad resolves an optional preview side; nil falls back to the configured
// default of zero.
func derefPad(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// clearFramePreview drops any live frame overlay so geometry falls back to
// the persisted values (settings cancel / close without save).
func (m *App) clearFramePreview() {
	if m != nil {
		m.frameOverlay = nil
	}
}

// frameTopRow is the first terminal row usable by shell chrome (below the
// top frame). The legacy geometry hardcoded this as row 1 (one pad row
// above the header).
func (m *App) frameTopRow() int { return m.frameInsets().Top }

// frameBottomRow is the first terminal row BELOW the shell (the row count
// occupied from the bottom by the bottom frame). Legacy value: 0.
func (m *App) frameBottomRow() int { return m.frameInsets().Bottom }

// frameLeftCol is the first terminal column usable by shell chrome.
// Legacy value: 0. The viewmodel folds it into the sidebar/content origin.
func (m *App) frameLeftCol() int { return m.frameInsets().Left }

// contentPad is the side padding of the main content: the theme's, or the
// phone margin on a phone, so text there lines up with the phone grid. It
// is the one owner of that padding; wrap widths and paint use it alike.
func (m *App) contentPad() int {
	if m.phoneChrome() {
		return ui.PhoneMargin
	}
	return m.Theme.Spacing.PadLR
}

// shellTopRow is the first row beneath the global header.
func (m *App) shellTopRow() int { return m.frameTopRow() + m.headerRows() }

// The phone app bar keeps one height, a three-row tap area, on every
// screen and while the keyboard is up, as a native app bar does. A grid too
// short for content below it folds it to one line, and a phone on its side
// gives it to the text while the keyboard is up.
func (m *App) headerRows() int {
	if !m.phoneChrome() {
		return 2
	}
	if m.phoneSideways() {
		if m.viewer.keyboard.Shown() {
			return 0
		}
		return 3
	}
	if m.height < phoneShortGrid {
		return 1
	}
	return 3
}

// phoneShortGrid is the grid height below which the phone bars fold to a
// single line each.
const phoneShortGrid = 18

// phoneStripRows is the most rows that a phone composer uses as one plain line.
// phoneFieldRows is the height of its message field with one line of text.
const (
	phoneStripRows = 3
	phoneFieldRows = 5
)

// The phone tab bar centres its icons in a three-row tap area. While the
// on-screen keyboard is up it gives its rows to the content, as a native
// tab bar does. The desktop uses its second row for the progress rule.
func (m *App) footerRows() int {
	if m.phoneChrome() {
		switch {
		case m.phoneSideways():
			return 0
		case m.viewer.keyboard.Shown():
			if m.voice.running() {
				return 1
			}
			return 0
		case m.height < phoneShortGrid:
			return 1
		}
		return ui.PhoneTargetRows
	}
	return 2
}

// chromeTopRow is the anchor shared by the tab bar, chat area, deck, and
// input stack: shellTopRow plus the two tab-bar rows when visible.
// Legacy value: 3, or 5 with the tab bar.
func (m *App) chromeTopRow() int {
	top := m.shellTopRow()
	if m.tabBarVisible() {
		top += 2
	}
	return top
}

// chromeBottomRows includes the footer rows and the frame.
func (m *App) chromeBottomRows() int { return m.footerRows() + m.frameBottomRow() }

func (m *App) computeLayout() LayoutInfo {
	frame := m.frameInsets()
	sidebarW := frame.Left + m.activityChromeWidth()
	if m.sidebarHostVisible() {
		sidebarW += m.sidebarPanelWidth() + 1
	}

	contentW := m.width - frame.Right - m.frameGap() - sidebarW - m.detailsSpace(sidebarW)
	padLR := m.contentPad()
	innerW := max(contentW-padLR*2, 20)
	editorW := max(contentW-padLR*2, 20)

	chatAreaTop := m.chromeTopRow()
	// Editor popovers/cursor navigation use the focused pane, not the whole
	// shell content column. Sidebar hit policy has its own geometry owner.
	if m.isEditorActive() && !m.editor.rect.Empty() {
		r := m.editor.rect
		padLR, innerW = ui.ContentInset(r.W, m.contentPad())
		return LayoutInfo{SidebarW: r.X, ContentW: r.W, InnerW: innerW, EditorW: innerW, ChatAreaTop: r.Y, ChatH: r.H, PadLR: padLR}
	}

	return LayoutInfo{
		SidebarW:    sidebarW,
		ContentW:    contentW,
		InnerW:      innerW,
		EditorW:     editorW,
		ChatAreaTop: chatAreaTop,
		PadLR:       padLR,
	}
}
