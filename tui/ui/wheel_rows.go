package ui

import tea "charm.land/bubbletea/v2"

// WheelNotch is how many rows a single notch of a mouse wheel scrolls.
const WheelNotch = 3

// WheelRows reports how many rows one wheel event scrolls. A mouse wheel
// moves a notch at a time, and further with more effort (WheelEffort). A finger drags the content itself: its viewer
// sends one event for each row the finger moved, so the content stays under
// the finger.
func (e Event) WheelRows() int {
	if e.Finger {
		return 1
	}
	return max(WheelNotch, e.rows)
}

// WheelDelta is the signed vertical scroll of a wheel event in rows: down is
// positive. It is 0 for every other event.
func (e Event) WheelDelta() int {
	if e.Kind != EventMouseWheel {
		return 0
	}
	switch e.MouseWheel.Button {
	case tea.MouseWheelUp:
		return -e.WheelRows()
	case tea.MouseWheelDown:
		return e.WheelRows()
	}
	return 0
}

// WheelRest converts finger rows into larger steps, such as items taller than
// one row, and keeps the rows left over for the next event.
type WheelRest struct{ rows int }

// Items is the signed number of items to scroll in a list whose items take
// pitch rows each. A single mouse notch scrolls WheelNotch items.
func (r *WheelRest) Items(evt Event, pitch int) int {
	delta := evt.WheelDelta()
	if !evt.Finger || pitch <= 1 || delta == 0 {
		r.rows = 0
		return delta
	}
	if r.rows != 0 && (r.rows < 0) != (delta < 0) {
		r.rows = 0 // the finger turned around
	}
	r.rows += delta
	items := r.rows / pitch
	r.rows -= items * pitch
	return items
}

// Notches is the signed number of whole steps for a control that acts once
// per mouse notch, such as a zoom or a page change.
func (r *WheelRest) Notches(evt Event) int {
	if evt.Finger {
		return r.Items(evt, WheelNotch)
	}
	r.rows = 0
	return evt.WheelDelta() / evt.WheelRows()
}
