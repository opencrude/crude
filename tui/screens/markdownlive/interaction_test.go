package markdownlive

import (
	"context"
	"image"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

type inlinePictures struct{ nativePictures }

func (p inlinePictures) Math(context.Context, string, bool, int, int) (*ui.Picture, int, error) {
	pixels := image.NewNRGBA(image.Rect(0, 0, 30, 20))
	return ui.NewPicture(3, 1, pixels, tea.NewTerminalImage([]byte("test"), pixels)), 0, nil
}

func (p inlinePictures) Typst(ctx context.Context, source, _ string, display bool, cols, rows int) (*ui.Picture, int, error) {
	return p.Math(ctx, source, display, cols, rows)
}

func TestInlineReaderKeepsCopyLinkAndHighlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := inlinePictures{nativePictures{protocol: tea.ImageSixel}}
		pics := NewReadPictures(p, "text", false, nil)
		defer pics.Close()
		reader := Reader{Pictures: pics}
		const target = "https://example.org/area"
		doc := ParseRead("Use [$a^2$](" + target + ") here.")
		for _, waiting := range []bool{true, false} {
			rows, _, pending := reader.Read(doc, 38)
			if len(rows) != 1 || pending != waiting {
				t.Fatalf("got %d rows, pending=%v, want pending=%v", len(rows), pending, waiting)
			}
			var copied strings.Builder
			for _, run := range rows[0].Runs {
				copied.WriteString(run.Copy.String())
				if run.Copy.String() == "a^2" && run.Link.Target() != target {
					t.Fatal("formula lost the enclosing link")
				}
			}
			if copied.String() != "Use a^2 here." {
				t.Fatalf("copy while pending=%v: %q", pending, copied.String())
			}
			if waiting {
				if rows[0].Media != nil {
					t.Fatal("first paint should be static text")
				}
				synctest.Wait()
				continue
			}
			if rows[0].Media == nil || rows[0].Media.Loading() {
				t.Fatal("formula did not replace its text")
			}
			buf := surface.NewCellBuffer(38, 1)
			selected := cell.BlankCell(cell.Blue)
			selected.Link = cell.NewLink(target, "")
			buf.Set(5, 0, selected)
			rows[0].Media.Paint(buf, 0, 0, 38, ui.PaintContext{Images: p.Graphics()}, nil, cell.Black)
			if g := buf.Get(5, 0); g.BG != cell.Blue || g.Link != selected.Link || g.Content == "" {
				t.Fatal("inline picture erased the selection or link")
			}
		}
	})
}

func TestLivePictureClickRequiresSameDrawingWithoutDrag(t *testing.T) {
	for _, tc := range []struct {
		src  string
		x, y int
	}{
		{"![A](one.png) ![B](two.png)\n\nEnd", 9, 2},
		{"Left ![B](two.png) end.\n\nEnd", 7, 1},
	} {
		v, ed := testView(t, tc.src, 40, 12)
		defer v.Close()
		msgs := make(chan tea.Msg, 8)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetPictures(fakePictures{graphics: true})
		ed.PlaceCaret(len(tc.src), false)
		settle(t, v, msgs)
		ctx := ui.EventContext{LocalX: v.pad + tc.x, LocalY: tc.y}
		down := ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft})
		up := ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}}
		v.Handle(ctx, down)
		result := v.Handle(ctx, up)
		if result.Action == nil || result.Action.ID != ui.ImageLinkActionID || result.Action.Payload.(ui.ImageLink).Destination != "two.png" {
			t.Fatalf("wrong picture at %d,%d: %+v", tc.x, tc.y, result.Action)
		}
		v.Handle(ui.EventContext{LocalX: ctx.LocalX - 2, LocalY: ctx.LocalY}, down)
		if got := v.Handle(ctx, up); got.Action != nil || !ed.HasSelection() {
			t.Fatal("a drag opened the picture or lost the selection")
		}
	}
}

func TestInlineReleaseWithoutMotionAndCancellation(t *testing.T) {
	const src = "One $a^2$ and $b_i$ end."
	v, ed := testView(t, src, 38, 8)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(inlinePictures{nativePictures{protocol: tea.ImageKitty}})
	settle(t, v, msgs)
	first, second := ui.EventContext{LocalX: v.pad + 5}, ui.EventContext{LocalX: v.pad + 13}
	down := ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft})
	up := ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}}
	v.Handle(second, down)
	v.Handle(first, up)
	if a, b := ed.CaretOffsets(); a != strings.Index(src, " end.") || b != strings.Index(src, "$") {
		t.Fatalf("reverse drag selected %d..%d", a, b)
	}
	v.Handle(first, down)
	v.CancelPointerCapture()
	v.Handle(first, up)
	if !ed.HasSelection() {
		t.Fatal("cancelled click opened the formula")
	}
	v.Handle(second, down)
	at := 0
	typeRune(t, ed, &at, 'X')
	v.Handle(second, up)
	if _, got := ed.CaretOffsets(); got != at {
		t.Fatalf("stale click moved the caret to %d", got)
	}
}

