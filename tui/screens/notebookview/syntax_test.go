package notebookview

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
)

func TestNotebookSyntaxSurvivesEditing(t *testing.T) {
	for _, language := range []string{"python", "R", "C", "C++", "Julia", "javascript", "rust"} {
		t.Run(language, func(t *testing.T) {
			hs := newHarness(t, 50, 22)
			hs.open(strings.ReplaceAll(notebook(testCell{typ: "code", source: `value = "example"`}), `"python"`, `"`+language+`"`))
			if !strings.EqualFold(hs.s.sources["c0"].doc.LanguageName(), language) {
				t.Errorf("lexer %q for %s", hs.s.sources["c0"].doc.LanguageName(), language)
			}
			colors := func() (cell.Color, cell.Color) {
				doc := hs.s.sources["c0"].doc
				if done := doc.SyntaxDone(); done != nil {
					<-done
				}
				buf := surface.NewCellBuffer(hs.w, hs.h)
				hs.host.Paint(buf)
				for y := range buf.Height() {
					for x := 0; x < buf.Width()-16; x++ {
						if buf.Get(x, y).Char == 'v' && buf.Get(x+1, y).Char == 'a' && buf.Get(x+10, y).Char == 'x' {
							return buf.Get(x+2, y).FG, buf.Get(x+10, y).FG
						}
					}
				}
				t.Fatalf("source missing: %q", bufferRows(buf))
				panic("unreachable")
			}
			a, b := colors()
			if a == b {
				t.Fatal("no syntax in command mode")
			}
			hs.key("enter", "end")
			check := func() {
				if x, y := colors(); x != a || y != b {
					t.Fatalf("active ink %v/%v, want %v/%v", x, y, a, b)
				}
			}
			check()
			hs.typeText(" ")
			check()
			hs.key("home")
			check()
			hs.key("esc")
			check()
		})
	}
}

func TestNotebookSyntaxUsesDocumentActionsAndUndo(t *testing.T) {
	hs := newHarness(t, 50, 22)
	hs.open(notebook(testCell{typ: "code", source: "first\nsecond"}, testCell{typ: "code", source: "last"}))
	hs.key("enter", "alt+down")
	if got := hs.doc().Cells[0].Source(); got != "second\nfirst" {
		t.Fatalf("Move lines down: %q", got)
	}
	hs.key("ctrl+z")
	if got := hs.doc().Cells[0].Source(); got != "first\nsecond" {
		t.Fatalf("Undo: %q", got)
	}
	old := hs.s.editor
	hs.key("esc", "j", "enter")
	old.PasteText("obsolete")
	if old.PasteActive() || hs.s.editor.doc.Value() != "last" || hs.doc().Cells[0].Source() != "first\nsecond" {
		t.Fatal("paste crossed cell ownership")
	}
}
