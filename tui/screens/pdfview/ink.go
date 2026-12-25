package pdfview

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Ink is what the user draws on a page with the pointer. The strokes of one
// drawing join one annotation, so a word or a sketch is one thing to move,
// ask about or delete, while each stroke is its own Undo. The palette that
// chooses the tool is in ink_palette.go.

type inkTool uint8

// Saved strokes keep these numbers.
const (
	inkPen inkTool = iota
	inkMarker
	inkLine
	inkArrow
	inkBox
	inkEllipse
	inkEraser
	inkTools
)

const (
	maxInkStrokes = 400
	maxInkPoints  = 4000 // in one stroke
	askMargin     = 14   // points around the ink that a question shows
)

// inkStroke is one press of the pointer, in points on its page. A shape has
// two points: where the press started and ended.
type inkStroke struct {
	Tool   inkTool
	Color  int
	Width  float64
	Points [][2]float64
}

var inkWidths = [3]float64{1.2, 2.4, 4.5}

func inkWidth(tool inkTool, size int) float64 {
	if tool == inkMarker {
		return 8 + 5*float64(size)
	}
	return inkWidths[size]
}

type inkState struct {
	on          bool
	tool        inkTool
	color, size int
	// shape is the shape in use last, and open the group that a narrow bar
	// shows above it.
	shape inkTool
	open  inkPart

	page  int
	live  *inkStroke  // the stroke under the pointer
	shown *annotation // live, as a drawing that is not saved
	erase bool        // an eraser press

	// id names the drawing that the next stroke joins.
	id       string
	controls []*inkControl
	dock     inkDock
	pictures inkPictures
}

// drawing reports whether the pointer is drawing or erasing.
func (k *inkState) drawing() bool { return k.live != nil || k.erase }

func (k *inkState) cancel() { k.live, k.shown, k.erase = nil, nil, false }

// toggleInk opens or closes the palette.
func (s *Screen) toggleInk() ui.EventResult {
	if !s.ink.on && (s.doc == nil || len(s.layout.pages) == 0 || s.notes == nil) {
		return painted
	}
	s.stopPlacing()
	s.ink.cancel()
	s.ink.on, s.ink.id, s.ink.open = !s.ink.on, "", partNone
	if s.ink.on {
		s.jumping, s.outlineOpen, s.hand = false, false, false
		s.clearSelection()
		s.reading.choice = pageImage
	}
	s.notice = ""
	s.request()
	s.refreshStatus()
	return noteLayoutResult()
}

// inkPress starts a stroke at a document pixel. It reports false for a marker
// on words: the text selection takes that press, and its release highlights
// exactly the words.
func (s *Screen) inkPress(px, py float64) (ui.EventResult, bool) {
	k := &s.ink
	page, left, top, inside := s.layout.toPage(px, py)
	if !inside || s.info.Pages[page].W == 0 {
		return painted, true
	}
	if !s.notes.ready {
		s.notice = "Wait for annotations to load."
		return painted, true
	}
	k.page = page
	switch k.tool {
	case inkEraser:
		k.erase = true
		s.eraseAt(page, left, top, true)
		return s.moved(), true
	case inkMarker:
		if s.texts[page].hit(left, top, .5*float64(s.layout.cellW)/s.scale, .5*float64(s.layout.cellH)/s.scale) >= 0 {
			return ui.EventResult{}, false
		}
	}
	k.live = &inkStroke{Tool: k.tool, Color: k.color, Width: inkWidth(k.tool, k.size), Points: [][2]float64{{left, top}}}
	s.showInk()
	return s.moved(), true
}

// inkMove takes the stroke to a document pixel, at most to the edge of the view.
func (s *Screen) inkMove(px, py float64) ui.EventResult {
	k := &s.ink
	left, top := s.view()
	px = min(max(px, float64(left)), float64(left+s.layout.viewW))
	py = min(max(py, float64(top)), float64(top+s.layout.viewH))
	x0, y0 := s.layout.toDoc(k.page, 0, 0)
	size := s.info.Pages[k.page]
	at := [2]float64{min(size.W, max(0, (px-x0)/s.layout.scale)), min(size.H, max(0, (py-y0)/s.layout.scale))}
	if k.erase {
		s.eraseAt(k.page, at[0], at[1], false)
		return s.moved()
	}
	points := k.live.Points
	switch last := points[len(points)-1]; {
	case last == at || len(points) >= maxInkPoints:
		return ui.EventResult{Handled: true}
	case k.live.shape() && len(points) == 2:
		points[1] = at
	default:
		k.live.Points = append(points, at)
	}
	s.showInk()
	return s.moved()
}

// showInk draws the stroke under the pointer through the same tiles as a
// saved drawing, so nothing jumps when the press ends.
func (s *Screen) showInk() {
	n := &annotation{Kind: drawing, Page: s.ink.page, Ink: []inkStroke{*s.ink.live}}
	n.drawInk()
	n.art = imagepreview.TextKey(n.SVG)
	s.ink.shown = n
}

