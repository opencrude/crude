package viewmodel

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/ui"
)

// touchMove is one or two fingers that move a page, picture or scene
// (ui.TouchSurface), from the first step until what they threw comes to rest.
type touchMove struct {
	surface ui.TouchSurface
	host    *ui.Host
	held    bool
	// columns, rows and scale are how far the fingers have moved it.
	columns, rows, scale float64
	// thrownX and thrownY are how far it still glides after a flick that ended
	// at startedAt; glidedX and glidedY how far it has.
	thrownX, thrownY, glidedX, glidedY float64
	startedAt                          time.Time
	framePending                       bool
}

// touchMoveFrameMsg moves a glide.
type touchMoveFrameMsg struct{ surface ui.TouchSurface }

// coastSlowdown is how fast a thrown page slows down, per millisecond, as a
// list does that the viewer scrolls (glide in crude.js).
const coastSlowdown = 0.0021

// moveTouched follows the fingers of a pan or a pinch.
func (m *App) moveTouched(msg hostterm.GestureMsg) {
	t := &m.viewer.move
	if !t.held {
		*t = touchMove{held: true, scale: 1}
		host, x, y := m.hostAt(msg.X, msg.Y)
		if surface, _ := host.TouchSurfaceAt(x, y); surface != nil {
			t.surface, t.host = surface, host
		}
	}
	if t.surface == nil {
		return
	}
	plane, _ := t.surface.(ui.TouchPlaner)
	if msg.Serial != 0 && plane != nil {
		plane.TouchSettled() // the fingers came down on what the screen shows
	}
	columns, rows := msg.Columns-t.columns, msg.Rows-t.rows
	moved := false
	if msg.Scale > 0 {
		// Between the fingers, before this step.
		x, y := touchedPlace(msg)
		x, y = m.cellOnTouched(x+t.columns, y+t.rows)
		moved = t.surface.TouchPinch(msg.Scale/t.scale, x, y, columns, rows)
		t.scale = msg.Scale
	} else {
		moved = t.surface.TouchMove(columns, rows)
	}
	t.columns, t.rows = msg.Columns, msg.Rows
	if msg.Serial != 0 {
		// The viewer waits for the place that includes this.
		m.viewer.planeSerial, moved = msg.Serial, true
		if plane != nil {
			plane.TouchSettled()
		}
	}
	if moved {
		m.showTouched()
	}
}

// touchedPlace is where a gesture began: the exact place, or the middle of its
// cell.
func touchedPlace(msg hostterm.GestureMsg) (x, y float64) {
	if msg.At != nil {
		return msg.At[0], msg.At[1]
	}
	return float64(msg.X) + .5, float64(msg.Y) + .5
}

// lookTouched prepares pictures for a place that the viewer already shows.
func (m *App) lookTouched(msg hostterm.GestureMsg) tea.Cmd {
	host, x, y := m.hostAt(msg.X, msg.Y)
	surface, at := host.TouchSurfaceAt(x, y)
	if plane, ok := surface.(ui.TouchPlaner); ok {
		px, py := touchedPlace(msg)
		factor := msg.Scale
		if factor <= 0 {
			factor = 1
		}
		plane.TouchLook(factor, px-float64(msg.X-x+at.X), py-float64(msg.Y-y+at.Y), msg.Columns, msg.Rows)
		m.forceFrame() // pictures that are ready already go to the viewer
	}
	return nil
}

// touchStroke is a finger that draws on a page (ui.TouchCanvas).
type touchStroke struct {
	canvas ui.TouchCanvas
	host   *ui.Host
	x, y   float64 // where the finger is, in cells of the canvas
}

