package editor

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

func BenchmarkBlamePaint(b *testing.B) {
	for _, n := range []int{200, 20000} {
		for _, shown := range []bool{false, true} {
			b.Run(fmt.Sprintf("%d/enabled=%t", n, shown), func(b *testing.B) {
				text := strings.Repeat("func openDocument(path string) error { return nil }\n", n)
				ed := newInlayTestEditor(b, text)
				lines := make([]GitBlameLine, n)
				for i := range lines {
					lines[i] = GitBlameLine{Line: i + 1, Hash: fmt.Sprint(i / 3), Author: "Kai Smith", When: time.Unix(1600000000+int64(i/3)*18000, 0)}
				}
				ed.SetGitAnnotation(ed.Revision(), text, nil, lines, false)
				ed.SetBlameShown(shown)
				surf := surface.NewSurface("ed", 120, 40, cell.TransparentBlank())
				ed.Render(surf, ui.PaintContext{})
				settleRows(b, ed)
				ed.SetCursorPosition(n/2, 0)
				ed.ScrollToCursor()
				ed.Render(surf, ui.PaintContext{})
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					ed.Render(surf, ui.PaintContext{})
				}
			})
		}
	}
}

func TestBlameLaneTracksSourceAndHover(t *testing.T) {
	text := "alpha\nbeta\ngamma\ndelta\n"
	ed := newInlayTestEditor(t, text)
	old := GitBlameLine{Line: 1, Hash: "abc123", Author: "Kai", Email: "kai@example.test", ShortHash: "abc", Subject: "Make the first change", When: time.Now().AddDate(-3, 0, -10)}
	next := old
	next.Line = 2
	last := old
	last.Line = 4
	ed.SetGitAnnotation(ed.Revision(), text, nil, []GitBlameLine{old, next, {Line: 3, Hash: "def456", Author: "Alex", When: time.Now().AddDate(0, 0, -12), Recency: 1}, last}, false)
	peer := ed.NewLinkedView()
	defer peer.Close()
	draw := func(w int) *surface.CellBuffer {
		surf := surface.NewSurface("ed", w, 10, cell.TransparentBlank())
		ed.Render(surf, ui.PaintContext{})
		return surf.Buffer()
	}
	draw(120)
	base := ed.GutterWidth()
	ed.SetBlameShown(true)
	ed.SetSelection(0, 1, 0, 3)
	buf := draw(120)
	start := ed.GutterWidth()
	if peer.BlameShown() || start != base+blameLane || laneText(buf, blameLane, 0) != " Kai          3y " || laneText(buf, blameLane, 1) != strings.Repeat(" ", blameLane) || laneText(buf, blameLane, 2) != " Alex        12d " || buf.Get(0, 0).BG != buf.Get(0, 1).BG || buf.Get(0, 2).BG == buf.Get(0, 1).BG {
		t.Fatal("wrong view, label, block or age color")
	}
	if pos, ok := ed.PositionAt(start, 1); !ok || pos.Line != 1 || pos.Col != 0 || buf.Get(start, 1).Char != 'b' {
		t.Fatalf("first text cell: %+v %v", pos, ok)
	}
	normal, selected := buf.Get(start, 1).BG, buf.Get(start+1, 0).BG
	ed.HandleEvent(tea.MouseMotionMsg{X: 4, Y: 1})
	b, anchor := ed.BlameHover()
	if b.Hash != old.Hash || anchor.Y != 1 || !strings.Contains(b.Tooltip(), old.Email) || !strings.Contains(b.Tooltip(), old.Subject) {
		t.Fatalf("wrong tooltip: %q %+v", b.Tooltip(), anchor)
	}
	buf = draw(120)
	if buf.Get(start, 1).BG == normal || buf.Get(start, 3).BG == normal || buf.Get(start, 2).BG != normal || buf.Get(start+1, 0).BG != selected {
		t.Fatal("commit highlight or selection")
	}
	cmd := ed.HandleEvent(tea.MouseClickMsg{X: 4, Y: 1, Button: tea.MouseLeft})
	if cmd == nil || cmd().(BlameClick).Hash != old.Hash || !ed.HasSelection() {
		t.Fatal("click changed selection or opened wrong commit")
	}
	if buf = draw(80); ed.GutterWidth() != base+blameAgeLane || laneText(buf, blameAgeLane, 0) != "   3y " {
		t.Fatalf("age-only lane: %q", laneText(buf, blameAgeLane, 0))
	}
	draw(minBlameView - 1)
	if ed.GutterWidth() != base || !ed.BlameShown() {
		t.Fatal("narrow width did not preserve the view preference")
	}
	draw(120)
	ed.ClearSelection()
	ed.SetCursorPosition(0, 0)
	ed.HandleEvent(tea.KeyPressMsg{Code: tea.KeyEnter})
	draw(120)
	if hit, ok := ed.BlameAtPoint(1, 0); !ok || hit.Hash != "" {
		t.Fatal("new line inherits a commit")
	}
	if hit, ok := ed.BlameAtPoint(1, 3); !ok || hit.Hash != "def456" {
		t.Fatalf("live edit shifted blame: %+v", hit)
	}
}

