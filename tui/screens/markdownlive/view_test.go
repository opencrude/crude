package markdownlive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// testView opens text in an editor and shows it in a view w × h.
func testView(t testing.TB, text string, w, h int) (*View, *editor.Editor) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doc.md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	th := theme.DefaultDark()
	ed := editor.New(th)
	if err := ed.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ed.Close() })
	v := New(th, "live", nil)
	v.Bind(ed)
	v.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
	return v, ed
}

// screen paints the view and returns its rows as text, without the
// scrollbar and trailing spaces.
func screen(v *View) []string {
	b := v.Bounds()
	buf := surface.NewCellBuffer(b.W, b.H)
	v.Paint(buf, 0, 0, ui.PaintContext{})
	var out []string
	for y := range b.H {
		var s strings.Builder
		for x := 0; x < b.W-ui.ScrollbarWidth; x++ {
			c := buf.Get(x, y)
			switch {
			case c.Width == 0:
			case c.Content != "":
				s.WriteString(c.Content)
			case c.Char != 0:
				s.WriteRune(c.Char)
			default:
				s.WriteByte(' ')
			}
		}
		out = append(out, strings.TrimRight(s.String(), " "))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "ctrl+enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl}
	case "shift+right":
		return tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift}
	}
	r := []rune(s)
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

func TestLiveShowsRenderedBlocks(t *testing.T) {
	src := "# Title\n\nSome **bold** and *it* text.\n\n- one\n- [ ] task\n- [x] done\n\n> quoted\n\n```go\nfunc main() {}\n```\n\n| a | bb |\n|---|---:|\n| 1 | 2 |\n\n---\n\nend\n"
	v, ed := testView(t, src, 40, 40)
	ed.PlaceCaret(len(src), false)
	got := screen(v)
	t.Logf("\n%s", strings.Join(got, "\n"))
	want := []string{"# Title", "━━━━", "Some bold and it text.", "• one", "[ ] task", "[x] done", "▎ quoted",
		" go", "func main() {}", "┌───┬────┐", "│ a │ bb │", "│ 1 │  2 │", "└───┴────┘", "────────", "end"}
	text := strings.Join(got, "\n")
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(text, "**") || strings.Contains(text, "```") {
		t.Errorf("markup away from the caret must hide:\n%s", text)
	}
}

func TestLiveLongParagraphReleasesScratch(t *testing.T) {
	src := "First **paragraph**.\n\n" + strings.Repeat("second ", 2048) + "end"
	v, ed := testView(t, src, 48, 10)
	for _, at := range []int{1, len(src), 1} {
		ed.PlaceCaret(at, false)
		text := strings.Join(screen(v), "\n")
		if at == 1 && (!strings.Contains(text, "First **paragraph**.") || !strings.Contains(text, "second second")) ||
			at == len(src) && !strings.Contains(text, "end") {
			t.Fatalf("wrong text after moving the caret: %s", text)
		}
		for _, it := range v.scratch[:cap(v.scratch)] {
			if it.c.text != "" || it.c.pic != nil || it.c.link != "" {
				t.Fatal("inline scratch still points to a source revision")
			}
		}
	}
}

func TestLiveEditingShowsOnlyCurrentLineMarkers(t *testing.T) {
	src := "Some **bold** text\nand *more* here.\n\n# Head\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(2, false)
	got := screen(v)
	if got[0] != " Some **bold** text" || got[1] != " and more here." {
		t.Fatalf("editing should reveal delimiters on just this line:\n%q", got)
	}
	ed.PlaceCaret(strings.Index(src, "Head"), false)
	got = screen(v)
	if !strings.Contains(strings.Join(got, "\n"), "# Head") || strings.Contains(strings.Join(got, "\n"), "**") {
		t.Fatalf("the heading must stay rendered:\n%q", got)
	}
}

func TestLiveArrowsReachEditableMarkup(t *testing.T) {
	src := "ab\n\n**cd** e\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(2, false) // end of "ab"
	v.HandleKey(key("right"))
	if _, c := ed.CaretOffsets(); c != 3 {
		t.Fatalf("right to the blank line: %d", c)
	}
	v.HandleKey(key("right"))
	// Move to the first visible marker.
	if _, c := ed.CaretOffsets(); c != 4 {
		t.Fatalf("right onto the line with markup: %d", c)
	}
	v.HandleKey(key("down"))
	_, c := ed.CaretOffsets()
	if c != len(src) {
		t.Fatalf("down past the last line goes to the end: %d", c)
	}
	v.HandleKey(key("up"))
	if _, c := ed.CaretOffsets(); c < 4 || c > 12 {
		t.Fatalf("up returns to the text line: %d", c)
	}
}

