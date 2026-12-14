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

// shellTopRow is the first row beneath the global header.
func (m *App) shellTopRow() int { return m.frameTopRow() + m.headerRows() }

// A tall touch header centres its controls in a three-row tap area. On a
// short grid the browser supplies the small inset above a single line.
func (m *App) headerRows() int {
	if !m.phoneChrome() {
		return 2
	}
	if m.height < 28 {
		return 1
	}
	return 3
}

// A touch dock stacks icons over labels unless the keyboard leaves too
// little room. The desktop uses its second row for the progress rule.
func (m *App) footerRows() int {
	if m.phoneChrome() {
		switch {
		case m.height >= 32:
			return 3 // about 46 px at the default phone text size
		case m.height < 18:
			return 1
		}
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

	contentW := m.width - frame.Right - sidebarW
	padLR := m.Theme.Spacing.PadLR
	innerW := max(contentW-padLR*2, 20)
	editorW := max(contentW-padLR*2, 20)

	chatAreaTop := m.chromeTopRow()
	// Editor popovers/cursor navigation use the focused pane, not the whole
	// shell content column. Sidebar hit policy has its own geometry owner.
	if m.isEditorActive() && !m.editor.rect.Empty() {
		r := m.editor.rect
		padLR, innerW = ui.ContentInset(r.W, m.Theme.Spacing.PadLR)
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
