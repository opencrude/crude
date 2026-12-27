package chatprojection

import (
	"image"
	"runtime"
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

func TestFileIconWrapsWithPath(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.ShowIcons, th.Tree.Config.UseNerdFont = true, new(true)
	labels := ui.FileLabels{Paths: rendering.NewProjectPaths("/repo"), Tokens: ui.NewTokenSet(th)}
	const path = "/repo/src/long_filename.go"
	const source = "Read this " + path
	glyph, _ := labels.Tokens.FileIcon(path)
	if glyph == "" {
		t.Fatal("expected a file icon")
	}
	check := func(kind string, width int, rows []PaintLine, linked bool) {
		t.Helper()
		for _, row := range rows {
			_, after, ok := strings.Cut(row.PlainText(), glyph)
			if !ok {
				continue
			}
			if !strings.HasPrefix(strings.TrimSpace(after), "s") {
				t.Fatalf("%s width %d stranded the file icon: %q", kind, width, rowsText(rows))
			}
			if linked {
				for _, span := range row.Spans {
					if span.Link.Target() == path && strings.Contains(span.Text, "s") {
						return
					}
				}
				t.Fatalf("%s lost target on wrapped row: %q", kind, row.PlainText())
			}
			return
		}
		t.Fatalf("%s lost the file icon: %q", kind, rowsText(rows))
	}
	var cache markdownReflowCache
	msg := conversation.ChatMessage{ToolName: "read_file", ToolArgs: path, ToolStatus: conversation.ToolStatusSuccess}
	for width := 11; width <= 30; width++ {
		md := rendering.MakeProjectMarkdown(width, th, labels.LinkLabel)
		check("Markdown", width, MarkdownRows(md, labels.Tokens, source, rendering.MarkdownLinks{}, nil, width), true)
		rows, _ := cache.render(source, "source", md, width, labels.Tokens)
		check("reflow", width, rows, true)
		check("reader", width, ProjectTextRows(source, width, nil, labels), true)
		check("tool", width, buildProjectToolTitleLines(msg, "", 0, width, DisclosureExpanded, labels), false)
		check("diff", width, diffFileHeadings(path, width, labels), true)
	}
}

// fixedPictures prepares a picture for the destinations it knows.
type fixedPictures map[string]*ui.Picture

func (f fixedPictures) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	picture := f[image.Destination]
	if picture == nil || picture.Cols > maxCols {
		return nil, false
	}
	return picture, false
}

func richRows(source string, pictures PictureSource) []PaintLine {
	th := theme.DefaultDark()
	return MarkdownRows(rendering.MakeMdRenderer(40, th), ui.NewTokenSet(th), source, rendering.MarkdownLinks{}, pictures, 40)
}

func rowsText(rows []PaintLine) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = strings.TrimRight(row.PlainText(), " ")
	}
	return strings.Join(lines, "\n")
}

// spanWith returns the first span whose text contains text.
func spanWith(rows []PaintLine, text string) (RowSpan, bool) {
	for _, row := range rows {
		for _, span := range row.Spans {
			if strings.Contains(span.Text, text) {
				return span, true
			}
		}
	}
	return RowSpan{}, false
}

func testPicture(cols, rows int) *ui.Picture {
	return ui.NewPicture(cols, rows, image.NewNRGBA(image.Rect(0, 0, cols*4, rows*8)), nil)
}

