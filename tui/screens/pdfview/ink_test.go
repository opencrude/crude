package pdfview

import (
	"math"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/theme"
	"crude/tui/ui"
)

// inkBook shows a page with one line of text and room to draw.
func inkBook(t *testing.T, w, hgt int) *harness {
	t.Helper()
	h := mount(t, testpdf.Document{Pages: []testpdf.Page{testpdf.Lines(612, 792, "Marked words here"), testpdf.Lines(612, 792, "Second")}}.Bytes(), w, hgt)
	h.s.SetOriginalColors(true)
	h.s.SetImageGraphics(tea.ImageKitty, 9, 18)
	h.opened()
	h.until("notes", func() bool { return h.s.notes != nil && h.s.notes.ready })
	h.until("page text", func() bool { return h.s.texts[0] != nil })
	return h
}

func (h *harness) cellAt(page int, x, y float64) [2]int {
	l := h.s.layout
	dx, dy := l.toDoc(page, x, y)
	return [2]int{h.s.viewport.X + int((dx-h.s.scrollX)/float64(l.cellW)), h.s.viewport.Y + int((dy-h.s.scrollY)/float64(l.cellH))}
}

func (h *harness) stroke(points ...[2]float64) {
	for i, p := range points {
		at := h.cellAt(0, p[0], p[1])
		if i == 0 {
			h.mouse(at, "press")
		}
		h.mouse(at, "move")
		if i == len(points)-1 {
			h.mouse(at, "release")
		}
	}
}

func TestInkStrokesJoinOneDrawingAndEraseApart(t *testing.T) {
	h := inkBook(t, 120, 60)
	s := h.s
	before := s.viewport.H
	h.key("d")
	h.host.Layout()
	if !s.ink.on || s.viewport.H != before-3 {
		t.Fatalf("the palette did not open: %+v", s.viewport)
	}
	h.stroke([2]float64{100, 300}, [2]float64{200, 330}, [2]float64{300, 300})
	h.key("6")
	h.key("a")
	h.stroke([2]float64{120, 400}, [2]float64{320, 440})
	notes := s.notes.items
	if len(notes) != 1 || len(notes[0].Ink) != 2 || notes[0].Page != 0 {
		t.Fatalf("two strokes made %d annotations: %+v", len(notes), notes)
	}
	pen, arrow := notes[0].Ink[0], notes[0].Ink[1]
	if pen.Tool != inkPen || pen.Color != 1 || arrow.Tool != inkArrow || arrow.Color != 5 || len(arrow.Points) != 2 {
		t.Fatalf("strokes: %+v", notes[0].Ink)
	}
	if !strings.Contains(notes[0].SVG, theme.Inks[1].Hex()) || !strings.Contains(notes[0].SVG, theme.Inks[5].Hex()) {
		t.Fatalf("drawing: %s", notes[0].SVG)
	}
	dx, dy := s.layout.toDoc(0, 220, 420)
	h.until("the arrow on the page", func() bool {
		h.paint()
		r, _, b, ok := shownPixel(s, int(dx), int(dy))
		return ok && b > 180 && r < 120
	})
	// Undo takes one stroke. The eraser takes the stroke that it touches.
	h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if got := s.notes.items; len(got) != 1 || len(got[0].Ink) != 1 {
		t.Fatalf("undo left %+v", got)
	}
	h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl | tea.ModShift})
	h.key("e")
	h.stroke([2]float64{200, 330}, [2]float64{202, 330})
	if got := s.notes.items; len(got) != 1 || len(got[0].Ink) != 1 || got[0].Ink[0].Tool != inkArrow {
		t.Fatalf("the eraser left %+v", got)
	}
	// Esc during a press drops the stroke; the next one closes the palette.
	h.key("p")
	h.mouse(h.cellAt(0, 100, 500), "press")
	h.mouse(h.cellAt(0, 200, 520), "move")
	h.send(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !s.ink.on || len(s.notes.items[0].Ink) != 1 || s.ink.shown != nil {
		t.Fatal("Esc did not drop only the stroke")
	}
	h.send(tea.KeyPressMsg{Code: tea.KeyEscape})
	h.host.Layout()
	if s.ink.on || s.viewport.H != before {
		t.Fatal("the palette kept its rows")
	}
}

