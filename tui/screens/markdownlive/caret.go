package markdownlive

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/ui"
)

// caretIn finds the row and logical column that show rel. A caret inside
// hidden source goes to the nearest stop.
func caretIn(rows []row, rel int32) (ri, col int) {
	best, bestRow, bestCol := int32(-1), 0, 0
	consider := func(d int32, r, c int) {
		if d < 0 {
			d = -d
		}
		if best < 0 || d < best {
			best, bestRow, bestCol = d, r, c
		}
	}
	for i := range rows {
		r := &rows[i]
		if !r.stops {
			continue
		}
		x := 0
		for j := range r.cells {
			c := &r.cells[j]
			if c.stop() {
				if c.src == c.end {
					if rel == c.src {
						return i, x
					}
				} else if rel >= c.src && rel < c.end {
					return i, x
				}
				consider(rel-c.src, i, x)
			}
			x += int(c.width)
		}
		if r.lineEnd {
			if rel == r.end {
				return i, r.endCol
			}
			consider(rel-r.end, i, r.endCol)
		}
	}
	return bestRow, bestCol
}

// rowStops appends the absolute offsets of a row's caret stops.
func rowStops(dst []int, r *row, base int) []int {
	for j := range r.cells {
		if c := &r.cells[j]; c.stop() {
			dst = append(dst, base+int(c.src))
		}
	}
	if r.lineEnd {
		dst = append(dst, base+int(r.end))
	}
	return dst
}

// stepStop returns the next caret stop after offset (right) or before it,
// as the text looks with the selection from anchor to that stop. The
// layout changes as the caret reaches a line, so the step looks twice.
func (v *View) stepStop(offset, anchor int, right bool) int {
	cand := v.findStop(offset, offset, anchor, right)
	if cand < 0 {
		return offset
	}
	if again := v.findStop(offset, cand, anchor, right); again >= 0 {
		if right && again < cand || !right && again > cand {
			return again
		}
	}
	return cand
}

// stepOnScreen returns the caret stop beside the caret on the screen, for
// the Move on screen setting, on a row with right-to-left text or columns.
// It reports false where a step on the screen is a step in text order: on
// a left-to-right row, or with the Follow text order setting. At the edge
// of a row the caret goes on in the row's reading direction.
func (v *View) stepOnScreen(caret int, right bool) (int, bool) {
	if !bidi.VisualCaret() {
		return 0, false
	}
	p, col := v.caretPos(caret)
	rows := v.rows(p.block)
	if p.row >= len(rows) {
		return 0, false
	}
	r := &rows[p.row]
	if len(r.segs) == 0 && !r.rtl {
		return 0, false
	}
	base := v.base(p.block)
	at := r.visualCol(col)
	best, bestCol := -1, 0
	lo, hi := -1, -1
	consider := func(off, vc int) {
		lo, hi = minStop(lo, off), max(hi, off)
		if off == caret || right && vc <= at || !right && vc >= at {
			return
		}
		if best < 0 || right && vc < bestCol || !right && vc > bestCol {
			best, bestCol = off, vc
		}
	}
	x := 0
	for j := range r.cells {
		c := &r.cells[j]
		if c.stop() {
			consider(base+int(c.src), r.visualCol(x))
		}
		x += int(c.width)
	}
	if r.lineEnd {
		consider(base+int(r.end), r.visualCol(r.endCol))
	}
	if best >= 0 {
		return best, true
	}
	if lo < 0 {
		return 0, false
	}
	// Past the edge: on to the next row in reading order.
	if forward := right != r.rtl; forward {
		return v.stepStop(hi, hi, true), true
	}
	return v.stepStop(lo, lo, false), true
}

func minStop(lo, off int) int {
	if lo < 0 || off < lo {
		return off
	}
	return lo
}

// findStop finds the nearest stop past offset in the direction, laying
// blocks out with the caret at at.
func (v *View) findStop(offset, at, anchor int, right bool) int {
	lo, hi := min(at, anchor), max(at, anchor)
	var stops []int
	for i := v.blockOf(offset); i >= 0 && i < v.blocks(); {
		l := v.layoutWith(i, lo, hi)
		base := v.base(i)
		stops = stops[:0]
		for k := range l.rows {
			stops = rowStops(stops, &l.rows[k], base)
		}
		best := -1
		for _, s := range stops {
			if right && s > offset && (best < 0 || s < best) || !right && s < offset && s > best {
				best = s
			}
		}
		if best >= 0 {
			return best
		}
		if right {
			i++
		} else {
			i--
		}
	}
	return -1
}

