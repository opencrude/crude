package viewmodel

import (
	"time"

	"crude/tui/ui"
	"crude/tui/wm"
)

// snackbarFeature shows the latest short notice on a phone as a snackbar
// above the composer and the tab bar. A desktop shows the same notices in
// its footer (footerHelpSegments).
type snackbarFeature struct {
	bar *ui.Snackbar
	// shown is when the notice on screen was posted; dismissed is when the
	// notice the person tapped away was posted.
	shown, dismissed time.Time
	rect             ui.Rect
}

// snackbarLife is how long a notice stays, as in the desktop footer.
const snackbarLife = 5 * time.Second

// syncSnackbar opens, moves or closes the snackbar for this frame.
func (m *App) syncSnackbar() {
	if m.overlayHost == nil {
		return
	}
	text, posted := "", time.Time{}
	if center := m.ws.Status(); center != nil && m.phoneChrome() && !m.drawerOpen() && m.viewer.pick.bar == nil {
		if notice, ok := center.LatestTransient(time.Now(), snackbarLife); ok && !notice.UpdatedAt.Equal(m.snackbar.dismissed) {
			text, posted = notice.Summary, notice.UpdatedAt
		}
	}
	if text == "" {
		m.closeSnackbar()
		return
	}
	left := m.activityChromeWidth()
	w := max(1, min(m.width-left, phoneSheetMax)-2*ui.PhoneMargin)
	h := ui.SnackbarHeight(text, w)
	// One blank row above the composer, or above the tab bar without one.
	bottom := m.height - m.footerRows()
	if r := m.composer.rect; !r.Empty() && r.Y < bottom {
		bottom = r.Y
	}
	rect := ui.Rect{X: left + ui.PhoneMargin, Y: max(m.headerRows(), bottom-1-h), W: w, H: h}
	if m.snackbar.bar != nil && m.overlayHost.Window(ui.OverlaySnackbar) != nil {
		changed := m.snackbar.bar.SetText(text)
		if fw := m.overlayHost.Window(ui.OverlaySnackbar); changed || rect != m.snackbar.rect {
			fw.SetSize(rect.W, rect.H)
			fw.SetPosition(rect.X, rect.Y)
			fw.MarkContentDirty()
		}
		m.snackbar.shown, m.snackbar.rect = posted, rect
		return
	}
	bar := ui.NewSnackbar(ui.NewID(ui.ComponentID(ui.OverlaySnackbar), "bar"))
	bar.SetText(text)
	widget := ui.NewComponentWidget(m.Theme, bar, rect.W, rect.H)
	fw := wm.NewFloatingWindow(string(ui.OverlaySnackbar), "", widget, rect.W, rect.H,
		wm.WithDecoration(false), wm.WithFocusable(false), wm.WithPresses(), wm.WithMovable(false), wm.WithResizable(false),
		wm.WithClosable(false), wm.WithModal(false), wm.WithClickOutside(wm.ClickOutsideKeepRoute))
	fw.SetPosition(rect.X, rect.Y)
	policy := ui.PopoverPolicy(false)
	policy.Passive = true
	m.overlayHost.Open(ui.OverlaySnackbar, fw, policy, func() { m.snackbar.bar = nil })
	m.snackbar.bar, m.snackbar.shown, m.snackbar.rect = bar, posted, rect
}

// dismissSnackbar puts the snackbar away after a tap. The notice stays in
// the notification history.
func (m *App) dismissSnackbar() {
	m.snackbar.dismissed = m.snackbar.shown
	m.closeSnackbar()
}

func (m *App) closeSnackbar() {
	if m.snackbar.bar == nil || m.overlayHost == nil {
		return
	}
	m.snackbar.bar = nil
	m.overlayHost.Close(ui.OverlaySnackbar)
	m.forceFrame()
}
