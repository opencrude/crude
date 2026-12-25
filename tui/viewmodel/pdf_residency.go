package viewmodel

import (
	"slices"

	"crude/tui/screens/pdfview"
	"crude/tui/window"
)

// warmPDFBytes bounds the pictures of all PDF tabs that are not on the screen.
// The newest of them are there at once when the user goes back; the others
// draw their page again.
const warmPDFBytes = 64 << 20

// pdfResidency knows which PDF views are on the screen, and those that are not,
// the one that was hidden last first.
type pdfResidency struct {
	shown, next, hidden []*pdfview.Screen
}

// syncPDFResidency follows the tabs that are on the screen.
func (m *App) syncPDFResidency() {
	r := &m.panes.pdfs
	if m.Win == nil || m.panes.layout == nil {
		return
	}
	r.next = r.next[:0]
	m.eachShownView(func(v *mainPaneView) {
		if v.pdf != nil {
			r.next = append(r.next, v.pdf)
		}
	})
	if slices.Equal(r.shown, r.next) {
		clear(r.next)
		return
	}
	for _, pdf := range r.next {
		if !slices.Contains(r.shown, pdf) {
			r.hidden = slices.DeleteFunc(r.hidden, func(h *pdfview.Screen) bool { return h == pdf })
			pdf.Show()
		}
	}
	for _, pdf := range r.shown {
		if !slices.Contains(r.next, pdf) {
			pdf.Hide()
			r.hidden = slices.Insert(r.hidden, 0, pdf)
		}
	}
	bytes := 0
	r.hidden = slices.DeleteFunc(r.hidden, func(pdf *pdfview.Screen) bool {
		if pdf.Closed() {
			return true
		}
		if bytes += pdf.PictureBytes(); bytes <= warmPDFBytes {
			return false
		}
		bytes -= pdf.PictureBytes()
		pdf.Rest()
		return true
	})
	r.shown, r.next = r.next, r.shown
	clear(r.next)
}

// eachShownView calls yield for the selected tab of every pane and window on
// the screen, the focused one first.
func (m *App) eachShownView(yield func(*mainPaneView)) {
	add := func(group window.GroupID) {
		if tab := m.Win.GroupActiveTab(group); tab != nil {
			if view := m.panes.layout.views[tab.ID]; view != nil {
				yield(view)
			}
		}
	}
	root, active := m.Win.PaneRoot(), m.Win.ActiveGroup()
	bounds := m.mainPaneBounds()
	// Other selected docked panes show too, unless the shared layout hides
	// them in compact mode.
	if m.Win.IsFloating(active) || !bounds.Empty() {
		add(active)
	}
	if !bounds.Empty() && !compactPaneLayout(root, bounds) {
		var walk func(*window.PaneNode)
		walk = func(n *window.PaneNode) {
			if n.Split == nil {
				if n.Group != active {
					add(n.Group)
				}
				return
			}
			walk(n.First)
			walk(n.Second)
		}
		walk(root)
	}
	for _, group := range m.Win.FloatingGroupIDs() {
		if group != active {
			add(group)
		}
	}
}
