package markdownlive

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Inspect the published cells, not caretPos or the layout's own stop map.
func paintedCursor(t *testing.T, v *View, frame int) (int, int, cell.Cell) {
	t.Helper()
	b := v.Bounds()
	buf := surface.NewCellBuffer(b.W+6, b.H+4)
	v.Paint(buf, 3, 2, ui.PaintContext{Focused: true, Frame: frame})
	x, y := -1, -1
	var cur cell.Cell
	for row := range buf.Height() {
		for col := range buf.Width() {
			c := buf.Get(col, row)
			// A wide grapheme's continuation cells carry the same attributes.
			if c.Width == 0 || c.Attr&cell.AttrReverse == 0 {
				continue
			}
			if x >= 0 || col < 3 || col >= 3+b.W-1 || row < 2 || row >= 2+b.H {
				t.Fatalf("duplicate or clipped cursor at %d,%d, first %d,%d", col, row, x, y)
			}
			x, y, cur = col-3, row-2, c
		}
	}
	if x < 0 {
		_, at := v.ed.CaretOffsets()
		t.Fatalf("no visible cursor at byte %d on frame %d; screen %q", at, frame, screen(v))
	}
	return x, y, cur
}

func TestLiveMotionGraphemesAndFirstInput(t *testing.T) {
	const src = "> - [ ] A界e\u0301👩‍💻X\n>   - next\n\nend"
	v, ed := testView(t, src, 42, 12)
	ed.PlaceCaret(len("> - [ ] "), false)
	for i, tc := range []struct {
		prefix string
		x      int
	}{{"", 7}, {"A", 8}, {"A界", 10}, {"A界e\u0301", 11}, {"A界e\u0301👩‍💻", 13}, {"A界e\u0301👩‍💻X", 14}} {
		if i > 0 {
			v.HandleKey(key("right"))
		}
		x, y, _ := paintedCursor(t, v, i*1200)
		_, at := ed.CaretOffsets()
		if x != tc.x || y != 0 || at != len("> - [ ] "+tc.prefix) {
			t.Fatalf("step %d: (%d,%d) at byte %d", i, x, y, at)
		}
	}
	v.HandleKey(key("enter"))
	x, y, _ := paintedCursor(t, v, 7200)
	if x != 7 || y != 1 {
		t.Fatalf("empty nested task: %d,%d", x, y)
	}
	_, at := ed.CaretOffsets()
	if err := ed.ReplaceSource(at, at, "Q", at+1); err != nil {
		t.Fatal(err)
	}
	x, y, _ = paintedCursor(t, v, 8400)
	if x != 8 || y != 1 {
		t.Fatalf("typed in empty task: %d,%d", x, y)
	}
}

func TestLiveMotionMixedNavigation(t *testing.T) {
	const section = "### Target\n\n> - [ ] ab **cd** é 界 👩‍💻 next\n>   - שלום 12 test گزارش\n>     - parent\n>       - | A | B |\n>         |---|---|\n>         | value | very long text to wrap repeatedly in a narrow table |\n>         | שפה | abc42 |\n\n```go\n\tvar s = \"Test 123\"\n```\n\nabc \u2067שלום 42\u2069 xyz\n\n"
	src := strings.Repeat(section, 4) + "Finish"
	v, ed := testView(t, src, 32, 8)
	visual := bidi.VisualCaret()
	defer bidi.SetVisualCaret(visual)
	keys := []rune{tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown}
	for _, mode := range []struct{ visual, sized bool }{{}, {true, false}, {false, true}, {true, true}} {
		bidi.SetVisualCaret(mode.visual)
		v.SetHeadings("auto", mode.sized)
		ed.PlaceCaret(0, false)
		rng := rand.New(rand.NewPCG(523, 782))
		for i := range 1600 {
			if i%41 == 0 {
				v.Layout(ui.LayoutContext{}, ui.Rect{W: 21 + rng.IntN(63), H: 5 + rng.IntN(10)})
			}
			code := keys[rng.IntN(len(keys))]
			v.HandleKey(tea.KeyPressMsg{Code: code})
			a, at := ed.CaretOffsets()
			if a != at || at < 0 || at > len(src) || at < len(src) && !utf8.RuneStart(src[at]) {
				t.Fatalf("step %d: invalid byte offset %d:%d", i, a, at)
			}
			x, y, c := paintedCursor(t, v, 1200*i)
			if at < len(src) && (src[at] >= 'a' && src[at] <= 'z' || src[at] >= 'A' && src[at] <= 'Z' || src[at] >= '0' && src[at] <= '9') {
				ch := c.Char
				if c.Content != "" {
					ch, _ = utf8.DecodeRuneInString(c.Content)
				}
				if ch != rune(src[at]) {
					t.Fatalf("step %d (%s): byte %d wants %c, cursor on %q at (%d,%d) in %q", i, tea.KeyPressMsg{Code: code}.String(), at, src[at], ch, x, y, screen(v))
				}
			}
		}
	}
}