// drawTouched follows a finger that draws.
func (m *App) drawTouched(msg hostterm.GestureMsg) {
	d := &m.viewer.draw
	for _, at := range msg.Path {
		step := ui.DrawMove
		if d.canvas == nil {
			host, x, y := m.hostAt(int(at[0]), int(at[1]))
			canvas := host.TouchCanvasAt(x, y)
			if canvas == nil {
				return
			}
			if host == m.rootHost {
				m.activatePaneAt(int(at[0]), int(at[1]))
			}
			*d, step = touchStroke{canvas: canvas, host: host}, ui.DrawStart
		}
		r, ok := m.touchedRect(d.host, d.canvas.ID())
		if !ok {
			*d = touchStroke{}
			return
		}
		d.x, d.y = at[0]-float64(r.X), at[1]-float64(r.Y)
		d.canvas.TouchDraw(d.x, d.y, step)
	}
	if d.canvas == nil {
		return
	}
	host, id := d.host, d.canvas.ID()
	switch msg.Name {
	case termstream.GestureDrawEnd:
		d.canvas.TouchDraw(d.x, d.y, ui.DrawEnd)
		*d = touchStroke{}
	case termstream.GestureDrawCancel:
		d.canvas.TouchDraw(d.x, d.y, ui.DrawCancel)
		*d = touchStroke{}
	}
	host.MarkComponentPaint(id)
	host.MarkLayout()
	m.showHost(host)
}

// cellOnTouched is a place on the screen in cells of the held surface.
func (m *App) cellOnTouched(x, y float64) (float64, float64) {
	if r, ok := m.touchedRect(m.viewer.move.host, m.viewer.move.surface.ID()); ok {
		return x - float64(r.X), y - float64(r.Y)
	}
	return x, y
}

// showTouched presents the surface where it is now. Zoom can give or take a
// scrollbar, so the host lays it out again.
func (m *App) showTouched() {
	t := &m.viewer.move
	t.host.MarkComponentPaint(t.surface.ID())
	t.host.MarkLayout()
	m.showHost(t.host)
}

// showHost presents a host inside a region of the shell.
func (m *App) showHost(host *ui.Host) {
	if host != m.rootHost && m.rootHost != nil {
		m.rootHost.MarkPaint()
	}
	if fw := m.windowOfHost(host); fw != nil {
		fw.MarkContentDirty()
	}
	m.forceFrame()
}

// throwTouched lets the surface go. What a flick threw glides on.
func (m *App) throwTouched(msg hostterm.GestureMsg) tea.Cmd {
	t := &m.viewer.move
	if plane, ok := t.surface.(ui.TouchPlaner); ok && msg.Name == termstream.GestureZoomEnd && plane.TouchSettled() {
		m.showTouched()
	}
	t.held = false
	t.thrownX, t.thrownY, t.startedAt = msg.Columns, msg.Rows, time.Now()
	return m.nextTouchedFrame()
}

func (m *App) nextTouchedFrame() tea.Cmd {
	t := &m.viewer.move
	if t.surface == nil || t.held || t.framePending {
		return nil
	}
	if math.Hypot(t.thrownX-t.glidedX, t.thrownY-t.glidedY) < .5 {
		*t = touchMove{}
		return nil
	}
	t.framePending = true
	frame := touchMoveFrameMsg{t.surface}
	return tea.Tick(interactiveFrameInterval, func(time.Time) tea.Msg { return frame })
}

// advanceTouched moves a glide to now. It ends at the edge of the content.
func (m *App) advanceTouched(msg touchMoveFrameMsg) tea.Cmd {
	t := &m.viewer.move
	if t.held || t.surface != msg.surface {
		return nil // a new finger stopped it
	}
	t.framePending = false
	way := 1 - math.Exp(-coastSlowdown*float64(time.Since(t.startedAt).Milliseconds()))
	x, y := t.thrownX*way, t.thrownY*way
	if !t.surface.TouchMove(x-t.glidedX, y-t.glidedY) && way > .1 {
		*t = touchMove{}
		return nil
	}
	t.glidedX, t.glidedY = x, y
	m.showTouched()
	m.presentImmediateFrame()
	return m.nextTouchedFrame()
}

// stopTouched reports a press that caught a gliding page: it only stops it.
func (m *App) stopTouched(msg tea.Msg) bool {
	t := &m.viewer.move
	if _, press := msg.(tea.MouseClickMsg); !press || t.surface == nil || t.held {
		return false
	}
	*t = touchMove{}
	return true
}
