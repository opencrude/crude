package notebookview

import (
	"slices"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/ui"
)

func streamOutput(text string) []map[string]any {
	return []map[string]any{{"output_type": "stream", "name": "stdout", "text": text}}
}

func searchedNotebook() string {
	cells := []testCell{
		{typ: "code", source: "handler = 1\nprint(handler)", outputs: streamOutput("the handler ran\n")},
		{typ: "markdown", source: "# About the *handler*\n\nText."},
	}
	for range 30 {
		cells = append(cells, testCell{typ: "code", source: "x = 0\ny = 1"})
	}
	return notebook(append(cells, testCell{typ: "code", source: "last(handler)"})...)
}

// marked returns the text of the cells that have the fill of a match.
func (hs *harness) marked(current bool) []string {
	hs.t.Helper()
	hs.layout()
	buf := surface.NewCellBuffer(hs.w, hs.h)
	hs.host.Paint(buf)
	fill := hs.s.tokens.FindMatchFill(current)
	var found []string
	for y := range buf.Height() {
		var b strings.Builder
		for x := range buf.Width() {
			if c := buf.Get(x, y); c.BG.Equal(fill) {
				b.WriteRune(c.Char)
			} else {
				b.WriteByte(' ')
			}
		}
		found = append(found, strings.Fields(b.String())...)
	}
	return found
}

// Find counts the whole notebook, marks sources, Markdown and outputs, and
// each step shows its match, also in a cell that was never in view.
func TestFindGoesThroughTheWholeNotebook(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(searchedNotebook())
	hs.s.SetFind(ui.FindQuery{Text: "Handler"})
	if state := hs.s.FindState(); state.Count != 5 || state.Current != 0 {
		t.Fatalf("state = %+v", state)
	}
	if got := hs.marked(true); !slices.Equal(got, []string{"handler"}) {
		t.Fatalf("current match = %q", got)
	}
	if got := hs.marked(false); len(got) != 3 {
		t.Fatalf("other matches in view = %q", got)
	}
	for want := 1; want <= 4; want++ {
		hs.s.StepFind(true)
		if state := hs.s.FindState(); state.Current != want {
			t.Fatalf("step %d: %+v", want, state)
		}
		if got := hs.marked(true); !slices.Equal(got, []string{"handler"}) {
			t.Fatalf("step %d shows %q:\n%s", want, got, strings.Join(hs.paint(), "\n"))
		}
	}
	if hs.s.selected != "c32" {
		t.Fatalf("the last match selected cell %q", hs.s.selected)
	}
	hs.s.StepFind(true)
	if state := hs.s.FindState(); state.Current != 0 || hs.s.selected != "c0" {
		t.Fatalf("no wrap: %+v in %q", state, hs.s.selected)
	}
	hs.s.StepFind(false)
	if hs.s.selected != "c32" {
		t.Fatal("no wrap backwards")
	}
	hs.s.CloseFind()
	if got := append(hs.marked(true), hs.marked(false)...); len(got) != 0 {
		t.Fatalf("closing left the marks %q", got)
	}
}

// Replace changes sources only, goes on to the next one, does not replace its
// own text, and Replace all is one change of the document.
func TestFindReplacesInSources(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(searchedNotebook())
	hs.s.SetFind(ui.FindQuery{Text: "handler", Replace: "handler_two"})
	if n := hs.s.ReplaceFind(false); n != 1 {
		t.Fatalf("replaced %d", n)
	}
	if got := sources(hs.doc())[0]; got != "code:handler_two = 1\nprint(handler)" {
		t.Fatalf("source = %q", got)
	}
	if state := hs.s.FindState(); state.Current != 1 {
		t.Fatalf("after Replace: %+v", state)
	}
	// The next one is past the output, in the Markdown cell.
	hs.s.ReplaceFind(false)
	if state := hs.s.FindState(); state.Current != 3 || hs.s.selected != "c1" {
		t.Fatalf("after the second Replace: %+v in %q", state, hs.s.selected)
	}
	changes := len(hs.texts)
	hs.s.SetFind(ui.FindQuery{Text: `(\w+)ler`, Replace: "$1le", Regex: true})
	if n := hs.s.ReplaceFind(true); n != 4 || len(hs.texts) != changes+1 {
		t.Fatalf("Replace all: %d in %d changes", n, len(hs.texts)-changes)
	}
	doc := hs.doc()
	if got := sources(doc); got[0] != "code:handle_two = 1\nprint(handle_two)" || got[1] != "markdown:# About the *handle*\n\nText." || got[32] != "code:last(handle)" {
		t.Fatalf("sources = %q", got)
	}
	if got := doc.Cells[0].Outputs[0].Text; got != "the handler ran\n" {
		t.Fatalf("Replace changed an output: %q", got)
	}
}

// The matches follow the document while Find is open.
func TestFindFollowsEdits(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(searchedNotebook())
	hs.key("enter") // edit the first cell
	hs.s.SetFind(ui.FindQuery{Text: "handler", WholeWord: true})
	hs.typeText("handler ")
	if state := hs.s.FindState(); state.Count != 6 {
		t.Fatalf("state after typing = %+v", state)
	}
	hs.s.StepFind(true)
	if hs.s.Mode() != "edit" {
		t.Fatal("a match in the open cell closed its editor")
	}
	hs.s.StepFind(true)
	hs.s.StepFind(true)
	hs.s.StepFind(true)
	if hs.s.Mode() != "command" || hs.s.selected != "c1" {
		t.Fatalf("mode %s, cell %q", hs.s.Mode(), hs.s.selected)
	}
	hs.s.SetFind(ui.FindQuery{Text: "(", Regex: true})
	if state := hs.s.FindState(); state.Error == "" || state.Count != 0 {
		t.Fatalf("bad pattern: %+v", state)
	}
}

