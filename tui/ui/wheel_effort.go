package ui

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"
)

// WheelEffort turns the effort at a mouse wheel or touchpad into rows: single
// notches move WheelNotch rows, and faster ones move more each. A Host has one,
// so every surface scrolls alike.
//
// It counts notches instead of the time between two of them. Notches that wait
// while the shell is busy arrive together and still show the same effort.
type WheelEffort struct {
	button tea.MouseButton
	last   time.Time
	// level is the number of recent notches, each fading with wheelMemory.
	level float64
	rest  float64 // parts of rows for the next notch
}

const (
	wheelMemory = 150 * time.Millisecond
	// Up to wheelCalm recent notches, about ten each second, is reading.
	wheelCalm = 2.
	wheelGain = .6
	// wheelMost bounds the speed: about 900 rows each second.
	wheelMost = 45.
)

// Rows returns how many rows this notch moves.
func (w *WheelEffort) Rows(now time.Time, button tea.MouseButton) int {
	gap := now.Sub(w.last)
	if button != w.button || gap < 0 || gap > WheelGestureIdle {
		*w = WheelEffort{button: button}
	} else {
		w.level *= math.Exp(-float64(gap) / float64(wheelMemory))
	}
	w.last = now
	w.level++
	rows := WheelNotch*max(1, min(1+(w.level-wheelCalm)*wheelGain, wheelMost/w.level)) + w.rest
	whole := math.Floor(rows)
	w.rest = rows - whole
	return int(whole)
}