func TestLiveMotionHeadingAtBottom(t *testing.T) {
	const src = "one\ntwo\nthree\n\n### Target after a wrap\n\nend"
	v, ed := testView(t, src, 24, 5)
	v.SetHeadings("osc66", true)
	ed.PlaceCaret(strings.Index(src, "Target"), false)
	for i := range len("Target after a wrap") {
		x, y, c := paintedCursor(t, v, i*1200)
		if c.TextSize == 0 || y+1 >= v.height {
			t.Fatalf("step %d: heading clipped at %d,%d", i, x, y)
		}
		_, at := ed.CaretOffsets()
		if c.Char != rune(src[at]) {
			t.Fatalf("step %d: cursor over %q instead of %c", i, c.Char, src[at])
		}
		v.HandleKey(key("right"))
	}
}

func TestLiveMotionRTLAndSelection(t *testing.T) {
	const src = "start\n\nאבג 123\n\n- **choose** here\n\nend"
	v, ed := testView(t, src, 36, 14)
	ed.PlaceCaret(strings.Index(src, "א"), false)
	for i, ch := range []string{"א", "ב", "ג"} {
		if i > 0 {
			v.HandleKey(key("left"))
		}
		x, y, _ := paintedCursor(t, v, i*1200)
		_, at := ed.CaretOffsets()
		if at != strings.Index(src, ch) || x != 33-i || y != 2 {
			t.Fatalf("visual %s at (%d,%d) offset %d", ch, x, y, at)
		}
	}
	pressAt(v, 5, 4)
	pressAt(v, 5, 4)
	if ed.SelectedText() != "choose" {
		t.Fatalf("double click: %q", ed.SelectedText())
	}
	pressAt(v, 5, 4)
	if ed.SelectedText() != "- **choose** here" {
		t.Fatalf("triple click: %q", ed.SelectedText())
	}
	v.HandleKey(key("right"))
	x, y, _ := paintedCursor(t, v, 3600)
	if x != 18 || y != 4 {
		t.Fatalf("selection collapse: %d,%d", x, y)
	}
}

func TestLiveMotionAcrossDirectionChanges(t *testing.T) {
	old := bidi.VisualCaret()
	bidi.SetVisualCaret(true)
	defer bidi.SetVisualCaret(old)
	const src = "start\n\n## A2 · یک آسمان، چهار زبان\n\nשלום 12\n\nRead: \u2067[شب ۱۴]\u2069 + \u2068[יום]\u2069.\n\n| A | B |\n|---|---|\n| long text wrapping under a narrow cell | سلام |\n| A | ערפל \\| مه and **bold words** |\n\nfinish"
	for _, sized := range []bool{false, true} {
		for _, k := range []string{"right", "left", "down", "up"} {
			v, ed := testView(t, src, 31, 7)
			v.SetHeadings("auto", sized)
			from, end := 0, len(src)
			if k == "left" || k == "up" {
				from, end = end, from
			}
			ed.PlaceCaret(from, false)
			seen := map[int]bool{}
			for {
				_, at := ed.CaretOffsets()
				if at == end {
					break
				}
				if seen[at] {
					t.Errorf("repeated %s revisited byte %d (sized=%t): %q", k, at, sized, screen(v))
					break
				}
				seen[at] = true
				v.HandleKey(key(k))
				paintedCursor(t, v, 0)
			}
		}
	}
}

func BenchmarkLiveLongListMotion(b *testing.B) {
	benchListMotion(b, tea.KeyLeft, tea.KeyRight)
}

func BenchmarkLiveLongListVertical(b *testing.B) {
	benchListMotion(b, tea.KeyUp, tea.KeyDown)
}

func benchListMotion(b *testing.B, back, forward rune) {
	var s strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&s, "- child %d **words**\n", i)
	}
	v, ed := testView(b, s.String(), 52, 14)
	ed.PlaceCaret(strings.Index(s.String(), "child 1100"), false)
	buf := surface.NewCellBuffer(52, 14)
	v.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	// Finish and apply the background syntax parse before the timed loop.
	// Its allocations otherwise land in some runs and not others, and the
	// count passed the gate's ceiling by one now and then.
	if cmd := ed.SyntaxCommand(); cmd != nil {
		if ready, ok := cmd().(editor.SyntaxReadyMsg); ok {
			ready.Apply()
		}
	}
	v.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	right := true
	for b.Loop() {
		code := back
		if right {
			code = forward
		}
		right = !right
		v.HandleKey(tea.KeyPressMsg{Code: code})
		v.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	}
}