func TestLiveTypstListEdits(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"+ one\n+ two\n", "+ one\n+ \n+ two\n"},
		{"1. one\n2. two\n+ three\n", "1. one\n2. \n3. two\n+ three\n"},
		{"/ Term: one\n", "/ Term: one\n/ \n"},
	} {
		v, ed := testView(t, tc.src, 40, 10)
		v.SetSyntax(Typst, "")
		ed.PlaceCaret(strings.IndexByte(tc.src, '\n'), false)
		v.HandleKey(key("enter"))
		if got := string(ed.SourceBytes()); got != tc.want {
			t.Errorf("enter in %q: %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestLiveListEdits(t *testing.T) {
	src := "- one\n- two\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(5, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "- one\n- \n- two\n" {
		t.Fatalf("enter continues the list: %q", got)
	}
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "- one\n\n- two\n" {
		t.Fatalf("enter on an empty item leaves the list: %q", got)
	}
	src = "1. a\n2. b\n3. c\n"
	v, ed = testView(t, src, 40, 10)
	ed.PlaceCaret(4, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "1. a\n2. \n3. b\n4. c\n" {
		t.Fatalf("ordered items number again: %q", got)
	}
	v.HandleKey(key("backspace"))
	if got := string(ed.SourceBytes()); got != "1. a\n\n3. b\n4. c\n" {
		t.Fatalf("backspace removes the marker: %q", got)
	}
	src = "- [ ] task\n"
	v, ed = testView(t, src, 40, 10)
	ed.PlaceCaret(8, false)
	v.HandleKey(key("ctrl+enter"))
	if got := string(ed.SourceBytes()); got != "- [x] task\n" {
		t.Fatalf("ctrl+enter checks the task: %q", got)
	}
	ed.PlaceCaret(len(src)-1, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); !strings.HasPrefix(got, "- [x] task\n- [ ] ") {
		t.Fatalf("a new task item is open: %q", got)
	}
	ed.Undo()
	if got := string(ed.SourceBytes()); got != "- [x] task\n" {
		t.Fatalf("one undo step per edit: %q", got)
	}
}

func TestLiveSelectionDoesNotTriggerListContinuation(t *testing.T) {
	const src = "- replace me\n"
	v, ed := testView(t, src, 40, 10)
	ed.SelectOffsets(2, len(src)-1)
	if handled, _ := v.HandleKey(key("enter")); handled || ed.SelectedText() != "replace me" || string(ed.SourceBytes()) != src {
		t.Fatal("Enter must replace the selection through the editor, not append a list item")
	}
}

func TestLiveCodeWrapKeepsIndentWithText(t *testing.T) {
	v, _ := testView(t, "```bash\n    abcdefghijklmnopqrstuvwxyz\n```\n", 20, 10)
	rows := screen(v)
	if len(rows) < 3 || !strings.Contains(rows[1], "    abc") {
		t.Fatalf("indent became an empty row: %q", rows)
	}
}

func TestLiveQuoteEdits(t *testing.T) {
	src := "> a\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(3, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "> a\n> \n" {
		t.Fatalf("enter continues the quote: %q", got)
	}
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != "> a\n\n" {
		t.Fatalf("enter on an empty quote line leaves it: %q", got)
	}
}

func TestLiveTableEdits(t *testing.T) {
	src := "| a | b |\n|---|---|\n| 1 | 2 |\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(3, false) // in "a"
	v.HandleKey(key("tab"))
	if _, c := ed.CaretOffsets(); c != 7 {
		t.Fatalf("tab goes to the end of the next cell: %d", c)
	}
	v.HandleKey(key("enter"))
	if _, c := ed.CaretOffsets(); c != strings.Index(src, "2")+1 {
		t.Fatalf("enter goes down one row: %d", c)
	}
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); got != src[:len(src)-1]+"\n|   |   |\n" {
		t.Fatalf("enter in the last row adds a row: %q", got)
	}
	v.HandleKey(key("|"))
	if got := string(ed.SourceBytes()); !strings.Contains(got, `| \|  |`) {
		t.Fatalf("a bar in a cell is escaped: %q", got)
	}
	got := screen(v)
	if !strings.Contains(strings.Join(got, "\n"), "│ 1 │ 2 │") {
		t.Fatalf("grid:\n%s", strings.Join(got, "\n"))
	}
}

