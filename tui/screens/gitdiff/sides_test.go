package gitdiff

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func wholeDocument(before, after string) *Document {
	document := iconDocument(gitrepo.AreaWorking, before, after)
	document.SetOwnerChrome(true, true)
	document.SetPresentation(Split)
	document.SetWhole(true)
	return document
}

// screenLines reads the line numbers of each side from the screen.
func screenLines(t *testing.T, document *Document, width, height int) (before, after []int) {
	t.Helper()
	document.Layout(ui.LayoutContext{}, ui.Rect{W: width, H: height})
	buf := surface.NewCellBuffer(width, height)
	document.Paint(buf, 0, 0, ui.PaintContext{})
	read := func(x, y int) int {
		number := 0
		for col := range document.numberW {
			if c := buf.Get(x+col, y).Char; c >= '0' && c <= '9' {
				number = 10*number + int(c-'0')
			}
		}
		return number
	}
	old := document.sourceRect(sideOld)
	for y := range document.body.H {
		before = append(before, read(old.X+old.W+1, y))
		after = append(after, read(document.sourceRect(sideNew).X-document.numberW-1, y))
	}
	return before, after
}

// A whole file shows every line of both sides in order and without holes. Each
// side only goes down while the person scrolls down, both start at the top and
// both reach their end.
func TestWholeFileSidesRunWithoutHoles(t *testing.T) {
	var old, next strings.Builder
	for i := range 300 {
		fmt.Fprintf(&old, "line %d\n", i)
		switch {
		case i == 40:
			for j := range 30 {
				fmt.Fprintf(&next, "added %d\n", j)
			}
		case i >= 120 && i < 145:
			continue // removed
		case i%50 == 7:
			fmt.Fprintf(&next, "line %d edited\n", i)
			continue
		}
		fmt.Fprintf(&next, "line %d\n", i)
	}
	document := wholeDocument(old.String(), next.String())
	const width, height = 140, 30
	screenLines(t, document, width, height)
	if !document.flowsSides() {
		t.Fatal("the sides of a whole file do not flow")
	}
	last := [2]int{}
	document.scroll.ScrollTo(0)
	for offset := 0; ; offset++ {
		document.scroll.ScrollTo(offset)
		if document.scroll.Offset() != offset {
			break
		}
		before, after := screenLines(t, document, width, height)
		for i, side := range [][]int{before, after} {
			if offset == 0 && side[0] != 1 {
				t.Fatalf("side %d starts at line %d", i, side[0])
			}
			if side[0] < last[i] || side[0] > last[i]+1 {
				t.Fatalf("offset %d: side %d jumps from %d to %d", offset, i, last[i], side[0])
			}
			last[i] = side[0]
			for y := 1; y < len(side); y++ {
				if side[y] != side[y-1]+1 {
					t.Fatalf("offset %d: side %d has a hole: %v", offset, i, side)
				}
			}
		}
		// Every pointer position finds the line that the screen shows there.
		for y := range before {
			for _, side := range []int{sideOld, sideNew} {
				index, _ := document.rowOn(side, y)
				r := document.rows.At(index)
				if got, want := map[int]int{sideOld: r.old, sideNew: r.new}[side], map[int]int{sideOld: before[y], sideNew: after[y]}[side]; got != want {
					t.Fatalf("offset %d row %d side %d: the pointer finds line %d under %d", offset, y, side, got, want)
				}
				if document.rowY(side, index) != document.body.Y+y {
					t.Fatalf("offset %d: line %d is at %d, not at %d", offset, before[y], document.rowY(side, index), y)
				}
			}
		}
	}
	before, after := screenLines(t, document, width, height)
	if before[len(before)-1] != 300 || after[len(after)-1] != len(document.files[0].after) {
		t.Fatalf("the end shows lines %d and %d", before[len(before)-1], after[len(after)-1])
	}
}

// The next change comes to the row where both sides agree, and a small file of
// one side only does not need the other.
func TestWholeFileGoesToItsChanges(t *testing.T) {
	document := wholeDocument(lines(200, nil), lines(200, map[int]string{60: "sixty", 150: "new"}))
	const width, height = 140, 30
	before, after := screenLines(t, document, width, height)
	first := document.anchorRow() + ContextLines
	if before[first] != 60 || after[first] != 60 {
		t.Fatalf("the file opens at lines %d and %d, not at its first change", before[first], after[first])
	}
	if !document.NavigateHunk(1) {
		t.Fatal("there is no next change")
	}
	if before, _ = screenLines(t, document, width, height); before[first] != 150 {
		t.Fatalf("the next change is at line %d", before[first])
	}
	document.SetWhole(false)
	if text := paint(document, width, height); !strings.Contains(text, "unchanged") {
		t.Fatalf("the changes alone do not say what they hide:\n%s", text)
	}
	for _, sides := range [][2]string{{"", lines(5, nil)}, {lines(5, nil), ""}} {
		document := wholeDocument(sides[0], sides[1])
		if text := paint(document, width, height); !strings.Contains(text, "line 5") {
			t.Fatalf("a file on one side only:\n%s", text)
		}
	}
}

