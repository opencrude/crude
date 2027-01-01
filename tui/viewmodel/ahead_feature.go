package viewmodel

import (
	"hash/maphash"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/hostterm"
	"crude/tui/surface"
	"crude/tui/ui"
)

// aheadFeature gives a touch viewer the rows around the view before a finger
// needs them. The viewer slides them itself, so content follows the finger
// from its first step, also when a frame is late or the network is slow.
type aheadFeature struct {
	surface    string // the surface that the viewer knows
	area       ui.Rect
	background cell.Color
	step       int
	fixed      []termstream.AheadBox
	offset     int
	place      [7]int         // what the last state said of the area and the position
	towards    int            // 1 or -1: where the last scroll went
	known      map[int]uint64 // what the viewer has, by content row
	check      int            // the next known row to look at again
	checked    time.Time      // when the last look at all rows ended
	busy       bool           // rows are still missing: frames go on
	unready    bool           // rows near the view are not laid out yet
	marks      []ui.AheadMark // the content at the top of the view and below it
	origin     int            // the sum of all moves: no surface starts again at zero
	shown      []cell.Cell    // the view of the last frame
	spare      []cell.Cell    // to use again
	shownAt    int            // and its first content row
	stale      bool           // much of the view changed: so did the rows around it
	hurry      bool           // look at all rows again without a rest
	buf        *surface.CellBuffer
	out        aheadQueue
	serial     uint64 // the last scroll of the viewer that was done
	told       uint64 // the serial in the last state
}

const (
	aheadRows  = 48 // rows kept ready on each side of the view
	aheadMore  = 96 // and on the side that a scroll goes to
	aheadFrame = 36 // rows painted for one frame
	// aheadCheck is how often the rows that the viewer has are compared with
	// what they would be now, such as a reply that grows below the view.
	aheadCheck = 250 * time.Millisecond
)

var aheadSeed = maphash.MakeSeed()

// publishAhead finds the surface of this frame and paints rows that the viewer
// does not have. They go to it after the output of the frame (aheadWritten).
func (m *App) publishAhead(now time.Time) {
	hosted := m.viewer.hosted
	if hosted == nil || hosted.Ahead == nil || !m.viewer.touch {
		return
	}
	a := &m.viewer.ahead
	host, found, ok := m.aheadSurface()
	state := termstream.Ahead{}
	if !ok {
		a.busy = false
		if a.surface != "" {
			*a = aheadFeature{out: a.out, serial: a.serial, origin: a.origin}
			a.out.add(state)
		}
		return
	}
	dx, dy := m.hostOrigin(host)
	step, area := found.Scroll.Step(), found.Area
	area.X, area.Y = area.X+dx, area.Y+dy
	offset, content := found.Scroll.Offset()*step, found.Scroll.Content()*step
	id := string(found.Painter.ID())
	background := m.rootHost.Tokens().Color(ui.ColorBg)
	if id != a.surface || area.X != a.area.X || area.W != a.area.W || step != a.step || background != a.background {
		*a = aheadFeature{surface: id, background: background, step: step, known: make(map[int]uint64), out: a.out, buf: a.buf, offset: offset, serial: a.serial, origin: a.origin}
		state.Reset = true
	} else if moved := a.follow(found.Painter); moved != 0 {
		state.Moved = moved
		a.shownAt += moved
		a.origin += moved
	}
	a.area = area
	if d := offset - a.offset - state.Moved; d != 0 {
		a.towards = 1
		if d < 0 {
			a.towards = -1
		}
	}
	a.offset = offset
	if marker, ok := found.Painter.(ui.AheadMarker); ok {
		a.marks = marker.AheadMarks(a.marks[:0], offset)
	}
	state.ID, state.X, state.Y, state.W, state.H = id, area.X, area.Y, area.W, area.H
	state.Offset, state.Content, state.Step, state.Serial, state.Origin = offset, content, step, a.serial, a.origin
	state.Rows = a.paint(host, found, step, content, a.changed(m.compositor.CurrentBuffer(), step), now)
	place := [7]int{area.X, area.Y, area.W, area.H, offset, content, step}
	state.Fixed = m.fixedOver(host, found.Area, found.Painter.ID(), dx, dy)
	if len(state.Rows) > 0 || state.Reset || state.Moved != 0 || place != a.place || a.serial != a.told || !slices.Equal(state.Fixed, a.fixed) {
		a.place, a.fixed, a.told = place, state.Fixed, a.serial
		a.out.add(state)
	}
}