func TestInlineClickEditAndReturnToDrawing(t *testing.T) {
	for _, syntax := range []Syntax{Markdown, Typst} {
		const src = "$a^2$ and $b_i$."
		v, ed := testView(t, src, 32, 8)
		defer v.Close()
		msgs := make(chan tea.Msg, 8)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetSyntax(syntax, "")
		v.SetPictures(inlinePictures{nativePictures{protocol: tea.ImageSixel}})
		settle(t, v, msgs)
		if got := screen(v)[0]; strings.Count(got, "▀▀▀") != 2 {
			t.Fatalf("syntax %d opened in source mode: %q", syntax, got)
		}
		pressAt(v, v.pad+1, 0)
		if got := screen(v)[0]; !strings.Contains(got, "$a^2$ and ▀▀▀") {
			t.Fatalf("expected just the first formula to open: %q", got)
		}
		at := strings.Index(src, "2")
		typeRune(t, ed, &at, '3')
		screen(v)
		if !v.EndEdit() {
			t.Fatalf("syntax %d: Esc did not end editing", syntax)
		}
		if got := screen(v)[0]; strings.Count(got, "▀▀▀") != 2 || v.NeedsFrame() || !v.PicturesPending() {
			t.Fatalf("lost previous drawing while the edit rendered: %q", got)
		}
		settle(t, v, msgs)
		if got := screen(v)[0]; strings.Count(got, "▀▀▀") != 2 || ed.Value() != "$a^32$ and $b_i$." {
			t.Fatalf("return to preview lost the drawing or edit: %q, %q", got, ed.Value())
		}
	}
}

func TestInlineRepeatedFormulaKeepsItsOwnLastDrawing(t *testing.T) {
	const src = "One $a^2$ and $a^2$."
	v, ed := testView(t, src, 48, 10)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(inlinePictures{nativePictures{protocol: tea.ImageSixel}})
	settle(t, v, msgs)
	at := strings.LastIndex(src, "2")
	typeRune(t, ed, &at, '3')
	screen(v)
	v.EndEdit()
	if got := screen(v)[0]; strings.Count(got, "▀▀▀") != 2 || !v.PicturesPending() {
		t.Fatalf("editing a reused formula lost its drawing: %q", got)
	}
	settle(t, v, msgs)
	if len(v.pics.entries) != 2 || ed.Value() != "One $a^2$ and $a^32$." {
		t.Fatal("the edit did not leave two distinct formulas")
	}
	// A different document can have the same provider and byte offsets.
	other, second := testView(t, "One $b^2$ and $b^32$.", 48, 10)
	defer other.Close()
	v.Bind(second)
	if got := screen(v)[0]; strings.Contains(got, "▀") || !strings.Contains(got, "One b^2 and b^32.") {
		t.Fatalf("the new document showed the previous document's formulas: %q", got)
	}
	settle(t, v, msgs)
}

func TestInlineTallFormulaSelectionAndNavigation(t *testing.T) {
	const src = "Start\n\nOne $a^2$ and $b_i$ end.\n\nLast"
	v, ed := testView(t, src, 38, 12)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	settle(t, v, msgs)
	// The first row of each drawing is above the text baseline.
	x, y := v.pad+4, 2
	pressAt(v, v.pad, y+1)
	v.HandleKey(key("up"))
	if _, at := ed.CaretOffsets(); at != len("Start\n") {
		t.Fatalf("Up stopped inside the drawing at %d", at)
	}
	v.HandleKey(key("down"))
	v.Handle(ui.EventContext{LocalX: x + 9, LocalY: y}, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft, Mod: tea.ModShift}))
	lo, hi := ed.CaretOffsets()
	if lo != strings.Index(src, "One") || hi != strings.Index(src, " end.") {
		t.Fatalf("Shift+click on top of the second drawing selected %d..%d", lo, hi)
	}
	buf := surface.NewCellBuffer(38, 12)
	v.Paint(buf, 0, 0, ui.PaintContext{Images: fakePictures{graphics: true}.Graphics()})
	for _, col := range []int{x, x + 8} {
		for row := y; row <= y+1; row++ {
			for j := range 3 {
				if got := buf.Get(col+j, row); got.BG != v.pal.selBg {
					t.Fatalf("selection missed %d,%d", col+j, row)
				}
			}
		}
	}
}