// A prepared image takes its own rows before the text of its block, with its
// description beside it; a click on either opens the image's file.
func TestImagesBecomePictureRowsBeforeTheirBlock(t *testing.T) {
	diagram := testPicture(6, 2)
	rows := richRows("Intro paragraph.\n\n![Diagram of the flow](docs/flow.png) The flow ends here.", fixedPictures{"docs/flow.png": diagram})
	first := -1
	for i, row := range rows {
		if picture, line, x := row.Picture(); picture != nil {
			if picture != diagram || x != 0 || line != i-max(first, 0) && first >= 0 {
				t.Fatalf("row %d shows picture %p line %d at %d", i, picture, line, x)
			}
			if first < 0 {
				first = i
			}
		}
	}
	if first < 0 {
		t.Fatalf("no picture rows:\n%s", rowsText(rows))
	}
	text := rowsText(rows)
	intro, after := strings.Index(text, "Intro paragraph."), strings.Index(text, "The flow ends here.")
	captionAt := strings.Index(text, "Diagram of the flow")
	if intro < 0 || after < 0 || captionAt <= intro || captionAt >= after {
		t.Fatalf("the picture is not between the blocks' text:\n%s", text)
	}
	if strings.Count(text, "Diagram of the flow") != 1 {
		t.Fatalf("the description shows twice:\n%s", text)
	}
	caption, ok := spanWith(rows[first:first+1], "Diagram of the flow")
	if !ok || caption.Role != ui.ColorMuted || caption.Action == nil || caption.Action.ID != ui.FileLinkActionID || caption.Action.Payload != "docs/flow.png" {
		t.Fatalf("caption = %+v", caption)
	}
	if LayoutOnlyRow(rows[first+1]) {
		t.Fatal("a picture row without text is treated as layout only")
	}
}

// The chat's Markdown reads the paths with spaces that the file preview reads.
func TestPathsWithSpacesInMessages(t *testing.T) {
	for _, tt := range []struct{ source, dest string }{
		{"![Map](my docs/full size (1).png)", "my docs/full size (1).png"},
		{"![Map](my docs/map.png \"A title\")", "my docs/map.png"},
		{`![Map](C:\My Pics\a b.png) and text`, `C:\My Pics\a b.png`},
		{"- item\n\n  ![Map](my docs/map.png)", "my docs/map.png"},
		{"![Map](<my docs/map.png>)", "my docs/map.png"},
	} {
		rows := richRows(tt.source, fixedPictures{tt.dest: testPicture(6, 2)})
		found := false
		for _, row := range rows {
			picture, _, _ := row.Picture()
			found = found || picture != nil
		}
		if text := rowsText(rows); !found || strings.Contains(text, "](") || strings.Contains(text, "png") {
			t.Errorf("%q shows no picture:\n%s", tt.source, text)
		}
	}
	rows := richRows("Read [the notes](my docs/the notes.md) first.", nil)
	if span, ok := spanWith(rows, "notes"); !ok || span.Link.Target() != "my docs/the notes.md" {
		t.Errorf("the link to a file with spaces is %q in:\n%s", span.Link.Target(), rowsText(rows))
	}
	// Prose in brackets stays as written.
	for _, source := range []string{"See [1](the second part) here", "Use x[0](a * b.length) here"} {
		if text := rowsText(richRows(source, nil)); text != source {
			t.Errorf("%q shows as %q", source, text)
		}
	}
}

// An image that is not prepared stays in the text as a link to its file.
func TestImagesWithoutPicturesStayLinks(t *testing.T) {
	for name, pictures := range map[string]PictureSource{"no source": nil, "not prepared": fixedPictures{}} {
		rows := richRows("![Diagram of the flow](docs/flow.png) The flow.", pictures)
		for _, row := range rows {
			if picture, _, _ := row.Picture(); picture != nil {
				t.Fatalf("%s: a picture showed", name)
			}
		}
		if !strings.Contains(rowsText(rows), "Diagram of the flow") {
			t.Fatalf("%s: the image's description is gone:\n%s", name, rowsText(rows))
		}
	}
}

