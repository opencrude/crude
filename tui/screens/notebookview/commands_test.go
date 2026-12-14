package notebookview

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// fourCells mounts a notebook of three code cells and one markdown cell
// on a running fake kernel.
func fourCells(t *testing.T) (*harness, *fakeKernels) {
	t.Helper()
	hs := newHarness(t, 80, 30)
	fake := newFakeKernels()
	fake.kernels = append(fake.kernels, kernelruntime.Info{ID: "k1", Notebook: hs.path,
		Spec: "python3", DisplayName: "Python 3", Language: "python", Generation: 1, State: kernelruntime.KernelIdle})
	hs.s.SetKernels(fake)
	hs.open(notebook(
		testCell{typ: "code", source: "a = 1", id: "c0"},
		testCell{typ: "markdown", source: "# Notes", id: "m1"},
		testCell{typ: "code", source: "b = 2", id: "c2"},
		testCell{typ: "code", source: "print(a + b)", id: "c3", count: 3, outputs: []map[string]any{
			{"output_type": "stream", "name": "stdout", "text": "3\n"}}},
	))
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	return hs, fake
}

// executedCells waits for n ExecuteCell calls and gives their cell ids.
func executedCells(hs *harness, fake *fakeKernels, n int) []string {
	hs.t.Helper()
	hs.pump(func() bool {
		executes, _, _, _ := fake.snapshot()
		return len(executes) >= n
	})
	executes, _, _, _ := fake.snapshot()
	var ids []string
	for _, e := range executes {
		ids = append(ids, e.CellID)
	}
	return ids
}

func command(hs *harness, id string) {
	hs.t.Helper()
	hs.s.HandleAction(hostContext(), ui.Action{ID: chooseCommandAction, Payload: ui.ListItem{ID: id}})
	hs.layout()
}

func TestRunAboveExcludesTheSelectedCell(t *testing.T) {
	hs, fake := fourCells(t)
	hs.key("j", "j") // c2
	command(hs, cmdRunAbove)
	if got := executedCells(hs, fake, 1); !slices.Equal(got, []string{"c0"}) {
		t.Fatalf("ran %q", got)
	}
	hs.key("g", "g")
	command(hs, cmdRunAbove)
	if hs.s.message != "No cell is above the selected cell." {
		t.Fatalf("message = %q", hs.s.message)
	}
}

func TestRunBelowIncludesTheSelectedCell(t *testing.T) {
	hs, fake := fourCells(t)
	hs.key("j") // markdown cell m1
	command(hs, cmdRunBelow)
	if got := executedCells(hs, fake, 2); !slices.Equal(got, []string{"c2", "c3"}) {
		t.Fatalf("ran %q", got)
	}
}

func TestRestartAndRunAllAsksFirst(t *testing.T) {
	hs, fake := fourCells(t)
	command(hs, cmdRestartRunAll)
	if !hs.s.confirm || !containsRow(hs.paint(), "Restart the kernel and run all cells?") {
		t.Fatalf("Restart and run all does not ask first:\n%s", joinRows(hs.paint()))
	}
	hs.key("esc")
	if hs.s.confirm || hs.s.confirmRunAll {
		t.Fatal("Esc did not cancel")
	}
	command(hs, cmdRestartRunAll)
	hs.key("enter")
	got := executedCells(hs, fake, 3)
	if !slices.Equal(got, []string{"c0", "c2", "c3"}) {
		t.Fatalf("ran %q", got)
	}
	_, _, controls, _ := fake.snapshot()
	if !slices.Equal(controls, []string{"restart k1"}) {
		t.Fatalf("controls = %q", controls)
	}
	// A plain restart afterwards runs nothing.
	hs.key("0", "0", "enter")
	hs.pump(func() bool {
		_, _, controls, _ := fake.snapshot()
		return len(controls) == 2 && !hs.s.runAfterRestart
	})
	hs.drain(50 * time.Millisecond)
	if executes, _, _, _ := fake.snapshot(); len(executes) != 3 {
		t.Fatalf("a plain restart ran cells: %d", len(executes))
	}
}

func TestClearAllOutputsCommand(t *testing.T) {
	hs, _ := fourCells(t)
	command(hs, cmdClearAll)
	nb := hs.doc()
	if len(nb.Cells[3].Outputs) != 0 || nb.Cells[3].ExecutionCount != nil {
		t.Fatal("the outputs are not cleared")
	}
}

