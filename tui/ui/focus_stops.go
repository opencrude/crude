package ui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"
)

// The actions of an ActionBar whose Tab leaves it.
const (
	ActionBarExitForward  = "actionbar.exit.forward"
	ActionBarExitBackward = "actionbar.exit.backward"
)

// moveTabFocus gives Tab a meaning in every window: where no control used it,
// the next control in reading order gets the focus. A window that has an order
// of its own answers the key first.
func (h *Host) moveTabFocus(key tea.KeyPressMsg, result EventResult) EventResult {
	frame, window := h.root.(*WindowFrame)
	if key.Code != tea.KeyTab || key.Mod&^tea.ModShift != 0 || !window || frame.keepsTab {
		return result
	}
	leaving := result.Action != nil && (result.Action.ID == ActionBarExitForward || result.Action.ID == ActionBarExitBackward)
	if result.Handled && !leaving {
		return result
	}
	stops := h.focusStops()
	at := slices.IndexFunc(stops, func(id ComponentID) bool { return id == h.focused || h.descendsFrom(h.focused, id) })
	step := 1
	if key.Mod.Contains(tea.ModShift) {
		step = -1
	}
	switch {
	case len(stops) == 0 || len(stops) == 1 && at == 0:
		return result
	case at < 0 && step < 0:
		at = 0
	}
	next := stops[(at+step+len(stops))%len(stops)]
	if bar, ok := h.registry[next].(*ActionBar); ok {
		bar.FocusFirst()
		if step < 0 {
			bar.FocusLast()
		}
	}
	if !h.Focus(next) {
		return result
	}
	return EventResult{Handled: true, Cmd: result.Cmd, Invalidate: InvalidateFocus | InvalidatePaint}
}

// focusStops are the visible controls that take keys, in reading order.
func (h *Host) focusStops() []ComponentID {
	var stops []ComponentID
	var visit func(Component)
	visit = func(c Component) {
		if c == nil {
			return
		}
		if r, mounted := h.screen[c.ID()]; mounted && !r.Empty() && takesKeys(c) {
			stops = append(stops, c.ID())
			return
		}
		if parent, ok := c.(Parent); ok {
			for _, child := range parent.Children() {
				visit(child)
			}
		}
	}
	visit(h.root)
	slices.SortStableFunc(stops, func(a, b ComponentID) int {
		ra, rb := h.screen[a], h.screen[b]
		return cmp.Or(cmp.Compare(ra.Y, rb.Y), cmp.Compare(ra.X, rb.X))
	})
	return stops
}

func takesKeys(c Component) bool {
	if bar, ok := c.(*ActionBar); ok {
		return !bar.Empty()
	}
	s := c.Semantics()
	switch s.Role {
	case RoleButton, RoleTextInput, RoleList, RoleTree:
		return !s.Disabled
	}
	return false
}