func TestMarkerHighlightsWordsAndDrawsElsewhere(t *testing.T) {
	h := inkBook(t, 120, 60)
	s := h.s
	h.key("d")
	h.host.Layout()
	h.key("h")
	h.key("5")
	box := runBoxes(s.texts[0].text, 0, 1)[0]
	h.stroke([2]float64{box.X0 + 2, (box.Y0 + box.Y1) / 2}, [2]float64{box.X0 + 60, (box.Y0 + box.Y1) / 2})
	if got := s.notes.items; len(got) != 1 || got[0].Kind != highlightNote || got[0].Color != 5 {
		t.Fatalf("marker on words: %+v", got)
	}
	h.stroke([2]float64{100, 400}, [2]float64{300, 400})
	if got := s.notes.items; len(got) != 2 || got[1].Kind != drawing || got[1].Ink[0].Tool != inkMarker {
		t.Fatalf("marker beside words: %+v", got)
	}
	// Moving a drawing keeps its strokes for the eraser.
	n := s.notes.items[1]
	moved := *n
	moved.X, moved.Y = n.X+50, n.Y+20
	moved.moveInk(50, 20)
	if math.Abs(moved.X-n.X-50) > .1 || math.Abs(moved.Ink[0].Points[0][0]-n.Ink[0].Points[0][0]-50) > .1 {
		t.Fatalf("moved from %+v to %+v", n, moved)
	}
}

func TestInkPaletteFitsEveryPane(t *testing.T) {
	// A narrow pane has the pen, marker, shapes, eraser, colors and widths.
	for _, tc := range []struct{ w, h, rows, shown int }{
		{120, 60, 3, int(inkTools) + theme.InkCount + 3 + 4},
		{52, 40, 3, 4 + 2 + 4},
		{50, 12, 1, 4 + 2 + 4},
		{30, 30, 3, 4 + 2 + 2},
	} {
		h := inkBook(t, tc.w, tc.h)
		before := h.s.viewport.H
		h.key("d")
		h.host.Layout()
		shown := 0
		for _, c := range h.s.ink.controls {
			r := c.Bounds()
			if r.Empty() {
				continue
			}
			shown++
			if r.X < h.s.body.X || r.X+r.W > tc.w || r.Y < h.s.viewport.Y+h.s.viewport.H || r.Y+r.H > tc.h {
				t.Fatalf("%dx%d: %s stands at %+v over the page %+v", tc.w, tc.h, c.name, r, h.s.viewport)
			}
			for _, other := range h.s.ink.controls {
				if o := other.Bounds(); other != c && !o.Empty() && r.X < o.X+o.W && o.X < r.X+r.W && r.Y < o.Y+o.H && o.Y < r.Y+r.H {
					t.Fatalf("%dx%d: %s overlaps %s", tc.w, tc.h, c.name, other.name)
				}
			}
		}
		if before-h.s.viewport.H != tc.rows || shown != tc.shown {
			t.Fatalf("%dx%d: %d rows and %d controls, want %d and %d", tc.w, tc.h, before-h.s.viewport.H, shown, tc.rows, tc.shown)
		}
		// Each control answers a click where it stands. The shapes of a
		// narrow pane open above its bar and close with the choice.
		click := func(part inkPart, index int) {
			for _, c := range h.s.ink.controls {
				if r := c.Bounds(); !r.Empty() && c.part == part && c.index == index {
					h.mouse([2]int{r.X + 1, r.Y}, "press")
					h.mouse([2]int{r.X + 1, r.Y}, "release")
					h.host.Layout()
					return
				}
			}
			t.Fatalf("%dx%d: no control %d %d", tc.w, tc.h, part, index)
		}
		if closed := h.s.viewport.H; tc.w < 100 {
			click(partShapes, 0)
			if h.s.viewport.H != closed-tc.rows {
				t.Fatalf("%dx%d: the shapes did not open", tc.w, tc.h)
			}
		}
		click(partTool, int(inkBox))
		if h.s.ink.tool != inkBox || h.s.ink.open != partNone || before-h.s.viewport.H != tc.rows {
			t.Fatalf("%dx%d: a click did not choose the box", tc.w, tc.h)
		}
	}
}

