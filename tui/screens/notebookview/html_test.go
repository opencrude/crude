package notebookview

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"crude/tui/ui"

	tea "charm.land/bubbletea/v2"
)

const pandasHTML = `<div>
<style scoped>
    .dataframe tbody tr th:only-of-type { vertical-align: middle; }
    .dataframe thead th { text-align: right; }
</style>
<table border="1" class="dataframe">
  <thead>
    <tr style="text-align: right;">
      <th></th>
      <th>name</th>
      <th>score</th>
      <th>ratio</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <th>0</th>
      <td>alice</td>
      <td>10</td>
      <td>0.5</td>
    </tr>
    <tr>
      <th>1</th>
      <td>bob</td>
      <td>200</td>
      <td>NaN</td>
    </tr>
  </tbody>
</table>
<p>2 rows × 3 columns</p>
</div>`

// texts gives the text of painted rows, each led by its offset.
func texts(rows []paintRow) []string {
	var out []string
	for _, r := range rows {
		var b strings.Builder
		b.WriteString(strings.Repeat(" ", r.x))
		for _, sp := range r.line.Spans {
			b.WriteString(sp.Text)
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}
	return out
}

func htmlText(t *testing.T, src string, width int) []string {
	t.Helper()
	s := New(nil, "pane/test", func(tea.Msg) {})
	t.Cleanup(s.Close)
	rows, pending := (&cellMedia{s: s}).htmlRows(parseHTML(src), width)
	if pending {
		t.Fatal("rows are pending")
	}
	return texts(rows)
}

func TestHTMLPandasTable(t *testing.T) {
	got := htmlText(t, pandasHTML, 60)
	want := []string{
		"   name   score  ratio",
		"─  ─────  ─────  ─────",
		"0  alice     10    0.5",
		"1  bob      200    NaN",
		"",
		"2 rows × 3 columns",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(strings.Join(got, "\n"), "vertical-align") {
		t.Fatal("the style sheet is shown")
	}
	doc := parseHTML(pandasHTML)
	if !doc.structured() || !slices.ContainsFunc(doc.blocks, func(b htmlBlock) bool { return b.kind == blockTable }) {
		t.Fatal("a table is not structured")
	}
}

func TestHTMLHeaderCellsAreBold(t *testing.T) {
	s := New(nil, "pane/test", func(tea.Msg) {})
	defer s.Close()
	rows, _ := (&cellMedia{s: s}).htmlRows(parseHTML(pandasHTML), 60)
	bold := false
	for _, sp := range rows[0].line.Spans {
		if strings.TrimSpace(sp.Text) == "name" && sp.Attr&1 != 0 {
			bold = true
		}
	}
	if !bold {
		t.Fatalf("header spans = %+v", rows[0].line.Spans)
	}
}

func TestHTMLSpannedCells(t *testing.T) {
	src := `<table>
<thead><tr><th></th><th colspan="2">group</th></tr>
<tr><th>key</th><th>a</th><th>b</th></tr></thead>
<tbody><tr><th rowspan="2">x</th><td>1</td><td>2</td></tr>
<tr><td>3</td><td>4</td></tr></tbody></table>`
	got := htmlText(t, src, 60)
	want := []string{
		"     group",
		"key  a   b",
		"───  ─  ──",
		"x    1   2",
		"     3   4",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestHTMLWideTableIsClipped(t *testing.T) {
	var b strings.Builder
	b.WriteString("<table><tr>")
	for i := range 12 {
		b.WriteString("<th>column")
		b.WriteString(itoa(i))
		b.WriteString("</th>")
	}
	b.WriteString("</tr><tr>")
	for range 12 {
		b.WriteString("<td>1</td>")
	}
	b.WriteString("</tr></table>")
	got := htmlText(t, b.String(), 40)
	for _, row := range got[:3] {
		if w := len([]rune(row)); w > 40 {
			t.Fatalf("row %q is %d wide", row, w)
		}
		if !strings.HasSuffix(row, "›") {
			t.Fatalf("row %q has no clip marker", row)
		}
	}
	if !containsRow(got, "The table is wider than the cell:") {
		t.Fatalf("no note of the cut columns:\n%s", strings.Join(got, "\n"))
	}
}

func writeNumberRow(b *strings.Builder, n int) {
	b.WriteString("<tr><td>")
	b.WriteString(itoa(n))
	b.WriteString("</td></tr>")
}

func TestHTMLLongTableIsCut(t *testing.T) {
	var b strings.Builder
	b.WriteString("<table>")
	for i := range maxTableRows + 20 {
		writeNumberRow(&b, i)
	}
	b.WriteString("</table>")
	got := htmlText(t, b.String(), 40)
	if !containsRow(got, "20 more rows are hidden.") {
		t.Fatalf("no note of the hidden rows: %q", got[len(got)-3:])
	}
}

func TestHTMLBlocks(t *testing.T) {
	src := `<h2>Title</h2><p>Some <b>bold</b> and <i>slanted</i> text<br>next line</p>
<ul><li>one</li><li>two<ul><li>inner</li></ul></li></ul>
<ol><li>first</li><li>second</li></ol>
<pre>  code
    indented</pre><hr><blockquote>quoted</blockquote>
<script>alert(1)</script><p>after</p>`
	got := htmlText(t, src, 40)
	want := []string{
		"Title", "", "Some bold and slanted text", "next line", "",
		"• one", "• two", "  ◦ inner", "", "1. first", "2. second", "",
		"  code", "    indented", "", "────────────────────────────────────────", "", "  quoted", "", "after",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestHTMLLinksAreSafe(t *testing.T) {
	doc := parseHTML(`<p><a href="https://example.com/x">site</a> <a href="javascript:alert(1)">bad</a></p>`)
	s := New(nil, "pane/test", func(tea.Msg) {})
	defer s.Close()
	rows, _ := (&cellMedia{s: s}).htmlRows(doc, 40)
	var links []string
	for _, sp := range rows[0].line.Spans {
		if sp.Link != nil {
			links = append(links, sp.Text+"="+sp.Link.Target())
		}
	}
	if len(links) != 1 || links[0] != "site=https://example.com/x" {
		t.Fatalf("links = %q", links)
	}
}

func TestHTMLLinkClickOpensTheWebPage(t *testing.T) {
	hs := newHarness(t, 80, 20)
	hs.open(notebook(testCell{typ: "code", source: "show()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/html": `<h3>Links</h3><p><a href="https://example.com/docs">docs</a></p>`, "text/plain": "x"}}}}))
	rows := hs.paint()
	for y, row := range rows {
		x := strings.Index(row, "docs")
		if x < 0 {
			continue
		}
		x = len([]rune(row[:x]))
		res := hs.s.click(x, y)
		if res.Action == nil || res.Action.ID != ui.WebLinkActionID || res.Action.Payload != "https://example.com/docs" {
			t.Fatalf("click result = %+v", res)
		}
		return
	}
	t.Fatalf("no link painted:\n%s", joinRows(rows))
}

func TestHTMLPreferredOnlyWhenStructured(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(
		testCell{typ: "code", source: "a", count: 1, outputs: []map[string]any{
			{"output_type": "execute_result", "execution_count": 1, "metadata": map[string]any{}, "data": map[string]any{
				"text/html": "<span>html words</span>", "text/plain": "plain words"}}}},
		testCell{typ: "code", source: "b", count: 2, outputs: []map[string]any{
			{"output_type": "execute_result", "execution_count": 2, "metadata": map[string]any{}, "data": map[string]any{
				"text/html": pandasHTML, "text/plain": "  name score ratio"}}}},
	))
	rows := hs.paint()
	if !containsRow(rows, "plain words") || containsRow(rows, "html words") {
		t.Fatalf("plain HTML replaced the text:\n%s", joinRows(rows))
	}
	if !containsRow(rows, "0  alice     10    0.5") || containsRow(rows, "  name score ratio") {
		t.Fatalf("the table is not shown:\n%s", joinRows(rows))
	}
}

func TestHTMLImageUsesThePicturePath(t *testing.T) {
	hs := newHarness(t, 80, 30)
	pictures := &fakePictures{}
	hs.s.SetPictures(pictures)
	png := base64.StdEncoding.EncodeToString([]byte("png bytes"))
	hs.open(notebook(testCell{typ: "code", source: "img()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/html": `<p>Plot</p><img src="data:image/png;base64,` + png + `" alt="plot"><img src="https://example.com/a.png" alt="remote">`}}}}))
	hs.pump(func() bool { return !containsRow(hs.paint(), "Drawing the image…") })
	rows := hs.paint()
	if !containsRow(rows, "▀▀▀▀▀▀") {
		t.Fatalf("the picture is not painted:\n%s", joinRows(rows))
	}
	if !containsRow(rows, "Image: remote") {
		t.Fatalf("a remote image is not named:\n%s", joinRows(rows))
	}
	pictures.mu.Lock()
	defer pictures.mu.Unlock()
	for _, seen := range pictures.seen {
		if strings.HasPrefix(seen, "https:") {
			t.Fatal("a remote image was asked for")
		}
	}
}

