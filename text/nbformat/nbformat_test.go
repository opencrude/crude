package nbformat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// marshalFresh always serializes the model, even when nothing changed.
func (nb *Notebook) marshalFresh() []byte {
	root, _ := nb.toNode(nb.ctx())
	return nb.write(root)
}

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mustParse(t testing.TB, data []byte) *Notebook {
	t.Helper()
	nb, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return nb
}

// diffAt describes the first difference between two byte slices.
func diffAt(got, want []byte) string {
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	lo := max(i-80, 0)
	return fmt.Sprintf("first difference at byte %d (len got %d, want %d)\n--- got\n%s\n--- want\n%s",
		i, len(got), len(want), got[lo:min(i+80, len(got))], want[lo:min(i+80, len(want))])
}

func fixtureNames(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("testdata", "*.ipynb"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for i := range names {
		names[i] = filepath.Base(names[i])
	}
	return names
}

// TestRoundTripFixtures checks that notebooks written by Python nbformat and
// by other writers (2 spaces with insertion key order, tabs, compact JSON
// with escaped non-ASCII, CRLF, single-string text) survive Parse and
// Marshal byte for byte, both through the unchanged fast path and through a
// full serialization of the model.
func TestRoundTripFixtures(t *testing.T) {
	for _, name := range fixtureNames(t) {
		t.Run(name, func(t *testing.T) {
			data := readFixture(t, name)
			nb := mustParse(t, data)
			if got := nb.Marshal(); !bytes.Equal(got, data) {
				t.Fatalf("Marshal changed an unchanged notebook: %s", diffAt(got, data))
			}
			if got := nb.marshalFresh(); !bytes.Equal(got, data) {
				t.Fatalf("serializing the model is not byte identical: %s", diffAt(got, data))
			}
		})
	}
}

func TestDetectedStyle(t *testing.T) {
	tests := []struct {
		name string
		want style
	}{
		{"py45_rich.ipynb", pythonStyle()},
		{"py45_ascii.ipynb", func() style { s := pythonStyle(); s.ascii = true; return s }()},
		{"colab_2space.ipynb", style{pretty: true, indent: "  ", newline: "\n", keySep: ": ", lineLists: true}},
		{"tabs.ipynb", func() style { s := pythonStyle(); s.indent = "\t"; return s }()},
		{"compact_ascii.ipynb", style{newline: "\n", keySep: ": ", trail: " ", sorted: true, ascii: true, lineLists: true}},
		{"crlf.ipynb", func() style { s := pythonStyle(); s.newline, s.suffix = "\r\n", "\r\n"; return s }()},
		{"strings.ipynb", func() style { s := pythonStyle(); s.lineLists = false; return s }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nb := mustParse(t, readFixture(t, tt.name))
			if nb.st != tt.want {
				t.Fatalf("style = %+v, want %+v", nb.st, tt.want)
			}
		})
	}
}