// A terminal with pictures shows the palette as one. Each choice shows at
// once, and the picture before it stays until the new one is drawn.
func TestInkPaletteIsAPicture(t *testing.T) {
	h := inkBook(t, 120, 40)
	s := h.s
	h.key("d")
	h.host.Layout()
	placed := func() (uint32, bool) {
		h.paint()
		palette, ok := s.inkPlacement()
		if !ok {
			return 0, false
		}
		for _, p := range s.AppendImagePlacements(nil) {
			if p.Image.ID() == palette.Image.ID() {
				return p.Image.ID(), true
			}
		}
		t.Fatal("the picture on screen has no placement")
		return 0, false
	}
	var pen uint32
	h.until("the palette's picture", func() (ok bool) { pen, ok = placed(); return ok })
	h.key("e")
	if id, ok := placed(); !ok || id != pen {
		t.Fatal("the palette went blank while the next picture was drawn")
	}
	h.until("the eraser's picture", func() bool { id, _ := placed(); return id != pen })
	h.key("p")
	if id, _ := placed(); id != pen {
		t.Fatal("a look that was drawn before was drawn again")
	}
	// A terminal without pictures gets glyphs.
	s.SetImageGraphics(tea.ImageNone, 0, 0)
	h.host.Layout()
	if text := screenText(h.paint()); !strings.Contains(text, "▟▙") {
		t.Fatalf("no crayons:\n%s", text)
	}
}

// A finger draws where it is, not where its cell is, and a second finger that
// comes to move the page drops the stroke.
func TestFingerDrawsInsideCells(t *testing.T) {
	h := inkBook(t, 80, 40)
	s := h.s
	if s.TouchDraws() {
		t.Fatal("a finger draws without the pen")
	}
	h.key("d")
	h.host.Layout()
	v := s.viewport
	at := func(step ui.DrawStep, x, y float64) { s.TouchDraw(float64(v.X)+x, float64(v.Y)+y, step) }
	at(ui.DrawStart, 20.1, 20.2)
	for i := range 9 {
		at(ui.DrawMove, 20.2+.1*float64(i), 20.2)
	}
	if got := len(s.ink.live.Points); got != 10 {
		t.Fatalf("ten places in one cell are %d points", got)
	}
	at(ui.DrawCancel, 21, 20.2)
	if s.ink.live != nil || s.ink.shown != nil || len(s.notes.items) != 0 {
		t.Fatal("a second finger kept the stroke")
	}
	at(ui.DrawStart, 20.1, 20.2)
	at(ui.DrawEnd, 20.1, 20.2)
	if got := s.notes.items; len(got) != 1 || len(got[0].Ink) != 1 {
		t.Fatalf("a tap made no dot: %+v", got)
	}
}

func TestPagesFollowAnAgentOnlyWhileTheReaderRests(t *testing.T) {
	h := inkBook(t, 92, 40)
	s := h.s
	place := Area{100, 300, 300, 400}
	if s.Sees(2, place) {
		t.Fatal("page 2 is already in view")
	}
	now := s.now()
	s.now = func() time.Time { return now }
	h.send(tea.MouseWheelMsg{X: 30, Y: 10, Button: tea.MouseWheelDown})
	h.drain()
	at := s.scrollY
	s.SetGuest(2, place)
	if h.run(s.Follow(2, place)); s.scrollY != at {
		t.Fatal("the pages moved under the reader")
	}
	now = now.Add(guestRest + time.Second)
	h.run(s.Follow(2, place))
	if !s.Sees(2, place) {
		t.Fatalf("the pages did not follow: %v", s.scrollY)
	}
	corner := s.guestMarks()[0]
	h.until("the frame", func() bool {
		h.paint()
		r, g, b, ok := shownPixel(s, corner.x0, corner.y0)
		want := s.colors().guest
		return ok && r == want.R && g == want.G && b == want.B
	})
	// The frame ends with the visit and is not in the agent's own pictures.
	s.SetGuest(0, Area{})
	h.until("no frame", func() bool {
		h.paint()
		r, g, b, ok := shownPixel(s, corner.x0, corner.y0)
		return ok && r > 240 && g > 240 && b > 240
	})
	// A reader who draws or types stays where they are.
	h.key("d")
	now = now.Add(time.Hour)
	at = s.scrollY
	if h.run(s.Follow(1, Area{})); s.scrollY != at {
		t.Fatal("the pages moved under a drawing")
	}
}
