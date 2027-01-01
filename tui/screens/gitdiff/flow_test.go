package gitdiff

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func iconDocument(area gitrepo.ChangeArea, before, after string) *Document {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	document := New("doc", ui.NewTokenSet(th))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{comparisonItem("a.txt", before, after, area)}))
	return document
}

// Two changes near each other share a hunk. Each one has its own check box,
// which says whether it is staged and acts on its own lines only.
func TestChangeBoxStagesItsOwnLines(t *testing.T) {
	before := lines(20, nil)
	after := strings.Replace(lines(20, map[int]string{5: "five"}), "line 9\n", "line 9\nnew one\nnew two\n", 1)
	want := []gitrepo.HunkRange{{OldStart: 4, OldEnd: 5, NewStart: 4, NewEnd: 5}, {OldStart: 9, OldEnd: 9, NewStart: 9, NewEnd: 11}}
	for _, area := range []gitrepo.ChangeArea{gitrepo.AreaWorking, gitrepo.AreaStaged} {
		for _, mode := range []Presentation{Unified, Split} {
			document := iconDocument(area, before, after)
			document.SetPresentation(mode)
			text := paint(document, 140, 40)
			if strings.Contains(text, "tage hunk") {
				t.Errorf("%v %v: the hunk has words and boxes:\n%s", area, mode, text)
			}
			var got []gitrepo.HunkRange
			for index := range document.rows.Len() {
				box, ok := document.changeBox(index)
				if !ok {
					continue
				}
				if box.Checked != (area == gitrepo.AreaStaged) {
					t.Errorf("%v %v: checked = %t", area, mode, box.Checked)
				}
				result := click(document, box.X, index-document.scroll.Offset())
				if result.Action == nil || result.Action.ID != ActionFile {
					t.Fatalf("%v %v: the box did not act: %+v", area, mode, result)
				}
				intent := result.Action.Payload.(FileIntent)
				op := OpStageHunk
				if area == gitrepo.AreaStaged {
					op = OpUnstageHunk
				}
				if intent.Op != op || !intent.SelectedLines {
					t.Errorf("%v %v: intent = %+v", area, mode, intent)
				}
				got = append(got, intent.Hunk)
			}
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Errorf("%v %v: ranges = %+v, want %+v", area, mode, got, want)
			}
		}
	}
	document := iconDocument(gitrepo.AreaWorking, before, after)
	document.SetReadOnly(true)
	paint(document, 140, 40)
	for index := range document.rows.Len() {
		if _, ok := document.changeBox(index); ok {
			t.Fatal("a read-only comparison has a check box")
		}
	}
}

// The fill of an edited line crosses the middle of a split comparison. A thin
// line shows where added lines belong on the side that has none, and the color
// grows from it over the numbers that are not there.
func TestSplitChangeCrossesTheMiddle(t *testing.T) {
	const width, height = 140, 20
	document := iconDocument(gitrepo.AreaWorking, "one\ntwo\nthree\nfour\n", "one\nTWO\nthree\nadded\nfour\n")
	document.SetReadOnly(true)
	document.SetPresentation(Split)
	host := ui.NewHost(theme.DefaultDark(), document)
	host.Resize(width, height)
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	middle := document.oldPane.X + document.oldPane.W
	base := document.tokens.Color(document.surface)
	edited, added := 0, 0
	for index := range document.rows.Len() {
		r := document.rows.At(index)
		if r.kind != rowLine || r.lk == lineContext {
			continue
		}
		y := document.body.Y + index
		cell := buf.Get(middle, y)
		left, right := buf.Get(middle-1, y), buf.Get(middle+1, y)
		text := buf.Get(document.oldPane.X, y)
		if r.old == 0 {
			added++
			if text.Char != '▔' || text.BG != base || left.BG != right.BG || cell.BG != right.BG || cell.BG == base {
				t.Errorf("added line: text %q, left %+v, middle %+v, right %+v", text.Char, left, cell, right)
			}
			continue
		}
		edited++
		if cell.Char != '▌' || cell.FG != left.BG || cell.BG != right.BG || left.BG == base || right.BG == base {
			t.Errorf("edited line: %+v between %+v and %+v", cell, left, right)
		}
	}
	if edited != 1 || added != 1 {
		t.Fatalf("%d edited and %d added rows", edited, added)
	}
}