// The edge of the band never has a gap: each column starts where the one before
// ended. No single column takes the full drop of a steep change.
func TestBandEdgeIsConnected(t *testing.T) {
	for _, width := range []int{1, 5, joinWidth, 11} {
		for from := -3; from <= 3; from++ {
			for to := -20; to <= 20; to++ {
				path := edgePath(from, to, width)
				limit := max(1, (max(from-to, to-from)+width-1)/width)
				at := from
				for col := range width {
					if path[col] != at {
						t.Fatalf("%d to %d in %d columns: column %d starts at %d, not at %d", from, to, width, col, path[col], at)
					}
					if step := path[col+1] - at; step < -limit || step > limit || step*(to-from) < 0 {
						t.Fatalf("%d to %d in %d columns: column %d goes %d rows", from, to, width, col, step)
					}
					at = path[col+1]
				}
				if at != to {
					t.Fatalf("%d to %d in %d columns ends at %d", from, to, width, at)
				}
			}
		}
	}
}

// A file can have one changed line after a large insertion. Even when
// both ends fit on screen, the drop can be taller than the gutter is wide.
func TestSteepChangeBandHasNoBreak(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(nerd)
		doc := New("steep", ui.NewTokenSet(th))
		base := doc.tokens.Color(doc.surface)
		old, _, _ := doc.lineColors(lineDeleted)
		next, _, _ := doc.lineColors(lineAdded)
		const height = 41
		buf := surface.NewCellBuffer(joinWidth+2, height)
		for _, dy := range []int{8, 12, 24, 36, -8, -12, -24, -36} {
			a, b := 2+max(0, -dy), 2+max(0, dy)
			buf.FillRect(surface.Rect{W: joinWidth + 2, H: height}, cell.BlankCell(base))
			doc.paintJoin(buf, 1, joinWidth, 1, height-1, joinRows{a, a + 1, b, b + 1}, old, next, cell.NoColor, false)
			for y := range height {
				painted := false
				for x := range joinWidth + 2 {
					c := buf.Get(x, y)
					if c.Char == ' ' && c.BG == base {
						continue
					}
					if x == 0 || x > joinWidth {
						t.Fatalf("band entered source column %d", x)
					}
					painted = true
				}
				if painted != (y >= min(a, b) && y <= max(a, b)) {
					t.Errorf("nerd=%v: band %d → %d, row %d painted=%t", nerd, a, b, y, painted)
					break
				}
			}
		}
	}
}

func TestCrowdedChangesKeepLineAcrossSplitResize(t *testing.T) {
	old, next := crowdedLines(300)
	doc := wholeDocument(old, next)
	paint(doc, 138, 20)
	doc.scroll.ScrollTo(246)
	first := doc.rows.At(doc.scroll.Offset())
	if first.new == 0 || first.old == 0 || first.lk == lineContext {
		t.Fatalf("fixture: %+v", first)
	}
	narrow := paint(doc, 47, 20)
	if !strings.Contains(narrow, "setting 246 = on") {
		t.Fatal("narrow comparison no longer shows the selected change")
	}
	if top := doc.rows.At(doc.scroll.Offset()); top.new != first.new && top.old != first.old {
		t.Fatalf("narrow view lost change %d: %+v", first.new, top)
	}
	paint(doc, 138, 20)
	if top := doc.rows.At(doc.scroll.Offset()); top != first {
		t.Fatalf("resize moved change %d to %+v", first.new, top)
	}
}