func TestLargeHTMLIsReadOnAWorker(t *testing.T) {
	var b strings.Builder
	b.WriteString("<table><tr><th>n</th></tr>")
	for i := 0; b.Len() <= htmlInlineBytes; i++ {
		writeNumberRow(&b, i)
	}
	b.WriteString("</table>")
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "big", count: 1, outputs: []map[string]any{
		{"output_type": "execute_result", "execution_count": 1, "metadata": map[string]any{}, "data": map[string]any{
			"text/html": b.String(), "text/plain": "plain"}}}}))
	// The text shows while a worker reads the HTML.
	if !containsRow(hs.paint(), "plain") {
		t.Fatalf("the text is not shown first:\n%s", joinRows(hs.paint()))
	}
	gen := hs.s.mediaGen
	hs.pump(func() bool { return hs.s.mediaGen > gen })
	rows := hs.paint()
	if !containsRow(rows, "─") || containsRow(rows, "plain") {
		t.Fatalf("the table is not shown:\n%s", joinRows(rows))
	}
}

func TestLargeHTMLWithoutTextShowsAPlaceholder(t *testing.T) {
	big := "<pre>" + strings.Repeat("line\n", htmlInlineBytes/4) + "</pre>"
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "big", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{"text/html": big}}}}))
	if !containsRow(hs.paint(), "Reading the HTML output…") {
		t.Fatalf("no placeholder:\n%s", joinRows(hs.paint()))
	}
	hs.pump(func() bool { return !containsRow(hs.paint(), "Reading the HTML output…") })
	if !containsRow(hs.paint(), "line") {
		t.Fatalf("the text is not shown:\n%s", joinRows(hs.paint()))
	}
}

func TestHTMLWithoutTextFallsBack(t *testing.T) {
	hs := newHarness(t, 80, 24)
	hs.open(notebook(testCell{typ: "code", source: "w", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/html": "<script>x()</script><style>p{}</style>"}}}}))
	if !containsRow(hs.paint(), "This HTML output has no text that the terminal can show.") {
		t.Fatalf("no note:\n%s", joinRows(hs.paint()))
	}
}

func TestHTMLParserBoundsBadInput(t *testing.T) {
	deep := strings.Repeat("<div>", maxHTMLDepth*2) + "deep" + strings.Repeat("</div>", maxHTMLDepth*2)
	doc := parseHTML(deep)
	if doc == nil {
		t.Fatal("no document")
	}
	if doc := parseHTML(strings.Repeat("<p>x</p>", maxHTMLBlocks+10)); !doc.cut || len(doc.blocks) > maxHTMLBlocks {
		t.Fatalf("blocks = %d, cut = %v", len(doc.blocks), doc.cut)
	}
	if doc := parseHTML("<table><tr><td colspan=999999>x</td></tr></table>"); doc == nil {
		t.Fatal("no document for a huge colspan")
	}
}
