package chatprojection_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// fixture holds every construct the renderer knows, with link definitions
// used before they are defined.
const fixture = "# Title\n\nSome *emphasis*, **strong**, ~~gone~~ and `code` with a [link][ref].\n" +
	"Second line of the same paragraph.\n\n" +
	"Heading two\n-----------\n\n" +
	"- one\n- two\n  - nested\n- [x] done\n\n" +
	"1. first\n2. second\n\n" +
	"> quoted\n> text\n\n" +
	"```go\nfunc main() {}\n```\n\n" +
	"    indented code\n\n" +
	"| Name | Value |\n|:-----|------:|\n| a | 1 |\n| b | 2 |\n\n" +
	"---\n\n" +
	"Term\n: Definition\n\n" +
	"![picture](img/a.png) and [file](guide/b.md#L3) and [heading](#title).\n\n" +
	"[ref]: https://example.com/\n"

// spans writes every painted attribute of rows. Blank layout rows are left
// out: the space between blocks is the document's own (one blank row), while
// a whole rendering keeps each block style's margins.
func spans(rows []chatprojection.PaintLine) string {
	var b strings.Builder
	for _, row := range rows {
		if chatprojection.LayoutOnlyRow(row) {
			continue
		}
		for _, span := range row.Spans {
			b.WriteString(span.Text)
			b.WriteString("\x01")
			b.WriteString(string(rune(span.Role)))
			fmt.Fprintf(&b, "%v%v%v%v%v%d", span.FGSet, span.FGColor, span.BGSet, span.BGColor, span.BgRole, span.Attr)
			b.WriteString(span.Copy.String())
			if span.Link != nil {
				b.WriteString(span.Link.Target())
			}
			if span.Action != nil {
				b.WriteString(span.Action.ID)
			}
			b.WriteString("\x02")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func readerRows(text string, width int, links rendering.MarkdownLinks) []chatprojection.PaintLine {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	labels := ui.FileLabels{Paths: links.Project, Tokens: tokens}
	return chatprojection.MarkdownRows(rendering.MakeProjectMarkdown(width, th, labels.LinkLabel), tokens, text, links, nil, width)
}

func TestSparseTableColumnKeepsWholeWordsAfterReflow(t *testing.T) {
	const note = "verify billing reports before sending invoices"
	const input = `| Service endpoint and environment | Checks before deployment | Notes |
| --- | --- | --- |
| service health is tested on each change | require all tests to pass before shipping | — |
| the next service is tested on each change | require all tests to pass before shipping | — |
| service health is tested on each change | require all tests to pass before shipping | ` + note + ` |`
	for _, width := range []int{78, 55, 150, 78} {
		rows := readerRows(input, width, rendering.MarkdownLinks{})
		var last []string
		for _, row := range rows {
			line := row.PlainText()
			if rendering.VisibleWidth(line) > width {
				t.Fatalf("width %d: row overflows: %q", width, line)
			}
			cols := strings.Split(line, "│")
			if len(cols) == 3 {
				if value := strings.TrimSpace(cols[2]); value != "" {
					last = append(last, value)
				}
			}
		}
		if got := strings.Join(last, " "); got != "Notes — — "+note {
			t.Errorf("width %d: last column = %q", width, got)
		}
	}
}

// Rendering a document block by block must paint the same text, styles,
// links, copy sources and actions as rendering it whole, for all read-only
// Markdown readers. The repository's own largest documents are the corpus.
func TestBlockRenderingEqualsWholeDocument(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	docs := []string{fixture}
	for _, path := range []string{"../../AGENTS.md", "../../docs/reference/editor.md", "../../docs/plans/autonomous-code-intelligence.md"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, string(data))
	}
	for i, source := range docs {
		for _, width := range []int{36, 100} {
			md := rendering.MakeMdRenderer(width, th)
			whole, err := md.RenderMapped(source)
			if err != nil {
				t.Fatal(err)
			}
			want := spans(chatprojection.BridgeSourceRows(whole, tokens))
			rows := readerRows(source, width, rendering.MarkdownLinks{})
			if got := spans(rows); got != want {
				gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
				for row := range min(len(gotLines), len(wantLines)) {
					if gotLines[row] != wantLines[row] {
						t.Fatalf("document %d width %d: row %d differs\nblocks: %q\nwhole:  %q", i, width, row, gotLines[row], wantLines[row])
					}
				}
				t.Fatalf("document %d width %d: %d rows, whole document has %d", i, width, len(gotLines), len(wantLines))
			}
			for j, row := range rows {
				if chatprojection.LayoutOnlyRow(row) && (j == 0 || j == len(rows)-1 || chatprojection.LayoutOnlyRow(rows[j-1])) {
					t.Fatalf("document %d: unexpected blank row at %d", i, j)
				}
			}
		}
	}
}

// Each block knows the source line it starts on, including blocks that a
// paragraph turns into (tables, setext headings) and blocks without text.
func TestBlocksStartOnTheirSourceLines(t *testing.T) {
	doc := rendering.MakeMdRenderer(80, theme.DefaultDark()).ParseBlocks(fixture, rendering.MarkdownLinks{})
	lines := strings.Split(fixture, "\n")
	want := []string{"# Title", "Some *emphasis*", "Heading two", "- one", "1. first", "> quoted", "```go", "    indented", "| Name", "---", "Term", "![picture]", "[ref]:"}
	if len(doc.Blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d", len(doc.Blocks), len(want))
	}
	for i, block := range doc.Blocks {
		if !strings.HasPrefix(lines[block.Line], want[i]) {
			t.Fatalf("block %d starts on line %d %q, want %q", i, block.Line, lines[block.Line], want[i])
		}
		if i > 0 && block.Line <= doc.Blocks[i-1].Line {
			t.Fatal("source lines are not increasing")
		}
	}
}

// Relative links open the file the author meant, and a heading link opens
// the heading's line.
func TestDocumentLinksResolveFromTheFile(t *testing.T) {
	rows := readerRows(fixture, 100, rendering.MarkdownLinks{Base: "C:/work/notes", Self: "C:/work/notes/README.md", Project: rendering.NewProjectPaths(`C:\work`)})
	targets := map[string]bool{}
	for _, row := range rows {
		if strings.Contains(row.PlainText(), "C:/work/") {
			t.Fatalf("absolute preview label: %s", row.PlainText())
		}
		for _, span := range row.Spans {
			if span.Link != nil {
				targets[span.Link.Target()] = true
			}
		}
	}
	for _, want := range []string{"C:/work/notes/img/a.png", "C:/work/notes/guide/b.md#L3", "C:/work/notes/README.md#L1", "https://example.com/"} {
		if !targets[want] {
			t.Fatalf("no link to %q in %v", want, targets)
		}
	}
}