func TestDragAcrossInlinePicturesKeepsDrawingAndSelection(t *testing.T) {
	for _, syntax := range []Syntax{Markdown, Typst} {
		for _, protocol := range []tea.ImageProtocol{tea.ImageSixel, tea.ImageKitty} {
			const src = "Start\n\nOne $a^2$ and $b_i$ end."
			v, ed := testView(t, src, 64, 10)
			defer v.Close()
			msgs := make(chan tea.Msg, 8)
			v.pics.deliver = func(m tea.Msg) { msgs <- m }
			v.SetSyntax(syntax, "")
			p := inlinePictures{nativePictures{protocol: protocol}}
			v.SetPictures(p)
			settle(t, v, msgs)
			buf := surface.NewCellBuffer(64, 10)
			paint := func() []tea.ImagePlacement {
				v.Paint(buf, 0, 0, ui.PaintContext{Focused: true, Images: p.Graphics()})
				return v.AppendImagePlacements(nil)
			}
			before := paint()
			if len(before) != 2 {
				t.Fatal("need two drawings")
			}
			x, y := v.pad+4, 2
			press := ui.EventContext{LocalX: x + 1, LocalY: y, Focused: true}
			v.Handle(press, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
			if len(paint()) != 2 {
				t.Fatal("starting a drag exposed the formula source")
			}
			to := ui.EventContext{LocalX: x + 9, LocalY: y, Focused: true}
			v.Handle(to, ui.Event{Kind: ui.EventMouseMotion, MouseMotion: tea.MouseMotionMsg{Button: tea.MouseLeft}})
			v.Handle(to, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
			got := paint()
			if len(got) != 2 || got[0].Image != before[0].Image || got[1].Image != before[1].Image || v.NeedsFrame() {
				t.Fatalf("selection replaced a drawing: syntax=%d protocol=%d", syntax, protocol)
			}
			lo, hi := ed.CaretOffsets()
			if src[lo:hi] != "$a^2$ and $b_i$" {
				t.Fatalf("drag selected %q", src[lo:hi])
			}
			for col := x; col < x+11; col++ {
				if buf.Get(col, y).BG != v.pal.selBg {
					t.Fatalf("gap in the selection at %d", col)
				}
			}
			pressAt(v, v.pad, y)
			if len(paint()) != 2 || buf.Get(x, y).BG == v.pal.selBg {
				t.Fatal("a text click changed an unrelated formula or kept the selection")
			}
			pressAt(v, x+1, y)
			if len(paint()) != 1 || !strings.Contains(strings.Join(screen(v), "\n"), "$a^2$") {
				t.Fatal("click did not open only the requested formula for editing")
			}
		}
	}
}

func pressAt(v *View, x, y int) {
	ctx := ui.EventContext{LocalX: x, LocalY: y, Focused: true}
	v.Handle(ctx, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	v.Handle(ctx, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
}

func TestLiveDiagramBodyEntersSource(t *testing.T) {
	const src = "before\n\n```mermaid\nflowchart LR\nA-->B\n```\n\nafter\n"
	for _, row := range []int{0, 2, 4} {
		v, ed := testView(t, src, 60, 30)
		msgs := make(chan tea.Msg, 16)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetPictures(fakePictures{graphics: true})
		settle(t, v, msgs)
		first := -1
		p := v.top
		for y := 0; y < v.height; y++ {
			if c := v.cellAt(p, v.width/2); c != nil && c.pic != nil {
				first = y
				break
			}
			var ok bool
			p, ok = v.next(p)
			if !ok {
				break
			}
		}
		if first < 0 {
			t.Fatal("diagram not painted")
		}
		pressAt(v, v.pad+v.width/2, first+row)
		_, c := ed.CaretOffsets()
		if c != strings.Index(src, "flowchart") || !strings.Contains(strings.Join(screen(v), "\n"), "A-->B") {
			t.Errorf("diagram row %d: caret at %d, want first line of source: %q", row, c, screen(v))
		}
		v.Close()
	}
}

func TestLiveClickAfterExpandedDiagramKeepsRow(t *testing.T) {
	src := strings.Repeat("before\n", 12) + "\n```mermaid\nclassDiagram\nA <|-- B\n```\n\nafter\n\nlast"
	v, ed := testView(t, src, 52, 16)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	ed.PlaceCaret(strings.Index(src, "classDiagram"), false)
	settle(t, v, msgs)
	v.scroll(12)
	for y, line := range screen(v) {
		if x := strings.Index(line, "after"); x >= 0 {
			pressAt(v, x, y)
			_, got, c := paintedCursor(t, v, 0)
			if got != y || c.Char != 'a' {
				t.Fatalf("clicked after at row %d; caret moved to %d on %q", y, got, c.Char)
			}
			return
		}
	}
	t.Fatal("no text after diagram")
}

func TestLiveStyledPointerStaysOnGlyph(t *testing.T) {
	const src = "start\n\n### Observation log\n\nA **bright** blue sky.\n\nend\n"
	for _, word := range []string{"Observation", "bright", "blue"} {
		v, ed := testView(t, src, 48, 20)
		rows := screen(v)
		for y, line := range rows {
			if x := strings.Index(line, word); x >= 0 {
				pressAt(v, x+1, y)
				_, c := ed.CaretOffsets()
				_, row, glyph := paintedCursor(t, v, 0)
				if c != strings.Index(src, word)+1 || glyph.Char != rune(word[1]) || row != y {
					t.Errorf("click on %s landed on %q at row %d, offset=%d: %q", word, glyph.Char, row, c, screen(v))
				}
				text := strings.Join(screen(v), "\n")
				if strings.Contains(text, "###") != (word == "Observation") || strings.Contains(text, "**") != (word != "Observation") {
					t.Errorf("expected markers only on the line being edited: %q", text)
				}
				if !v.EndEdit() || strings.Join(screen(v), "\n") != strings.Join(rows, "\n") || ed.Value() != src {
					t.Fatal("leaving the edit did not restore the rendered view")
				}
			}
		}
	}
}

func TestLiveDeepQuoteAndListEdits(t *testing.T) {
	const src = "> - outer\n>   - inner\n>     - child\n>   - sibling\n"
	v, ed := testView(t, src, 40, 16)
	ed.PlaceCaret(strings.Index(src, "inner"), false)
	v.HandleKey(key("tab"))
	if got := string(ed.SourceBytes()); got != "> - outer\n>     - inner\n>       - child\n>   - sibling\n" {
		t.Fatalf("Tab changed the wrong container: %q", got)
	}
	v.HandleKey(key("shift+tab"))
	if string(ed.SourceBytes()) != src {
		t.Fatalf("outdent: %q", ed.SourceBytes())
	}
}

func TestLiveDeepContainersKeepTextVisible(t *testing.T) {
	src := strings.Repeat("> ", 14) + "**leaf** word\n"
	v, ed := testView(t, src, 24, 12)
	ed.PlaceCaret(strings.Index(src, "leaf"), false)
	if text := strings.Join(screen(v), "\n"); !strings.Contains(text, "leaf") {
		t.Fatalf("container decorations clipped the text: %q", text)
	}
}

func TestLiveNestedFenceEnter(t *testing.T) {
	const src = "> - ```go\n"
	v, ed := testView(t, src, 45, 12)
	ed.PlaceCaret(len(src)-1, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "> - ```go\n>   \n>   ```\n" {
		t.Fatalf("new code block=%q", got)
	}
	_, at := ed.CaretOffsets()
	if at != len("> - ```go\n>   ") {
		t.Fatalf("caret %d", at)
	}
}

func TestLiveEscapedPipeIsOneEditableUnit(t *testing.T) {
	const src = "start\n\n| key | value |\n|---|---|\n| one | a\\|b |"
	v, ed := testView(t, src, 42, 12)
	ed.PlaceCaret(strings.Index(src, "a\\|"), false)
	v.HandleKey(key("right"))
	_, at := ed.CaretOffsets()
	_, _, cur := paintedCursor(t, v, 0)
	if at != strings.Index(src, `\|`) || cur.Char != '|' {
		t.Fatalf("caret splits the escape: byte %d on %q", at, cur.Char)
	}
	if err := ed.ReplaceSource(at, at, "X", at+1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(screen(v), "\n"), "aX|b") {
		t.Fatalf("inserting before a pipe split the cell: %s", ed.Value())
	}
	v.HandleKey(key("right"))
	if _, at = ed.CaretOffsets(); at != strings.Index(ed.Value(), "b |") {
		t.Fatal("arrow did not cross the complete escape")
	}
	v.HandleKey(key("backspace"))
	if !strings.HasSuffix(ed.Value(), "| one | aXb |") {
		t.Fatal("Backspace left a dangling escape")
	}
}

func TestLivePictureArrivalKeepsClickedRow(t *testing.T) {
	src := strings.Repeat("before\n", 22) + "\n![picture](a.png)\n\nafter\n" + strings.Repeat("last\n", 8)
	v, _ := testView(t, src, 52, 19)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	v.scroll(20)
	for y, line := range screen(v) {
		if x := strings.Index(line, "after"); x >= 0 {
			pressAt(v, x, y)
			_, before, _ := paintedCursor(t, v, 0)
			settle(t, v, msgs)
			_, after, g := paintedCursor(t, v, 0)
			if before != y || after != y || g.Char != 'a' {
				t.Fatalf("image moved click from row %d to %d (pressed %d)", before, after, y)
			}
			return
		}
	}
	t.Fatal("clicked row missing from fixture")
}
