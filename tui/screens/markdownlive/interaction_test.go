package markdownlive

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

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
