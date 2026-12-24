package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// wheelProbe records the wheel events that a host delivers.
type wheelProbe struct {
	Base
	events []Event
}

func (p *wheelProbe) Handle(_ EventContext, evt Event) EventResult {
	p.events = append(p.events, evt)
	return EventResult{Handled: true}
}

// A finger drags the content itself: one event is one row. A mouse notch
// scrolls WheelNotch rows. The host tells them apart for every component.
func TestWheelFollowsTheFinger(t *testing.T) {
	probe := &wheelProbe{Base: NewBase("probe")}
	h := NewHost(nil, probe)
	h.Resize(10, 5)
	h.Layout()
	send := func(button tea.MouseButton) Event {
		h.Handle(tea.MouseWheelMsg{X: 1, Y: 1, Button: button})
		return probe.events[len(probe.events)-1]
	}
	if got := send(tea.MouseWheelDown).WheelDelta(); got != WheelNotch {
		t.Fatalf("a mouse notch scrolls %d rows", got)
	}
	h.SetCoarsePointer(true)
	if got := send(tea.MouseWheelDown).WheelDelta(); got != 1 {
		t.Fatalf("one row of a finger scrolls %d rows", got)
	}
	if got := send(tea.MouseWheelUp).WheelDelta(); got != -1 {
		t.Fatalf("one row of a finger up scrolls %d rows", got)
	}
}

// Items three rows tall scroll by one for each three rows of the finger, and
// a finger that turns around starts again.
func TestWheelRestScrollsTallItemsWithTheFinger(t *testing.T) {
	event := func(button tea.MouseButton, finger bool) Event {
		evt := MouseWheelEvent(tea.MouseWheelMsg{Button: button})
		evt.Finger = finger
		return evt
	}
	var rest WheelRest
	total := 0
	for range 9 {
		total += rest.Items(event(tea.MouseWheelDown, true), 3)
	}
	if total != 3 {
		t.Fatalf("nine finger rows scrolled %d three-row items", total)
	}
	rest.Items(event(tea.MouseWheelDown, true), 3)
	rest.Items(event(tea.MouseWheelDown, true), 3)
	if got := rest.Items(event(tea.MouseWheelUp, true), 3); got != 0 {
		t.Fatalf("turning around scrolled %d items at once", got)
	}
	if got := rest.Items(event(tea.MouseWheelDown, false), 3); got != WheelNotch {
		t.Fatalf("a mouse notch scrolled %d items", got)
	}
	if got := rest.Notches(event(tea.MouseWheelUp, false)); got != -1 {
		t.Fatalf("a mouse notch is %d steps", got)
	}
}
