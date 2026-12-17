package markdownlive

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Look at the first focused frame, not just the correct source offset.
func TestLiveListEnterPaintsEmptyItem(t *testing.T) {
	for _, tc := range []struct{ line, next, mark string }{
		{"- Crude ·", "- ", "•"}, {"9. nine", "10. ", "10."}, {"- [x] done", "- [ ] ", "[ ]"}, {"> - outer\n>   - nested", ">   - ", "◦"},
	} {
		for _, suffix := range []string{"", "\n", "\n\n[editor]: ./editor.md\n"} {
			t.Run(fmt.Sprintf("%s/end%d", tc.mark, len(suffix)), func(t *testing.T) {
				v, ed := testView(t, tc.line+suffix, 52, 15)
				ed.PlaceCaret(len(tc.line), false)
				v.HandleKey(key("enter"))
				before := tc.line + "\n" + tc.next
				_, at := ed.CaretOffsets()
				if src := string(ed.SourceBytes()); src != before+suffix || at != len(before) {
					t.Fatalf("Enter: %q, caret %d", src, at)
				}
				buf := surface.NewCellBuffer(52, 15)
				v.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
				y := strings.Count(before, "\n")
				lines := screen(v)
				if len(lines) <= y || !strings.HasSuffix(lines[y], tc.mark) {
					t.Fatalf("missing marker: %q", lines)
				}
				x := rendering.VisibleWidth(lines[y]) + 1
				if got := buf.Get(x, y); got.Attr&cell.AttrReverse == 0 {
					p, col := v.caretPos(at)
					t.Fatalf("expected painted caret (%d,%d) just after marker, got (%d,%d) in %q", x, y, col+v.pad, v.distance(v.top, p), lines)
				}
				v.HandleKey(key("enter"))
				if strings.Contains(string(ed.SourceBytes()), "\n"+tc.next+"\n"+tc.next) {
					t.Fatal("Enter on an empty item made another empty item")
				}
			})
		}
	}
}

func TestLiveNestedTableGrowsUnderSameParent(t *testing.T) {
	for _, depth := range []int{1, 8, 48, 128} {
		for _, body := range []bool{false, true} {
			var b strings.Builder
			for i := range depth {
				fmt.Fprintf(&b, "%s- parent %d\n", strings.Repeat("  ", i), i)
			}
			pad := strings.Repeat("  ", depth)
			fmt.Fprintf(&b, "%s- | Key | Value |\n%s  |---|---|", pad, pad)
			target := "Value"
			if body {
				target = "last"
				fmt.Fprintf(&b, "\n%s  | %s | last |", pad, strings.Repeat("دوربین 42 ", 35))
			}
			src := b.String()
			suffix := "\n\n- sibling\n"
			v, ed := testView(t, src+suffix, 38, 12)
			ed.PlaceCaret(strings.Index(src, target)+1, false)
			v.HandleKey(key("tab"))
			want := src + "\n" + pad + "  |   |   |" + suffix
			if got := string(ed.SourceBytes()); got != want {
				t.Errorf("depth %d, body %t: row did not follow delimiter inside parent: %q", depth, body, got[max(0, len(got)-70):])
				continue
			}
			_, off := ed.CaretOffsets()
			if off != len(src)+len(pad)+5 {
				t.Errorf("wrong new cell offset %d", off)
			}
			if err := ed.ReplaceSource(off, off, "Leaf", off+4); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(screen(v), "\n"); !strings.Contains(got, "Leaf") || !strings.Contains(got, "│") {
				t.Errorf("depth %d: edited table cell not visible in grid: %s", depth, got)
			}
		}
	}
}

func TestLiveListNestedLongSiblings(t *testing.T) {
	const depth = 16
	var b strings.Builder
	for level := range depth {
		fmt.Fprintf(&b, "%s- parent %d\n", strings.Repeat("  ", level), level)
	}
	pad := strings.Repeat("  ", depth)
	for i := range 1200 {
		fmt.Fprintf(&b, "%s- child %d\n", pad, i)
	}
	text := b.String()
	v, ed := testView(t, text+"\nNext section", 46, 14)
	ed.PlaceCaret(len(text)-1, false)
	v.HandleKey(key("enter"))
	_, at := ed.CaretOffsets()
	if at != len(text)+len(pad)+2 || !strings.Contains(strings.Join(screen(v), "\n"), "child 1199") {
		t.Fatal("wrong final list item")
	}
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != text+pad[2:]+"- \n\nNext section" {
		t.Fatalf("Enter must go up just one level: %q", got[len(got)-90:])
	}
}

func TestLiveDeepEmptyItemStaysUnderFirstCharacter(t *testing.T) {
	const depth = 48
	var src strings.Builder
	for i := range depth {
		fmt.Fprintf(&src, "%s- parent %d\n", strings.Repeat("  ", i), i)
	}
	src.WriteString(strings.Repeat("  ", depth))
	src.WriteString("- [x] last")
	for _, w := range []int{24, 40, 80} {
		v, ed := testView(t, src.String()+"\n\nnext", w, 8)
		ed.PlaceCaret(src.Len(), false)
		v.HandleKey(key("enter"))
		x, y, _ := paintedCursor(t, v, 0)
		_, at := ed.CaretOffsets()
		if err := ed.ReplaceSource(at, at, "Q", at+1); err != nil {
			t.Fatal(err)
		}
		xx, yy, _ := paintedCursor(t, v, 1200)
		if xx != x+1 || yy != y {
			t.Fatalf("width %d: empty item caret (%d,%d), after Q (%d,%d)", w, x, y, xx, yy)
		}
		ed.Undo()
		xx, yy, _ = paintedCursor(t, v, 2400)
		if xx != x || yy != y {
			t.Fatalf("undo did not return to the empty item at %d,%d", x, y)
		}
		ed.Redo()
		v.HandleKey(key("left"))
		xx, yy, c := paintedCursor(t, v, 3600)
		if xx != x || yy != y || c.Char != 'Q' {
			t.Fatalf("redo and Left: %d,%d over %c", xx, yy, c.Char)
		}
	}
}