func TestLineNumbers(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "x = 1\ny = 2\nz = 3"}, testCell{typ: "markdown", source: "text"}))
	if containsRow(hs.paint(), "1 x = 1") {
		t.Fatal("line numbers show before L")
	}
	hs.key("l")
	rows := hs.paint()
	for _, want := range []string{"1 x = 1", "2 y = 2", "3 z = 3"} {
		if !containsRow(rows, want) {
			t.Fatalf("no %q:\n%s", want, joinRows(rows))
		}
	}
	if containsRow(rows, "1 text") {
		t.Fatal("a markdown cell has line numbers")
	}
	// The editor keeps the numbers.
	hs.key("enter")
	rows = hs.paint()
	if !containsRow(rows, "2 y = 2") {
		t.Fatalf("the editor has no line numbers:\n%s", joinRows(rows))
	}
	hs.key("esc", "l")
	if containsRow(hs.paint(), "1 x = 1") {
		t.Fatal("L did not hide the line numbers")
	}
}

func TestHideCellInput(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "secret = 1\nmore = 2", count: 1, outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "visible\n"}}}))
	hs.key("H")
	rows := hs.paint()
	if containsRow(rows, "secret = 1") || !containsRow(rows, "The input is hidden (2 lines). Press Shift+H to show it.") {
		t.Fatalf("the input is not hidden:\n%s", joinRows(rows))
	}
	if !containsRow(rows, "visible") {
		t.Fatal("hiding the input hid the outputs")
	}
	// Editing shows the source again.
	hs.key("enter")
	if !containsRow(hs.paint(), "secret = 1") {
		t.Fatal("the editor does not show the source")
	}
	hs.key("esc")
	if containsRow(hs.paint(), "secret = 1") {
		t.Fatal("the input did not hide again after edit")
	}
	hs.key("H")
	if !containsRow(hs.paint(), "secret = 1") {
		t.Fatal("Shift+H did not show the input")
	}
}

func TestCommandsListOpensAndCloses(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	hs.key("p")
	if !hs.s.commandsOpen {
		t.Fatal("P did not open the commands")
	}
	rows := joinRows(hs.paint())
	for _, want := range []string{"Run all cells above", "Run selected and all below", "Restart kernel and run all",
		"Clear all outputs", "Show line numbers", "Hide cell input"} {
		if !strings.Contains(rows, want) {
			t.Fatalf("no %q:\n%s", want, rows)
		}
	}
	hs.key("esc")
	if hs.s.commandsOpen {
		t.Fatal("Esc did not close the commands")
	}
	hs.s.HandleAction(hostContext(), uiAction(commandsAction))
	if !hs.s.commandsOpen {
		t.Fatal("the toolbar action did not open the commands")
	}
	command(hs, cmdToggleLineNumbers)
	if hs.s.commandsOpen || !hs.s.lineNumbers {
		t.Fatal("choosing a command did not run it and close the list")
	}
}

func TestNotebookPopupUsesVisibleOwner(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {32, 10}} {
		hs := newHarness(t, size[0], size[1])
		hs.open(threeCells())
		hs.key("p")
		box := hs.s.popup.Bounds()
		if box.Empty() || box.X < 0 || box.X+box.W > hs.w || box.Y+box.H > hs.h || !containsRow(hs.paint(), "Notebook commands") {
			t.Fatalf("menu out of bounds: %+v\n%s", box, joinRows(hs.paint()))
		}
		close := hs.s.popup.CloseBounds()
		hs.host.Handle(tea.MouseClickMsg{X: box.X + close.X + 1, Y: box.Y, Button: tea.MouseLeft})
		hs.layout()
		if hs.s.commandsOpen || hs.host.Focused() != hs.s.ID() || hs.s.Mode() != "command" {
			t.Fatal("close did not return to cells")
		}
	}
}

func TestNotebookPopupAddsMarkdownOnPhone(t *testing.T) {
	hs := newHarness(t, 32, 12)
	hs.open(threeCells())
	hs.key("p", "end", "enter")
	if hs.s.Mode() != "edit" || hs.host.Focused() != hs.s.Editor().ID() {
		t.Fatal("Add Markdown did not focus the new cell")
	}
	hs.typeText("new note")
	if got := sources(hs.doc()); len(got) != 4 || got[1] != "markdown:new note" {
		t.Fatal(got)
	}
}