type fixtureMessages struct {
	Messages []struct {
		MsgType string          `json:"msg_type"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	EditedSource string `json:"edited_source"`
}

func loadMessages(t *testing.T) fixtureMessages {
	t.Helper()
	var m fixtureMessages
	if err := json.Unmarshal(readFixture(t, "messages.json"), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestEditsMatchPython repeats the edits of gen_fixtures.py (apply_edits) and
// checks that Marshal writes exactly what Python nbformat wrote for the same
// edits: a re-split source, metadata changes, a deleted and an inserted
// cell, kernel outputs of every type and a new kernelspec.
func TestEditsMatchPython(t *testing.T) {
	msgs := loadMessages(t)
	for _, name := range []string{"py45_rich", "py44_noids", "py45_ascii", "py45_unknown", "crlf", "strings"} {
		t.Run(name, func(t *testing.T) {
			nb := mustParse(t, readFixture(t, name+".ipynb"))
			want := readFixture(t, name+".edited.ipynb")
			nb.Cells[0].SetSource(msgs.EditedSource)
			if err := nb.Cells[2].Metadata.Set("tags", json.RawMessage(`["parameters", "x"]`)); err != nil {
				t.Fatal(err)
			}
			if err := nb.DeleteCell(7); err != nil {
				t.Fatal(err)
			}
			c, err := nb.InsertCell(1, CellMarkdown, "inserted")
			if err != nil {
				t.Fatal(err)
			}
			if nb.Minor >= 5 {
				c.ID = "fixed123"
			} else if c.ID != "" {
				t.Fatalf("a 4.%d notebook got cell id %q", nb.Minor, c.ID)
			}
			target := nb.Cells[2]
			for _, m := range msgs.Messages {
				o, err := OutputFromMessage(m.MsgType, m.Content)
				if err != nil {
					t.Fatal(err)
				}
				target.AppendOutput(o)
			}
			seven := 7
			target.ExecutionCount = &seven
			nb.SetKernelspec("julia-1.10", "Julia 1.10", "julia")
			if got := nb.Marshal(); !bytes.Equal(got, want) {
				t.Fatalf("edited notebook differs from Python nbformat: %s", diffAt(got, want))
			}
			again := mustParse(t, want)
			if got := again.Cells[0].Source(); got != msgs.EditedSource {
				t.Fatalf("source after re-parse = %q", got)
			}
		})
	}
}

// TestEditKeepsOtherStyle checks that an edit of a 2-space, insertion-order
// notebook without a final newline changes only the edited values.
func TestEditKeepsOtherStyle(t *testing.T) {
	msgs := loadMessages(t)
	nb := mustParse(t, readFixture(t, "colab_2space.ipynb"))
	nb.Cells[0].SetSource(msgs.EditedSource)
	if err := nb.Cells[2].Metadata.Set("tags", json.RawMessage(`["parameters","x"]`)); err != nil {
		t.Fatal(err)
	}
	if err := nb.DeleteCell(7); err != nil {
		t.Fatal(err)
	}
	want := readFixture(t, "colab_2space.edited.ipynb")
	if got := nb.Marshal(); !bytes.Equal(got, want) {
		t.Fatalf("edited notebook changed its style: %s", diffAt(got, want))
	}
}

// TestNewNotebookMatchesPython builds a notebook from nothing and checks
// that it is written like Jupyter writes it.
func TestNewNotebookMatchesPython(t *testing.T) {
	want := readFixture(t, "py45_small.ipynb")
	ref := mustParse(t, want)
	nb := New()
	nb.SetKernelspec("python3", "Python 3", "python")
	c, err := nb.InsertCell(0, CellCode, "print(1)")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(c.ID) {
		t.Fatalf("new cell id %q is not 8 lower-case hex digits", c.ID)
	}
	c.ID = ref.Cells[0].ID
	one := 1
	c.ExecutionCount = &one
	o, err := OutputFromMessage("stream", json.RawMessage(`{"name":"stdout","text":"1\n"}`))
	if err != nil {
		t.Fatal(err)
	}
	c.AppendOutput(o)
	m, err := nb.InsertCell(1, CellMarkdown, "hi é")
	if err != nil {
		t.Fatal(err)
	}
	m.ID = ref.Cells[1].ID
	if got := nb.Marshal(); !bytes.Equal(got, want) {
		t.Fatalf("new notebook differs from Python nbformat: %s", diffAt(got, want))
	}
}

func TestIrregularFormattingIsNotDirtyOnOpen(t *testing.T) {
	data := []byte("\ufeff  {\"nbformat\" :4,\n\"nbformat_minor\":  2, \"metadata\":{ },\n  \"cells\":[ {\"cell_type\":\"code\",\"source\":\"x\",\n\"metadata\":{},\"outputs\":[],\"execution_count\":null, \"z\": 1.50e0}]}\n\n")
	nb := mustParse(t, data)
	if got := nb.Marshal(); !bytes.Equal(got, data) {
		t.Fatalf("Marshal of an unchanged notebook changed it: %s", diffAt(got, data))
	}
	nb.Cells[0].SetSource("y")
	out := nb.Marshal()
	again := mustParse(t, out)
	if again.Cells[0].Source() != "y" || !bytes.Contains(out, []byte(`1.50e0`)) {
		t.Fatalf("edit lost data: %s", out)
	}
	if !bytes.HasPrefix(out, []byte("\ufeff  {")) || !bytes.HasSuffix(out, []byte("}\n\n")) {
		t.Fatalf("edit lost the prefix or suffix: %q", out)
	}
}

func TestMissingRequiredKeysAreNotDirty(t *testing.T) {
	data := []byte(`{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code"}, {"cell_type": "markdown", "source": "a"}]}`)
	nb := mustParse(t, data)
	if got := nb.Marshal(); !bytes.Equal(got, data) {
		t.Fatalf("Marshal changed an unchanged notebook: %s", got)
	}
	nb.Cells[1].SetSource("b")
	out := string(nb.Marshal())
	// Insertion key order and single-string text, like the input.
	want := `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "execution_count": null, "metadata": {}, "outputs": [], "source": ""}, {"cell_type": "markdown", "source": "b", "metadata": {}}], "metadata": {}}`
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
}

func TestParseErrors(t *testing.T) {
	deep := strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1)
	tests := []struct {
		name string
		data string
		want error
		text string
	}{
		{"v3", `{"nbformat": 3, "nbformat_minor": 0, "worksheets": []}`, ErrUnsupportedVersion, "nbformat 3.0"},
		{"v5", `{"nbformat": 5, "nbformat_minor": 1, "cells": []}`, ErrUnsupportedVersion, "nbformat 5.1"},
		{"array root", `[]`, ErrMalformed, "not a JSON object"},
		{"invalid JSON", `{"nbformat": 4,}`, ErrMalformed, "byte"},
		{"trailing data", `{"nbformat": 4, "nbformat_minor": 5, "cells": []} x`, ErrMalformed, "after the notebook"},
		{"invalid UTF-8", "{\"nbformat\": 4, \"x\": \"\xff\"}", ErrMalformed, "UTF-8"},
		{"control char", "{\"nbformat\": 4, \"x\": \"a\x01\"}", ErrMalformed, "control character"},
		{"no version", `{"cells": []}`, ErrMalformed, "nbformat version is missing"},
		{"string version", `{"nbformat": "4", "cells": []}`, ErrMalformed, "not an integer"},
		{"no minor", `{"nbformat": 4, "cells": []}`, ErrMalformed, "nbformat_minor"},
		{"no cells", `{"nbformat": 4, "nbformat_minor": 5}`, ErrMalformed, "no cells"},
		{"cells object", `{"nbformat": 4, "nbformat_minor": 5, "cells": {}}`, ErrMalformed, "not a list"},
		{"cell not object", `{"nbformat": 4, "nbformat_minor": 5, "cells": [1]}`, ErrMalformed, "cell 1"},
		{"no cell type", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"source": ""}]}`, ErrMalformed, "cell_type is missing"},
		{"bad source", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "source": 1}]}`, ErrMalformed, "source"},
		{"bad source line", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "source": ["a", 2]}]}`, ErrMalformed, "source"},
		{"bad outputs", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "outputs": {}}]}`, ErrMalformed, "outputs"},
		{"bad output", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "outputs": [{"text": "x"}]}]}`, ErrMalformed, "output 1: output_type"},
		{"bad count", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "execution_count": "1"}]}`, ErrMalformed, "execution_count"},
		{"bad traceback", `{"nbformat": 4, "nbformat_minor": 5, "cells": [{"cell_type": "code", "outputs": [{"output_type": "error", "traceback": "x"}]}]}`, ErrMalformed, "traceback"},
		{"bad metadata", `{"nbformat": 4, "nbformat_minor": 5, "metadata": [], "cells": []}`, ErrMalformed, "metadata"},
		{"too deep", `{"nbformat": 4, "nbformat_minor": 5, "cells": [], "x": ` + deep + `}`, ErrMalformed, "nesting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.data))
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("error %q does not mention %q", err, tt.text)
			}
		})
	}
	if _, err := Parse(make([]byte, MaxSize+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized input: %v", err)
	}
}