// inkEnd saves the stroke in the drawing that the user is making.
func (s *Screen) inkEnd() ui.EventResult {
	k, b := &s.ink, s.notes
	stroke := k.live
	k.cancel()
	if stroke == nil || stroke.shape() && len(stroke.Points) < 2 {
		return s.moved()
	}
	stroke.Points = slices.Clip(stroke.Points)
	var old *annotation
	if at := slices.IndexFunc(b.items, func(n *annotation) bool { return n.ID == k.id }); k.id != "" && at >= 0 {
		if n := b.items[at]; n.Page == k.page && len(n.Ink) > 0 && len(n.Ink) < maxInkStrokes {
			old = n
		}
	}
	next := &annotation{Kind: drawing, Page: k.page}
	if old != nil {
		*next = *old
	}
	next.Ink = append(slices.Clip(next.Ink), *stroke)
	next.drawInk()
	if len(next.SVG) > imagepreview.MaxArtworkBytes/4 {
		old, next = nil, &annotation{Kind: drawing, Page: k.page, Ink: []inkStroke{*stroke}}
		next.drawInk()
	}
	b.change(old, next)
	k.id = next.ID
	return s.moved()
}

// eraseAt removes the ink under the pointer. A press also removes a drawing
// or a highlight as a whole; a drag over one does not.
func (s *Screen) eraseAt(page int, x, y float64, press bool) {
	reach := max(3, .6*float64(max(s.layout.cellW, s.layout.cellH))/s.layout.scale)
	for _, n := range slices.Backward(slices.Clone(s.notes.pages[page])) {
		if len(n.Ink) > 0 {
			left := slices.DeleteFunc(slices.Clone(n.Ink), func(k inkStroke) bool { return k.near(x, y, reach) })
			if len(left) == len(n.Ink) {
				continue
			}
			if len(left) == 0 {
				s.notes.change(n)
			} else {
				next := *n
				next.Ink = left
				next.drawInk()
				s.notes.change(n, &next)
			}
			return
		}
		inside := n.Kind == drawing && x >= n.X && x < n.X+n.W && y >= n.Y && y < n.Y+n.H
		for _, b := range n.Boxes {
			inside = inside || n.Kind == highlightNote && b.Contains(x, y)
		}
		if press && inside {
			s.notes.change(n)
			s.notice = "Annotation removed. Ctrl+Z to undo."
			return
		}
	}
}

// markWords ends a marker press that started on words: it highlights what was
// passed over, or the word under a click.
func (s *Screen) markWords(ctx ui.EventContext) ui.EventResult {
	if ctx.LocalX != s.dragX || ctx.LocalY != s.dragY {
		s.handleMotion(ctx)
	}
	if !s.hasSel {
		s.clicks = 2
		s.extendSelection(s.anchor)
	}
	s.CancelPointerCapture()
	s.clicks = 0
	return s.annotationAction(markAction)
}

// askInk asks about the part that the user drew around.
func (s *Screen) askInk(task AskTask) ui.EventResult {
	for _, n := range s.notes.items {
		if n.ID == s.ink.id && s.ink.id != "" {
			area := s.clip(n.Page, pdfdoc.Box{X0: n.X - askMargin, Y0: n.Y - askMargin, X1: n.X + n.W + askMargin, Y1: n.Y + n.H + askMargin})
			s.ink.id = ""
			return s.send(AskRequest{Target: s, Task: task, Page: n.Page + 1, Area: boxArea(area), Marked: true})
		}
	}
	return s.ask(task)
}

func (k *inkStroke) shape() bool { return k.Tool >= inkLine && k.Tool <= inkEllipse }

// near reports whether a point is on the stroke, as the user sees it.
func (k *inkStroke) near(x, y, reach float64) bool {
	reach += k.Width / 2
	points := k.Points
	if len(points) == 2 && (k.Tool == inkBox || k.Tool == inkEllipse) {
		a, b := points[0], points[1]
		if k.Tool == inkEllipse {
			cx, cy := (a[0]+b[0])/2, (a[1]+b[1])/2
			rx, ry := max(1, math.Abs(b[0]-a[0])/2), max(1, math.Abs(b[1]-a[1])/2)
			d := math.Hypot((x-cx)/rx, (y-cy)/ry)
			return math.Abs(d-1)*min(rx, ry) <= reach
		}
		points = [][2]float64{a, {b[0], a[1]}, b, {a[0], b[1]}, a}
	}
	for i, p := range points {
		q := points[max(0, i-1)]
		dx, dy := p[0]-q[0], p[1]-q[1]
		t := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			t = min(1, max(0, ((x-q[0])*dx+(y-q[1])*dy)/l))
		}
		if math.Hypot(x-q[0]-t*dx, y-q[1]-t*dy) <= reach {
			return true
		}
	}
	return false
}

