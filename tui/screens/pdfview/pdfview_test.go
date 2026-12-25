package pdfview

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/pdfdoc"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// inbox collects what the workers post.
type inbox chan tea.Msg

func (in inbox) post(msg tea.Msg) { in <- msg }

func bytesOpener(data []byte) Opener {
	return func(context.Context) (pdfdoc.Source, func(), error) {
		return bytes.NewReader(data), nil, nil
	}
}

type harness struct {
	t    *testing.T
	s    *Screen
	host *ui.Host
	in   inbox
	w, h int
}

func mount(t *testing.T, data []byte, w, h int) *harness {
	t.Helper()
	in := make(inbox, 4096)
	s := New(nil, "pane/pdf", "book.pdf", bytesOpener(data), in.post)
	t.Cleanup(s.Close)
	host := ui.NewHost(nil, s)
	host.Resize(w, h)
	host.Layout()
	host.Focus(s.ID())
	return &harness{t: t, s: s, host: host, in: in, w: w, h: h}
}

// run applies a command's message when it is one of ours, and keeps going
// until the animation it starts ends.
func (h *harness) run(cmd tea.Cmd) {
	for cmd != nil {
		msg := cmd()
		m, ok := msg.(Msg)
		if !ok {
			if batch, isBatch := msg.(tea.BatchMsg); isBatch {
				for _, c := range batch {
					h.run(c)
				}
			}
			return
		}
		_, cmd = h.s.Apply(m)
	}
}

