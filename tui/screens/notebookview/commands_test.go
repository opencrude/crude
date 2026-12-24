package notebookview

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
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

// menuItem finds a command in the menu of the notebook and its submenus.
func menuItem(menu *ui.ContextMenuState, id string) *ui.ContextMenuItem {
	for _, section := range menu.Sections {
		for i := range section.Items {
			item := &section.Items[i]
			if item.ID == "notebook/"+id {
				return item
			}
			if item.Submenu != nil {
				if found := menuItem(item.Submenu, id); found != nil {
					return found
				}
			}
		}
	}
	return nil
}

// run is what the shell does with a command that the menu gives it.
func (hs *harness) run(command tea.Msg) {
	hs.host.Deliver(hs.s.ID(), command)
	hs.echo()
	hs.layout()
}

// choose runs a command of the menu that P opens.
func (hs *harness) choose(id string) {
	hs.t.Helper()
	item := menuItem(hs.s.Menu(hs.run), id)
	if item == nil || item.Disabled {
		hs.t.Fatalf("the menu does not offer %q", id)
	}
	item.Action()
}

func TestRunAboveExcludesTheSelectedCell(t *testing.T) {
	hs, fake := fourCells(t)
	hs.key("j", "j") // c2
	hs.choose(cmdRunAbove)
	if got := executedCells(hs, fake, 1); !slices.Equal(got, []string{"c0"}) {
		t.Fatalf("ran %q", got)
	}
	hs.key("g")
	if item := menuItem(hs.s.Menu(hs.run), cmdRunAbove); item == nil || !item.Disabled {
		t.Fatal("the first cell offers to run the cells above it")
	}
}

func TestRunBelowIncludesTheSelectedCell(t *testing.T) {
	hs, fake := fourCells(t)
	hs.key("j") // markdown cell m1
	hs.choose(cmdRunBelow)
	if got := executedCells(hs, fake, 2); !slices.Equal(got, []string{"c2", "c3"}) {
		t.Fatalf("ran %q", got)
	}
}

func TestRestartAndRunAllAsksFirst(t *testing.T) {
	hs, fake := fourCells(t)
	hs.choose(cmdRestartRunAll)
	hs.agree(true)
	got := executedCells(hs, fake, 3)
	if !slices.Equal(got, []string{"c0", "c2", "c3"}) {
		t.Fatalf("ran %q", got)
	}
	_, _, controls, _ := fake.snapshot()
	if !slices.Equal(controls, []string{"restart k1"}) {
		t.Fatalf("controls = %q", controls)
	}
	// A plain restart afterwards runs nothing.
	hs.key("0", "0")
	hs.agree(false)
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
	hs.choose(cmdClearAll)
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
	if containsRow(rows, "secret = 1") || !containsRow(rows, "2 lines of input are hidden. Click or press Shift+H.") {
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

// A right click and a long press open the menu of the cell under them. The
// command runs on that cell, also when the selection moved in between.
func TestCellMenuActsOnTheCellUnderThePress(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	at := func(text string) (int, int) {
		t.Helper()
		for y, row := range hs.paint() {
			if before, _, found := strings.Cut(row, text); found {
				return rendering.VisibleWidth(before), y
			}
		}
		t.Fatalf("no %q", text)
		return 0, 0
	}
	open := func(text string) *ui.ContextMenuState {
		t.Helper()
		x, y := at(text)
		menu, ok := hs.s.MenuAt(x, y, hs.run)
		if !ok {
			t.Fatalf("no menu at %q", text)
		}
		hs.layout()
		return menu
	}

	menu := open("print(a)")
	if menu.Title != "Cell 3" || hs.s.SelectedCell() != hs.s.nb.Cells[2].Key() {
		t.Fatalf("the menu is for %q", menu.Title)
	}
	if last := menu.Sections[len(menu.Sections)-1].Items; len(last) != 1 || !last[0].Danger {
		t.Fatal("Delete cell is not a last command of its own")
	}
	hs.key("g") // the selection goes to another cell
	menuItem(menu, cmdDeleteCell).Action()
	if got := sources(hs.doc()); !slices.Equal(got, []string{"code:a = 1", "markdown:# Title"}) {
		t.Fatalf("after Delete cell: %q", got)
	}
	menuItem(menu, cmdDeleteCell).Action() // its cell is gone
	if got := sources(hs.doc()); len(got) != 2 {
		t.Fatalf("a stale menu deleted another cell: %q", got)
	}
	hs.choose(cmdRestoreCell)

	menuItem(open("a = 1"), cmdMoveDown).Action()
	menuItem(open("a = 1"), cmdToMarkdown).Action()
	if got := sources(hs.doc()); !slices.Equal(got, []string{"markdown:# Title", "markdown:a = 1", "code:print(a)"}) {
		t.Fatalf("after Move down and Change to Markdown: %q", got)
	}
	menuItem(open("print(a)"), cmdCopyCell).Action()
	menuItem(open("Title"), cmdPasteCell).Action()
	menuItem(open("a = 1"), cmdAddCodeAbove).Action()
	if hs.s.Mode() != "edit" || hs.host.Focused() != hs.s.Editor().ID() {
		t.Fatal("a new cell does not wait for its text")
	}
	hs.typeText("b = 2")
	want := []string{"markdown:# Title", "code:print(a)", "code:b = 2", "markdown:a = 1", "code:print(a)"}
	if got := sources(hs.doc()); !slices.Equal(got, want) {
		t.Fatalf("after Paste and Add: %q", got)
	}
	// The menu of the edited cell has its text first and keeps the edit mode.
	x, y := at("b = 2")
	menu, _ = hs.s.MenuAt(x, y, hs.run)
	if hs.s.Mode() != "edit" || menuItem(menu, cmdPasteText) == nil {
		t.Fatal("the menu of the edited cell has no text commands")
	}
	menuItem(menu, cmdSplit).Action()
	if got := sources(hs.doc()); len(got) != 6 {
		t.Fatalf("after Split: %q", got)
	}
}

func TestMenuKeysOpenTheShellsMenu(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(threeCells())
	for name, result := range map[string]ui.EventResult{
		"P":          hs.host.Handle(keyMsg("p")),
		"the button": hs.host.RunAction(hs.s.ID(), uiAction(commandsAction)),
	} {
		if result.Action == nil || result.Action.ID != MenuAction || result.Action.Payload != hs.s {
			t.Fatalf("%s does not ask for the menu: %+v", name, result.Action)
		}
	}
	hs.choose(cmdToggleLineNumbers)
	if !hs.s.lineNumbers {
		t.Fatal("choosing a command did not run it")
	}
}

// The line in place of hidden rows is a control: a click shows them again.
func TestClickShowsHiddenInputAndOutput(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "secret = 1", count: 1, outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "visible\n"}}}))
	hs.key("H", "o")
	for _, text := range []string{"input is hidden", "1 output is hidden"} {
		for y, row := range hs.paint() {
			if before, _, found := strings.Cut(row, text); found {
				x := rendering.VisibleWidth(before)
				hs.host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				hs.host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				hs.layout()
				break
			}
		}
	}
	if rows := hs.paint(); !containsRow(rows, "secret = 1") || !containsRow(rows, "visible") {
		t.Fatalf("the clicks did not show the rows:\n%s", joinRows(rows))
	}
}