// offsetAt returns the offset that a screen column of row p shows: the
// stop under the column, or the row's end past its text.
func (v *View) offsetAt(p viewPos, vcol int) int {
	rows := v.rows(p.block)
	base := v.base(p.block)
	if p.row < 0 || p.row >= len(rows) {
		return base
	}
	r := &rows[p.row]
	lc := r.logicalCol(vcol)
	x, first, last := 0, -1, -1
	for j := range r.cells {
		c := &r.cells[j]
		w := int(c.width)
		if c.stop() {
			if first < 0 {
				first = int(c.src)
			}
			last = int(c.src)
			if lc >= x && lc < x+w {
				return base + int(c.src)
			}
		}
		x += w
	}
	switch {
	case lc >= r.endCol && r.lineEnd:
		return base + int(r.end)
	case lc >= r.endCol && last >= 0:
		return base + last
	case first >= 0 && lc < r.endCol:
		// Left of the text, on a bullet or a bar.
		for j, x := 0, 0; j < len(r.cells); j++ {
			if r.cells[j].stop() && x > lc {
				return base + int(r.cells[j].src)
			}
			x += int(r.cells[j].width)
		}
		return base + first
	case r.lineEnd:
		return base + int(r.end)
	}
	return base
}

// stepRows moves the caret n rows down (n > 0) or up through rows with
// stops, keeping the goal column.
func (v *View) stepRows(caret, n int) int {
	p, col := v.caretPos(caret)
	rows := v.rows(p.block)
	if v.goal < 0 && p.row < len(rows) {
		v.goal = rows[p.row].visualCol(col)
	}
	for n != 0 {
		var (
			q  viewPos
			ok bool
		)
		if n > 0 {
			q, ok = v.next(p)
		} else {
			q, ok = v.prev(p)
		}
		if !ok {
			if n > 0 {
				return len(v.src)
			}
			return 0
		}
		p = q
		if v.rows(p.block)[p.row].stops {
			if n > 0 {
				n--
			} else {
				n++
			}
		}
	}
	return v.offsetAt(p, v.goal)
}

// rowEdge returns the start or the end of the caret's row.
func (v *View) rowEdge(caret int, end bool) int {
	p, _ := v.caretPos(caret)
	rows := v.rows(p.block)
	base := v.base(p.block)
	r := &rows[p.row]
	if !end {
		return base + int(r.start)
	}
	if r.lineEnd {
		return base + int(r.end)
	}
	last := int(r.start)
	for j := range r.cells {
		if r.cells[j].stop() {
			last = int(r.cells[j].src)
		}
	}
	return base + last
}

// rowAt returns the row at screen row y of the view.
func (v *View) rowAt(y int) (viewPos, bool) {
	p := v.top
	for range y {
		q, ok := v.next(p)
		if !ok {
			return p, false
		}
		p = q
	}
	return p, true
}

// cellAt returns the cell at a screen position, or nil.
func (v *View) cellAt(p viewPos, vcol int) *vcell {
	rows := v.rows(p.block)
	r := &rows[p.row]
	lc := r.logicalCol(vcol)
	x := 0
	for j := range r.cells {
		w := int(r.cells[j].width)
		if lc >= x && lc < x+w {
			return &r.cells[j]
		}
		x += w
	}
	return nil
}

// cellSpan returns the source range of the text cell at column vcol of
// row p, or off twice when the column holds no text.
func (v *View) cellSpan(p viewPos, vcol, off int) (int, int) {
	c := v.cellAt(p, vcol)
	if c == nil || !c.stop() || c.end <= c.src || c.pic != nil {
		return off, off
	}
	base := v.base(p.block)
	return base + int(c.src), base + int(c.end)
}

// pointerState follows a mouse press.
type pointerState struct {
	down      bool
	scrollbar bool
	clicks    int
	lastAt    time.Time
	lastX     int
	lastY     int
	// anchor is the word or line a double or triple click selected, for
	// dragging by words or lines.
	anchorLo, anchorHi int
}

const doubleClick = 450 * time.Millisecond

// moveCaret places the caret and keeps it in view.
func (v *View) moveCaret(offset int, extend, keepGoal bool) {
	if !keepGoal {
		v.goal = -1
	}
	v.ed.PlaceCaret(max(0, min(offset, len(v.src))), extend)
	v.blink.MarkActivity()
	v.prepare()
	if keepGoal {
		return
	}
	v.goal = -1
}