// until applies worker results until done reports true.
func (h *harness) until(what string, done func() bool) {
	h.t.Helper()
	deadline := time.After(time.Minute) // the first open compiles the engine
	for !done() {
		select {
		case msg := <-h.in:
			if m, ok := msg.(Msg); ok {
				_, cmd := h.s.Apply(m)
				h.run(cmd)
			}
		case <-deadline:
			h.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// drain applies every result that arrives within a short quiet time.
func (h *harness) drain() {
	for {
		select {
		case msg := <-h.in:
			if m, ok := msg.(Msg); ok {
				_, cmd := h.s.Apply(m)
				h.run(cmd)
			}
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}

// search searches as the shell's Find window does.
func (h *harness) search(q ui.FindQuery) {
	h.s.SetFind(q)
}

func (h *harness) send(msg tea.Msg) ui.EventResult {
	res := h.host.Handle(msg)
	h.run(res.Cmd)
	return res
}

func (h *harness) key(k string) ui.EventResult {
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "pgdown":
		msg = tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "end":
		msg = tea.KeyPressMsg{Code: tea.KeyEnd}
	case "backspace":
		msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+f":
		msg = tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl}
	case "ctrl+c":
		msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	default:
		r := []rune(k)
		msg = tea.KeyPressMsg{Code: r[0], Text: k}
	}
	return h.send(msg)
}

func (h *harness) typeText(text string) {
	for _, r := range text {
		h.key(string(r))
	}
}

func (h *harness) paint() *surface.CellBuffer {
	buf := surface.NewCellBuffer(h.w, h.h)
	h.host.Paint(buf)
	return buf
}

func screenText(buf *surface.CellBuffer) string {
	var out strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Content != "" {
				out.WriteString(c.Content)
			} else if c.Char != 0 {
				out.WriteRune(c.Char)
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func (h *harness) opened() {
	h.t.Helper()
	h.until("the document to open", func() bool { return h.s.doc != nil || h.s.openErr != nil || h.s.askPassword })
}

// visibleTilesDrawn reports whether every tile the view shows is drawn.
func (h *harness) visibleTilesDrawn() bool {
	rows, cols := h.s.visibleSpans()
	if len(rows) == 0 {
		return false
	}
	for _, r := range rows {
		for _, c := range cols {
			if h.s.shownTile(r.tile, c.tile) == nil {
				return false
			}
		}
	}
	return true
}

func TestOpensAndShowsPagesAndStatus(t *testing.T) {
	h := mount(t, testpdf.Book(30).Bytes(), 80, 30)
	if got := screenText(h.paint()); !strings.Contains(got, "Opening book.pdf") {
		t.Fatalf("opening pane:\n%s", got)
	}
	h.opened()
	if h.s.openErr != nil {
		t.Fatal(h.s.openErr)
	}
	if got := h.s.Status(); !strings.HasPrefix(got, "Page 1 of 30 · ") || h.s.Title() != "Test book" {
		t.Fatalf("status %q", got)
	}
	h.until("readable text", func() bool { return strings.Contains(screenText(h.paint()), "the quick brown fox") })
	h.key("t")
	h.until("tiles", h.visibleTilesDrawn)
	got := screenText(h.paint())
	if !strings.ContainsRune(got, '▀') || strings.Contains(got, "Page 1 of 30") || h.s.viewport.Y != 0 {
		t.Fatalf("drawn pane:\n%s", got)
	}
}

func TestKittyPlacementsCoverEveryViewCellOnceAtAnyScroll(t *testing.T) {
	h := mount(t, testpdf.Book(12).Bytes(), 100, 40)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	for _, y := range []float64{0, 1, 7, 333, 1601.5, 5000} {
		h.s.scrollTo(0, y, false)
		h.s.request()
		h.until("tiles", h.visibleTilesDrawn)
		placements := h.s.AppendImagePlacements(nil)
		rows, cols := h.s.visibleSpans()
		if len(placements) < len(rows)*len(cols) {
			t.Fatalf("y=%v %d placements for %d tiles", y, len(placements), len(rows)*len(cols))
		}
		area := 0
		buf := h.paint()
		for i, p := range placements[:len(rows)*len(cols)] {
			r, c := rows[i/len(cols)], cols[i%len(cols)]
			tile := h.s.shownTile(r.tile, c.tile)
			if p.SourceWidth != 0 || p.SourceHeight != 0 || p.Columns*8 != tile.pixels.Rect.Dx() || p.Rows*16 != tile.pixels.Rect.Dy() {
				t.Fatalf("partial tile was scaled instead of clipped: %+v", p)
			}
			for dy := range r.count {
				for dx := range c.count {
					got := buf.Get(h.s.viewport.X+c.first+dx, h.s.viewport.Y+r.first+dy)
					want := rendering.ImagePlaceholder(p.Image.ID(), r.offset/16+dy, c.offset/8+dx)
					if got.Content != want {
						t.Fatalf("tile %d at %d,%d addresses the wrong source cell", i, dx, dy)
					}
				}
			}
			area += c.count * r.count
		}
		if area != h.s.viewport.W*h.s.viewport.H {
			t.Fatalf("y=%v placements cover %d cells of %d", y, area, h.s.viewport.W*h.s.viewport.H)
		}
		// The pixel offset of the first row moves with the scroll.
		_, sy := h.s.view()
		if rows[0].offset != sy-rows[0].tile*h.s.grid.h {
			t.Fatalf("y=%v first row offset %d, tile %d, grid %d", y, rows[0].offset, rows[0].tile, h.s.grid.h)
		}
	}
}

func TestKeysScrollSmoothlyAndPagesChange(t *testing.T) {
	h := mount(t, testpdf.Book(20).Bytes(), 80, 30)
	h.opened()
	h.key("pgdown")
	if h.s.scrollY <= 0 || h.s.animating {
		t.Fatalf("page down did not settle: y=%v animating=%v", h.s.scrollY, h.s.animating)
	}
	h.key("end")
	_, my := h.s.layout.maxScroll()
	if h.s.scrollY != my || !strings.Contains(h.s.Status(), "Page 20 of 20") {
		t.Fatalf("end: y=%v of %v, status %q", h.s.scrollY, my, h.s.Status())
	}
	h.key("g")
	if h.s.scrollY != 0 {
		t.Fatalf("home: y=%v", h.s.scrollY)
	}
	h.typeText("12")
	h.key("enter")
	if !strings.Contains(h.s.Status(), "Page 12 of 20") {
		t.Fatalf("go to page: %q", h.s.Status())
	}
	h.key("]")
	if !strings.Contains(h.s.Status(), "Page 13 of 20") {
		t.Fatalf("next page: %q", h.s.Status())
	}
}

func TestAnimationEasesToTarget(t *testing.T) {
	h := mount(t, testpdf.Book(5).Bytes(), 80, 30)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	res := h.host.Handle(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelDown})
	if res.Cmd == nil || !h.s.animating {
		t.Fatal("wheel did not start an animation")
	}
	target := h.s.targetY
	steps := 0
	cmd := res.Cmd
	last := h.s.scrollY
	for cmd != nil {
		m := cmd().(Msg)
		_, cmd = h.s.Apply(m)
		if h.s.scrollY < last {
			t.Fatal("animation went back")
		}
		last = h.s.scrollY
		steps++
	}
	if h.s.scrollY != target || steps < 3 || steps > 40 {
		t.Fatalf("y=%v target=%v after %d steps", h.s.scrollY, target, steps)
	}
	// Sixel jumps: every step would send the pictures again.
	h.s.SetImageGraphics(tea.ImageSixel, 8, 16)
	res = h.host.Handle(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelDown})
	if h.s.animating || res.Cmd != nil {
		t.Fatal("sixel animated")
	}
}

func TestFindHighlightsEveryMatchAndSteps(t *testing.T) {
	book := testpdf.Book(40)
	h := mount(t, book.Bytes(), 90, 30)
	h.opened()
	if r := h.key("ctrl+f"); r.Action == nil || r.Action.ID != ui.ActionOpenFind {
		t.Fatalf("Ctrl+F asked for %+v", r.Action)
	}
	h.search(ui.FindQuery{Text: "Chapter 3"})
	h.until("search", func() bool { return h.s.searchDone })
	// Chapter 3, 30 to 39.
	if len(h.s.matches) != 11 {
		t.Fatalf("%d matches", len(h.s.matches))
	}
	h.until("current match shown", func() bool { return h.s.pendingShow < 0 })
	page := h.s.layout.currentPage(h.s.scrollY + float64(h.s.viewport.H*h.s.layout.cellH)/3)
	if page != h.s.matches[h.s.current].page {
		t.Fatalf("view at page %d, match on %d", page, h.s.matches[h.s.current].page)
	}
	if got := h.s.FindState(); got != (ui.FindState{Count: 11}) {
		t.Fatalf("state %+v", got)
	}
	h.s.StepFind(true)
	if h.s.current != 1 {
		t.Fatalf("current %d", h.s.current)
	}
	h.until("text of the match page", func() bool { return h.s.texts[h.s.matches[1].page] != nil })
	marks := h.s.pageMarks[h.s.matches[1].page]
	current := 0
	for _, m := range marks {
		if m.kind == markCurrent {
			current++
		}
	}
	if current != 1 {
		t.Fatalf("%d current marks on page: %+v", current, marks)
	}
	// Options: whole word drops "Chapter 30".."39".
	h.search(ui.FindQuery{Text: "Chapter 3", WholeWord: true})
	h.until("search", func() bool { return h.s.searchDone })
	if len(h.s.matches) != 1 {
		t.Fatalf("whole word: %d matches", len(h.s.matches))
	}
	h.s.CloseFind()
	if len(h.s.matches) != 0 || len(h.s.pageMarks) != 0 || h.s.FindQuery().Text != "Chapter 3" {
		t.Fatal("the end of the search left its marks, or lost its text")
	}
}

func TestHighlightChangesTheTilePicture(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 80, 30)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	h.until("tiles", h.visibleTilesDrawn)
	before := h.s.shownTile(0, 0)
	h.search(ui.FindQuery{Text: "Line 2 of page 1"})
	h.until("search", func() bool { return h.s.searchDone && len(h.s.matches) == 1 })
	h.until("text", func() bool { return h.s.texts[0] != nil })
	h.s.request()
	h.until("highlighted tile", func() bool {
		return h.s.shownTile(0, 0) != before && h.s.shownTile(0, 0).key.marks != 0
	})
}

func TestSelectCopyAndWordClick(t *testing.T) {
	h := mount(t, testpdf.Book(2).Bytes(), 120, 60)
	h.opened()
	h.key("t") // hit test the page image, not the reflowed text
	h.until("text", func() bool { return h.s.texts[0] != nil })
	pt := h.s.texts[0].text
	// The cell over the middle of "quick" on the first body line.
	start := strings.Index(string(pt.Text), "quick")
	i := len([]rune(string(pt.Text)[:start])) + 2
	b := pt.Boxes[i]
	x, y := h.s.layout.toDoc(0, (b.X0+b.X1)/2, (b.Y0+b.Y1)/2)
	sx, sy := h.s.view()
	col := int((x-float64(sx))/float64(h.s.layout.cellW)) + h.s.viewport.X
	row := int((y-float64(sy))/float64(h.s.layout.cellH)) + h.s.viewport.Y
	click := tea.MouseClickMsg{X: col, Y: row, Button: tea.MouseLeft}
	h.send(click)
	h.send(tea.MouseReleaseMsg{X: col, Y: row, Button: tea.MouseLeft})
	h.send(click)
	h.send(tea.MouseReleaseMsg{X: col, Y: row, Button: tea.MouseLeft})
	if got := h.s.selectedText(); got != "quick" {
		t.Fatalf("double click selected %q", got)
	}
	res := h.key("ctrl+c")
	if res.Cmd == nil || h.s.notice != "Copied" {
		t.Fatalf("copy: %+v notice %q", res, h.s.notice)
	}
	h.key("esc")
	if h.s.hasSel {
		t.Fatal("esc kept the selection")
	}
}

func TestLinksGoToTheirPlaceOrAskTheShell(t *testing.T) {
	doc := testpdf.Book(6)
	doc.Pages[0].Links = []testpdf.Link{
		{X0: 40, Y0: 700, X1: 300, Y1: 760, Page: 4, Y: 400},
		{X0: 40, Y0: 600, X1: 300, Y1: 650, URL: "https://example.com/manual"},
	}
	h := mount(t, doc.Bytes(), 120, 60)
	h.opened()
	h.key("t")
	h.until("text", func() bool { return h.s.texts[0] != nil })
	at := func(px, py float64) (int, int) {
		x, y := h.s.layout.toDoc(0, px, 792-py)
		sx, sy := h.s.view()
		return int((x-float64(sx))/float64(h.s.layout.cellW)) + h.s.viewport.X,
			int((y-float64(sy))/float64(h.s.layout.cellH)) + h.s.viewport.Y
	}
	x, y := at(200, 625)
	res := h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ui.WebLinkActionID || res.Action.Payload != "https://example.com/manual" {
		t.Fatalf("web link: %+v", res.Action)
	}
	h.send(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	x, y = at(200, 730)
	h.s.lastClick = time.Time{}
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if !strings.Contains(h.s.Status(), "Page 5 of 6") {
		t.Fatalf("internal link: %q", h.s.Status())
	}
}

func TestOutlineOpensAndJumps(t *testing.T) {
	h := mount(t, testpdf.Book(50).Bytes(), 100, 30)
	h.opened()
	h.key("o")
	if !h.s.outlineOpen {
		t.Fatal("outline did not open")
	}
	got := screenText(h.paint())
	if !strings.Contains(got, "Contents") || !strings.Contains(got, "Chapter 21") {
		t.Fatalf("outline:\n%s", got)
	}
	h.key("j")
	h.key("j")
	h.key("enter")
	if h.s.outlineOpen || !strings.Contains(h.s.Status(), "Page 21 of 50") {
		t.Fatalf("outline jump: open=%v %q", h.s.outlineOpen, h.s.Status())
	}
}

func TestPageLabelsAndZoom(t *testing.T) {
	doc := testpdf.Book(10)
	doc.Labels = 3
	h := mount(t, doc.Bytes(), 80, 30)
	h.opened()
	h.typeText(":ii")
	h.key("enter")
	if got := h.s.Status(); !strings.Contains(got, "Page ii (2 of 10)") {
		t.Fatalf("label jump: %q", got)
	}
	fit := h.s.scale
	h.key("+")
	if h.s.scale <= fit || h.s.mode != fitNone {
		t.Fatalf("zoom in: %v -> %v", fit, h.s.scale)
	}
	if !strings.Contains(h.s.Status(), "Page ii (2 of 10)") {
		t.Fatalf("zoom moved the page: %q", h.s.Status())
	}
	h.key("0")
	if h.s.scale != actualSize {
		t.Fatalf("actual size %v", h.s.scale)
	}
	h.key("w")
	if h.s.scale != fit {
		t.Fatalf("fit width %v, want %v", h.s.scale, fit)
	}
}

func TestPasswordProtectedFile(t *testing.T) {
	data, err := os.ReadFile("../../pdfdoc/testdata/locked.pdf")
	if err != nil {
		t.Fatal(err)
	}
	h := mount(t, data, 80, 20)
	h.opened()
	if !h.s.askPassword {
		t.Fatalf("no password row; err=%v", h.s.openErr)
	}
	h.typeText("wrong")
	h.key("enter")
	h.until("second try", func() bool { return !h.s.opening })
	if !h.s.passwordErr || h.s.doc != nil {
		t.Fatal("wrong password accepted")
	}
	if got := screenText(h.paint()); !strings.Contains(got, "not right") || strings.Contains(got, "wrong") {
		t.Fatalf("password pane:\n%s", got)
	}
	h.typeText("crude")
	h.key("enter")
	h.until("open", func() bool { return h.s.doc != nil })
}

func TestReloadKeepsThePlace(t *testing.T) {
	h := mount(t, testpdf.Book(20).Bytes(), 80, 30)
	h.opened()
	h.typeText("15")
	h.key("enter")
	h.s.Reload(bytesOpener(testpdf.Book(25).Bytes()))
	h.until("reload", func() bool { return len(h.s.info.Pages) == 25 })
	if got := h.s.Status(); !strings.Contains(got, "Page 15 of 25") {
		t.Fatalf("after reload %q", got)
	}
}

// A notice about a file does not say that its content changed: a watch that
// starts sends one too. The open document stays then, with the selection.
func TestNoticeOfAnUnchangedFileKeepsTheDocument(t *testing.T) {
	file := func(pages int, version string) Opener {
		return func(context.Context) (pdfdoc.Source, func(), error) {
			return stampedBook{bytes.NewReader(testpdf.Book(pages).Bytes()), version}, nil, nil
		}
	}
	h := mount(t, testpdf.Book(3).Bytes(), 80, 30)
	h.s.Reload(file(4, "one"))
	h.until("the first version", func() bool { return h.s.version == "one" })
	doc := h.s.doc
	var answered atomic.Bool
	_, epoch := h.s.Fence()
	h.s.Refresh(func(ctx context.Context) (pdfdoc.Source, func(), error) {
		src, _, err := file(4, "one")(ctx)
		return src, func() { answered.Store(true) }, err
	})
	h.drain()
	if _, now := h.s.Fence(); !answered.Load() || h.s.doc != doc || h.s.opening || now != epoch {
		t.Fatal("a file that did not change was opened again")
	}
	h.s.Refresh(file(5, "two"))
	h.until("the new version", func() bool { return h.s.version == "two" && len(h.s.info.Pages) == 5 })
}

func TestDamagedFileSaysSo(t *testing.T) {
	h := mount(t, []byte("%PDF-1.7 broken"), 80, 20)
	h.opened()
	if h.s.openErr == nil {
		t.Fatal("damaged file opened")
	}
	if got := screenText(h.paint()); !strings.Contains(got, "damaged") {
		t.Fatalf("damaged pane:\n%s", got)
	}
}

func TestPhoneSizedPaneKeepsStatusAndButtons(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 36, 40)
	h.opened()
	got := screenText(h.paint())
	if !strings.Contains(h.s.Status(), "Page 1 of 3") || h.s.viewport.Y != 0 || h.s.viewport.H != 40 {
		t.Fatalf("narrow pane:\n%s", got)
	}
	// Touch drag in the browser client arrives as wheel steps.
	before := h.s.scrollY
	h.send(tea.MouseWheelMsg{X: 5, Y: 10, Button: tea.MouseWheelDown})
	if h.s.scrollY <= before {
		t.Fatal("wheel did not scroll")
	}
}

func TestCloseIgnoresLateResults(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 80, 20)
	h.s.Close()
	h.drain()
	if h.s.doc != nil {
		t.Fatal("closed pane kept a document")
	}
}

func BenchmarkScrollFrame(b *testing.B) {
	in := make(inbox, 4096)
	s := New(nil, "pane/pdf", "book.pdf", bytesOpener(testpdf.Book(200).Bytes()), in.post)
	defer s.Close()
	host := ui.NewHost(nil, s)
	host.Resize(160, 50)
	host.Layout()
	s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h := &harness{t: &testing.T{}, s: s, host: host, in: in, w: 160, h: 50}
	deadline := time.Now().Add(20 * time.Second)
	for s.doc == nil && time.Now().Before(deadline) {
		if m, ok := (<-in).(Msg); ok {
			s.Apply(m)
		}
	}
	for !h.visibleTilesDrawn() && time.Now().Before(deadline) {
		if m, ok := (<-in).(Msg); ok {
			s.Apply(m)
		}
	}
	// Let the workers finish the tiles ahead and behind, so only the frame
	// is measured.
	for quiet := time.NewTimer(time.Second); ; {
		select {
		case msg := <-in:
			if m, ok := msg.(Msg); ok {
				s.Apply(m)
			}
			quiet.Reset(time.Second)
			continue
		case <-quiet.C:
		}
		break
	}
	buf := surface.NewCellBuffer(160, 50)
	placements := make([]tea.ImagePlacement, 0, 256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		// Move within the drawn tiles, as one animation step does.
		s.scrollY = float64(i % 64)
		host.Paint(buf)
		placements = s.AppendImagePlacements(placements[:0])
	}
}

func BenchmarkDrawTile(b *testing.B) {
	in := make(inbox, 4096)
	s := New(nil, "pane/pdf", "book.pdf", bytesOpener(testpdf.Book(5).Bytes()), in.post)
	defer s.Close()
	host := ui.NewHost(nil, s)
	host.Resize(160, 50)
	host.Layout()
	s.SetImageGraphics(tea.ImageKitty, 8, 16)
	for s.doc == nil {
		if m, ok := (<-in).(Msg); ok {
			s.Apply(m)
		}
	}
	j := s.tileJob(0, 0)
	b.ReportAllocs()
	for b.Loop() {
		s.library.tiles.Forget(j.rasterKey(s.renderer.content))
		if t := s.renderer.drawTile(b.Context(), j); t == nil {
			b.Fatal(fmt.Errorf("no tile"))
		}
	}
}

func TestOutlineEdgeDragsThePanelWidth(t *testing.T) {
	h := mount(t, testpdf.Book(50).Bytes(), 100, 30)
	h.opened()
	h.key("o")
	before := h.s.outlineRect
	edge := h.s.outlineEdge.Bounds()
	if edge.Empty() || edge.X != before.X+before.W {
		t.Fatalf("edge %v beside panel %v", edge, before)
	}
	if got := h.paint().Get(edge.X, edge.Y+2); got.Char == ' ' || got.Char == 0 {
		t.Fatalf("edge not drawn: %q", got.Char)
	}
	y := edge.Y + 3
	h.send(tea.MouseClickMsg{X: edge.X, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: edge.X + 8, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: edge.X + 8, Y: y, Button: tea.MouseLeft})
	h.host.Layout()
	if !h.s.outlineOpen || h.s.outlineRect.W != before.W+8 {
		t.Fatalf("drag: open=%v width %d, want %d", h.s.outlineOpen, h.s.outlineRect.W, before.W+8)
	}
	h.key("esc")
	if h.s.outlineOpen {
		t.Fatal("Esc left the panel open")
	}
	if got := h.paint().Get(edge.X+8, edge.Y+2); got.Char == '│' {
		t.Fatal("edge stays after the panel closes")
	}
}

func TestShortRailKeepsFocusAcrossOpen(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 56, 12)
	if got := screenText(h.paint()); strings.Count(got, "book.pdf") != 1 {
		t.Errorf("opening repeated the file name: %s", got)
	}
	h.send(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	more := ui.NewID(h.s.ID(), "tools-more")
	if h.host.Focused() != more {
		t.Fatalf("Shift+Tab while opening focused %s", h.host.Focused())
	}
	h.opened()
	h.paint()
	if h.host.Focused() != more {
		t.Fatal("opening the document lost keyboard focus")
	}
	h.send(tea.KeyPressMsg{Code: tea.KeyTab})
	if h.host.Focused() != h.s.ID() {
		t.Fatal("Tab did not return to the document")
	}
}

func TestViewerActionStatesAndFittedIcons(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 92, 37)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	h.host.SetTheme(th)
	h.paint()
	get := func(id string) *viewerButton {
		for _, b := range h.s.buttons {
			if b.ID() == ui.NewID(h.s.ID(), id) {
				return b
			}
		}
		t.Fatal(id)
		return nil
	}
	if get("fit").Button.Semantics().Label == get("fit-page").Button.Semantics().Label || strings.Contains(get("inspect-colors").Button.Semantics().Label, "\uf53f") {
		t.Error("indistinguishable Fit or missing color glyph")
	}
	if !get("previous-page").Semantics().Disabled || get("next-page").Semantics().Disabled || !get("copy").Semantics().Disabled || !get("fit").Semantics().Selected {
		t.Error("incorrect first-page state")
	}
	h.key("f")
	if !get("fit-page").Semantics().Selected || get("fit").Semantics().Selected {
		t.Error("Fit page is not selected")
	}
	h.key("p")
	if !get("pan").Semantics().Selected || get("pan").Semantics().Label != "Select text" {
		t.Error("pan does not explain the return action")
	}
	h.key("i")
	if !get("inspect-colors").Semantics().Selected || get("inspect-colors").Semantics().Label != "Use theme colors" {
		t.Error("color switch did not change")
	}
	h.send(tea.KeyPressMsg{Code: tea.KeyEnd})
	if !get("next-page").Semantics().Disabled {
		t.Error("next is enabled on last page")
	}
}