// fixedOver are the controls of a host over an area of a component, and the
// windows.
func (m *App) fixedOver(host *ui.Host, a ui.Rect, id ui.ComponentID, dx, dy int) []termstream.AheadBox {
	var fixed []termstream.AheadBox
	for _, r := range host.FixedOver(a, id) {
		fixed = append(fixed, termstream.AheadBox{X: r.X + dx, Y: r.Y + dy, W: r.W, H: r.H})
	}
	if m.windowManager == nil {
		return fixed
	}
	for _, fw := range m.windowManager.Windows() {
		if !fw.Visible() || windowContentHost(fw) == host {
			continue
		}
		x, y := fw.Position()
		w, h := fw.Size()
		x0, y0 := max(x, a.X+dx), max(y, a.Y+dy)
		x1, y1 := min(x+w, a.X+dx+a.W), min(y+h, a.Y+dy+a.H)
		if x0 < x1 && y0 < y1 {
			fixed = append(fixed, termstream.AheadBox{X: x0, Y: y0, W: x1 - x0, H: y1 - y0})
		}
	}
	return fixed
}

// aheadWritten is what sends the waiting rows when the output of a view is
// written, or nil.
func (m *App) aheadWritten() func() {
	if hosted := m.viewer.hosted; hosted != nil && hosted.Ahead != nil {
		return m.viewer.ahead.out.written(hosted.Ahead)
	}
	return nil
}

// aheadSurface is the content that a finger scrolls on this frame.
func (m *App) aheadSurface() (*ui.Host, ui.Ahead, bool) {
	if m.drawerOpen() || m.pickShown() {
		return nil, ui.Ahead{}, false
	}
	host := m.rootHost
	if fw := m.focusedPopup(); fw != nil {
		host = windowContentHost(fw)
	}
	found, ok := host.AheadArea()
	return host, found, ok
}

// follow finds how far the known rows moved because content above them changed.
func (a *aheadFeature) follow(painter ui.AheadPainter) int {
	marker, ok := painter.(ui.AheadMarker)
	if !ok {
		return 0
	}
	moved := 0
	for i, mark := range a.marks {
		start, found := marker.AheadFind(mark.ID)
		if !found {
			continue // it became a part of another item
		}
		moved = start - mark.Start
		// The first item of all can also lose rows of its own when others come
		// before it. The next one tells how far the rest went.
		if i > 0 || mark.Start > 0 || moved == 0 {
			break
		}
	}
	if moved == 0 {
		return 0
	}
	known := make(map[int]uint64, len(a.known))
	for row, sum := range a.known {
		known[row+moved] = sum
	}
	a.known, a.check = known, max(0, a.check+moved)
	return moved
}

// changed returns the items in the view that this frame shows in another way
// than the last one. The viewer covers the screen with its own rows, so it
// needs them now: a folder opens, a reply grows.
func (a *aheadFeature) changed(buf *surface.CellBuffer, step int) []int {
	r, last, lastAt := a.area, a.shown, a.shownAt
	same := len(last) == r.W*r.H
	a.shown, a.spare, a.shownAt = a.spare[:0], last, a.offset
	var items []int
	both := 0
	for y := range r.H {
		var row []cell.Cell
		if r.Y+y < buf.Height() {
			row = buf.Row(r.Y + y)
		}
		row = row[min(r.X, len(row)):min(r.X+r.W, len(row))]
		a.shown = append(a.shown, row...)
		for range r.W - len(row) {
			a.shown = append(a.shown, cell.Cell{})
		}
		was := y + a.offset - lastAt
		if !same || was < 0 || was >= r.H {
			continue
		}
		both++
		if item := (a.offset + y) / step * step; !slices.Equal(last[was*r.W:(was+1)*r.W], a.shown[y*r.W:]) && (len(items) == 0 || items[len(items)-1] != item) {
			items = append(items, item)
		}
	}
	a.stale = a.stale || len(items)*step*4 > both
	return items
}