// HandleKey moves the caret through the view or makes a Markdown edit. It
// reports false for keys that the editor handles: typing, deleting by
// character, the clipboard and undo.
func (v *View) HandleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if !v.ready() {
		return false, nil
	}
	v.prepare()
	anchor, caret := v.ed.CaretOffsets()
	key := msg.String()
	extend := false
	if rest, ok := strings.CutPrefix(key, "shift+"); ok && motionKeys[rest] {
		extend, key = true, rest
	} else if rest, ok := strings.CutPrefix(key, "ctrl+shift+"); ok && motionKeys["ctrl+"+rest] {
		extend, key = true, "ctrl+"+rest
	}
	if !extend && anchor != caret {
		// Without Shift, a horizontal arrow first collapses the selection
		// to its side.
		switch key {
		case "left":
			v.moveCaret(min(anchor, caret), false, false)
			return true, nil
		case "right":
			v.moveCaret(max(anchor, caret), false, false)
			return true, nil
		}
	}
	if !extend && motionKeys[key] {
		anchor = caret
	}
	switch key {
	case "left", "right":
		right := key == "right"
		target, ok := v.stepOnScreen(caret, right)
		if !ok {
			target = v.stepStop(caret, anchor, right)
		}
		v.moveCaret(target, extend, false)
	case "up":
		v.moveCaret(v.stepRows(caret, -1), extend, true)
	case "down":
		v.moveCaret(v.stepRows(caret, 1), extend, true)
	case "pgup", "pgdown":
		n := max(1, v.height-1)
		if key == "pgup" {
			n = -n
		}
		target := v.stepRows(caret, n)
		v.scroll(n)
		v.moveCaret(target, extend, true)
	case "home":
		v.moveCaret(v.rowEdge(caret, false), extend, false)
	case "end":
		v.moveCaret(v.rowEdge(caret, true), extend, false)
	case "ctrl+home":
		if !v.jumpDoc(0, extend) {
			v.moveCaret(0, extend, false)
		}
	case "ctrl+end":
		if !v.jumpDoc(v.docLen(), extend) {
			v.moveCaret(len(v.src), extend, false)
		}
	default:
		if extend {
			return false, nil
		}
		return v.structural(key, caret, anchor)
	}
	return true, nil
}

// motionKeys are the keys that move the caret; with Shift they select.
var motionKeys = map[string]bool{"left": true, "right": true, "up": true, "down": true, "home": true, "end": true,
	"pgup": true, "pgdown": true, "ctrl+home": true, "ctrl+end": true}