func TestLiveTypingUpdatesTheView(t *testing.T) {
	src := "# A\n\npara\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(len(src)-1, false)
	if err := ed.ReplaceSource(len(src)-1, len(src)-1, " **x**", len(src)+5); err != nil {
		t.Fatal(err)
	}
	ed.PlaceCaret(0, false)
	got := screen(v)
	if !strings.Contains(strings.Join(got, "\n"), "para x") {
		t.Fatalf("edit must show:\n%s", strings.Join(got, "\n"))
	}
}

func TestLiveRightToLeft(t *testing.T) {
	src := "مرحبا بالعالم\n\nhello\n"
	v, ed := testView(t, src, 30, 10)
	ed.PlaceCaret(len(src), false)
	got := screen(v)
	if !strings.HasPrefix(got[0], "      ") || strings.TrimSpace(got[0]) == "" {
		t.Fatalf("a right-to-left paragraph aligns right:\n%q", got)
	}
	// Move on screen: Left goes on to the next letter of right-to-left text.
	ed.PlaceCaret(0, false)
	v.HandleKey(key("left"))
	if _, c := ed.CaretOffsets(); c != len("م") {
		t.Fatalf("left moves to the next letter on the screen: %d", c)
	}
	v.HandleKey(key("right"))
	if _, c := ed.CaretOffsets(); c != 0 {
		t.Fatalf("right moves back to the first letter: %d", c)
	}
	// The physical left edge of the first row has no preceding row.
	ed.PlaceCaret(len("مرحبا بالعالم"), false)
	v.HandleKey(key("left"))
	if _, c := ed.CaretOffsets(); c != len("مرحبا بالعالم") {
		t.Fatalf("left must stop at the physical edge: %d", c)
	}
	// Follow text order: Right is always forward.
	bidi.SetVisualCaret(false)
	defer bidi.SetVisualCaret(true)
	ed.PlaceCaret(0, false)
	v.HandleKey(key("right"))
	if _, c := ed.CaretOffsets(); c != len("م") {
		t.Fatalf("right moves one letter in text order: %d", c)
	}
}

// A table with a right-to-left header puts its first column on the right,
// and the arrows move through its cells on the screen.
func TestLiveRightToLeftTable(t *testing.T) {
	src := "| ب | د |\n| --- | --- |\n| ج | ه |\n\nend\n"
	v, ed := testView(t, src, 40, 10)
	ed.PlaceCaret(len(src), false)
	got := screen(v)
	row := got[1]
	// The screen shows the letters in their isolated presentation forms.
	if a, b := strings.Index(row, "\ufe8f"), strings.Index(row, "\ufea9"); a < 0 || b < 0 || a < b {
		t.Fatalf("the first column must be on the right:\n%s", strings.Join(got, "\n"))
	}
	body := strings.Index(src, "ج")
	ed.PlaceCaret(body, false)
	v.HandleKey(key("tab"))
	if _, c := ed.CaretOffsets(); c < strings.Index(src, "ه") {
		t.Fatalf("tab must go to the next cell: %d", c)
	}
}

func TestLiveSourceShowsLinesWithNumbers(t *testing.T) {
	src := "package main\n\nfunc main() {\n\tprintln(\"*not bold* # no heading\")\n}\n"
	v, ed := testView(t, src, 60, 12)
	v.SetSyntax(Source, "Go")
	rows := screen(v)
	want := []string{"1 package main", "2", "3 func main() {", "4", "5 }", "6"}
	if len(rows) < len(want) {
		t.Fatalf("rows %q", rows)
	}
	for i, w := range want {
		got := strings.TrimSpace(rows[i])
		if i == 3 {
			if !strings.HasPrefix(got, "4") || !strings.Contains(got, `println("*not bold* # no heading")`) {
				t.Fatalf("row 4 %q shows markup as Markdown", got)
			}
			continue
		}
		if got != w {
			t.Fatalf("row %d %q, want %q (rows %q)", i, got, w, rows)
		}
	}
	// Enter inside code keeps the line's indent.
	ed.PlaceCaret(strings.Index(src, "println"), false)
	ed.PlaceCaret(strings.Index(src, ")\n}")+1, false)
	v.HandleKey(key("enter"))
	if got := string(ed.SourceBytes()); !strings.Contains(got, "\")\n\t\n}") {
		t.Fatalf("enter gave %q", got)
	}
	if rows := screen(v); !strings.HasPrefix(strings.TrimSpace(rows[6]), "7") {
		t.Fatalf("rows after enter %q", rows)
	}
}