func TestAccessors(t *testing.T) {
	nb := mustParse(t, readFixture(t, "py45_rich.ipynb"))
	ks, ok := nb.Kernelspec()
	if !ok || ks != (Kernelspec{Name: "python3", DisplayName: "Python 3 (ipykernel)", Language: "python"}) {
		t.Fatalf("kernelspec = %+v %v", ks, ok)
	}
	if name, ok := nb.LanguageInfoName(); !ok || name != "python" || nb.Language() != "python" {
		t.Fatalf("language_info.name = %q %v", name, ok)
	}
	if nb.Major != 4 || nb.Minor != 5 || len(nb.Cells) != 9 {
		t.Fatalf("version %d.%d with %d cells", nb.Major, nb.Minor, len(nb.Cells))
	}
	nb.SetKernelspec("ir", "R", "")
	ks, _ = nb.Kernelspec()
	if ks != (Kernelspec{Name: "ir", DisplayName: "R"}) {
		t.Fatalf("after SetKernelspec: %+v", ks)
	}
	if !bytes.Contains(nb.Marshal(), []byte("\"kernelspec\": {\n   \"display_name\": \"R\",\n   \"name\": \"ir\"\n  }")) {
		t.Fatalf("kernelspec not written: %s", nb.Marshal())
	}
	if New().Language() != "" {
		t.Fatal("empty notebook has a language")
	}

	c := nb.Cells[1]
	if c.Type != CellCode || *c.ExecutionCount != 1 || !strings.HasPrefix(c.Source(), "import math\n") {
		t.Fatalf("cell 1 = %v %v %q", c.Type, c.ExecutionCount, c.Source())
	}
	if c.Outputs[0].Name != "stdout" || c.Outputs[0].Text != "héllo\nprogress 100%\n" {
		t.Fatalf("stream output = %+v", c.Outputs[0])
	}
	res := nb.Cells[2].Outputs[0]
	if res.Type != OutputExecuteResult || *res.ExecutionCount != 2 {
		t.Fatalf("execute_result = %+v", res)
	}
	if got := res.MIMETypes(); !slices.Equal(got, []string{"application/json", "text/html", "text/plain"}) {
		t.Fatalf("MIME types = %v", got)
	}
	if raw, ok := res.JSON("application/json"); !ok || string(raw) != `{"a":1.0,"b":[1,2],"c":{"deep":[1e+100,-0.5,3]}}` {
		t.Fatalf("application/json = %s", raw)
	}
	if text, ok := res.DataText("text/plain"); !ok || text != "{'a': 1.0,\n 'b': [1, 2]}" {
		t.Fatalf("text/plain = %q", text)
	}
	if _, ok := res.DataText("application/json"); ok {
		t.Fatal("a JSON entry has text")
	}
	if mime, ok := res.PreferredMIME([]string{"image/png", "text/html", "text/plain"}); !ok || mime != "text/html" {
		t.Fatalf("preferred = %q", mime)
	}
	if v, ok := res.Metadata.Value("application/json"); !ok || string(v) != `{"expanded":false,"root":"root"}` {
		t.Fatalf("output metadata = %s", v)
	}
	plot := nb.Cells[3].Outputs[1]
	if raw, ok := plot.JSON("application/vnd.plotly.v1+json"); !ok || !bytes.Contains(raw, []byte(`"y":[1.5,2.25,3.0]`)) {
		t.Fatalf("plotly = %s", raw)
	}
	if png, ok := nb.Cells[3].Outputs[0].DataText("image/png"); !ok || !strings.HasPrefix(png, "iVBORw0KGgo") {
		t.Fatalf("image/png = %q", png)
	}
	errOut := nb.Cells[4].Outputs[0]
	if errOut.Type != OutputError || errOut.EName != "ZeroDivisionError" || len(errOut.Traceback) != 4 ||
		!strings.Contains(errOut.Traceback[0], "\x1b[0;31m") {
		t.Fatalf("error output = %+v", errOut)
	}
	md := nb.Cells[5]
	if len(md.Attachments) != 2 || md.Attachments[0].Name != "notes.txt" || md.Attachments[1].Name != "pic.png" {
		t.Fatalf("attachments = %v", md.Attachments)
	}
	if text, ok := md.Attachments[0].Data.Text("text/plain"); !ok || text != "line 1\nline 2\n" {
		t.Fatalf("attachment text = %q", text)
	}
	if raw, ok := nb.Cells[6].Metadata.String("raw_mimetype"); !ok || raw != "text/latex" {
		t.Fatalf("raw cell metadata = %q", raw)
	}
	if nb.Cells[8].Source() != "x = 1\r\ny = 2\r\n" {
		t.Fatalf("CRLF source = %q", nb.Cells[8].Source())
	}
}

