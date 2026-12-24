package chatprojection

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

func largeGoPatch(name string, lines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "```diff\n--- a/%[1]s.go\n+++ b/%[1]s.go\n@@ -0,0 +1,%[2]d @@\n", name, lines)
	for i := range lines {
		fmt.Fprintf(&b, "+func %sHelper%d(value int) (string, error) { return fmt.Sprint(value), nil }\n", name, i)
	}
	return b.String() + "```\n"
}

func awaitDiffSyntax(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for DiffSyntaxBusy() {
		if time.Now().After(deadline) {
			t.Fatal("background diff lexing never finished")
		}
		time.Sleep(time.Millisecond)
	}
}

func syntaxColored(rows []PaintLine) bool {
	for _, row := range rows {
		for _, span := range row.Spans {
			if span.FGSet && strings.Contains(span.Text, "Helper") {
				return true
			}
		}
	}
	return false
}

// History materialization renders file edits expanded on the UI goroutine.
// A large edit must not lex there: it paints its diff immediately without
// syntax colors, keeps exactly the same rows, and gains the colors once the
// background lexer finishes.
func TestLargeDiffLexesOffTheCallerAndKeepsGeometry(t *testing.T) {
	raw := strings.TrimSuffix(strings.TrimPrefix(largeGoPatch(t.Name()[4:24], 160), "```diff\n"), "```\n")
	first, pending := buildBandedDiffRows(raw, 100, 104, true, ui.FileLabels{})
	if !pending {
		t.Fatal("a large expanded diff was lexed on the calling goroutine")
	}
	if syntaxColored(first) {
		t.Fatal("pending rows painted syntax colors they could not have")
	}
	awaitDiffSyntax(t)
	second, pending := buildBandedDiffRows(raw, 100, 104, true, ui.FileLabels{})
	if pending || !syntaxColored(second) {
		t.Fatalf("finished lexing did not color the diff (pending=%v)", pending)
	}
	if len(first) != len(second) {
		t.Fatalf("colors changed the row count: %d → %d", len(first), len(second))
	}
	for i := range first {
		if first[i].PlainText() != second[i].PlainText() {
			t.Fatalf("row %d text changed with colors: %q → %q", i, first[i].PlainText(), second[i].PlainText())
		}
	}
}

// A small edit and a collapsed preview stay synchronous, so they never flash.
func TestSmallDiffStaysSynchronous(t *testing.T) {
	raw := "--- a/small.go\n+++ b/small.go\n@@ -1 +1 @@\n-func old() {}\n+func smallHelper() {}\n"
	rows, pending := buildBandedDiffRows(raw, 100, 104, true, ui.FileLabels{})
	if pending || !syntaxColored(rows) {
		t.Fatalf("small diff was not colored synchronously (pending=%v)", pending)
	}
}

type countingDiffLexer struct {
	chroma.Lexer
	calls int
}

func (l *countingDiffLexer) Tokenise(options *chroma.TokeniseOptions, text string) (chroma.Iterator, error) {
	l.calls++
	return l.Lexer.Tokenise(options, text)
}

func TestSmallDiffReflowReusesOnlyMatchingSyntax(t *testing.T) {
	lexer := &countingDiffLexer{Lexer: rendering.MatchLexer("reflow.go")}
	text := fmt.Sprintf("func reflowHelper%d() {}", time.Now().UnixNano())
	paint := func(source string, role ui.SemanticColor) []RowSpan {
		t.Helper()
		cache := make(map[diffSyntaxKey][]RowSpan)
		budget := diffSyntaxSyncBytes
		if !prepareDiffSyntax(lexer, []string{source}, cache, &budget) {
			t.Fatal("small edit did not paint immediately")
		}
		return syntaxDiffSpans(lexer, source, role, cache)
	}
	first := paint(text, ui.ColorDiffDeletion)
	if !syntaxColored([]PaintLine{{Spans: first}}) {
		t.Fatal("missing initial syntax colors")
	}
	first[0].Text = "changed"
	again := paint(text, ui.ColorDiffAddition)
	if got := (PaintLine{Spans: again}).PlainText(); got != text || !syntaxColored([]PaintLine{{Spans: again}}) {
		t.Fatalf("reflow lost text or syntax colors: %q", got)
	}
	for _, span := range again {
		if span.Role != ui.ColorDiffAddition {
			t.Fatal("reflow reused the deletion role")
		}
	}
	if lexer.calls != 1 {
		t.Fatalf("the same edit was lexed %d times", lexer.calls)
	}
	edited := text + " // updated"
	if got := (PaintLine{Spans: paint(edited, ui.ColorDiffAddition)}).PlainText(); got != edited || lexer.calls != 2 {
		t.Fatalf("stale edit: %q, lexer calls %d", got, lexer.calls)
	}
}

// A history page is projected again after an older page arrives or the pane
// width changes. Short source lines still fit, but the bands must be rebuilt.
func BenchmarkSmallDiffReflow(b *testing.B) {
	raw := strings.TrimSuffix(strings.TrimPrefix(largeGoPatch("Reflow", 10), "```diff\n"), "```\n")
	BuildBandedDiffRows(raw, 100, 104, true)
	b.ReportAllocs()
	width := 100
	for b.Loop() {
		width = 220 - width
		rows := BuildBandedDiffRows(raw, width, width+4, true)
		if len(rows) != 10 || !syntaxColored(rows) || rows[0].VisibleWidth() != width+4 {
			b.Fatal("reflow lost colored rows or band width")
		}
	}
}

// A pending edit row repaints like an animating row until its colors arrive,
// and the projection keeps frames coming meanwhile.
func TestPendingDiffRowRepaintsWhenColorsArrive(t *testing.T) {
	msg := conversation.ChatMessage{Role: conversation.RoleTool, ToolName: "apply_patch", ToolArgs: "pending.go", ToolStatus: "success", ToolPreviewPhase: "done",
		Content: "Success. Updated the following files:\nM pending.go\n" + largeGoPatch("Pending", 140)}
	render := func() messageLines {
		return renderToolMessageLines(msg, theme.DefaultDark(), 100, 104, 0, 40, msg.ToolPreviewPhase, DisclosureExpanded)
	}
	first := render()
	if !first.frameSensitive {
		t.Fatal("a row waiting for colors is not repainted when they arrive")
	}
	awaitDiffSyntax(t)
	second := render()
	if second.frameSensitive {
		t.Fatal("a colored row keeps repainting every activity phase")
	}
	if !syntaxColored(second.native) || !reflect.DeepEqual(first.lines, second.lines) {
		t.Fatal("colored repaint changed text or lacks colors")
	}
}