func TestFindFollowsWrappedOutputWindow(t *testing.T) {
	long := strings.Repeat("item ", 8000)
	for name, out := range map[string][]map[string]any{
		"stream": streamOutput("MARKER " + long + "\nlast"),
		"plain":  {displayOutput(mimePlain, "first\n"+long+"MARKER")},
		"error":  {{"output_type": "error", "ename": "ValueError", "evalue": long + "MARKER", "traceback": []string{"Traceback"}}},
	} {
		t.Run(name, func(t *testing.T) {
			hs := newHarness(t, 120, 24)
			hs.open(notebook(testCell{typ: "code", source: "check(data)", outputs: out}))
			hs.s.SetFind(ui.FindQuery{Text: "MARKER"})
			for _, w := range []int{120, 40, 120} {
				hs.w = w
				hs.host.Resize(w, hs.h)
				hs.layout()
				hs.s.StepFind(true)
				got, state := hs.marked(true), hs.s.FindState()
				if w == 40 {
					if state.Count != 0 || state.Current != -1 || len(got) != 0 {
						t.Errorf("narrow Find reports an omitted row: %+v, marks=%q", state, got)
					}
				} else if state.Count != 1 || state.Current != 0 || !slices.Equal(got, []string{"MARKER"}) {
					t.Errorf("wide Find lost its visible result: %+v, marks=%q", state, got)
				}
			}
			hs.key("o")
			if state := hs.s.FindState(); state.Count != 0 || state.Current != -1 {
				t.Fatalf("collapsed output kept its match: %+v", state)
			}
			hs.key("o")
			hs.s.StepFind(false)
			if got := hs.marked(true); !slices.Equal(got, []string{"MARKER"}) {
				t.Fatalf("expanded output lost its match: %q", got)
			}
		})
	}
}

func TestFindReleasesReplacedNotebookCells(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(searchedNotebook())
	hs.s.SetFind(ui.FindQuery{Text: "marker"})
	for i := 2; i <= 10; i++ {
		data := notebook(testCell{typ: "code", source: "run()", outputs: streamOutput(strings.Repeat("x", 64<<10) + strings.Repeat(" marker", i))})
		hs.s.SetDocument(hs.path, data, uint64(i))
		hs.layout()
		if state := hs.s.FindState(); state.Count != i {
			t.Fatalf("revision %d: %+v", i, state)
		}
	}
	if n := len(hs.s.find.cells); n != 1 {
		t.Fatalf("one cell in the current revision, Find still holds %d cells", n)
	}
}

func TestFindRenderedOutputAcrossRows(t *testing.T) {
	for _, tt := range []struct {
		name, query string
		outputs     []map[string]any
	}{
		{"wrapped", strings.Repeat("w", 54), streamOutput(strings.Repeat("w", 54) + " next\n")},
		{"markdown", "MARKER", []map[string]any{displayOutput(mimeMarkdown, strings.Repeat("data\n\n", 300)+"MARKER")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hs := newHarness(t, 40, 24)
			hs.open(notebook(testCell{typ: "code", source: "run()", outputs: tt.outputs}))
			hs.s.SetFind(ui.FindQuery{Text: tt.query})
			hs.s.StepFind(true)
			got := strings.Join(hs.marked(true), "")
			if state := hs.s.FindState(); state.Count != 1 || got != tt.query {
				t.Fatalf("Find %+v, highlighted %q, want %q", state, got, tt.query)
			}
		})
	}
}

func TestFindUsesDisplayedOutputFormat(t *testing.T) {
	for name, data := range map[string]map[string]any{
		"HTML":          {mimeHTML: "<h3>Results</h3><p><strong>needle</strong> here</p>", mimePlain: "alternate"},
		"JSON":          {mimeJSON: map[string]any{"result": "needle"}},
		"ImageFallback": {mimePNG: "AAAA", mimePlain: "needle"},
		"Plain":         {mimePlain: "needle"},
	} {
		t.Run(name, func(t *testing.T) {
			hs := newHarness(t, 118, 30)
			hs.open(notebook(testCell{typ: "code", source: "results()", outputs: []map[string]any{{"output_type": "display_data", "metadata": map[string]any{}, "data": data}}}))
			for _, w := range []int{118, 38} {
				hs.w, hs.h = w, w/3
				hs.host.Resize(w, hs.h)
				hs.layout()
				if !containsRow(hs.paint(), "needle") {
					t.Fatalf("invalid fixture %s", joinRows(hs.paint()))
				}
				for _, q := range []string{"needle", "alternate"} {
					hs.s.SetFind(ui.FindQuery{Text: q})
					hs.s.StepFind(true)
					marks := strings.Join(hs.marked(true), "")
					st := hs.s.FindState()
					want := 0
					if q == "needle" {
						want = 1
					}
					if st.Count != want || want == 1 && marks != q {
						t.Errorf("%d cols q=%s count=%d current=%d marks=%q; painted %q", w, q, st.Count, st.Current, marks, hs.paint()[:min(hs.h, 9)])
					}
				}
			}
		})
	}
}