func TestUnknownPartsArePreserved(t *testing.T) {
	data := readFixture(t, "py45_unknown.ipynb")
	nb := mustParse(t, data)
	last := nb.Cells[len(nb.Cells)-1]
	if last.Type != "x_future" || last.Type.Known() || last.Source() != "?" {
		t.Fatalf("unknown cell = %q %q", last.Type, last.Source())
	}
	widget := nb.Cells[1].Outputs[2]
	if widget.Type != "x_widget" {
		t.Fatalf("unknown output = %q", widget.Type)
	}
	if raw, ok := nb.Cells[3].Outputs[0].JSON("image/x-custom"); ok || raw != nil {
		t.Fatal("a list of strings under a non-JSON MIME type is not text")
	}
	if text, ok := nb.Cells[3].Outputs[0].DataText("image/x-custom"); !ok || text != "line\ntwo" {
		t.Fatalf("image/x-custom = %q", text)
	}
	// Touch everything modeled; the unknown parts must survive.
	for _, c := range nb.Cells {
		c.SetSource(c.Source() + "!")
	}
	nb.Cells[1].AppendOutput(&Output{Type: OutputStream, Name: "stdout", Text: "x\n"})
	out := nb.Marshal()
	for _, want := range []string{`"x_extra": {`, "\"keep\": [\n   1.0,\n   2.5,", `"x_custom": {`, `"output_type": "x_widget"`, `"payload": {`, `"application/x-unknown": {`, `"cell_type": "x_future"`, `"blob": 1`} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("lost %s", want)
		}
	}
	if _, err := Parse(out); err != nil {
		t.Fatal(err)
	}
}

