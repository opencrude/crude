package editor

import (
	"crude/text/textencoding"
	"crude/types/insight"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/ui"
	"crude/workspace/document"
)

func TestDiagnosticGutterAndOverlapShowHighestSeverity(t *testing.T) {
	for _, tc := range []struct {
		name             string
		severity, lesser int
		glyph            rune
		role             ui.SemanticColor
		underline        cell.Attrs
	}{
		{"error", DiagError, DiagWarning, 'E', ui.ColorError, cell.AttrUndercurl},
		{"warning", DiagWarning, DiagInfo, 'W', ui.ColorWarning, cell.AttrUnderlineDotted},
		{"information", DiagInfo, DiagHint, 'I', ui.ColorAccent2, cell.AttrUnderline},
	} {
		for _, reversed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reversed=%t", tc.name, reversed), func(t *testing.T) {
				ed := loadEditorText(t, "severity.txt", "abcdefghij\n")
				ed.th.Tree.Config.UseNerdFont = new(false)
				ed.tokens.Rebuild(ed.th)
				ed.SetCursorPosition(1, 0)
				diags := []insight.LSPDiagnostic{
					{Line: 0, Col: 0, EndCol: 6, Severity: tc.severity},
					{Line: 0, Col: 2, EndCol: 10, Severity: tc.lesser},
				}
				if reversed {
					slices.Reverse(diags)
				}
				setTestDiagnostics(ed, diags)
				paint := paintEditor(ed, 40, 6)
				gutter := paint.Get(ed.gutterGeometry().diagX, 0)
				overlap := paint.Get(ed.gutterWidth()+3, 0)
				ink := ed.tokens.Color(tc.role)
				if gutter.Char != tc.glyph || !gutter.FG.Equal(ink) ||
					!overlap.FG.Equal(ink) || overlap.Attr&tc.underline == 0 {
					t.Fatalf("gutter and overlapping source must show %s: gutter=%+v overlap=%+v", tc.name, gutter, overlap)
				}
				if got := diagSeverityAtCol(ed.lineDiagnostics(0), 8); got != tc.lesser {
					t.Fatalf("non-overlapping source lost its own severity: %d", got)
				}
				setTestDiagnostics(ed, nil)
				if got := paintEditor(ed, 40, 6).Get(ed.gutterGeometry().diagX, 0).Char; got != ' ' {
					t.Fatalf("cleared diagnostics left a gutter marker: %q", got)
				}
			})
		}
	}
}

func TestTypingPreservesDiagnosticPaintOnUnchangedSourceOnly(t *testing.T) {
	ed := loadEditorText(t, "diagnostic.go", "package main\nvar value = 1\nvar bad = missing\n")
	ed.SetCursorPosition(1, len("var value"))
	setTestDiagnostics(ed, []insight.LSPDiagnostic{{Line: 2, Col: 10, EndLine: 2, EndCol: 17, Severity: DiagError, Message: "undefined: missing"}})
	before := paintEditor(ed, 80, 10)
	ed.InsertRune('x')
	after := paintEditor(ed, 80, 10)
	x := ed.gutterWidth() + 10
	if a, b := before.Get(x, 2), after.Get(x, 2); a.Attr != b.Attr || !a.FG.Equal(b.FG) {
		t.Fatalf("typing removed diagnostic ink on unchanged line: %+v -> %+v", a, b)
	}
	if len(ed.DiagnosticsAt(2, 10)) != 0 || ed.FirstError() != nil || ed.NextError(0, 0) != nil || ed.PrevError(99, 0) != nil {
		t.Fatal("provisional paint authorized stale diagnostic interaction")
	}
	ed.SetCursorPosition(2, 10)
	ed.InsertRune('x')
	if len(ed.lineDiagnostics(2)) != 0 {
		t.Fatal("edited line retained stale diagnostic range")
	}
}

