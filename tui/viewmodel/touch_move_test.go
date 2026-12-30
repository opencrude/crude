package viewmodel

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
)

// phonePDF shows a PDF on a phone.
func phonePDF(t *testing.T) (phoneFinger, sceneSink) {
	t.Helper()
	app := askCrudeApp(t, 160, 40, nil)
	path := writePDFFixture(t, app.ws.RootPath(), "book.pdf", 6)
	sink := openPDFFromTree(t, app, path)
	f := onPhone(t, app)
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()
	app.View()
	view := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return view != nil && view.State().State == "ready" })
	return f, sink
}

// One finger moves a page by parts of rows and a flick lets it glide; two
// fingers zoom around the place between them, and then one finger moves the
// page both ways at once.
func TestPhoneFingersMoveAndZoomAPDF(t *testing.T) {
	f, _ := phonePDF(t)
	view := f.app.activePDFView()
	if shown := f.app.viewer.touchShown; !strings.Contains(shown, `"areas":[`) || strings.Contains(shown, `"rows":true`) || strings.Contains(shown, `"columns":true`) {
		t.Fatalf("two fingers must zoom a page that fits its width, and one slide it as a list: %s", shown)
	}
	at := termstream.Gesture{X: 20, Y: 20}
	pan := func(columns, rows float64) {
		t.Helper()
		g := at
		g.Name, g.Columns, g.Rows = termstream.GesturePan, columns, rows
		f.gesture(g)
	}
	start := view.Place()
	pan(0, -2.5)
	pan(0, -6.5) // the whole way since the finger went down
	moved := view.Place()
	if moved.Page != start.Page || moved.Fraction <= start.Fraction {
		t.Fatalf("the page did not follow the finger: %+v, %+v", start, moved)
	}
	flick := at
	flick.Name, flick.Rows = termstream.GesturePanEnd, -40
	f.gesture(flick)
	for range 200 {
		if f.app.viewer.move.surface == nil {
			break
		}
		f.app.viewer.move.startedAt = f.app.viewer.move.startedAt.Add(-50 * time.Millisecond)
		f.app.Update(touchMoveFrameMsg{f.app.viewer.move.surface})
	}
	f.app.View()
	if thrown := view.Place(); f.app.viewer.move.surface != nil || thrown.Page == moved.Page && thrown.Fraction <= moved.Fraction {
		t.Fatalf("the flick did not throw the page: %+v, %+v", moved, thrown)
	}

	zoom := at
	zoom.Name = termstream.GestureZoom
	before := view.State()
	for _, scale := range []float64{1.2, 1.8, 2.5} {
		zoom.Scale = scale
		f.gesture(zoom)
	}
	f.gesture(termstream.Gesture{Name: termstream.GestureZoomEnd})
	zoomed := view.State()
	if zoomed.Zoom*10 < 23*before.Zoom || zoomed.Zoom*10 > 27*before.Zoom {
		t.Fatalf("two fingers zoomed from %v to %v", before.Zoom, zoomed.Zoom)
	}
	if !strings.Contains(f.app.viewer.touchShown, `"columns":true,"rows":true`) {
		t.Fatalf("the page is wider than the screen, but one finger does not move it sideways: %s", f.app.viewer.touchShown)
	}
	pan(-6, -3)
	if after := view.State(); slices.Equal(after.Visible, zoomed.Visible) {
		t.Fatal("the zoomed page did not follow the finger")
	}
	f.gesture(termstream.Gesture{Name: termstream.GesturePanEnd})
	if f.app.drawer.window != nil {
		t.Fatal("moving the page sideways opened the drawer")
	}
}

// A press on a page that glides stops it and does nothing else.
func TestPhonePressStopsAGlide(t *testing.T) {
	f, _ := phonePDF(t)
	at := termstream.Gesture{Name: termstream.GesturePan, X: 20, Y: 20, Rows: -2}
	f.gesture(at)
	at.Name, at.Rows = termstream.GesturePanEnd, -60
	f.gesture(at)
	if f.app.viewer.move.surface == nil {
		t.Fatal("the flick does not glide")
	}
	f.app.Update(tea.MouseClickMsg{X: 20, Y: 20, Button: tea.MouseLeft})
	if f.app.viewer.move.surface != nil {
		t.Fatal("the press did not stop the page")
	}
}

// A long press beside the text opens the page's menu.
func TestPhoneLongPressOnABlankPDFOpensItsMenu(t *testing.T) {
	f, _ := phonePDF(t)
	r, _ := f.app.screenRectOf(f.app.activePDFView().ID())
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: r.X + 1, Y: r.Y + r.H - 2})
	if st, _, _ := f.app.contextMenuLevel(0); st == nil || st.Title != "Page" {
		t.Fatalf("no page menu: %+v", st)
	}
}