func TestCellOperations(t *testing.T) {
	nb := mustParse(t, readFixture(t, "py45_rich.ipynb"))
	n := len(nb.Cells)
	ids := map[string]bool{}
	for _, c := range nb.Cells {
		ids[c.ID] = true
		if c.Key() != c.ID {
			t.Fatalf("key %q != id %q", c.Key(), c.ID)
		}
	}
	for range 50 {
		c, err := nb.InsertCell(len(nb.Cells), CellRaw, "")
		if err != nil {
			t.Fatal(err)
		}
		if ids[c.ID] || len(c.ID) != 8 {
			t.Fatalf("id %q is not new or not 8 characters", c.ID)
		}
		ids[c.ID] = true
	}
	for len(nb.Cells) > n {
		if err := nb.DeleteCell(len(nb.Cells) - 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []int{-1, n + 1} {
		if _, err := nb.InsertCell(at, CellCode, ""); !errors.Is(err, ErrIndex) {
			t.Fatalf("InsertCell(%d) = %v", at, err)
		}
	}
	if _, err := nb.InsertCell(0, "heading", ""); err == nil {
		t.Fatal("inserted an unknown cell type")
	}
	if err := nb.DeleteCell(n); !errors.Is(err, ErrIndex) {
		t.Fatalf("DeleteCell out of range = %v", err)
	}
	if err := nb.MoveCell(0, n); !errors.Is(err, ErrIndex) {
		t.Fatalf("MoveCell out of range = %v", err)
	}
	if err := nb.MergeCells(n - 1); !errors.Is(err, ErrIndex) {
		t.Fatalf("MergeCells of the last cell = %v", err)
	}
	if err := nb.SetCellType(n, CellCode); !errors.Is(err, ErrIndex) {
		t.Fatalf("SetCellType out of range = %v", err)
	}

	first, second := nb.Cells[0].Key(), nb.Cells[1].Key()
	if err := nb.MoveCell(0, 2); err != nil {
		t.Fatal(err)
	}
	if nb.CellIndex(first) != 2 || nb.CellIndex(second) != 0 || nb.CellIndex("nope") != -1 {
		t.Fatalf("after move: %d %d", nb.CellIndex(first), nb.CellIndex(second))
	}
	if err := nb.MoveCell(2, 0); err != nil {
		t.Fatal(err)
	}
	if got := nb.Marshal(); !bytes.Equal(got, readFixture(t, "py45_rich.ipynb")) {
		t.Fatalf("move and move back changed the file: %s", diffAt(got, readFixture(t, "py45_rich.ipynb")))
	}

	// code -> markdown drops outputs and execution_count; back adds them empty.
	code := nb.Cells[2]
	if err := nb.SetCellType(2, CellMarkdown); err != nil {
		t.Fatal(err)
	}
	out := mustParse(t, nb.Marshal())
	if c := out.Cells[2]; c.Type != CellMarkdown || c.Outputs != nil || c.raw.lookup("outputs") != nil || c.raw.lookup("execution_count") != nil {
		t.Fatalf("markdown cell kept code keys: %+v", c.raw.pairs)
	}
	if err := nb.SetCellType(2, CellCode); err != nil {
		t.Fatal(err)
	}
	out = mustParse(t, nb.Marshal())
	if c := out.Cells[2]; c.Type != CellCode || c.Outputs == nil || len(c.Outputs) != 0 || c.ExecutionCount != nil ||
		c.raw.lookup("execution_count").kind != kindNull || c.Metadata.Len() != 3 || c.Source() != code.Source() {
		t.Fatalf("code cell = %+v", c)
	}
	md := nb.Cells[5]
	if err := nb.SetCellType(5, CellCode); err != nil || md.Attachments != nil {
		t.Fatalf("attachments after the change to code: %v %v", err, md.Attachments)
	}

	// Split and merge are inverse when the split is at a line break.
	nb = mustParse(t, readFixture(t, "py45_rich.ipynb"))
	src := nb.Cells[1].Source()
	if _, err := nb.SplitCell(1, 3); err != nil {
		t.Fatal(err)
	}
	if nb.Cells[1].Source() != "imp" || nb.Cells[2].Source() != src[3:] {
		t.Fatalf("split = %q | %q", nb.Cells[1].Source(), nb.Cells[2].Source())
	}
	if err := nb.MergeCells(1); err != nil {
		t.Fatal(err)
	}
	if nb.Cells[1].Source() != "imp\n"+src[3:] {
		t.Fatalf("merge after a split inside a line = %q", nb.Cells[1].Source())
	}
	nb = mustParse(t, readFixture(t, "py45_rich.ipynb"))
	nl := strings.Index(src, "\n")
	second2, err := nb.SplitCell(1, nl)
	if err != nil {
		t.Fatal(err)
	}
	if nb.Cells[1].Source() != "import math" || second2.Source() != src[nl+1:] || second2.ID == nb.Cells[1].ID ||
		second2.Type != CellCode || len(second2.Outputs) != 0 || len(nb.Cells[1].Outputs) != 2 {
		t.Fatalf("split at a newline = %q | %q", nb.Cells[1].Source(), second2.Source())
	}
	if err := nb.MergeCells(1); err != nil {
		t.Fatal(err)
	}
	if nb.Cells[1].Source() != src || len(nb.Cells[1].Outputs) != 0 || nb.Cells[1].ExecutionCount != nil {
		t.Fatalf("merge = %q, outputs %d", nb.Cells[1].Source(), len(nb.Cells[1].Outputs))
	}
	if _, err := nb.SplitCell(0, len(nb.Cells[0].Source())+1); err == nil {
		t.Fatal("split outside the source")
	}
	if _, err := nb.SplitCell(0, strings.Index(nb.Cells[0].Source(), "é")+1); err == nil {
		t.Fatal("split inside a character")
	}

	// Markdown merge combines attachments; the later cell wins a clash.
	nb = mustParse(t, readFixture(t, "py45_rich.ipynb"))
	if _, err := nb.InsertCell(6, CellMarkdown, "more"); err != nil {
		t.Fatal(err)
	}
	nb.Cells[6].Attachments = []*Attachment{{Name: "pic.png"}, {Name: "new.txt"}}
	nb.Cells[6].Attachments[0].Data.SetText("image/png", "AAAA")
	nb.Cells[6].Attachments[1].Data.SetText("text/plain", "n")
	if err := nb.MergeCells(5); err != nil {
		t.Fatal(err)
	}
	a := nb.Cells[5].Attachments
	if len(a) != 3 || a[0].Name != "notes.txt" || a[1].Name != "pic.png" || a[2].Name != "new.txt" {
		t.Fatalf("merged attachments = %v", a)
	}
	if png, _ := a[1].Data.Text("image/png"); png != "AAAA" {
		t.Fatalf("clash kept %q", png)
	}
	if _, err := Parse(nb.Marshal()); err != nil {
		t.Fatal(err)
	}

	nb.ClearAllOutputs()
	for _, c := range nb.Cells {
		if c.Type == CellCode && (len(c.Outputs) != 0 || c.ExecutionCount != nil) {
			t.Fatalf("outputs left after ClearAllOutputs: %+v", c)
		}
	}
}

func TestCellKeysWithoutIDs(t *testing.T) {
	data := readFixture(t, "py44_noids.ipynb")
	nb := mustParse(t, data)
	keys := map[string]bool{}
	for _, c := range nb.Cells {
		if c.ID != "" || !strings.HasPrefix(c.Key(), "#") || keys[c.Key()] {
			t.Fatalf("cell id %q key %q", c.ID, c.Key())
		}
		keys[c.Key()] = true
	}
	c, err := nb.InsertCell(0, CellCode, "x")
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "" || keys[c.Key()] {
		t.Fatalf("new cell in 4.4: id %q key %q", c.ID, c.Key())
	}
	key := nb.Cells[3].Key()
	if err := nb.MoveCell(3, 1); err != nil || nb.CellIndex(key) != 1 {
		t.Fatalf("key did not follow the move: %v", err)
	}
	out := nb.Marshal()
	if bytes.Contains(out, []byte(`"id"`)) || bytes.Contains(out, []byte(`#`+strings.TrimPrefix(key, "#")+`"`)) {
		t.Fatalf("in-memory keys were written: %s", out)
	}
	// Duplicate saved ids still give unique keys.
	dup := mustParse(t, []byte(`{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[{"cell_type":"raw","id":"a","metadata":{},"source":""},{"cell_type":"raw","id":"a","metadata":{},"source":""}]}`))
	if dup.Cells[0].Key() != "a" || dup.Cells[1].Key() == "a" {
		t.Fatalf("duplicate id keys: %q %q", dup.Cells[0].Key(), dup.Cells[1].Key())
	}
}

func TestOutputFromMessage(t *testing.T) {
	o, err := OutputFromMessage("display_data", json.RawMessage(`{"data":{"text/plain":"a\u00e9","application/json":{"x":1.10}},"metadata":{"k":2},"transient":{"display_id":"d1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if o.Type != OutputDisplayData || o.DisplayID() != "d1" {
		t.Fatalf("display output = %+v", o)
	}
	if text, _ := o.DataText("text/plain"); text != "aé" {
		t.Fatalf("text = %q", text)
	}
	if raw, _ := o.JSON("application/json"); string(raw) != `{"x":1.10}` {
		t.Fatalf("json = %s", raw)
	}
	o, err = OutputFromMessage("execute_result", json.RawMessage(`{"execution_count":3,"data":{"text/plain":"3"},"metadata":{}}`))
	if err != nil || o.Type != OutputExecuteResult || *o.ExecutionCount != 3 {
		t.Fatalf("execute_result = %+v %v", o, err)
	}
	o, err = OutputFromMessage("error", json.RawMessage(`{"ename":"E","evalue":"v","traceback":["a","b"]}`))
	if err != nil || o.Type != OutputError || o.EName != "E" || !slices.Equal(o.Traceback, []string{"a", "b"}) {
		t.Fatalf("error = %+v %v", o, err)
	}
	o, err = OutputFromMessage("stream", json.RawMessage(`{"name":"stderr","text":"w"}`))
	if err != nil || o.Type != OutputStream || o.Name != "stderr" || o.Text != "w" {
		t.Fatalf("stream = %+v %v", o, err)
	}
	for _, bad := range []struct{ t, c string }{
		{"status", `{"execution_state":"idle"}`},
		{"stream", `[]`},
		{"stream", `{"name":1}`},
		{"display_data", `{"data":[]}`},
		{"execute_result", `{"execution_count":"x"}`},
		{"error", `{"traceback":"x"}`},
		{"stream", `{`},
	} {
		if _, err := OutputFromMessage(bad.t, json.RawMessage(bad.c)); err == nil {
			t.Errorf("%s %s: no error", bad.t, bad.c)
		}
	}
}

func streamMsg(t *testing.T, name, text string) *Output {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"name": name, "text": text})
	o, err := OutputFromMessage("stream", b)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestAppendOutputLikeJupyter(t *testing.T) {
	nb := New()
	c, _ := nb.InsertCell(0, CellCode, "for i in tqdm(range(3)): print(i)")
	c.AppendOutput(streamMsg(t, "stdout", "a\n"))
	c.AppendOutput(streamMsg(t, "stdout", "b\n"))
	c.AppendOutput(streamMsg(t, "stderr", " 0%|\r"))
	c.AppendOutput(streamMsg(t, "stderr", " 50%|#####\r"))
	c.AppendOutput(streamMsg(t, "stderr", "100%|##########\n"))
	c.AppendOutput(streamMsg(t, "stdout", "c\n"))
	if len(c.Outputs) != 3 || c.Outputs[0].Text != "a\nb\n" || c.Outputs[1].Text != "100%|##########\n" || c.Outputs[2].Text != "c\n" {
		for _, o := range c.Outputs {
			t.Logf("%s %q", o.Name, o.Text)
		}
		t.Fatal("streams were not merged and resolved")
	}

	c.ClearOutputsOnNext()
	if len(c.Outputs) != 3 {
		t.Fatal("clear_output(wait=True) cleared at once")
	}
	disp, err := OutputFromMessage("display_data", json.RawMessage(`{"data":{"text/plain":"v1"},"metadata":{},"transient":{"display_id":"bar"}}`))
	if err != nil {
		t.Fatal(err)
	}
	c.AppendOutput(disp)
	if len(c.Outputs) != 1 || c.Outputs[0] != disp {
		t.Fatalf("clear on next output: %d outputs", len(c.Outputs))
	}
	c2, _ := nb.InsertCell(1, CellCode, "")
	res, _ := OutputFromMessage("execute_result", json.RawMessage(`{"execution_count":2,"data":{"text/plain":"r"},"metadata":{},"transient":{"display_id":"bar"}}`))
	c2.AppendOutput(res)
	upd, err := OutputFromMessage("update_display_data", json.RawMessage(`{"data":{"text/plain":"v2","text/html":"<b>v2</b>"},"metadata":{"m":1},"transient":{"display_id":"bar"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := nb.UpdateDisplay(upd.DisplayID(), upd); n != 2 {
		t.Fatalf("updated %d outputs", n)
	}
	if nb.UpdateDisplay("other", upd) != 0 || nb.UpdateDisplay("", upd) != 0 {
		t.Fatal("updated outputs of another display")
	}
	for _, o := range []*Output{c.Outputs[0], c2.Outputs[0]} {
		if text, _ := o.DataText("text/plain"); text != "v2" || o.Type != OutputDisplayData || o.ExecutionCount != nil || o.DisplayID() != "bar" {
			t.Fatalf("updated output = %+v", o)
		}
	}
	c.Outputs[0].Data.SetText("text/plain", "only one")
	if text, _ := c2.Outputs[0].DataText("text/plain"); text != "v2" {
		t.Fatal("updated outputs share data")
	}
	out := nb.Marshal()
	if bytes.Contains(out, []byte("display_id")) || bytes.Contains(out, []byte("transient")) {
		t.Fatalf("display id was saved: %s", out)
	}
	again := mustParse(t, out)
	if again.Cells[1].Outputs[0].raw.lookup("execution_count") != nil {
		t.Fatalf("display_data kept execution_count: %s", out)
	}
	c.ClearOutputs()
	if len(c.Outputs) != 0 {
		t.Fatal("ClearOutputs left outputs")
	}
}

func TestResolveCarriageReturns(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain\ntext", "plain\ntext"},
		{"abc\rx", "xbc"},
		{"progress 10%\rprogress 20%\rprogress 100%\n", "progress 100%\n"},
		{"line\r\nnext", "line\nnext"},
		{"a\r\r\nb", "a\nb"},
		{"abc\b\bd", "ad"},
		{"\bstart", "start"},
		{"pending\r", "pending\r"},
		{"x\n\rab", "x\nab"},
		{"\x1b[31mred\x1b[0m\rRE", "\x1b[31mREd\x1b[0m"},
		{"ab\r\x1b[1mX", "\x1b[1mXb"},
		{"héllo\rH", "Héllo"},
		{"a\x1b[0m\bb", "\x1b[0mb"},
	}
	for _, tt := range tests {
		if got := ResolveCarriageReturns(tt.in); got != tt.want {
			t.Errorf("ResolveCarriageReturns(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	long := strings.Repeat("x", 200000) + "\r" + strings.Repeat("y", 200000)
	if got := ResolveCarriageReturns(long); got != strings.Repeat("y", 200000) {
		t.Fatalf("long line resolved to %d bytes", len(got))
	}
}

func TestStripANSI(t *testing.T) {
	tests := []struct{ in, want string }{
		{"no escapes", "no escapes"},
		{"\x1b[0;31mZeroDivisionError\x1b[0m: x", "ZeroDivisionError: x"},
		{"\x1b[38;5;241m1\x1b[39m", "1"},
		{"\x1b]8;;http://x\x07link\x1b]8;;\x1b\\", "link"},
		{"\x1b(Bok", "ok"},
		{"trailing \x1b", "trailing "},
		{"\x1b[1", ""},
	}
	for _, tt := range tests {
		if got := StripANSI(tt.in); got != tt.want {
			t.Errorf("StripANSI(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSourceDigest(t *testing.T) {
	if got := SourceDigest(""); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("digest of empty source = %s", got)
	}
	if SourceDigest("a") == SourceDigest("a\n") {
		t.Fatal("digests of different sources are equal")
	}
}

func TestObjectAndBundle(t *testing.T) {
	nb := mustParse(t, readFixture(t, "py45_rich.ipynb"))
	md := &nb.Cells[2].Metadata
	if !slices.Equal(md.Keys(), []string{"jupyter", "scrolled", "tags"}) || !md.Has("scrolled") {
		t.Fatalf("keys = %v", md.Keys())
	}
	j, ok := md.Object("jupyter")
	if !ok {
		t.Fatal("no jupyter object")
	}
	j.SetString("outputs_hidden", "yes")
	if !md.Delete("scrolled") || md.Delete("scrolled") {
		t.Fatal("Delete")
	}
	if err := md.Set("bad", json.RawMessage(`{`)); err == nil {
		t.Fatal("Set accepted invalid JSON")
	}
	raw, _ := md.MarshalJSON()
	if string(raw) != `{"jupyter":{"source_hidden":false,"outputs_hidden":"yes"},"tags":["parameters"]}` {
		t.Fatalf("metadata = %s", raw)
	}
	out := string(nb.Marshal())
	if !strings.Contains(out, "\"jupyter\": {\n     \"outputs_hidden\": \"yes\",\n     \"source_hidden\": false\n    },\n    \"tags\"") {
		t.Fatalf("nested change not written in sorted style:\n%s", out[:2000])
	}

	var zero Object
	zero.SetString("a", "b")
	if v, _ := zero.Value("a"); string(v) != `"b"` || zero.Len() != 1 {
		t.Fatal("zero Object")
	}

	var b Bundle
	b.SetText("text/plain", "x")
	if err := b.SetJSON("application/json", json.RawMessage(`[1, 2.0]`)); err != nil {
		t.Fatal(err)
	}
	b.SetText("application/vnd.custom+json", "s")
	if raw, _ := b.JSON("application/vnd.custom+json"); string(raw) != `"s"` {
		t.Fatalf("text under a JSON MIME type = %s", raw)
	}
	if raw, _ := b.JSON("application/json"); string(raw) != `[1,2.0]` {
		t.Fatalf("json = %s", raw)
	}
	if !b.Delete("text/plain") || b.Has("text/plain") || b.Len() != 2 {
		t.Fatal("Bundle.Delete")
	}
}

// modelEqual compares two notebooks through their models. In a notebook
// that sorts keys, keys added in memory are sorted on save, so object key
// order is compared only for notebooks that keep insertion order.
func modelEqual(a, b *Notebook) error {
	if a.Major != b.Major || a.Minor != b.Minor {
		return fmt.Errorf("version %d.%d != %d.%d", a.Major, a.Minor, b.Major, b.Minor)
	}
	sorted := a.st.sorted
	if err := objectEqual(&a.Metadata, &b.Metadata, sorted); err != nil {
		return fmt.Errorf("metadata: %w", err)
	}
	if len(a.Cells) != len(b.Cells) {
		return fmt.Errorf("%d cells != %d", len(a.Cells), len(b.Cells))
	}
	for i := range a.Cells {
		if err := cellEqual(a.Cells[i], b.Cells[i], sorted); err != nil {
			return fmt.Errorf("cell %d: %w", i, err)
		}
	}
	return nil
}

func objectEqual(a, b *Object, sorted bool) error {
	st := style{keySep: ":", sorted: sorted}
	encode := func(o *Object) []byte {
		if o.n == nil {
			return []byte("{}")
		}
		w := writer{st: &st}
		w.value(o.n, 0)
		return w.b
	}
	ja, jb := encode(a), encode(b)
	if !bytes.Equal(ja, jb) {
		return fmt.Errorf("%s != %s", ja, jb)
	}
	return nil
}

func bundleEqual(a, b *Bundle, sorted bool) error {
	ma, mb := a.MIMETypes(), b.MIMETypes()
	if sorted {
		slices.Sort(ma)
		slices.Sort(mb)
	}
	if !slices.Equal(ma, mb) {
		return fmt.Errorf("MIME types %v != %v", ma, mb)
	}
	for _, m := range ma {
		ta, oka := a.Text(m)
		tb, okb := b.Text(m)
		var ja, jb []byte
		if e := a.entry(m); e.json != nil {
			ja = sortedJSON(e.json, sorted)
		}
		if e := b.entry(m); e.json != nil {
			jb = sortedJSON(e.json, sorted)
		}
		if ta != tb || oka != okb || !bytes.Equal(ja, jb) {
			return fmt.Errorf("%s differs", m)
		}
	}
	return nil
}

func sortedJSON(n *node, sorted bool) []byte {
	st := style{keySep: ":", sorted: sorted}
	w := writer{st: &st}
	w.value(n, 0)
	return w.b
}

func cellEqual(a, b *Cell, sorted bool) error {
	if a.ID != b.ID || a.Type != b.Type || a.Source() != b.Source() || !eqInt(a.ExecutionCount, b.ExecutionCount) {
		return fmt.Errorf("fields differ: %q %q %q", a.ID, a.Type, a.Source())
	}
	if err := objectEqual(&a.Metadata, &b.Metadata, sorted); err != nil {
		return err
	}
	if (a.Attachments == nil) != (b.Attachments == nil) || len(a.Attachments) != len(b.Attachments) {
		return fmt.Errorf("attachments differ")
	}
	attA, attB := slices.Clone(a.Attachments), slices.Clone(b.Attachments)
	if sorted {
		byName := func(x, y *Attachment) int { return strings.Compare(x.Name, y.Name) }
		slices.SortStableFunc(attA, byName)
		slices.SortStableFunc(attB, byName)
	}
	for i := range attA {
		if attA[i].Name != attB[i].Name {
			return fmt.Errorf("attachment names differ")
		}
		if err := bundleEqual(&attA[i].Data, &attB[i].Data, sorted); err != nil {
			return err
		}
	}
	if len(a.Outputs) != len(b.Outputs) {
		return fmt.Errorf("%d outputs != %d", len(a.Outputs), len(b.Outputs))
	}
	for i := range a.Outputs {
		oa, ob := a.Outputs[i], b.Outputs[i]
		if oa.Type != ob.Type || oa.Name != ob.Name || oa.Text != ob.Text || oa.EName != ob.EName ||
			oa.EValue != ob.EValue || !slices.Equal(oa.Traceback, ob.Traceback) || !eqInt(oa.ExecutionCount, ob.ExecutionCount) {
			return fmt.Errorf("output %d fields differ", i)
		}
		if err := bundleEqual(&oa.Data, &ob.Data, sorted); err != nil {
			return fmt.Errorf("output %d: %w", i, err)
		}
		if err := objectEqual(&oa.Metadata, &ob.Metadata, sorted); err != nil {
			return fmt.Errorf("output %d: %w", i, err)
		}
	}
	return nil
}

func TestEditedModelsSurviveReparse(t *testing.T) {
	for _, name := range fixtureNames(t) {
		nb := mustParse(t, readFixture(t, name))
		for _, c := range nb.Cells {
			c.SetSource(c.Source() + "\nedited")
			for _, o := range c.Outputs {
				if o.Type == OutputStream {
					o.Text += "more\n"
				}
			}
		}
		again := mustParse(t, nb.Marshal())
		if err := modelEqual(nb, again); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestEscapeStyle(t *testing.T) {
	data := []byte(`{"nbformat":4,"nbformat_minor":5,"metadata":{"a":"\u00E9\u003C\/"},"cells":[{"cell_type":"raw","metadata":{},"source":"x"}]}`)
	nb := mustParse(t, data)
	if !nb.st.ascii || !nb.st.upperHex || !nb.st.escapeHTML || !nb.st.escapeSlash || nb.st.pretty || nb.st.lineLists {
		t.Fatalf("style = %+v", nb.st)
	}
	nb.Cells[0].SetSource("<\u00e9\U0001F600/\x7f\u2028\x01\t")
	want := `"source":"\u003C\u00E9\uD83D\uDE00\/\u007F\u2028\u0001\t"`
	if out := nb.Marshal(); !bytes.Contains(out, []byte(want)) {
		t.Fatalf("got %s\nwant %s", out, want)
	}
	// Python's default: raw non-ASCII, nothing else escaped.
	nb = mustParse(t, readFixture(t, "py45_small.ipynb"))
	nb.Cells[1].SetSource("<\u00e9\U0001F600/\x7f\x1b\u2028x")
	want = "[\n    \"<\u00e9\U0001F600/\x7f\\u001b\u2028\",\n    \"x\"\n   ]"
	if out := nb.Marshal(); !bytes.Contains(out, []byte(want)) {
		t.Fatalf("got %s\nwant %s", out, want)
	}
}

func TestDecodeString(t *testing.T) {
	tests := []struct{ raw, want string }{
		{`"plain"`, "plain"},
		{`"\ud83d\ude00"`, "\U0001F600"},
		{`"\ud800"`, "\uFFFD"},
		{`"\ud800\u0041"`, "\uFFFDA"},
		{`"\ude00x"`, "\uFFFDx"},
		{`"a\n\t\"\\\/\b\f\r"`, "a\n\t\"\\/\b\f\r"},
	}
	for _, tt := range tests {
		if got := decodeString(tt.raw); got != tt.want {
			t.Errorf("decodeString(%s) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestSplitLinesLikePython(t *testing.T) {
	// Python: "a\nb\r\nc\rd\x0be\x0cf\x1cg\x1dh\x1ei\x85j\u2028k\u2029l".splitlines(True)
	got := splitLines("a\nb\r\nc\rd\ve\ff\x1cg\x1dh\x1ei\u0085j\u2028k\u2029l")
	want := []string{"a\n", "b\r\n", "c\r", "d\v", "e\f", "f\x1c", "g\x1d", "h\x1e", "i\u0085", "j\u2028", "k\u2029", "l"}
	if !slices.Equal(got, want) {
		t.Fatalf("splitLines = %q", got)
	}
	if splitLines("") != nil || !slices.Equal(splitLines("x\n"), []string{"x\n"}) {
		t.Fatal("splitLines edge cases")
	}
}