func laneText(buf *surface.CellBuffer, width, y int) string {
	var text strings.Builder
	for x := range width {
		if ch := buf.Get(x, y).Char; ch != 0 {
			text.WriteRune(ch)
		} else {
			text.WriteByte(' ')
		}
	}
	return text.String()
}

// The first name stands for a long one, never without the age.
func TestBlameLaneShortensNames(t *testing.T) {
	text := "alpha\nbeta\n"
	ed := newInlayTestEditor(t, text)
	ed.SetGitAnnotation(ed.Revision(), text, nil, []GitBlameLine{
		{Line: 1, Hash: "a", Author: "Oluwaseun Afolabi-Adebayo", When: time.Now().AddDate(0, -11, -3)},
		{Line: 2, Hash: "b", Author: "李小龍李小龍李小龍", When: time.Now().Add(-30 * time.Second)},
	}, false)
	ed.SetBlameShown(true)
	surf := surface.NewSurface("ed", 120, 6, cell.TransparentBlank())
	ed.Render(surf, ui.PaintContext{})
	if got := laneText(surf.Buffer(), blameLane, 0); got != " Oluwaseun  11mo " {
		t.Fatalf("lane = %q", got)
	}
	if got := laneText(surf.Buffer(), blameLane, 1); !strings.HasSuffix(got, "now ") || !strings.HasPrefix(got, " 李") {
		t.Fatalf("lane = %q", got)
	}
}

func TestBlameLaneWrappedHit(t *testing.T) {
	text := strings.Repeat("a", 150) + "\nשלום\n"
	ed := newInlayTestEditor(t, text)
	ed.SetPresentation(wrapSettings(4))
	ed.SetGitAnnotation(ed.Revision(), text, nil, []GitBlameLine{{Line: 1, Hash: "abc"}, {Line: 2, Hash: "def"}}, false)
	ed.SetBlameShown(true)
	surf := surface.NewSurface("ed", 100, 12, cell.TransparentBlank())
	ed.Render(surf, ui.PaintContext{})
	settleRows(t, ed)
	ed.Render(surf, ui.PaintContext{})
	if b, ok := ed.BlameAtPoint(3, 1); !ok || b.Hash != "abc" {
		t.Fatalf("continuation hit: %+v", b)
	}
	x, y, ok := ed.PositionScreenPosition(Position{Line: 1, Col: 2}, 0, 0)
	if !ok {
		t.Fatal("second line missing")
	}
	if b, ok := ed.BlameAtPoint(3, y); !ok || b.Hash != "def" {
		t.Fatalf("RTL line hit: %+v", b)
	}
	if p, ok := ed.PositionAt(x, y); !ok || p.Line != 1 || p.Col != 2 {
		t.Fatalf("RTL source hit: %+v", p)
	}
}

func TestBlameFoldAndLineSelectionUseProjectedGutter(t *testing.T) {
	ed := loadEditorText(t, "fold.go", foldFixture)
	var lines []GitBlameLine
	for i := range ed.LineCount() {
		lines = append(lines, GitBlameLine{Line: i + 1, Hash: fmt.Sprint(i + 1)})
	}
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, lines, false)
	ed.SetLineNumbers(true)
	ed.SetBlameShown(true)
	paintEditor(ed, 120, 14)
	g := ed.gutterGeometry()
	ed.HandleEvent(tea.MouseClickMsg{X: g.foldX, Y: 1, Button: tea.MouseLeft})
	paintEditor(ed, 120, 14)
	if hit, ok := ed.BlameAtPoint(1, 2); !ok || hit.Hash != "6" {
		t.Fatalf("hidden lines displaced blame: %+v", hit)
	}
	ed.HandleEvent(tea.MouseClickMsg{X: g.numberX, Y: 2, Button: tea.MouseLeft})
	first, _, _, _ := ed.SelectionRange()
	if !ed.HasSelection() || first != 5 {
		t.Fatal("shifted line number did not select the visible source line")
	}
}