// A badge opens its page, an embedded image opens in the viewer, and
// a picture that is too wide stays a link.
func TestPictureLinksFollowTheDocument(t *testing.T) {
	badge, embedded := "data:image/png;base64,QkFER0U=", "data:image/png;base64,SUNPTg=="
	pictures := fixedPictures{badge: testPicture(4, 1), embedded: testPicture(3, 1), "wide.png": testPicture(80, 1)}
	rows := richRows("[![build passing]("+badge+")](https://ci.example.test/run) and ![icon]("+embedded+") and ![wide](wide.png)", pictures)
	var actions []*ui.Action
	for _, row := range rows {
		if picture, line, _ := row.Picture(); picture != nil && line == 0 {
			var picked *ui.Action
			for _, span := range row.Spans {
				if strings.TrimSpace(span.Text) == "" && span.Action != nil {
					picked = span.Action
				}
			}
			actions = append(actions, picked)
		}
	}
	if len(actions) != 2 || actions[0] == nil || actions[0].ID != ui.WebLinkActionID || actions[0].Payload != "https://ci.example.test/run" || actions[1] == nil || actions[1].ID != ui.ImageLinkActionID {
		t.Fatalf("picture actions = %+v, want the badge's page, then the image viewer", actions)
	}
	text := rowsText(rows)
	if !strings.Contains(text, "wide") || strings.Contains(text, "QkFER0U") || strings.Contains(text, "ci.example.test/run") {
		t.Fatalf("the text kept a lifted image or its empty link, or lost the wide image:\n%s", text)
	}
}

func TestWorkspaceImageCaptionBeforeAndAfterLoading(t *testing.T) {
	th := theme.DefaultDark()
	labels := ui.FileLabels{Paths: rendering.NewProjectPaths("/project"), Tokens: ui.NewTokenSet(th)}
	md := rendering.MakeProjectMarkdown(80, th, labels.LinkLabel)
	const path = "/project/maps/plan.png"
	const source = "![" + path + "](" + path + ")"
	for _, pictures := range []PictureSource{nil, fixedPictures{path: testPicture(5, 2)}} {
		rows := MarkdownRows(md, labels.Tokens, source, rendering.MarkdownLinks{}, pictures, 80)
		text := rowsText(rows)
		span, found := spanWith(rows, "maps/plan.png")
		if !found || span.Link.Target() != path || strings.Contains(text, "/project/") || strings.Count(text, "maps/plan.png") != 1 {
			t.Errorf("loaded=%v: %q, link %q", pictures != nil, text, span.Link.Target())
		}
	}
}

func TestTableFileLinksKeepDestinationsWithoutEmbeddedPayloads(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	labels := ui.FileLabels{Paths: rendering.NewProjectPaths("/project"), Tokens: ui.NewTokenSet(th)}
	md := rendering.MakeProjectMarkdown(80, th, labels.LinkLabel)
	const source = "| Image | File |\n| --- | --- |\n| ![icon](data:image/png;base64,QUJD) | [/project/a.go](/project/a.go) |\n| ![/project/map.png](/project/map.png) | Map |"
	rows := MarkdownRows(md, labels.Tokens, source, rendering.MarkdownLinks{}, nil, 80)
	text := rowsText(rows)
	if strings.Contains(text, "/project/") || strings.Contains(text, "QUJD") || !strings.Contains(text, "a.go") || !strings.Contains(text, "map.png") {
		t.Fatal(text)
	}
	for _, row := range rows {
		for _, span := range row.Spans {
			if span.Link.Target() == "/project/a.go" && strings.Contains(span.Text, "a.go") {
				return
			}
		}
	}
	t.Fatal("table file link lacks its original destination")
}