func TestLaterDiagnosticBatchCannotBlankUnchangedInkWhileSourceAdvances(t *testing.T) {
	ed := loadEditorText(t, "diagnostic.go", "var value = 1\nvar bad = missing\n")
	diags := []insight.LSPDiagnostic{{Line: 1, Col: 10, EndLine: 1, EndCol: 17, Severity: DiagError, Message: "undefined: missing"}}
	setTestDiagnostics(ed, diags)
	ed.SetCursorPosition(0, 9)
	before := paintEditor(ed, 80, 8).Get(ed.gutterWidth()+10, 1)
	acknowledge := func(id string) {
		t.Helper()
		change, err := ed.CaptureDocumentEdits(projectionOwner, id, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := ed.AcceptDocumentReceipt(document.Receipt{DocumentID: change.DocumentID, RequestID: change.RequestID,
			Before: change.BaseRevision, Revision: change.BaseRevision + 1, Accepted: true}); err != nil {
			t.Fatal(err)
		}
	}
	ed.InsertRune('x')
	acknowledge("first")
	later := testDiagnosticFacts(ed, diags) // a different batch for revision 42
	ed.InsertRune('y')
	acknowledge("second")
	later.State = insight.Stale // publication 42 arrives after source 43
	ed.SetDiagnostics(later)
	after := paintEditor(ed, 80, 8).Get(ed.gutterWidth()+10, 1)
	if !before.Equal(after) {
		t.Fatalf("a later, unprojectable batch erased mapped ink: %+v -> %+v", before, after)
	}
	if len(ed.DiagnosticsAt(1, 10)) != 0 || ed.FirstError() != nil {
		t.Fatal("mapped ink authorized interaction with an old diagnostic")
	}
	// A current empty answer is authoritative and must clear the old decoration.
	ed.SetDiagnostics(testDiagnosticFacts(ed, nil))
	if paintEditor(ed, 80, 8).Get(ed.gutterWidth()+10, 1).Attr&cell.AttrUnderline != 0 {
		t.Fatal("current empty diagnostics did not clear provisional ink")
	}
}

func TestDiagnosticPaintMapsLineChangesAndClearsOnPublication(t *testing.T) {
	ed := loadEditorText(t, "mapped.go", "package main\nvar bad = missing\n")
	setTestDiagnostics(ed, []insight.LSPDiagnostic{{Line: 1, Col: 10, EndLine: 1, EndCol: 17, Severity: DiagError}})
	ed.SetCursorPosition(0, 0)
	ed.InsertRune('\n')
	if len(ed.lineDiagnostics(2)) != 1 || len(ed.lineDiagnostics(1)) != 0 {
		t.Fatal("line insertion did not move diagnostic paint with unchanged source")
	}
	if len(ed.Diagnostics()) != 0 {
		t.Fatal("mapped paint escaped as current diagnostic data")
	}
	setTestDiagnostics(ed, nil)
	if len(ed.lineDiagnostics(2)) != 0 {
		t.Fatal("empty new publication retained provisional underline")
	}
	setTestDiagnostics(ed, []insight.LSPDiagnostic{{Line: 2, Col: 10, EndLine: 2, EndCol: 17, Severity: DiagError}})
	ed.ApplyDisk([]byte("package replacement\n"), textencoding.UTF8, sha256.Sum256([]byte("package replacement\n")))
	if len(ed.lineDiagnostics(2)) != 0 {
		t.Fatal("replacement retained unrelated diagnostic paint")
	}
}

func TestLSPDiagnosticsUTF16ColumnsReachVisualCharacter(t *testing.T) {
	ed := loadEditorText(t, "unicode.txt", "\t界é😀abc\r\nab\t界é😀XYZ\r\n")
	// First line: tab=4, 界=2, é=1, 😀=2, so UTF-16 6 is visual 9.
	// Second line: ab+tab=4, then 界é😀=5, X=1: UTF-16 9 is visual 10.
	wire := []insight.LSPDiagnostic{{Line: 0, Col: 6, EndLine: 1, EndCol: 9, Severity: DiagError}}
	want := insight.LSPDiagnostic{Line: 0, Col: 9, EndLine: 1, EndCol: 10, Severity: DiagError}
	for range 3 {
		setTestDiagnostics(ed, wire)
		if got := ed.Diagnostics(); len(got) != 1 || got[0] != want {
			t.Fatalf("multiline diagnostic endpoints must use their own source line: %+v", got)
		}
		if !reflect.DeepEqual(ed.buffer.Diagnostics().Diagnostics, wire) || wire[0].Col != 6 || wire[0].EndCol != 9 {
			t.Fatal("projection mutated raw UTF-16 cache")
		}
	}
	if got := ed.DiagnosticsAt(0, 9); len(got) != 1 || got[0] != want {
		t.Fatalf("diagnostic did not reach visual b: %+v", got)
	}
	if len(ed.DiagnosticsAt(1, 9)) != 1 || len(ed.DiagnosticsAt(1, 10)) != 0 {
		t.Fatal("multiline hover did not honor half-open end on destination line")
	}
	paint := paintEditor(ed, 80, 8)
	for _, point := range []Position{{Line: 0, Col: 9}, {Line: 0, Col: 11}, {Line: 1, Col: 4}, {Line: 1, Col: 9}} {
		if paint.Get(ed.gutterWidth()+point.Col, point.Line).Attr&cell.AttrUnderline == 0 {
			t.Fatalf("multiline diagnostic missing rendered underline at %+v", point)
		}
	}
	if paint.Get(ed.gutterWidth()+10, 1).Attr&cell.AttrUnderline != 0 {
		t.Fatal("multiline underline extended beyond destination endpoint")
	}
}

func TestLSPDiagnosticMultilinePaintHasBoundedExpansion(t *testing.T) {
	ed := loadEditorText(t, "bounded.txt", strings.Repeat("abc\n", 20_000))
	diags := make([]insight.LSPDiagnostic, 100)
	for i := range diags {
		diags[i] = insight.LSPDiagnostic{Line: i, Col: 1, EndLine: int(^uint(0) >> 1), EndCol: 1, Severity: DiagError}
	}
	setTestDiagnostics(ed, diags)
	total := 0
	for _, spans := range ed.diagByLine {
		total += len(spans)
	}
	if total > len(diags)+4096 {
		t.Fatalf("server range expanded beyond bounded paint budget: %d", total)
	}
	if len(ed.lineDiagnostics(19_999)) != 0 {
		t.Fatal("unbounded range expanded over complete source on Update")
	}
}

func TestLSPDiagnosticsCannotHoverOrPaintOldTextAfterEditAndUndo(t *testing.T) {
	ed := opsEditor(t, "main.go", "bad")
	diagnostics := []insight.LSPDiagnostic{{Line: 0, EndLine: 0, EndCol: 3, Severity: DiagError, Message: "old source error"}}
	setTestDiagnostics(ed, diagnostics)
	old := ed.DiagnosticFacts()
	if len(ed.DiagnosticsAt(0, 0)) != 1 || len(ed.lineDiagnostics(0)) != 1 {
		t.Fatal("fresh diagnostics missing")
	}
	if err := ed.BindDocumentOwner(projectionOwner); err != nil {
		t.Fatal(err)
	}
	var intent DocumentUndoIntent
	ed.SetOnDocumentUndo(func(i DocumentUndoIntent) { intent = i })
	ed.InsertRune('x')
	ed.SetDiagnostics(old) // actual old publication arrives AFTER local mutation
	if len(ed.DiagnosticsAt(0, 0)) != 0 || len(ed.lineDiagnostics(0)) != 0 {
		t.Fatal("late publication attached to private draft")
	}
	change, err := ed.CaptureDocumentEdits(projectionOwner, "edit", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := ed.AcceptDocumentReceipt(document.Receipt{DocumentID: change.DocumentID, RequestID: change.RequestID, Before: 41, Revision: 42, Accepted: true}); err != nil {
		t.Fatal(err)
	}
	ed.Undo()
	if intent.ExpectedRevision != 42 {
		t.Fatal("undo was not admitted at acknowledged revision")
	}
	snapshot := ed.DocumentSnapshot()
	snapshot.Revision, snapshot.Text = 43, []byte("bad")
	if err := ed.CompleteDocumentUndo(intent, nil); err != nil {
		t.Fatal(err)
	}
	if err := ed.ApplyDocumentDelta(document.Change{DocumentID: snapshot.ID, BaseRevision: 42, Edits: []document.Edit{{Start: 0, End: 1}}}, snapshot); err != nil {
		t.Fatal(err)
	}
	ed.CompleteDocumentHistorySync()
	ed.SetDiagnostics(old)
	if ed.Value() != "bad" || len(ed.DiagnosticsAt(0, 0)) != 0 || len(ed.lineDiagnostics(0)) != 0 {
		t.Fatal("equal-text undo revived old canonical revision")
	}
	setTestDiagnostics(ed, diagnostics)
	if len(ed.DiagnosticsAt(0, 0)) != 1 {
		t.Fatal("new exact-source diagnostics unavailable after undo")
	}
}

func TestMouseDiagnosticHoverStaysWithinExactDiagnosticSet(t *testing.T) {
	e := newInlayTestEditor(t, "abcdefghijklmnop")
	setTestDiagnostics(e, []insight.LSPDiagnostic{
		{Line: 0, Col: 2, EndCol: 12, Severity: DiagError, Message: "error"},
		{Line: 0, Col: 5, EndCol: 8, Severity: DiagWarning, Message: "warning"},
		{Line: 0, Col: 13, EndCol: 16, Severity: DiagHint, Message: "hint"},
	})
	renderTestInlays(e, 40, 8, false)
	x := e.gutterWidth()
	for _, tc := range []struct {
		col, anchor int
		messages    []string
	}{
		{4, 2, []string{"error"}}, {3, 2, []string{"error"}},
		{6, 5, []string{"error", "warning"}}, {7, 5, []string{"error", "warning"}},
		{9, 8, []string{"error"}}, {11, 8, []string{"error"}},
		{12, 0, nil}, {15, 13, []string{"hint"}},
	} {
		e.refreshMouseHover(x+tc.col, 0)
		got := e.HoverState()
		if !reflect.DeepEqual(got.Messages, tc.messages) || len(tc.messages) > 0 && got.Col != tc.anchor {
			t.Fatalf("col %d: %+v; want anchor %d messages %v", tc.col, got, tc.anchor, tc.messages)
		}
	}
}

// A moving pointer within one issue must not rebuild its message list or scan
// every diagnostic on each cell. Include a dense publication in the benchmark.
func BenchmarkDiagnosticHoverWithinSpan(b *testing.B) {
	e := newInlayTestEditor(b, "abcdefghijklmnop")
	ds := make([]insight.LSPDiagnostic, 1000)
	for i := range ds {
		ds[i] = insight.LSPDiagnostic{Line: 0, Col: 2, EndCol: 12, Severity: DiagError, Message: "diagnostic"}
	}
	e.SetDiagnostics(testDiagnosticFacts(e, ds))
	renderTestInlays(e, 40, 8, false)
	x := e.gutterWidth()
	e.refreshMouseHover(x+3, 0)
	b.ReportAllocs()

	for i := 0; b.Loop(); i++ {
		e.refreshMouseHover(x+3+i%8, 0)
	}
}

func TestDiagnosticHoverAnchorWhenSpanStartsOffscreen(t *testing.T) {
	e := newInlayTestEditor(t, "abcdefghijklmnop")
	setTestDiagnostics(e, []insight.LSPDiagnostic{{Line: 0, Col: 1, EndCol: 15, Severity: DiagInfo, Message: "info"}})
	renderTestInlays(e, 40, 8, false)
	e.scrollX = 5
	x := e.gutterWidth()
	e.refreshMouseHover(x+2, 0)
	first := e.HoverState()
	if first.Col != 7 || len(first.Messages) != 1 {
		t.Fatalf("offscreen anchor: %+v", first)
	}
	e.refreshMouseHover(x+4, 0)
	if got := e.HoverState(); got.Col != first.Col {
		t.Fatalf("anchor moved within range: %+v", got)
	}
}

func BenchmarkDiagnosticHoverPrevious(b *testing.B) {
	e := newInlayTestEditor(b, "abcdefghijklmnop")
	ds := make([]insight.LSPDiagnostic, 1000)
	for i := range ds {
		ds[i] = insight.LSPDiagnostic{Line: 0, Col: 2, EndCol: 12, Severity: DiagError, Message: "diagnostic"}
	}
	e.SetDiagnostics(testDiagnosticFacts(e, ds))
	renderTestInlays(e, 40, 8, false)
	x := e.gutterWidth()
	b.ReportAllocs()

	for i := 0; b.Loop(); i++ {
		px := x + 3 + i%8
		if e.inlineInsertionAt(px, 0) {
			e.ClearHover()
			continue
		}
		pos, ok := e.mouseToPosition(px, 0)
		if !ok {
			e.ClearHover()
			continue
		}
		diags := e.diagnosticsAt(pos.Line, pos.Col)
		if len(diags) == 0 {
			e.ClearHover()
			continue
		}
		msgs := make([]string, 0, len(diags))
		severity := 0
		for _, d := range diags {
			msgs = append(msgs, d.Message)
			if d.Severity > severity {
				severity = d.Severity
			}
		}
		e.SetHover(px, 0, pos.Line, pos.Col, severity, msgs)
	}
}
