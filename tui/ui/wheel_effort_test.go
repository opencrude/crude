package ui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// travel is how many rows a wheel moves in one second at a steady rate.
func travel(perSecond, burst int) (rows, first int) {
	var w WheelEffort
	at := time.Unix(1, 0)
	for i := range perSecond {
		if i%burst == 0 {
			at = at.Add(time.Second * time.Duration(burst) / time.Duration(perSecond))
		}
		n := w.Rows(at, tea.MouseWheelDown)
		if i == 0 {
			first = n
		}
		rows += n
	}
	return rows, first
}

// More effort goes further, and each notch counts more, not only the same.
func TestWheelFollowsTheEffort(t *testing.T) {
	before, perNotch := 0, 0
	for _, rate := range []int{5, 12, 20, 30, 45} {
		rows, first := travel(rate, 1)
		if first != WheelNotch {
			t.Fatalf("a scroll starts with %d rows", first)
		}
		if rows <= before || rows*100/rate < perNotch {
			t.Fatalf("%d notches a second move %d rows, fewer notches %d", rate, rows, before)
		}
		before, perNotch = rows, rows*100/rate
	}
	if slow, _ := travel(8, 1); slow != 8*WheelNotch {
		t.Fatalf("reading speed is not exact: %d rows", slow)
	}
	if fast, _ := travel(40, 1); fast < 40*WheelNotch*5/2 {
		t.Fatalf("a hard scroll moves only %d rows", fast)
	}
	if rows, _ := travel(400, 1); rows > 1500 {
		t.Fatalf("a touchpad flick moves %d rows", rows)
	}
	// Notches that wait behind a busy frame are as strong as those that do not.
	if smooth, _ := travel(40, 1); true {
		if late, _ := travel(40, 8); late < smooth*3/4 {
			t.Fatalf("a busy shell scrolls %d rows, a free one %d", late, smooth)
		}
	}
}

// A turn is exact again at once, and so is a scroll after a pause.
func TestWheelTurnsPrecisely(t *testing.T) {
	var w WheelEffort
	at := time.Unix(1, 0)
	for range 40 {
		at = at.Add(20 * time.Millisecond)
		w.Rows(at, tea.MouseWheelDown)
	}
	if n := w.Rows(at.Add(20*time.Millisecond), tea.MouseWheelUp); n != WheelNotch {
		t.Fatalf("the first notch back moves %d rows", n)
	}
	if n := w.Rows(at.Add(time.Second), tea.MouseWheelUp); n != WheelNotch {
		t.Fatalf("the first notch after a pause moves %d rows", n)
	}
}

// Every surface gets the effort through its Host. A zoom still acts once for
// each notch.
func TestHostGivesTheEffortToSurfaces(t *testing.T) {
	list := NewList("list", nil)
	items := make([]ListItem, 4000)
	list.SetItems(items)
	host := NewHost(nil, list)
	host.Resize(40, 30)
	host.Layout()
	for range 60 {
		host.Handle(tea.MouseWheelMsg{X: 3, Y: 3, Button: tea.MouseWheelDown})
	}
	if got := list.scroll.Offset(); got < 60*WheelNotch*3/2 {
		t.Fatalf("a hard scroll moved the list %d rows", got)
	}
	evt := MouseWheelEvent(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	evt.rows = 11
	var rest WheelRest
	if rest.Notches(evt) != -1 {
		t.Fatalf("a hard notch is %d steps", rest.Notches(evt))
	}
}
