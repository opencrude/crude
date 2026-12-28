package markdownlive

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

const htmlDocument = "Top\n" +
	"\n" +
	"<p align=\"center\">\n" +
	"  <strong>Bold words</strong><br>\n" +
	"  Next &amp; line\n" +
	"</p>\n" +
	"\n" +
	"<h1 align=\"center\">Crude</h1>\n" +
	"\n" +
	"Press <kbd>Ctrl</kbd>+<kbd>K</kbd><br>\n" +
	"then List<T> stays.\n" +
	"\n" +
	"<p><a href=\"https://example.com/r\"><img alt=\"Latest release\" src=\"https://img.shields.io/x.svg\"></a></p>\n" +
	"\n" +
	"<script>alert(1)</script>\n" +
	"\n" +
	"<details>\n" +
	"<summary>More</summary>\n" +
	"\n" +
	"Hidden *text*\n" +
	"\n" +
	"</details>\n" +
	"\n" +
	"Water is H<sub>2</sub>O and x<sup>2</sup>.\n" +
	"\n" +
	"<p>E = mc<sup>2</sup></p>\n"

// rowWith returns the screen row whose trimmed text is want.
func rowWith(rows []string, want string) (string, bool) {
	for _, r := range rows {
		if strings.TrimSpace(r) == want {
			return r, true
		}
	}
	return "", false
}

func centered(t *testing.T, rows []string, want string, width int) {
	t.Helper()
	r, ok := rowWith(rows, want)
	if !ok {
		t.Fatalf("no row shows %q:\n%s", want, strings.Join(rows, "\n"))
	}
	left := len(r) - len(strings.TrimLeft(r, " "))
	if mid := (width - len([]rune(want))) / 2; left < mid-2 || left > mid+2 {
		t.Fatalf("%q starts at column %d, not centered in %d columns", want, left, width)
	}
}

// A block that shows nothing, such as a script, keeps its source as a quiet
// row in the editor, so that the caret can still reach it.
func TestHTMLBlocksShowWhatGitHubShows(t *testing.T) {
	v, _ := testView(t, htmlDocument, 62, 60)
	defer v.Close()
	rows := screen(v)
	all := strings.Join(rows, "\n")
	width := textWidth(rows)
	centered(t, rows, "Bold words", width)
	centered(t, rows, "Next & line", width)
	centered(t, rows, "# Crude", width)
	for _, want := range []string{"Press Ctrl+K", "then List<T> stays.", "Latest release", "▾ More", "Hidden text", "Water is H₂O and x².", "E = mc²"} {
		if !strings.Contains(all, want) {
			t.Fatalf("the document does not show %q:\n%s", want, all)
		}
	}
	for _, gone := range []string{"<p", "<strong", "<br", "&amp;", "<kbd", "<img", "shields.io", "<summary"} {
		if strings.Contains(all, gone) {
			t.Fatalf("the document shows %q away from the caret:\n%s", gone, all)
		}
	}
}