// Pages wider than the pane show a scrollbar below them that a person can
// drag, and give the row back when they fit.
func TestWidePagesHaveAScrollbarBelow(t *testing.T) {
	h := mount(t, testpdf.Book(3).Bytes(), 80, 30)
	s := h.s
	s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	h.host.Layout()
	if !s.barAcross.Bounds().Empty() || s.viewport.H != 30 {
		t.Fatal("pages that fit have a scrollbar")
	}
	for range 4 {
		h.key("+")
	}
	h.host.Layout()
	bar := s.barAcross.Bounds()
	if bar.W != s.viewport.W || bar.Y != 29 || s.viewport.H != 29 {
		t.Fatalf("scrollbar %+v below a view of %d rows", bar, s.viewport.H)
	}
	mx, _ := s.layout.maxScroll()
	if s.scrollX <= 0 || s.scrollX >= mx {
		t.Fatalf("zoom left the view at %v of %v", s.scrollX, mx)
	}
	before := s.scrollX
	start, size := s.scrollAcross.ThumbBounds(bar.W)
	x := bar.X + start + size/2
	h.send(tea.MouseClickMsg{X: x, Y: bar.Y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: bar.X + bar.W + 5, Y: bar.Y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: bar.X + bar.W + 5, Y: bar.Y, Button: tea.MouseLeft})
	if s.scrollX <= before || s.scrollX != mx {
		t.Fatalf("dragging the bar moved the pages from %v to %v of %v", before, s.scrollX, mx)
	}
	h.key("w")
	h.host.Layout()
	if !s.barAcross.Bounds().Empty() || s.viewport.H != 30 {
		t.Fatal("the scrollbar stayed")
	}
}
