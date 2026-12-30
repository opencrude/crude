package ui

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// The palette is one surface: the query and the rows start on one column, the lines join the border, and the selected row fills the width
// between the borders.
func TestQueryListWindowAlignsItsRows(t *testing.T) {
	th := theme.DefaultDark()
	th.Lines = true // the border belongs to the themes with lines
	th.Tree.Config.UseNerdFont = new(false)
	cw := BuildCommandPaletteFrame(th, CommandPaletteSpec{Title: "Commands", Width: 50, Height: 9, Items: []ListItem{
		{Header: true, Label: "File"}, {ID: "open", Label: "Open", Detail: "Ctrl+O"}, {Separator: true}, {ID: "save", Label: "Save"},
	}, Selected: 1})
	w, h := cw.Measure(50, 9)
	surf := surface.NewSurface("palette", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	rows := strings.Split(plainAll(surf), "\n")
	column := func(row int, text string) int {
		at := strings.Index(rows[row], text)
		if at < 0 {
			t.Fatalf("no %q in row %d:\n%s", text, row, strings.Join(rows, "\n"))
		}
		return len([]rune(rows[row][:at]))
	}
	want := 1 + WindowInset
	for row, text := range map[int]string{1: "Search", 3: "File", 4: "Open", 6: "Save"} {
		if got := column(row, text); got != want {
			t.Fatalf("%q starts at column %d, want %d:\n%s", text, got, want, strings.Join(rows, "\n"))
		}
	}
	for _, row := range []int{2, 5} {
		if line := rows[row]; !strings.HasPrefix(line, "├─") || !strings.HasSuffix(strings.TrimSpace(line), "─┤") {
			t.Fatalf("row %d does not join the border: %q", row, line)
		}
	}
	buf := surf.Buffer()
	fill := buf.Get(w/2, 4).BG
	if fill.Equal(buf.Get(w/2, 6).BG) || !buf.Get(1, 4).BG.Equal(fill) || !buf.Get(w-2, 4).BG.Equal(fill) {
		t.Fatal("the selected row does not fill the window")
	}
	if !buf.Get(want, 1).BG.Equal(buf.Get(want, 6).BG) {
		t.Fatal("the query has a fill of its own")
	}
}

type notedContent struct {
	*Label
	note string
}

func (c notedContent) WindowNote() (string, SemanticColor) { return c.note, ColorMuted }

// The note stands after the title, and a narrow window shortens the title
// first: the count is what changes.
func TestWindowNoteStandsBesideTheTitle(t *testing.T) {
	th := theme.DefaultDark()
	paint := func(width int) string {
		frame := NewWindowFrame("noted", FrameWindow, NewTokenSet(th))
		frame.SetTitle("Replace in Files")
		frame.SetContent(notedContent{NewLabel("noted/text", "", th), "121 in 4 files"})
		cw := NewComponentWidget(th, frame, width, 4)
		surf := surface.NewSurface("noted", width, 4, cell.TransparentBlank())
		cw.Render(surf, &wm.RenderContext{Theme: th})
		return strings.Split(plainAll(surf), "\n")[0]
	}
	if row := paint(60); !strings.Contains(row, "Replace in Files  121 in 4 files ") {
		t.Fatalf("wide: %q", row)
	}
	if row := paint(34); !strings.Contains(row, "121 in 4 files") || !strings.Contains(row, "Repl") {
		t.Fatalf("narrow: %q", row)
	}
}

// Without lines a thin line on the rim shows where a window ends. The frame of
// the shell has the fill of a window, so the fill alone does not.
func TestWindowWithoutLinesHasAThinEdge(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	cw := BuildCommandPaletteFrame(th, CommandPaletteSpec{Title: "Commands", Width: 50, Height: 9, Items: []ListItem{{ID: "open", Label: "Open"}, {ID: "save", Label: "Save"}}})
	w, h := cw.Measure(50, 9)
	surf := surface.NewSurface("palette", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	tokens := NewTokenSet(th)
	buf, fill := surf.Buffer(), tokens.Color(ColorPopupBg)
	check := func(x, y int, want rune) {
		t.Helper()
		c := buf.Get(x, y)
		if c.Char != want || !c.BG.Equal(fill) {
			t.Errorf("edge cell %d,%d is %q on %v, want %q on %v", x, y, c.Char, c.BG, want, fill)
		}
		for _, behind := range []SemanticColor{ColorBg, ColorFrameBg, ColorPopupBg} {
			if ratio := cell.ContrastRatio(c.FG, tokens.Color(behind)); ratio < 1.15 {
				t.Errorf("the edge at %d,%d does not show on %v: %.2f", x, y, behind, ratio)
			}
		}
	}
	for y := range h {
		check(0, y, edgeLeft)
		check(w-1, y, edgeRight)
	}
	for x := 1; x < w-1; x++ {
		check(x, 0, WindowEdgeTop)
		check(x, h-1, edgeBottom)
	}
}
