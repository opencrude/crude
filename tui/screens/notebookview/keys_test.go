package notebookview

import (
	"slices"
	"strings"
	"testing"
)

func threeCells() string {
	return notebook(
		testCell{typ: "code", source: "a = 1"},
		testCell{typ: "markdown", source: "# Title"},
		testCell{typ: "code", source: "print(a)"},
	)
}

func TestEnterEditsAndEscReturnsToCommandMode(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	if hs.s.Mode() != "command" {
		t.Fatalf("mode = %s", hs.s.Mode())
	}
	hs.key("enter")
	if hs.s.Mode() != "edit" || hs.host.Focused() != hs.s.Editor().ID() {
		t.Fatalf("mode = %s, focus = %s", hs.s.Mode(), hs.host.Focused())
	}
	hs.key("end")
	hs.typeText("0")
	if got := sources(hs.doc())[0]; got != "code:a = 10" {
		t.Fatalf("edited source = %q", got)
	}
	hs.key("esc")
	if hs.s.Mode() != "command" || hs.host.Focused() != hs.s.ID() {
		t.Fatalf("after Esc: mode = %s, focus = %s", hs.s.Mode(), hs.host.Focused())
	}
	// Esc in command mode is the shell's: the screen does not take it.
	if r := hs.host.Handle(keyMsg("esc")); r.Handled {
		t.Fatal("command mode took Esc")
	}
}

func TestInsertDeleteUndoAndMove(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	hs.key("b")
	got := sources(hs.doc())
	want := []string{"code:a = 1", "code:", "markdown:# Title", "code:print(a)"}
	if !slices.Equal(got, want) {
		t.Fatalf("after b: %q", got)
	}
	hs.key("a")
	if got := sources(hs.doc()); len(got) != 5 || got[1] != "code:" || got[2] != "code:" {
		t.Fatalf("after a: %q", got)
	}
	hs.key("d", "d", "d", "d")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "markdown:# Title", "code:print(a)"}) {
		t.Fatalf("after d d d d: %q", got)
	}
	// One d then another key deletes nothing.
	hs.key("d", "j")
	if got := sources(hs.doc()); len(got) != 3 {
		t.Fatalf("d j deleted a cell: %q", got)
	}
	hs.key("k", "d", "d")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "code:print(a)"}) {
		t.Fatalf("after deleting the Markdown cell: %q", got)
	}
	hs.key("z")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "markdown:# Title", "code:print(a)"}) {
		t.Fatalf("after z: %q", got)
	}
	if hs.s.SelectedCell() != hs.s.nb.Cells[1].Key() {
		t.Fatal("z did not select the restored cell")
	}
	hs.key("J")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "code:print(a)", "markdown:# Title"}) {
		t.Fatalf("after J: %q", got)
	}
	hs.key("shift+up", "shift+up")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"markdown:# Title", "code:a = 1", "code:print(a)"}) {
		t.Fatalf("after Shift+Up twice: %q", got)
	}
}

func TestMergeSplitAndTypeChange(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	hs.key("M")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1\n# Title", "code:print(a)"}) {
		t.Fatalf("after M: %q", got)
	}
	// Split at the caret, after "a = 1".
	hs.key("enter", "right", "right", "right", "right", "right", "ctrl+shift+-")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "code:# Title", "code:print(a)"}) {
		t.Fatalf("after the split: %q", got)
	}
	if hs.s.Mode() != "edit" || hs.s.editKey != hs.s.nb.Cells[1].Key() {
		t.Fatal("the split does not edit the second half")
	}
	hs.key("esc", "m")
	if got := sources(hs.doc())[1]; got != "markdown:# Title" {
		t.Fatalf("after m: %q", got)
	}
	hs.key("r")
	if got := sources(hs.doc())[1]; got != "raw:# Title" {
		t.Fatalf("after r: %q", got)
	}
	hs.key("y")
	if got := sources(hs.doc())[1]; got != "code:# Title" {
		t.Fatalf("after y: %q", got)
	}
}

func TestCutCopyPaste(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(
		testCell{typ: "code", source: "x = 2", count: 3, outputs: []map[string]any{
			{"output_type": "stream", "name": "stdout", "text": "hello\n"}}},
		testCell{typ: "code", source: "y"},
	))
	hs.key("c", "j", "v")
	nb := hs.doc()
	if got := sources(nb); !slices.Equal(got, []string{"code:x = 2", "code:y", "code:x = 2"}) {
		t.Fatalf("after c j v: %q", got)
	}
	pasted := nb.Cells[2]
	if len(pasted.Outputs) != 1 || pasted.Outputs[0].Text != "hello\n" || pasted.ExecutionCount == nil || *pasted.ExecutionCount != 3 {
		t.Fatalf("the pasted cell lost its outputs: %+v", pasted.Outputs)
	}
	if pasted.Key() == nb.Cells[0].Key() {
		t.Fatal("the pasted cell has the same id")
	}
	hs.key("x")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:x = 2", "code:y"}) {
		t.Fatalf("after x: %q", got)
	}
	hs.key("V")
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:x = 2", "code:x = 2", "code:y"}) {
		t.Fatalf("after Shift+V: %q", got)
	}
}

func TestOutputsToggleAndClear(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "print(1)", count: 1, outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "1\n"}}}))
	if !containsRow(hs.paint(), "1") {
		t.Fatal("the output is not shown")
	}
	hs.key("o")
	if !containsRow(hs.paint(), "1 output is hidden. Press O to show it.") {
		t.Fatalf("hidden outputs are not counted:\n%s", joinRows(hs.paint()))
	}
	hs.key("o", "O")
	nb := hs.doc()
	if len(nb.Cells[0].Outputs) != 0 || nb.Cells[0].ExecutionCount != nil {
		t.Fatal("Shift+O did not clear the outputs")
	}
}

func TestRunWithoutServiceSaysSo(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	hs.key("shift+enter")
	if hs.s.message != "Cells cannot run here: no kernel service is available." {
		t.Fatalf("message = %q", hs.s.message)
	}
	if hs.s.SelectedCell() != hs.s.nb.Cells[1].Key() {
		t.Fatal("Shift+Enter did not select the next cell")
	}
	if hs.s.Status() != "No kernel service" {
		t.Fatalf("status = %q", hs.s.Status())
	}
}

func TestShiftEnterOnLastCellAddsACodeCell(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	hs.key("G", "shift+enter")
	if got := sources(hs.doc()); len(got) != 4 || got[3] != "code:" {
		t.Fatalf("cells = %q", got)
	}
	if hs.s.SelectedCell() != hs.s.nb.Cells[3].Key() {
		t.Fatal("the new cell is not selected")
	}
}

func containsRow(rows []string, text string) bool {
	for _, row := range rows {
		if strings.Contains(row, text) {
			return true
		}
	}
	return false
}

func joinRows(rows []string) string { return strings.Join(rows, "\n") }