// Handle takes pointer input: clicks place the caret and select, the
// wheel scrolls, and a click on a task box checks it.
func (v *View) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !v.ready() {
		return ui.EventResult{}
	}
	v.prepare()
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	x, y := ctx.LocalX-v.pad, ctx.LocalY
	onBar := ctx.LocalX >= v.Bounds().W-ui.ScrollbarWidth
	switch evt.Kind {
	case ui.EventMouseWheel:
		step := 3
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
			v.scroll(-step)
		case tea.MouseWheelDown:
			v.scroll(step)
		default:
			return ui.EventResult{}
		}
		return paint
	case ui.EventMouseClick:
		m := evt.MouseClick
		if m.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		if onBar {
			v.pointer = pointerState{down: true, scrollbar: true}
			v.scrollTo(y)
			paint.Action = &ui.Action{ID: "ui.capture", Payload: v.ID()}
			return paint
		}
		p, ok := v.rowAt(y)
		if !ok {
			p, _ = v.rowAt(max(0, v.height-1))
		}
		if c := v.cellAt(p, x); c != nil {
			if c.task {
				return v.toggleTask(v.base(p.block)+int(c.end), paint)
			}
			if c.link != "" && (m.Mod&tea.ModCtrl != 0 || m.Mod&tea.ModSuper != 0 || !ctx.Focused) {
				if act, ok := v.linkAction(c.link); ok {
					paint.Action = act
					return paint
				}
			}
		}
		now := time.Now()
		pt := &v.pointer
		if now.Sub(pt.lastAt) < doubleClick && abs(pt.lastX-x) <= 1 && pt.lastY == y {
			pt.clicks = pt.clicks%3 + 1
		} else {
			pt.clicks = 1
		}
		pt.lastAt, pt.lastX, pt.lastY, pt.down, pt.scrollbar = now, x, y, true, false
		off := v.offsetAt(p, x)
		switch pt.clicks {
		case 1:
			v.moveCaret(off, m.Mod&tea.ModShift != 0, false)
			pt.anchorLo, pt.anchorHi = v.cellSpan(p, x, off)
		case 2:
			lo, hi := wordAt(v.src, off)
			pt.anchorLo, pt.anchorHi = lo, hi
			v.ed.SelectOffsets(lo, hi)
			v.prepare()
		case 3:
			lo, hi := lineStart(v.src, off), lineEnd(v.src, off)
			pt.anchorLo, pt.anchorHi = lo, hi
			v.ed.SelectOffsets(lo, hi)
			v.prepare()
		}
		paint.Action = &ui.Action{ID: "ui.capture", Payload: v.ID()}
		return paint
	case ui.EventMouseMotion:
		pt := &v.pointer
		if !pt.down {
			return ui.EventResult{}
		}
		if pt.scrollbar {
			v.scrollTo(y)
			return paint
		}
		if y < 0 {
			v.scroll(-1)
			y = 0
		} else if y >= v.height {
			v.scroll(1)
			y = v.height - 1
		}
		p, _ := v.rowAt(y)
		off := v.offsetAt(p, x)
		switch pt.clicks {
		case 2:
			lo, hi := wordAt(v.src, off)
			v.selectSpan(pt.anchorLo, pt.anchorHi, lo, hi)
		case 3:
			v.selectSpan(pt.anchorLo, pt.anchorHi, lineStart(v.src, off), lineEnd(v.src, off))
		default:
			// A drag selects whole cells: the pressed one and the one under
			// the pointer, as in the other text views.
			lo, hi := v.cellSpan(p, x, off)
			v.selectSpan(pt.anchorLo, pt.anchorHi, lo, hi)
		}
		return paint
	case ui.EventMouseRelease:
		if !v.pointer.down {
			return ui.EventResult{}
		}
		v.pointer.down, v.pointer.scrollbar = false, false
		return paint
	}
	return ui.EventResult{}
}

// CancelPointerCapture ends a drag.
func (v *View) CancelPointerCapture() {
	v.pointer.down, v.pointer.scrollbar = false, false
}

var _ ui.PointerCaptureCanceller = (*View)(nil)

// selectSpan selects from the anchor span to the span under the pointer,
// whole words or lines.
func (v *View) selectSpan(alo, ahi, lo, hi int) {
	if lo < alo {
		v.ed.SelectOffsets(ahi, lo)
	} else {
		v.ed.SelectOffsets(alo, max(hi, ahi))
	}
	v.prepare()
}

// scrollTo moves the view to the part of the text at scrollbar row y.
func (v *View) scrollTo(y int) {
	total := v.docLen()
	if v.height <= 0 || total == 0 {
		return
	}
	y = max(0, min(y, v.height-1))
	abs := int64(y) * total / int64(max(1, v.height-1))
	if w, ok := v.window(); ok {
		start, _ := w.Span()
		if abs < start || abs > start+int64(len(v.src)) {
			// The part that holds the offset is not here yet: it
			// shows at the top when it comes.
			v.topAbs, v.wantTop = abs, true
			w.Reach(abs)
			return
		}
	}
	off := int(abs - v.winStart)
	v.top, _ = v.caretPos(off)
	v.top = v.normalize(v.top)
	v.clampBottom()
}

// wordAt returns the word around offset, or the run of other characters
// there.
func wordAt(src string, offset int) (int, int) {
	offset = max(0, min(offset, len(src)))
	class := func(r rune) int {
		switch {
		case r == '\n':
			return 0
		case unicode.IsSpace(r):
			return 1
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || unicode.Is(unicode.Mn, r):
			return 2
		}
		return 3
	}
	at := offset
	if at == len(src) && at > 0 {
		_, n := utf8.DecodeLastRuneInString(src[:at])
		at -= n
	}
	if at >= len(src) {
		return offset, offset
	}
	r, _ := utf8.DecodeRuneInString(src[at:])
	k := class(r)
	if k == 0 {
		return at, at
	}
	lo, hi := at, at
	for lo > 0 {
		p, n := utf8.DecodeLastRuneInString(src[:lo])
		if class(p) != k {
			break
		}
		lo -= n
	}
	for hi < len(src) {
		p, n := utf8.DecodeRuneInString(src[hi:])
		if class(p) != k {
			break
		}
		hi += n
	}
	return lo, hi
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