func TestScrollThumbUsesMeasuredRowsNotVisibleBytes(t *testing.T) {
	v, _ := testView(t, strings.Repeat("a\n\n", 25)+strings.Repeat(strings.Repeat("b", 90)+"\n\n", 25), 44, 12)
	for i := range v.blocks() {
		v.rows(i)
	}
	screen(v)
	if v.bar == nil {
		t.Fatal("no scroll track")
	}
	_, height := v.bar.ThumbBounds(v.height)
	var total int
	for i := range v.blocks() {
		total += len(v.rows(i))
	}
	if v.bar.Content() != total || v.bar.Viewport() != 12 {
		t.Fatalf("track got %d/%d, expected 12/%d", v.bar.Viewport(), v.bar.Content(), total)
	}
	for y := 0; y < v.height; y++ {
		v.scrollTo(y)
		screen(v)
		_, h := v.bar.ThumbBounds(v.height)
		if h != height {
			t.Fatalf("thumb changed size at %d: %d != %d", y, h, height)
		}
	}
	if v.bar.Offset() != v.bar.MaxOffset() {
		t.Fatal("last thumb position did not reach end")
	}
}

// The live preview shows the matches of the editor's open search where it
// draws the text, the current one in its own color, and none after it closes.
func TestLivePreviewShowsSearchMatches(t *testing.T) {
	v, ed := testView(t, "Plan a **release** now.\n\nThe release is soon.\n", 40, 10)
	fills := func() map[cell.Color]int {
		buf := surface.NewCellBuffer(40, 10)
		v.Paint(buf, 0, 0, ui.PaintContext{})
		counts := map[cell.Color]int{}
		for y := range 10 {
			for x := range 40 {
				counts[buf.Get(x, y).BG]++
			}
		}
		return counts
	}
	current, other := v.tokens.FindMatchFill(true), v.tokens.FindMatchFill(false)
	ed.ConfigureSearch("release", "", editor.SearchOptions{})
	ed.SetSearchOpen(true)
	if got := fills(); got[current] != len("release") || got[other] != len("release") {
		t.Fatalf("the current match covers %d cells and the other %d", got[current], got[other])
	}
	// Find selects its match. The selection does not hide the color of a match.
	ed.SelectOffsets(len("Plan a **"), len("Plan a **release"))
	if got := fills(); got[current] != len("release") || got[other] != len("release") {
		t.Fatalf("a selected match covers %d cells and the other %d", got[current], got[other])
	}
	ed.SelectOffsets(0, 0)
	ed.SetSearchOpen(false)
	if got := fills(); got[current]+got[other] != 0 {
		t.Fatal("a closed search left its colors")
	}
	state := ed.Search()
	last := state.LastCompute
	for range 2 {
		ed.InsertRune('z')
		if got := fills(); got[current]+got[other] != 0 {
			t.Fatal("editing restored closed search colors")
		}
		if state.HasMatches() || !state.LastCompute.Equal(last) {
			t.Fatalf("paint rebuilt %d matches after closing Find", state.MatchCount())
		}
	}
	ed.ConfigureSearch(ed.Search().Query, "", editor.SearchOptions{})
	if got := fills(); got[current] != len("release") || got[other] != len("release") {
		t.Fatal("reopening Find did not highlight the edited source")
	}
}

func BenchmarkLiveClosedFindPaint(b *testing.B) {
	v, ed := testView(b, strings.Repeat("a b c d e f g h i\n\n", 1024), 80, 24)
	buf := surface.NewCellBuffer(80, 24)
	v.Paint(buf, 0, 0, ui.PaintContext{})
	ed.ConfigureSearch(" ", "", editor.SearchOptions{})
	ed.SetSearchOpen(false)
	b.ReportAllocs()
	insert := true
	for b.Loop() {
		b.StopTimer()
		if insert {
			ed.InsertRune('z')
		} else {
			ed.Undo()
		}
		insert = !insert
		b.StartTimer()
		v.Paint(buf, 0, 0, ui.PaintContext{})
	}
}
