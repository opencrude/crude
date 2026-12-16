package editor

import (
	"testing"
)

func TestLiveCaretOffsets(t *testing.T) {
	e := loadEditorText(t, "note.md", "# Title\n\nsome é text\n")
	src := e.SourceBytes()
	if string(src) != "# Title\n\nsome é text\n" {
		t.Fatalf("source = %q", src)
	}
	e.PlaceCaret(14, false)
	if a, c := e.CaretOffsets(); a != 14 || c != 14 {
		t.Fatalf("caret = %d %d", a, c)
	}
	// An offset inside é snaps to its start.
	e.PlaceCaret(15, false)
	if _, c := e.CaretOffsets(); c != 14 {
		t.Fatalf("snap = %d", c)
	}
	e.SelectOffsets(9, 13)
	if a, c := e.CaretOffsets(); a != 9 || c != 13 || e.SelectedText() != "some" {
		t.Fatalf("select = %d %d %q", a, c, e.SelectedText())
	}
	if err := e.ReplaceSource(9, 13, "many", 13); err != nil {
		t.Fatal(err)
	}
	if e.Value() != "# Title\n\nmany é text\n" || e.HasSelection() {
		t.Fatalf("after replace %q", e.Value())
	}
	// The old slice did not change.
	if string(src) != "# Title\n\nsome é text\n" {
		t.Fatalf("old source changed: %q", src)
	}
	e.Undo()
	if e.Value() != "# Title\n\nsome é text\n" {
		t.Fatalf("undo %q", e.Value())
	}
	e.Redo()
	if a, c := e.CaretOffsets(); a != 13 || c != 13 || e.SelectedText() != "" {
		t.Fatalf("redo restored a different insertion point: %d..%d", a, c)
	}
}