// Plain text links the same way in every reader: links look like links and
// run the shell's actions, colored runes keep their color, and copying
// returns the original text.
func TestTextRowsLinkPlainTextAndCopyItExactly(t *testing.T) {
	text := "✕ undefined: Answer (see tui/ui/link.go:12)\nRead https://example.test/errors\tfor more."
	rows := TextRows(text, 40, map[int]ui.SemanticColor{0: ui.ColorError})
	file, ok := spanWith(rows, "tui/ui/link.go:12")
	if !ok || file.Role != ui.LinkRole || file.Attr&ui.LinkAttr == 0 || file.Action == nil || file.Action.ID != ui.FileLinkActionID || file.Action.Payload != "tui/ui/link.go:12" {
		t.Fatalf("file link span = %+v", file)
	}
	web, ok := spanWith(rows, "https://example.test/errors")
	if !ok || web.Action == nil || web.Action.ID != ui.WebLinkActionID {
		t.Fatalf("web link span = %+v", web)
	}
	if mark, ok := spanWith(rows, "✕"); !ok || mark.Role != ui.ColorError || mark.Text != "✕" {
		t.Fatalf("severity mark = %+v", mark)
	}
	var copied strings.Builder
	last := 0
	for _, row := range rows {
		for _, span := range row.Spans {
			if span.Copy.Valid() {
				copied.WriteString(span.Copy.Text.Value[last:span.Copy.Start])
				copied.WriteString(span.Copy.Text.Value[span.Copy.Start:span.Copy.End])
				last = span.Copy.End
			}
		}
	}
	if want := strings.ReplaceAll(text, "\t", "    "); copied.String() != want {
		t.Fatalf("copied %q, want %q", copied.String(), want)
	}
}

func TestReaderResizeKeepsMixedDirectionLinkAndCopySource(t *testing.T) {
	const target = "https://example.test/guide"
	const text = "ראה " + target + " ואז קרא את ההערה."
	rows := ReflowReaderRows(TextRows(text, 80, nil), 12)
	message := MessageRow{Native: rows}
	var linked strings.Builder
	for _, row := range rows {
		message.Lines = append(message.Lines, row.PlainText())
		if row.VisibleWidth() > 12 {
			t.Fatalf("wide row after resize: %q", row.PlainText())
		}
		for _, span := range row.Spans {
			if span.Action != nil && span.Action.ID == ui.WebLinkActionID && span.Action.Payload == target {
				linked.WriteString(span.Text)
			}
		}
	}
	if linked.String() != target {
		t.Fatalf("link after resize = %q, want %q", linked.String(), target)
	}
	if copied := CopySelection([]MessageRow{message}, 0, 0, len(rows), 0); copied != text {
		t.Fatalf("copy after resize = %q, want %q", copied, text)
	}
}

func TestMultilineReaderReflow(t *testing.T) {
	text := strings.TrimSpace(strings.Repeat("שלום עולם\n", 128))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows := ReflowReaderRows(TextRows(text, 20, nil), 4)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 3<<20 {
		t.Errorf("allocated %d bytes for %d bytes of RTL text", used, len(text))
	}
	m := MessageRow{Lines: make([]string, len(rows)), Native: rows}
	if len(rows) != 256 || !ArrangedLine(rows[255], 4).RTL() || CopySelection([]MessageRow{m}, 0, 0, len(rows), 0) != text {
		t.Fatal("lost reading order or source on resize")
	}
}

func BenchmarkMultilineReaderReflow(b *testing.B) {
	text := strings.TrimSpace(strings.Repeat("שלום עולם\n", 128))
	b.ReportAllocs()
	for b.Loop() {
		ReflowReaderRows(TextRows(text, 20, nil), 4)
	}
}

func BenchmarkNarrowStyledReflow(b *testing.B) {
	line := BridgeAnsiLine(strings.Repeat("\x1b[1mx\x1b[0my", 2048), nil)
	b.ReportAllocs()
	for b.Loop() {
		ReflowReaderRows([]PaintLine{line}, 1)
	}
}

func BenchmarkReaderFittingLines(b *testing.B) {
	lines := make([]PaintLine, 500)
	for i := range lines {
		lines[i].Spans = []RowSpan{{Text: "No wrapping needed."}}
	}
	b.ReportAllocs()
	for b.Loop() {
		rows, cut := ReflowReaderWindow(lines, 80, 1000, true)
		if cut || len(rows) != len(lines) {
			b.Fatal("lost rows")
		}
	}
}