func TestCopyOutputHasTheWholeText(t *testing.T) {
	hs := newHarness(t, 40, 24)
	long := strings.Repeat("word ", 30) + "end"
	hs.open(notebook(testCell{typ: "code", source: "x", count: 1, outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "\x1b[31m" + long + "\x1b[0m\n"},
		{"output_type": "execute_result", "execution_count": 1, "metadata": map[string]any{}, "data": map[string]any{"text/plain": "42"}},
	}}))
	var copied string
	hs.host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	hs.choose(cmdCopyOutput)
	if copied != long+"\n42" {
		t.Fatalf("copied %q", copied)
	}
}

func TestOutputActionsKeepRichTextWithoutAPlainAlternative(t *testing.T) {
	items := make([]string, 600)
	items[0], items[599] = "first", "last"
	hs := newHarness(t, 72, 17)
	hs.open(notebook(testCell{typ: "code", source: "data()", outputs: []map[string]any{
		displayOutput(mimeJSON, items), displayOutput(mimeHTML, "<p>Example</p>"),
		displayOutput(mimeLaTeX, `x^2`), displayOutput(mimeTypst, `$ x $`),
	}}))
	want, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	full := string(want) + "\n<p>Example</p>\nx^2\n$ x $"
	var copied string
	hs.host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	hs.choose(cmdCopyOutput)
	if copied != full {
		t.Fatal("Copy output omitted a rich value or copied the truncated preview")
	}
	menu := hs.s.Menu(func(msg tea.Msg) {
		result := hs.host.Deliver(hs.s.ID(), msg)
		if result.Action == nil || result.Action.ID != OpenOutputAction {
			t.Fatal("no output action")
		}
		request := result.Action.Payload.(OutputRequest)
		hs.s.clearAllOutputs()
		if request.Text() != full {
			t.Fatal("the output snapshot changed after Clear")
		}
	})
	item := menuItem(menu, cmdOpenOutput)
	if item == nil || item.Disabled {
		t.Fatal("Open output as text unavailable")
	}
	item.Action()
}

func TestOutputActionsKeepBlankLinesAndTheExactException(t *testing.T) {
	hs := newHarness(t, 38, 20)
	hs.open(notebook(testCell{typ: "code", source: "run()", outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "first\n\n\n"},
		{"output_type": "error", "ename": "ValueError", "evalue": "bad",
			"traceback": []string{"Earlier ValueError: badger", "Last line"}},
		{"output_type": "error", "ename": "Error", "evalue": "two\nlines",
			"traceback": []string{"Trace:", "\x1b[31mError: two\nlines\x1b[0m", "end"}},
		displayOutput(mimePlain, "result\n\n"),
	}}))
	want := "first\n\n\nValueError: bad\nEarlier ValueError: badger\nLast line\nTrace:\nError: two\nlines\nend\nresult\n\n"
	var copied, opened string
	hs.host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	hs.choose(cmdCopyOutput)
	menu := hs.s.Menu(func(msg tea.Msg) {
		result := hs.host.Deliver(hs.s.ID(), msg)
		if result.Action == nil || result.Action.ID != OpenOutputAction {
			t.Fatal("no output action")
		}
		opened = result.Action.Payload.(OutputRequest).Text()
	})
	item := menuItem(menu, cmdOpenOutput)
	if item == nil || item.Disabled {
		t.Fatal("Open output as text unavailable")
	}
	item.Action()
	if copied != want || opened != want {
		t.Fatalf("copied %q, opened %q, want %q", copied, opened, want)
	}
}