func TestCaretInAnHTMLBlockEditsEachLineInPlace(t *testing.T) {
	v, ed := testView(t, htmlDocument, 62, 60)
	defer v.Close()
	at := strings.Index(htmlDocument, "Bold")
	ed.SetCursorOffset(at)
	rows := screen(v)
	all := strings.Join(rows, "\n")
	for _, want := range []string{`<p align="center">`, "<strong>Bold words</strong><br>", "Next &amp; line", "</p>"} {
		if _, ok := rowWith(rows, want); !ok {
			t.Fatalf("the active block has no row for the line %q:\n%s", want, all)
		}
	}
	// The other blocks stay as they show.
	if strings.Contains(all, "<h1") || !strings.Contains(all, "Crude") {
		t.Fatalf("a block away from the caret shows its source:\n%s", all)
	}
	// The text keeps its look: bold stays bold.
	found := false
	for i := range v.layouts {
		for _, r := range v.rows(i) {
			for _, c := range r.cells {
				if c.text == "B" && c.attr&1 != 0 && c.src >= 0 {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("bold text lost its style on the line being edited")
	}
	// Typing changes the source at the caret.
	if err := ed.ReplaceSource(at, at, "X", at+1); err != nil {
		t.Fatal(err)
	}
	if _, ok := rowWith(screen(v), "<strong>XBold words</strong><br>"); !ok {
		t.Fatalf("typing did not edit the line in place:\n%s", strings.Join(screen(v), "\n"))
	}
	// Away again, the block shows its result.
	ed.SetCursorOffset(0)
	if _, ok := rowWith(screen(v), "XBold words"); !ok {
		t.Fatalf("the edited block does not show again:\n%s", strings.Join(screen(v), "\n"))
	}
}

func TestInlineHTMLMarkupShowsOnlyOnTheEditedLine(t *testing.T) {
	v, ed := testView(t, htmlDocument, 62, 60)
	defer v.Close()
	ed.SetCursorOffset(strings.Index(htmlDocument, "Press"))
	all := strings.Join(screen(v), "\n")
	if !strings.Contains(all, "Press <kbd>Ctrl</kbd>+<kbd>K</kbd><br>") || !strings.Contains(all, "then List<T> stays.") {
		t.Fatalf("the edited line does not show its tags:\n%s", all)
	}
}

func TestHTMLInRepliesReadsLikeTheDocument(t *testing.T) {
	rows, _, _ := Reader{}.ReadRows(htmlDocument+"\n| a | b |\n|---|---|\n| one<br>two | x |\n", 60)
	var lines []string
	for _, r := range rows {
		var b strings.Builder
		for _, run := range r.Runs {
			b.WriteString(run.Text)
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	all := strings.Join(lines, "\n")
	centered(t, lines, "# Crude", 60)
	for _, want := range []string{"Bold words", "Next & line", "Press Ctrl+K", "Latest release", "Hidden text"} {
		if !strings.Contains(all, want) {
			t.Fatalf("a reply does not show %q:\n%s", want, all)
		}
	}
	for _, gone := range []string{"<p", "<strong", "<br", "alert", "</details"} {
		if strings.Contains(all, gone) {
			t.Fatalf("a reply shows %q:\n%s", gone, all)
		}
	}
	// A line break in a table cell starts a new line in that cell.
	one, two := slices.IndexFunc(lines, func(s string) bool { return strings.Contains(s, "one") }),
		slices.IndexFunc(lines, func(s string) bool { return strings.Contains(s, "two") })
	if one < 0 || two != one+1 {
		t.Fatalf("a table cell ignored <br>:\n%s", all)
	}
	// The remote badge keeps its address as a link.
	linked := false
	for _, r := range rows {
		for _, run := range r.Runs {
			if strings.TrimSpace(run.Text) != "" && strings.Contains("Latest release", run.Text) && run.Link != nil && run.Link.Target() == "https://example.com/r" {
				linked = true
			}
		}
	}
	if !linked {
		t.Fatal("the badge description does not open the enclosing link")
	}
}

func TestHTMLImagesDrawCenteredAtTheirSize(t *testing.T) {
	src := "# Top\n\n<p align=\"center\">\n  <img src=\"icon.png\" width=\"96\" height=\"96\" alt=\"Icon\">\n</p>\n\nAfter\n"
	v, _ := testView(t, src, 62, 30)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(recordingPictures{fakePictures{graphics: true}})
	// The author's size is reserved while the picture loads.
	screen(v)
	var waiting int
	for _, r := range v.rows(1) {
		for _, c := range r.cells {
			if c.loading && c.pic != nil {
				waiting = c.pic.Rows
			}
		}
	}
	if waiting != 6 {
		t.Fatalf("the image reserved %d rows, not the 6 its height asks for", waiting)
	}
	settle(t, v, msgs)
	found := false
	for _, r := range v.rows(1) {
		col := 0
		for _, c := range r.cells {
			if c.pic != nil && !c.loading {
				found = true
				if mid := (textWidth(screen(v)) - c.pic.Cols) / 2; col < mid-2 || col > mid+2 {
					t.Fatalf("the picture starts at column %d, not centered", col)
				}
				if c.link != "icon.png" {
					t.Fatalf("the picture opens %q", c.link)
				}
			}
			col += int(c.width)
		}
	}
	if !found {
		t.Fatal("the local image did not draw")
	}
}

// recordingPictures draws images at the size asked for.
type recordingPictures struct{ fakePictures }

func (recordingPictures) Image(_ context.Context, _ string, maxCols, maxRows int) (*ui.Picture, error) {
	return ui.NewPicture(maxCols, maxRows, nil, nil), nil
}

// textWidth is the width of the text: the length of a heading's rule.
func textWidth(rows []string) int {
	for _, r := range rows {
		if t := strings.TrimSpace(r); t != "" && strings.Trim(t, "━") == "" {
			return len([]rune(t))
		}
	}
	return 0
}

// On a phone-size pane every row, rendered or being edited, stays inside
// the pane, and the caret can still reach every line of an HTML block.
func TestHTMLFitsNarrowPanes(t *testing.T) {
	for _, width := range []int{14, 20, 32} {
		v, ed := testView(t, htmlDocument, width, 12)
		for _, caret := range []int{0, strings.Index(htmlDocument, "Bold"), strings.Index(htmlDocument, "Crude")} {
			ed.SetCursorOffset(caret)
			for _, r := range screen(v) {
				if w := len([]rune(r)); w > width {
					t.Fatalf("a %d-column row is wider than its %d-column pane: %q", w, width, r)
				}
			}
		}
		v.Close()
		rows, _, _ := Reader{}.ReadRows(htmlDocument, width)
		for _, r := range rows {
			w := 0
			for _, run := range r.Runs {
				w += len([]rune(run.Text))
			}
			if w > width {
				t.Fatalf("a reply row of %d columns is wider than %d", w, width)
			}
		}
	}
}

// Arrows reach every line of an HTML block, including lines that hold only
// tags, and leave it again. Entering the block shows its tag lines, so the
// line of its first tag is one step up from its first text.
func TestArrowsReachEveryLineOfAnHTMLBlock(t *testing.T) {
	for _, width := range []int{62, 20} {
		v, ed := testView(t, htmlDocument, width, 40)
		ed.PlaceCaret(0, false)
		seen := map[int]bool{}
		for _, k := range []string{"down", "down", "up", "down", "down", "down", "down", "down", "down"} {
			v.HandleKey(key(k))
			_, c := ed.CaretOffsets()
			seen[strings.Count(htmlDocument[:c], "\n")] = true
		}
		for line := 2; line <= 7; line++ {
			if !seen[line] {
				t.Fatalf("at %d columns the caret never reached line %d (reached %v)", width, line, seen)
			}
		}
		v.Close()
	}
}

// A large drawn heading is centered as one picture: the room before it is
// part of the row before its glyphs are drawn.
func TestCenteredHTMLHeadingDrawsCentered(t *testing.T) {
	v, _ := testView(t, "# Left\n\n<h1 align=\"center\">Crude</h1>\n", 80, 20)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	settle(t, v, msgs)
	// The picture is painted from the row's first column, so the room
	// before the words must be part of it.
	lead := func(block int) (int, bool) {
		for _, r := range v.rows(block) {
			if r.heading == nil || r.heading.lower || r.heading.pic == nil {
				continue
			}
			n := 0
			for _, c := range r.cells {
				if c.src >= 0 || c.text != " " {
					break
				}
				n++
			}
			words := 0
			for _, c := range r.cells[n:] {
				if c.src >= 0 {
					words += int(c.width)
				}
			}
			if want := (n + words) * r.heading.scale / 100; r.heading.pic.Cols < want-1 {
				t.Fatalf("the heading picture is %d columns, so it does not hold the %d columns before its words", r.heading.pic.Cols, n)
			}
			return n, true
		}
		return 0, false
	}
	left, ok := lead(0)
	if !ok || left != 0 {
		t.Fatalf("the Markdown heading is not a drawn heading at the margin (%d, %v)", left, ok)
	}
	center, ok := lead(1)
	if !ok {
		t.Fatal("the HTML heading is not drawn large")
	}
	if columns := v.Bounds().W * 100 / 200; center < columns/2-8 || center > columns/2 {
		t.Fatalf("the centered heading starts after %d of %d heading columns", center, columns)
	}
}