// paint returns the changed items of the view, the rows that the viewer does
// not have, the closest first, and when it has all of them, those that changed
// since.
func (a *aheadFeature) paint(host *ui.Host, found ui.Ahead, step, content int, changed []int, now time.Time) []termstream.AheadRows {
	changed = slices.DeleteFunc(changed, func(row int) bool {
		_, known := a.known[row]
		return !known || row >= content || !found.Painter.AheadReady(row)
	})
	out := a.rows(host, found, changed, step, true)
	for row := range a.known {
		if row < a.offset-termstream.AheadKeep || row >= a.offset+a.area.H+termstream.AheadKeep || row >= content {
			delete(a.known, row)
		}
	}
	above, below := aheadRows, aheadRows
	if a.towards > 0 {
		below = aheadMore
	} else if a.towards < 0 {
		above = aheadMore
	}
	first := max(0, a.offset-above) / step * step
	last := min(content, a.offset+a.area.H+below)
	a.unready = false
	missing := func(row int) bool {
		if _, known := a.known[row]; known {
			return false
		}
		ready := found.Painter.AheadReady(row)
		a.unready = a.unready || !ready
		return ready
	}
	// From the view outwards, on the side of the scroll first.
	top, bottom := a.offset, a.offset
	var want []int
	for (top >= first || bottom < last) && len(want)*step < aheadFrame {
		sides := [2]int{bottom, top - step}
		bottom, top = bottom+step, top-step
		if a.towards < 0 {
			sides[0], sides[1] = sides[1], sides[0]
		}
		for _, row := range sides {
			if row >= first && row < last && missing(row) {
				want = append(want, row)
			}
		}
	}
	a.busy = len(want) > 0
	if a.busy {
		return append(out, a.rows(host, found, want, step, false)...)
	}
	if a.stale {
		a.stale, a.hurry, a.check, a.checked = false, true, 0, time.Time{}
	}
	if a.check == 0 && now.Sub(a.checked) < aheadCheck {
		return out
	}
	row := max(a.check, first) / step * step
	for ; row < last && len(want)*step < aheadFrame; row += step {
		if found.Painter.AheadReady(row) {
			want = append(want, row)
		}
	}
	a.check = row
	if row >= last {
		a.check, a.checked, a.hurry = 0, now, false
	}
	a.busy = a.hurry
	return append(out, a.rows(host, found, want, step, true)...)
}

// rows paints items and returns them, or only those that changed.
func (a *aheadFeature) rows(host *ui.Host, found ui.Ahead, items []int, step int, changed bool) []termstream.AheadRows {
	if len(items) == 0 {
		return nil
	}
	first, last := items[0], items[0]
	for _, row := range items {
		first, last = min(first, row), max(last, row+step)
	}
	wanted := make(map[int]bool, len(items))
	for _, row := range items {
		wanted[row] = true
	}
	var out []termstream.AheadRows
	for from := first; from < last; {
		if !wanted[from] {
			from += step
			continue
		}
		to := from
		for wanted[to] {
			to += step
		}
		out = a.run(out, host, found, from, to-from, changed)
		from = to
	}
	return out
}

func (a *aheadFeature) run(out []termstream.AheadRows, host *ui.Host, found ui.Ahead, first, count int, changed bool) []termstream.AheadRows {
	if a.buf == nil || a.buf.Width() != a.area.W || a.buf.Height() != count {
		a.buf = surface.NewCellBuffer(a.area.W, count)
	}
	a.buf.Fill(cell.BlankCell(a.background))
	host.PaintAhead(found, a.buf, first, count)
	// The compositor shows the page behind cells without a color.
	for y := range count {
		row := a.buf.Row(y)
		for x := range row {
			if row[x].BG.IsDefault() {
				row[x].BG = a.background
			}
		}
	}
	next := -1
	for y, line := range strings.Split(compositor.GenerateANSI(a.buf), "\n") {
		row, sum := first+y, maphash.String(aheadSeed, line)
		if old, known := a.known[row]; changed && known && old == sum {
			continue
		}
		a.known[row] = sum
		if row == next {
			run := &out[len(out)-1]
			run.Count++
			run.ANSI += "\r\n" + line
		} else {
			out = append(out, termstream.AheadRows{First: row, Count: 1, ANSI: line})
		}
		next = row + 1
	}
	return out
}

// aheadQueue keeps states until the output of their frame, or of a later one,
// is written. The program's writer takes them on its own goroutine.
type aheadQueue struct{ box *aheadBox }

type aheadBox struct {
	mu      sync.Mutex
	made    int // states so far
	sent    int
	waiting []termstream.Ahead
}

func (q *aheadQueue) add(state termstream.Ahead) {
	if q.box == nil {
		q.box = &aheadBox{}
	}
	q.box.mu.Lock()
	defer q.box.mu.Unlock()
	q.box.made++
	q.box.waiting = append(q.box.waiting, state)
}