func TestWholeFileIndicatorsFollowInputAndFont(t *testing.T) {
	doc := wholeDocument(lines(80, nil), lines(80, map[int]string{10: "new", 48: "extra"}))
	for _, state := range []struct{ icons, touch bool }{{true, false}, {false, false}, {true, true}, {true, false}} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(state.icons)
		doc.SetTokens(ui.NewTokenSet(th))
		doc.Layout(ui.LayoutContext{Touch: state.touch}, ui.Rect{W: 128, H: 28})
		doc.scroll.ScrollTo(0)
		buf := surface.NewCellBuffer(128, 28)
		doc.Paint(buf, 0, 0, ui.PaintContext{})
		var text strings.Builder
		for y := range 28 {
			for x := range 128 {
				text.WriteRune(buf.Get(x, y).Char)
			}
		}
		if strings.Contains(text.String(), "Stage hunk") == (state.icons && !state.touch) {
			t.Fatalf("%+v: wrong staging controls on screen", state)
		}
		controls := 0
		for _, r := range doc.rows.All() {
			if r.kind == rowHunk {
				controls++
			}
		}
		want := 2
		if state.icons && !state.touch {
			want = 0
		}
		if controls != want {
			t.Errorf("%+v: %d action rows, want %d", state, controls, want)
		}
	}
}

func crowdedLines(count int) (string, string) {
	var old, next strings.Builder
	for i := range count {
		if i%2 == 0 {
			fmt.Fprintf(&old, "setting %d = off\n", i)
			fmt.Fprintf(&next, "setting %d = on\n", i)
		} else {
			fmt.Fprintf(&old, "context %d\n", i)
			fmt.Fprintf(&next, "context %d\n", i)
		}
	}
	return old.String(), next.String()
}

// A single long hunk with sparse edits at either end exercises the same
// presentation and pointer paths as a regenerated file in Changes.
func BenchmarkCrowdedChangeIndicators(b *testing.B) {
	for _, count := range []int{200, 100000} {
		before := strings.Repeat("before\n", count) + "context\nlast old\nend\n"
		after := strings.Repeat("after\n", count) + "context\nlast new\nend\n"
		doc := wholeDocument(before, after)
		wide, narrow := ui.Rect{W: 148, H: 34}, ui.Rect{W: 52, H: 34}
		ctx := ui.LayoutContext{}
		doc.Layout(ctx, wide)
		doc.scroll.ScrollTo(count)
		buf := surface.NewCellBuffer(wide.W, wide.H)
		doc.Paint(buf, 0, 0, ui.PaintContext{})
		b.Run(fmt.Sprintf("paint/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				doc.Paint(buf, 0, 0, ui.PaintContext{})
			}
		})
		b.Run(fmt.Sprintf("press/%d", count), func(b *testing.B) {
			box, ok := doc.changeBox(count + 1)
			if !ok {
				b.Fatalf("missing last change: %d", doc.rows.Len())
			}
			y := doc.rowY(sideNew, count+1)
			b.ReportAllocs()
			for b.Loop() {
				if click(doc, box.X, y).Action == nil {
					b.Fatal("missing action")
				}
			}
		})
		b.Run(fmt.Sprintf("resize/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				doc.scroll.ScrollTo(count - 50)
				doc.Layout(ctx, narrow)
				doc.Layout(ctx, wide)
			}
		})
	}
}

func TestCompactReviewDividerPreservesTextAndDrag(t *testing.T) {
	const w, h = 106, 28
	before := lines(180, map[int]string{1: strings.Repeat("a", 46), 15: "original"})
	doc := wholeDocument(before, strings.Replace(before, "original", "after\nmore", 1))
	doc.SetReadOnly(true)
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	host := ui.NewHost(th, doc)
	host.Resize(w, h)
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	doc.scroll.ScrollTo(0)
	host.Paint(buf)
	line := doc.divider.Bounds().X
	if buf.Get(line, 2).Char != '│' || host.HitTest(line, 2) != doc.divider.ID() {
		t.Errorf("missing resize rule at %d: %+v", line, buf.Get(line, 2))
	}
	if body := doc.sourceRect(sideOld); body.W < 46 || buf.Get(body.X+45, 0).Char != 'a' {
		t.Errorf("padding clipped a 46-column line at %d columns", body.W)
	}
	if buf.Get(line, 14).Char == '│' {
		t.Error("idle rule cut through a change")
	}
	host.Handle(tea.MouseMotionMsg{X: line, Y: 14})
	host.Paint(buf)
	if c := buf.Get(line, 14); c.Char != '│' || c.FG != doc.tokens.Color(ui.ColorAccent) {
		t.Errorf("invisible drag target over the band: %+v", c)
	}
	host.Handle(tea.MouseClickMsg{X: line, Y: 14, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: line - 5, Y: 16, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: line - 5, Y: 16, Button: tea.MouseLeft})
	host.Layout()
	host.Paint(buf)
	if x := doc.divider.Bounds().X; x != line-5 || host.HitTest(x, 2) != doc.divider.ID() || buf.Get(x, 2).Char != '│' {
		t.Fatalf("resize cue and hit target did not follow drag: handle %d, target %d", x, line-5)
	}
}