// drawInk makes the drawing of an annotation's strokes and places it. The
// drawing's own units are the points of the page.
func (n *annotation) drawInk() {
	box := unionInk(n.Ink)
	var body strings.Builder
	for _, k := range n.Ink {
		k.svg(&body)
	}
	n.X, n.Y, n.W, n.H, n.art = box.X0, box.Y0, box.X1-box.X0, box.Y1-box.Y0, ""
	n.SVG = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" fill="none" stroke-linecap="round" stroke-linejoin="round" viewBox="%.2f %.2f %.2f %.2f">%s</svg>`,
		n.X, n.Y, n.W, n.H, body.String())
}

// unionInk is the part of the page that strokes cover, with their width.
func unionInk(strokes []inkStroke) pdfdoc.Box {
	box := pdfdoc.Box{X0: math.Inf(1), Y0: math.Inf(1), X1: math.Inf(-1), Y1: math.Inf(-1)}
	for _, k := range strokes {
		pad := k.Width/2 + 1
		if k.Tool == inkArrow {
			pad += arrowHead(k.Width)
		}
		for _, p := range k.Points {
			box.X0, box.Y0 = min(box.X0, p[0]-pad), min(box.Y0, p[1]-pad)
			box.X1, box.Y1 = max(box.X1, p[0]+pad), max(box.Y1, p[1]+pad)
		}
	}
	return box
}

// moveInk keeps the strokes under their drawing after a move. The next
// stroke and the eraser use them.
func (n *annotation) moveInk(dx, dy float64) {
	if len(n.Ink) == 0 {
		return
	}
	n.Ink = slices.Clone(n.Ink)
	for i := range n.Ink {
		n.Ink[i].Points = slices.Clone(n.Ink[i].Points)
		for j := range n.Ink[i].Points {
			n.Ink[i].Points[j][0] += dx
			n.Ink[i].Points[j][1] += dy
		}
	}
	n.drawInk()
}

func arrowHead(width float64) float64 { return 6 + 2.5*width }

func (k *inkStroke) svg(b *strings.Builder) {
	color := theme.Inks[min(max(0, k.Color), theme.InkCount-1)].Hex()
	style := fmt.Sprintf(`stroke="%s" stroke-width="%.2f"`, color, k.Width)
	p := k.Points
	if k.shape() && len(p) > 1 {
		a, z := p[0], p[1]
		switch k.Tool {
		case inkBox:
			fmt.Fprintf(b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2.5" %s/>`,
				min(a[0], z[0]), min(a[1], z[1]), math.Abs(z[0]-a[0]), math.Abs(z[1]-a[1]), style)
			return
		case inkEllipse:
			fmt.Fprintf(b, `<ellipse cx="%.1f" cy="%.1f" rx="%.1f" ry="%.1f" %s/>`,
				(a[0]+z[0])/2, (a[1]+z[1])/2, math.Abs(z[0]-a[0])/2, math.Abs(z[1]-a[1])/2, style)
			return
		case inkArrow:
			const spread = .46
			turn, head := math.Atan2(z[1]-a[1], z[0]-a[0]), arrowHead(k.Width)
			fmt.Fprintf(b, `<path d="M%.1f %.1fL%.1f %.1fM%.1f %.1fL%.1f %.1fL%.1f %.1f" %s/>`, a[0], a[1], z[0], z[1],
				z[0]-head*math.Cos(turn-spread), z[1]-head*math.Sin(turn-spread), z[0], z[1],
				z[0]-head*math.Cos(turn+spread), z[1]-head*math.Sin(turn+spread), style)
			return
		}
		fmt.Fprintf(b, `<path d="M%.1f %.1fL%.1f %.1f" %s/>`, a[0], a[1], z[0], z[1], style)
		return
	}
	if k.Tool == inkMarker {
		style += ` stroke-opacity="0.38"`
	}
	fmt.Fprintf(b, `<path d="%s" %s/>`, smoothPath(p), style)
}

// smoothPath draws a curve through a stroke. The pointer reports cells, so a
// slanted line arrives as a staircase: two passes of averaging remove the
// steps, and a Catmull-Rom spline passes through what remains. The ends stay
// where the user put them.
func smoothPath(p [][2]float64) string {
	if len(p) == 0 {
		return ""
	}
	if len(p) == 1 {
		return fmt.Sprintf("M%.1f %.1fh0.01", p[0][0], p[0][1])
	}
	for range 2 {
		next := slices.Clone(p)
		for i := 1; i < len(p)-1; i++ {
			for axis := range 2 {
				next[i][axis] = (p[i-1][axis] + 2*p[i][axis] + p[i+1][axis]) / 4
			}
		}
		p = next
	}
	var b strings.Builder
	fmt.Fprintf(&b, "M%.1f %.1f", p[0][0], p[0][1])
	for i := range len(p) - 1 {
		before, a, z, after := p[max(0, i-1)], p[i], p[i+1], p[min(len(p)-1, i+2)]
		fmt.Fprintf(&b, "C%.1f %.1f %.1f %.1f %.1f %.1f", a[0]+(z[0]-before[0])/6, a[1]+(z[1]-before[1])/6,
			z[0]-(after[0]-a[0])/6, z[1]-(after[1]-a[1])/6, z[0], z[1])
	}
	return b.String()
}
