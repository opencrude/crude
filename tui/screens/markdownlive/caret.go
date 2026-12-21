package markdownlive

import (
	"sort"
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

// Verify the order once for a long layout. Wrapped table cells, repeated
// object rows and hidden syntax need not be in increasing source order.
func orderedStops(rows []row) bool {
	last := int32(-1)
	for i := range rows {
		r := &rows[i]
		if !r.stops || r.start <= last {
			return false
		}
		for j := range r.cells {
			if c := &r.cells[j]; c.stop() {
				if c.src < r.start {
					return false
				}
				last = max(last, c.src, c.end-1)
			}
		}
		if r.lineEnd {
			if r.end < r.start {
				return false
			}
			last = max(last, r.end)
		}
	}
	return true
}

// near includes both neighbors so motions across a line break and a caret
// inside hidden markup use the same nearest-stop rule as a short block.
func (l *blockLayout) near(rel int32) ([]row, int) {
	if !l.ordered {
		return l.rows, 0
	}
	after := sort.Search(len(l.rows), func(i int) bool { return l.rows[i].start > rel })
	first := max(0, after-2)
	return l.rows[first:min(after+1, len(l.rows))], first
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

// A visual arrow walks the physical rows in one order, even when the next
// paragraph changes direction. Mixing a visual step with a logical wrap
// sends the caret back to the row it just left. Match the source editor.
func (v *View) stepOnScreen(caret int, right bool) (int, bool) {
	if !bidi.VisualCaret() {
		return 0, false
	}
	p, col := v.caretPos(caret)
	r := &v.rows(p.block)[p.row]
	base := v.base(p.block)
	if off := r.beside(r.visualCol(col), right, caret-base); off >= 0 {
		return base + off, true
	}
	for {
		var ok bool
		if right {
			p, ok = v.next(p)
		} else {
			p, ok = v.prev(p)
		}
		if !ok {
			return caret, true
		}
		r = &v.rows(p.block)[p.row]
		if !r.stops {
			continue
		}
		base = v.base(p.block)
		edge := -2
		if !right {
			edge = v.width + 2
		}
		off := r.beside(edge, right, caret-base)
		if off < 0 {
			continue
		}
		// A newly active line can gain delimiters and extra wraps. Enter
		// its actual outer edge, not the old collapsed line's first byte.
		if v.syntax == Markdown && v.layout(p.block).caretDependent && lineStart(v.src, base+off) != lineStart(v.src, caret) {
			at := base + off
			layout := v.layoutWith(p.block, at, at)
			rows, _ := layout.near(int32(off))
			i, _ := caretIn(rows, int32(off))
			start, end := lineStart(v.src, at)-base, lineEnd(v.src, at)-base
			delta := 1
			if right {
				delta = -1
			}
			for j := i + delta; j >= 0 && j < len(rows); j += delta {
				if !rows[j].stops {
					continue
				}
				if int(rows[j].start) < start || int(rows[j].start) > end {
					break
				}
				i = j
			}
			if actual := rows[i].beside(edge, right, caret-base); actual >= 0 {
				off = actual
			}
		}
		return base + off, true
	}
}

// beside returns the closest stop strictly on one side of a visual column.
// Tables interleave different cells' source ranges across wrapped rows.
func (r *row) beside(at int, right bool, skip int) int {
	best, bestCol := -1, 0
	consider := func(off, col int) {
		if off == skip {
			return
		}
		vc := r.visualCol(col)
		if right && vc > at && (best < 0 || vc < bestCol) || !right && vc < at && (best < 0 || vc > bestCol) {
			best, bestCol = off, vc
		}
	}
	x := 0
	for j := range r.cells {
		c := &r.cells[j]
		if c.stop() {
			consider(int(c.src), x)
		}
		x += int(c.width)
	}
	if r.lineEnd {
		consider(int(r.end), r.endCol)
	}
	return best
}

// findStop finds the nearest stop past offset in the direction, laying
// blocks out with the caret at at.
func (v *View) findStop(offset, at, anchor int, right bool) int {
	lo, hi := min(at, anchor), max(at, anchor)
	for i := v.blockOf(offset); i >= 0 && i < v.blocks(); {
		l := v.layoutWith(i, lo, hi)
		base := v.base(i)
		best := -1
		consider := func(rel int32) {
			s := base + int(rel)
			if right && s > offset && (best < 0 || s < best) || !right && s < offset && s > best {
				best = s
			}
		}
		rows, _ := l.near(int32(offset - base))
		for k := range rows {
			r := &rows[k]
			if !r.stops {
				continue
			}
			for j := range r.cells {
				if c := &r.cells[j]; c.stop() {
					consider(c.src)
				}
			}
			if r.lineEnd {
				consider(r.end)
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
	if r.hit > 0 {
		return base + int(r.hit) - 1
	}
	if !r.stops && r.heading == nil {
		// Borders and dividers belong to the closest text row in this
		// block, not to the blank line preceding the whole block.
		for delta := 1; delta < len(rows); delta++ {
			for _, j := range []int{p.row - delta, p.row + delta} {
				if j >= 0 && j < len(rows) && rows[j].stops {
					return v.offsetAt(viewPos{p.block, j}, vcol)
				}
			}
		}
	}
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

// cellSpan returns the source range of a grapheme or inline drawing.
// A block picture with only a hit position has no selectable range.
func (v *View) cellSpan(p viewPos, vcol, off int) (int, int) {
	c := v.cellAt(p, vcol)
	if c == nil || c.src < 0 || c.end <= c.src {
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
	// A press on an inline drawing may become a drag. Keep the drawn
	// geometry for hit testing until the release confirms a plain click.
	inline   bool
	image    *ui.Picture
	revision uint64
}

const doubleClick = 450 * time.Millisecond

// moveCaret places the caret and keeps it in view.
func (v *View) moveCaret(offset int, extend, keepGoal bool) {
	if !keepGoal {
		v.goal = -1
	}
	v.editing = true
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
	if msg.Code == tea.KeyEsc {
		return v.EndEdit(), nil
	}
	if motionKeys[msg.String()] {
		v.CancelLanding()
	}
	if motionKeys[msg.String()] || msg.Text != "" || msg.Code == tea.KeyEnter || msg.Code == tea.KeyBackspace || msg.Code == tea.KeyDelete {
		v.editing = true
	}
	if v.formatKey(msg) {
		return true, nil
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
		v.CancelLanding()
		p, ok := v.rowAt(y)
		if !ok {
			p, _ = v.rowAt(max(0, v.height-1))
		}
		hit := v.cellAt(p, x)
		if c := hit; c != nil {
			if c.task {
				return v.toggleTask(v.base(p.block)+int(c.end), paint)
			}
			if !c.image && c.link != "" && (m.Mod&tea.ModCtrl != 0 || m.Mod&tea.ModSuper != 0) {
				if act, ok := v.linkAction(c.link); ok {
					paint.Action = act
					return paint
				}
			}
		}
		now := time.Now()
		pt := &v.pointer
		if !m.Mod.Contains(tea.ModShift) && now.Sub(pt.lastAt) < doubleClick && abs(pt.lastX-x) <= 1 && pt.lastY == y {
			pt.clicks = pt.clicks%3 + 1
		} else {
			pt.clicks = 1
		}
		pt.lastAt, pt.lastX, pt.lastY, pt.down, pt.scrollbar = now, x, y, true, false
		pt.inline, pt.image, pt.revision = false, nil, v.rev
		off := v.offsetAt(p, x)
		switch pt.clicks {
		case 1:
			// Resolve both ends against the painted layout. Moving the caret
			// may open a diagram or change the wrapping of this block.
			pt.anchorLo, pt.anchorHi = v.cellSpan(p, x, off)
			if ok && hit != nil && hit.image && !m.Mod.Contains(tea.ModShift) {
				pt.inline, pt.image = true, hit.pic
				break
			}
			if hit != nil && hit.pic != nil && pt.anchorHi > pt.anchorLo {
				if m.Mod.Contains(tea.ModShift) {
					anchor, _ := v.ed.CaretOffsets()
					v.selectSpan(anchor, anchor, pt.anchorLo, pt.anchorHi)
					pt.anchorLo, pt.anchorHi = anchor, anchor
				} else {
					pt.inline = true
				}
				break
			}
			// Anchor a text press across reflow (e.g. closing a drawing
			// above the press). A drawing itself opens at its header.
			row := &v.rows(p.block)[p.row]
			anchor := row.stops && row.hit == 0
			if row.heading != nil && row.heading.lower {
				anchor = true
				y--
			}
			v.moveCaret(off, m.Mod&tea.ModShift != 0, false)
			if ok && anchor {
				v.anchorCaret(y)
			}
		case 2:
			lo, hi := wordAt(v.src, pt.anchorLo)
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
	case ui.EventMouseMotion, ui.EventMouseRelease:
		pt := &v.pointer
		if !pt.down {
			return ui.EventResult{}
		}
		if evt.Kind == ui.EventMouseRelease {
			defer v.CancelPointerCapture()
			// A terminal may coalesce the motion into the release.
			if !pt.inline {
				return paint
			}
			if x == pt.lastX && y == pt.lastY {
				if pt.revision != v.rev {
					return paint
				}
				if pt.image != nil {
					// Scrolling or picture reflow can replace the cell even
					// when the text revision and pointer have not changed.
					if p, ok := v.rowAt(y); ok {
						if c := v.cellAt(p, x); c != nil && c.image && c.pic == pt.image {
							paint.Action = &ui.Action{ID: ui.ImageLinkActionID, Payload: ui.ImageLink{Destination: c.link, Document: v.links.Self}}
						}
					}
				} else {
					v.moveCaret(pt.anchorLo, false, false)
					v.anchorCaret(pt.lastY)
				}
				return paint
			}
		}
		if pt.scrollbar {
			v.scrollTo(y)
			return paint
		}
		if pt.inline && pt.revision != v.rev {
			v.CancelPointerCapture()
			return paint
		}
		if pt.inline && x == pt.lastX && y == pt.lastY {
			return paint
		}
		pt.inline = false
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
	}
	return ui.EventResult{}
}

// CancelPointerCapture ends a drag.
func (v *View) CancelPointerCapture() {
	v.pointer.down, v.pointer.scrollbar, v.pointer.inline = false, false, false
	v.pointer.image = nil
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
	if v.scrollMeasured(y) {
		return
	}
	den := int64(max(1, v.height-1))
	abs := int64(y)*(total/den) + int64(y)*(total%den)/den
	if _, ok := v.window(); ok {
		v.ScrollDocument(abs)
		return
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