// A mouse asks about selected text from the menu. The same button still moves
// the pages when it drags.
func TestPDFRightClickOpensTheMenuAndRightDragMovesThePages(t *testing.T) {
	app := askCrudeApp(t, 160, 40, nil)
	path := writePDFFixture(t, app.ws.RootPath(), "book.pdf", 6)
	sink := openPDFFromTree(t, app, path)
	view := app.activePDFView()
	pumpPDF(t, app, sink, func() bool { return view.State().State == "ready" })
	r, _ := app.screenRectOf(view.ID())
	x, y := r.X+r.W/2, r.Y+r.H/2

	rowJourneyClick(t, app, x, y, tea.MouseRight)
	if st, _, _ := app.contextMenuLevel(0); st == nil || st.Title != "Page" {
		t.Fatal("a right click opened no page menu")
	}
	app.closeContextMenu()

	before := view.State().Visible
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	app.Update(tea.MouseMotionMsg{X: x, Y: y - 6, Button: tea.MouseRight})
	app.Update(tea.MouseReleaseMsg{X: x, Y: y - 6, Button: tea.MouseRight})
	if st, _, _ := app.contextMenuLevel(0); st != nil {
		t.Fatal("a right drag opened a menu")
	}
	if slices.Equal(before, view.State().Visible) {
		t.Fatal("a right drag did not move the pages")
	}

	pumpPDF(t, app, sink, func() bool {
		pdfKey(t, app, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}) // the text loads with the page
		return view.HasActiveSelection()
	})
	rowJourneyClick(t, app, x, y, tea.MouseRight)
	st, _, _ := app.contextMenuLevel(0)
	if st == nil {
		t.Fatal("no menu over the selection")
	}
	var labels []string
	for _, section := range st.Sections {
		for _, item := range section.Items {
			labels = append(labels, item.Label)
		}
	}
	for _, want := range []string{"Copy selection", "Ask Crude", "Explain"} {
		if !slices.Contains(labels, want) {
			t.Fatalf("the menu over selected text has no %s: %q", want, labels)
		}
	}
}

// A long press selects in a PDF, and Ask Crude gives the chat that text, not
// the page.
func TestPhoneAsksAboutPickedPDFText(t *testing.T) {
	f, sink := phonePDF(t)
	view := f.app.activePDFView()
	r, ok := f.app.screenRectOf(view.ID())
	if !ok {
		t.Fatal("the PDF is not on the screen")
	}
	// Pages have pictures of text, so look for a word under the finger.
	picked := false
	pumpPDF(t, f.app, sink, func() bool {
		for y := r.Y + 2; y < r.Y+r.H-2 && !picked; y++ {
			f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: r.X + 12, Y: y})
			picked = f.app.viewer.pick.picker != nil
			if !picked {
				f.app.overlayHost.CloseAll()
			}
		}
		return picked
	})
	word := f.app.viewer.pick.picker.PickedText()
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
	f.command("Ask Crude")
	pumpPDF(t, f.app, sink, func() bool { return len(f.app.composerAttachments()) > 0 })
	ref := askComposerRef(t, f.app)
	if text := ref.Content; word == "" || !strings.Contains(text, word) {
		t.Fatalf("%q was picked, the chat got %q as %s", word, text, ref.DisplayName())
	}
}

// A finger draws with the pen. The page does not move and the drawer stays
// closed, and two fingers still zoom.
func TestPhoneFingerDrawsOnAPage(t *testing.T) {
	f, _ := phonePDF(t)
	page := f.app.activePDFView()
	f.app.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	f.app.View()
	if !page.TouchDraws() {
		t.Fatal("the pen is not out")
	}
	area := f.app.viewer.touchShown
	if !strings.Contains(area, `"draws":true`) {
		t.Fatalf("the viewer does not know that a finger draws: %s", area)
	}
	before := page.State()
	f.gesture(termstream.Gesture{Name: termstream.GestureDraw, Path: [][2]float64{{10.2, 20.5}, {14.7, 21.1}}})
	f.gesture(termstream.Gesture{Name: termstream.GestureDraw, Path: [][2]float64{{30.4, 20.9}}})
	f.gesture(termstream.Gesture{Name: termstream.GestureDrawEnd})
	if f.app.drawerOpen() {
		t.Fatal("a stroke opened the drawer")
	}
	after := page.State()
	if after.Annotations != before.Annotations+1 {
		t.Fatalf("the stroke is not on the page: %d", after.Annotations)
	}
	f.gesture(termstream.Gesture{Name: termstream.GestureZoom, X: 20, Y: 20, Scale: 2})
	f.gesture(termstream.Gesture{Name: termstream.GestureZoomEnd})
	if got := page.State(); got.Zoom <= after.Zoom {
		t.Fatalf("two fingers did not zoom with the pen out: %d%%", got.Zoom)
	}
}

// A page that fits the width slides under the finger as a list does. The rows
// around the view come with pictures that the page of the browser already has.
func TestPhoneSlidesAPDF(t *testing.T) {
	f, sink := phonePDF(t)
	view := f.app.activePDFView()
	page := newSlidingPage(t, f.app)
	uploaded := map[uint32]bool{}
	ready := func() bool {
		for range 8 { // the clock goes on while the pictures are drawn
			shown := f.app.View()
			for _, placement := range contentImages(shown) {
				uploaded[placement.Image.ID()] = true
			}
			if shown.Written != nil {
				shown.Written()
			}
		}
		return page.now.ID == string(view.ID()) && page.has(page.now.Offset, page.now.Offset+page.now.H+10)
	}
	pumpPDF(t, f.app, sink, ready)
	page.matches("at the start of the PDF")
	f.gesture(termstream.Gesture{Name: termstream.GestureScroll, X: 20, Y: 20, Row: 7.3})
	pumpPDF(t, f.app, sink, func() bool { return ready() && page.now.Offset == 7 })
	page.matches("seven rows down")
	if len(uploaded) == 0 {
		t.Fatal("the rows have no pictures")
	}
}