// written returns the function that sends what waits now.
func (q *aheadQueue) written(send func(termstream.Ahead)) func() {
	b := q.box
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.waiting) == 0 {
		return nil
	}
	until := b.made
	return func() {
		b.mu.Lock()
		count := max(0, min(until-b.sent, len(b.waiting)))
		ready := b.waiting[:count:count]
		b.waiting = b.waiting[count:]
		b.sent += count
		b.mu.Unlock()
		for i, state := range ready {
			// Only the last position was shown. An earlier frame still
			// brings its rows.
			if i == len(ready)-1 || state.Reset || state.Moved != 0 || len(state.Rows) > 0 || state.ID != ready[i+1].ID {
				send(state)
			}
		}
	}
}

// scrollTouched puts a content row at the top of the surface under a finger.
// It scrolls as the finger itself would, so that everything that a scroll
// does, such as loading older messages, still happens.
func (m *App) scrollTouched(msg hostterm.GestureMsg) tea.Cmd {
	m.viewer.ahead.serial = max(m.viewer.ahead.serial, msg.Serial)
	host, found, ok := m.aheadSurface()
	if !ok {
		return nil
	}
	step := found.Scroll.Step()
	target := max(0, min(int(msg.Row)/step, found.Scroll.MaxOffset()))
	if painter, ok := found.Painter.(ui.AheadScroller); ok {
		cmd := painter.ScrollAhead(target * step)
		host.MarkComponentPaint(found.Painter.ID())
		host.MarkLayout()
		m.showHost(host)
		return cmd
	}
	var cmds []tea.Cmd
	for left := aheadSteps; left > 0; left-- {
		before := found.Scroll.Offset()
		if before == target {
			break
		}
		wheel := tea.MouseWheelMsg{X: msg.X, Y: msg.Y, Button: tea.MouseWheelDown}
		if target < before {
			wheel.Button = tea.MouseWheelUp
		}
		for range step {
			_, cmd := m.Update(wheel)
			cmds = append(cmds, cmd)
		}
		_, now, ok := m.aheadSurface()
		if !ok || now.Painter != found.Painter || now.Scroll.Offset() == before {
			break
		}
		found = now
	}
	return tea.Batch(cmds...)
}

// renumber counts the row of a gesture as the content is now. Rows can have come
// in above it since the viewer reported it.
func (a *aheadFeature) renumber(msg *hostterm.GestureMsg) {
	msg.Row = max(0, msg.Row+float64(a.origin-msg.Origin))
	msg.Origin = a.origin
}

// aheadSteps bounds one GestureScroll.
const aheadSteps = 4 * termstream.AheadKeep

// tapTouched presses a content row.
func (m *App) tapTouched(msg hostterm.GestureMsg) tea.Cmd {
	m.viewer.ahead.serial = max(m.viewer.ahead.serial, msg.Serial)
	msg.Content = true
	shown := m.showTouchedRow(&msg)
	_, press := m.Update(tea.MouseClickMsg{X: msg.X, Y: msg.Y, Button: tea.MouseLeft})
	_, release := m.Update(tea.MouseReleaseMsg{X: msg.X, Y: msg.Y, Button: tea.MouseLeft})
	return tea.Batch(shown, press, release)
}

// showTouchedRow scrolls no more than needed to show the item under a finger,
// and puts the cell of the gesture on it. The viewer can show an item that the
// screen of Crude has only partly or not yet.
func (m *App) showTouchedRow(msg *hostterm.GestureMsg) tea.Cmd {
	host, found, ok := m.aheadSurface()
	if !ok || !msg.Content {
		return nil
	}
	step := found.Scroll.Step()
	row := min(int(msg.Row), found.Scroll.Content()*step-1)
	offset := found.Scroll.Offset() * step
	first := row / step * step
	want := max(min(offset, first), first+step-found.Area.H)
	var cmd tea.Cmd
	if want != offset {
		to := *msg
		to.Row = float64((want + step - 1) / step * step)
		cmd = m.scrollTouched(to)
		// A press acts on the rows of the last frame.
		m.configureShell()
		m.prepareShellSurface()
		m.paintShellSurface()
		m.rootHost.MarkPaint() // the frame itself still goes out
		if _, found, ok = m.aheadSurface(); !ok {
			return cmd
		}
		offset = found.Scroll.Offset() * step
	}
	_, dy := m.hostOrigin(host)
	msg.Y = found.Area.Y + dy + row - offset
	return cmd
}
