package gitdiff

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/surface"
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
		after = append(after, read(document.newPane.X+1, y))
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
// ended, and only the middle goes straight down.
func TestBandEdgeIsConnected(t *testing.T) {
	for _, width := range []int{1, 5, joinWidth, 11} {
		for from := -3; from <= 3; from++ {
			for to := -20; to <= 20; to++ {
				path, jump := edgePath(from, to, width)
				at := from
				for col := range width {
					if col == width/2 {
						at += jump
					}
					if path.from[col] != at {
						t.Fatalf("%d to %d in %d columns: column %d starts at %d, not at %d", from, to, width, col, path.from[col], at)
					}
					if step := path.to[col] - at; step < -1 || step > 1 {
						t.Fatalf("%d to %d in %d columns: column %d goes %d rows", from, to, width, col, step)
					}
					at = path.to[col]
				}
				if at != to {
					t.Fatalf("%d to %d in %d columns ends at %d", from, to, width, at)
				}
			}
		}
	}
}
