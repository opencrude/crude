package viewmodel

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/chatprojection"
	"crude/tui/imagepreview"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/types/statuscenter"
	"crude/workspace/eventbus"
)

type pictureHandoff struct {
	started chan struct{}
	ended   chan struct{}
	release chan struct{}
}

func (s pictureHandoff) Send(msg any) { s.SendContext(context.Background(), msg) }

func (s pictureHandoff) SendContext(ctx context.Context, msg any) bool {
	switch msg.(type) {
	case markdownlive.PictureMsg, markdownview.RenderedMsg:
		s.started <- struct{}{}
		select {
		case <-ctx.Done():
			s.ended <- struct{}{}
		case <-s.release:
		}
		return false
	}
	return true
}

func TestDocumentCloseRetiresPictureDelivery(t *testing.T) {
	for _, file := range []string{"guide.md", "diagram.svg"} {
		t.Run(file, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 96, 25)
			md, _ := openMarkdownFile(t, app, ws.RootPath, file, "Start")
			sink := pictureHandoff{make(chan struct{}, 8), make(chan struct{}, 8), make(chan struct{})}
			defer close(sink.release)
			app.eventBus.SetSink(sink)
			defer app.eventBus.SetSink(nil)
			text := "\n\n![Photo](" + testPNGData(t) + ")"
			if err := app.EditorState.Editor.ReplaceSource(5, 5, text, 0); err != nil {
				t.Fatal(err)
			}
			app.paintShellFrame()
			select {
			case <-sink.started:
				md.Close()
				select {
				case <-sink.ended:
				case <-time.After(5 * time.Second):
					t.Fatal("the delivery can still block after closing the document")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("picture did not reach the shell")
			}
		})
	}
}

// Every surface follows one rich-content contract: links open through the
// shell and the images a document names show as pictures. These journeys use
// the product's entry points; only language servers are fakes.
// See docs/reference/rich-content.md.

// richTestPNG is a w × h image, red on top and blue below.
func richTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.NRGBA{R: 220, G: 40, B: 40, A: 255}
			if y >= h/2 {
				c = color.NRGBA{R: 40, G: 40, B: 220, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testPNGData(t *testing.T) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(richTestPNG(t, 32, 32))
}

// Hit the painted lower row, not the Markdown label or the first caret stop.
func clickRenderedPicture(t *testing.T, app *App, rect ui.Rect) {
	t.Helper()
	app.paintShellFrame()
	buf := app.mainSurf.Buffer()
	for y := rect.Y + rect.H - 1; y >= rect.Y; y-- {
		for x := rect.X; x < rect.X+rect.W; x++ {
			g := buf.Get(x, y)
			if g.Char != '▀' && g.Content != "▀" && g.Char != '▄' && g.Content != "▄" {
				continue
			}
			_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			runAppCommand(t, app, cmd)
			if app.activeImageView() != nil {
				t.Fatal("image opened before release")
			}
			_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
			runAppCommand(t, app, cmd)
			if app.activeImageView() == nil {
				t.Fatalf("click at %d,%d did not open the rendered image", x, y)
			}
			return
		}
	}
	t.Fatal("no painted image cell")
}

func TestMarkdownPictureClickOpensOriginalAndZooms(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		app, ws := newRealShellApp(t)
		paneJourneySize(app, 120, 32)
		dir := filepath.Join(ws.RootPath, "guide")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		png := richTestPNG(t, 800, 400)
		target, file := "full%20size.png", filepath.Join(dir, "full size.png")
		if embedded {
			target = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		} else if err := os.WriteFile(file, png, 0600); err != nil {
			t.Fatal(err)
		}
		src := "Introduction\n\n![Map](" + target + ")\n\nEnd."
		md, sink := openMarkdownFile(t, app, dir, "guide.md", src)
		pumpMarkdown(t, app, sink, func() bool { return strings.ContainsAny(liveText(app, md), "▀▄") })
		ed := app.EditorState.Editor
		a, b := ed.CaretOffsets()
		clickRenderedPicture(t, app, app.mainScreenRect(md.PreviewRect()))
		tab := app.Win.ActiveTab()
		if !app.Win.IsFloating(tab.Group) {
			t.Fatal("image did not use the normal image window")
		}
		if embedded && (!isAttachmentWindowPath(tab.Resource.ID) || strings.Contains(tab.Title, "base64")) || !embedded && tab.Resource.ID != file {
			t.Fatal("the viewer lost the source identity")
		}
		_ = app.View()
		before := app.activeImageView().Status()
		if !strings.Contains(before, "800 × 400") {
			t.Fatalf("viewer used a thumbnail: %q", before)
		}
		_, cmd := app.Update(tea.KeyPressMsg{Code: '+', Text: "+"})
		runAppCommand(t, app, cmd)
		if app.activeImageView().Status() == before {
			t.Fatal("zoom did not change")
		}
		runAppCommand(t, app, app.closePopupWindowByID(string(paneWindowID(tab.Group))))
		if x, y := ed.CaretOffsets(); x != a || y != b || ed.Value() != src || app.activeMarkdown() != md {
			t.Fatal("opening the image changed its document, caret or tab")
		}
	}
}

// linkCell finds the cell that links to target in buf.
func linkCell(buf *surface.CellBuffer, target string) (int, int, bool) {
	for y := range buf.Height() {
		for x := range buf.Width() {
			if buf.Get(x, y).Link.Target() == target {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// windowBuffer paints a window's content at its own size.
func windowBuffer(app *App, fw *wm.FloatingWindow) *surface.CellBuffer {
	app.advanceReveals(time.Now().Add(2 * revealDuration))
	app.View()
	w, h := fw.Size()
	surf := surface.NewSurface("rich-content-test", w, h, app.mainSurf.Buffer().Get(0, 0))
	fw.Content.Render(surf, app.renderCtx)
	return surf.Buffer()
}

// clickWindowLink clicks the link to target in a window, as a user does.
func clickWindowLink(t *testing.T, app *App, fw *wm.FloatingWindow, target string) {
	t.Helper()
	x, y, ok := linkCell(windowBuffer(app, fw), target)
	if !ok {
		t.Fatalf("%s is not painted as a link", target)
	}
	wx, wy := fw.Position()
	_, press := app.Update(tea.MouseClickMsg{X: wx + x, Y: wy + y, Button: tea.MouseLeft})
	runAppCommand(t, app, press)
	_, release := app.Update(tea.MouseReleaseMsg{X: wx + x, Y: wy + y, Button: tea.MouseLeft})
	runAppCommand(t, app, release)
}

func expectWebLinkPrompt(t *testing.T, app *App, target, where string) {
	t.Helper()
	if app.webLink == nil || app.webLink.target != target || !app.overlayHost.IsOpen(webLinkOverlay) {
		t.Fatalf("a click on the link in %s did not ask to open %s", where, target)
	}
}

// A link in symbol documentation opens through the shell, exactly as a link
// in the chat does: the web address asks first.
func TestSymbolDocumentationLinksOpenLikeChatLinks(t *testing.T) {
	app, service := symbolHoverTestApp(t, 160, 32)
	service.hover = insight.LSPHover{Text: "Answer returns the value.\n\nRead [the guide](https://example.test/guide).", Markdown: true}
	symbolHoverRest(t, app, 2, 16)
	clickWindowLink(t, app, hoverCardWindow(t, app), "https://example.test/guide")
	expectWebLinkPrompt(t, app, "https://example.test/guide", "symbol documentation")
}

func TestSymbolDocumentationFileLinkOpensTheExactSourceLocation(t *testing.T) {
	app, service := symbolHoverTestApp(t, 80, 24)
	path := filepath.Join(app.ws.RootPath(), "helper.go")
	const source = "package main\n\nfunc Helper() {}\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	service.hover = insight.LSPHover{Text: "Defined in [the helper](helper.go:3:6).", Markdown: true}
	app.composer.input.SetInput("Private draft")
	symbolHoverRest(t, app, 2, 16)
	clickWindowLink(t, app, hoverCardWindow(t, app), "helper.go:3:6")
	ed := app.EditorState.Editor
	if ed == nil || filepath.Clean(ed.FilePath()) != filepath.Clean(path) || ed.Value() != source ||
		ed.CursorLine() != 2 || ed.CursorCol() != 5 {
		t.Fatal("the hover link did not open the helper at line 3, column 6")
	}
	if app.composer.input.Value() != "Private draft" {
		t.Fatal("following a documentation link changed the composer draft")
	}
}

// A read-only prose reader links its text: an operation issue that names a
// web address opens it through the same prompt.
func TestOperationIssueLinksOpenThroughTheShell(t *testing.T) {
	app, _ := newRealShellApp(t)
	paneJourneySize(app, 160, 40)
	app.presentOperationIssue(statuscenter.OperationIssue{Title: "Could not start the tool",
		Summary: "The tool did not start.", Guidance: "Read https://example.test/help for the setup steps."})
	fw := app.windowManager.Window(string(ui.OverlayOperationIssue))
	if fw == nil {
		t.Fatal("the operation issue did not open")
	}
	clickWindowLink(t, app, fw, "https://example.test/help")
	expectWebLinkPrompt(t, app, "https://example.test/help", "an operation issue")
}

// Parameter information and problems are plain text or Markdown from the
// server; both link what they name, as the chat does.
func TestEditorReadersLinkServerText(t *testing.T) {
	th := theme.DefaultDark()
	help := insight.LSPSignatureHelp{Signatures: []insight.LSPSignature{{Label: "func Answer(n int) int",
		Documentation: "See [the spec](https://example.test/spec).", DocumentationMarkdown: true,
		Parameters: []insight.LSPSignatureParameter{{Label: "n int", Documentation: "Defined in tui/ui/link.go:12."}}, ActiveParameter: 0}}}
	rows := signatureHelpRows(help, true, 60, th, nil, nil)
	problems, _ := diagnosticRows([]insight.LSPDiagnostic{{Severity: 1, Message: "undefined: Answer; see https://example.test/errors"}}, 60, ui.FileLabels{})
	for _, want := range []struct {
		rows   []chatprojection.PaintLine
		where  string
		id     string
		target string
	}{
		{rows, "the signature's Markdown", ui.WebLinkActionID, "https://example.test/spec"},
		{rows, "the parameter's text", ui.FileLinkActionID, "tui/ui/link.go:12"},
		{problems, "a problem", ui.WebLinkActionID, "https://example.test/errors"},
	} {
		found := false
		for _, row := range want.rows {
			for _, span := range row.Spans {
				if span.Action != nil && span.Action.ID == want.id && span.Action.Payload == want.target {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%s does not link %s", want.where, want.target)
		}
	}
}

// chatPictureCells counts painted picture cells in the chat.
func chatPictureCells(app *App) int {
	app.paintShellFrame()
	buf := app.mainSurf.Buffer()
	cells := 0
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H; y++ {
		for x := app.chat.rect.X; x < app.chat.rect.X+app.chat.rect.W; x++ {
			if c := buf.Get(x, y); c.Char == '▀' || c.Content == "▀" {
				cells++
			}
		}
	}
	return cells
}

// An image in a chat reply shows as a picture once it is prepared; the
// reply keeps its text, and a terminal that draws images gets a placement.
func TestChatRepliesShowEmbeddedImagesAsPictures(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "picture", Role: conversation.RoleAssistant,
		Content: "Here is the chart.\n\n![Weekly chart](" + testPNGData(t) + ")\n\nIt rises on Friday."})
	pumpMarkdown(t, app, sink, func() bool { return chatPictureCells(app) > 0 })
	text := bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"Here is the chart.", "Weekly chart", "It rises on Friday."} {
		if !strings.Contains(text, want) {
			t.Fatalf("the reply lost %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "base64") {
		t.Fatal("the reply shows the image's data")
	}
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()
	pumpMarkdown(t, app, sink, func() bool { app.paintShellFrame(); return len(contentImages(app.View())) == 1 })
}

func TestChatRenderedPictureOpensWithoutExposingData(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.resetPictures()
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "picture", Role: conversation.RoleAssistant,
		Content: "Chart:\n\n![Weekly chart](" + testPNGData(t) + ")"})
	pumpMarkdown(t, app, sink, func() bool { return chatPictureCells(app) > 0 })
	clickRenderedPicture(t, app, app.chat.rect)
	if !isAttachmentWindowPath(app.Win.ActiveTab().Resource.ID) || strings.Contains(frameText(app), "base64") {
		t.Fatal("the embedded image was treated as a file or web address")
	}
}

// A Markdown file shows the images beside it as pictures.
func TestMarkdownPreviewShowsImagesBesideTheFile(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	if err := os.MkdirAll(filepath.Join(ws.RootPath, "img"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.RootPath, "img", "diagram.png"), richTestPNG(t, 64, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	md, sink := openMarkdownFile(t, app, ws.RootPath, "guide.md", "# Guide\n\n![The diagram](img/diagram.png)\n\nThe text after it.")
	if !app.liveMotion(false) || !strings.Contains(liveText(app, md), "▒") {
		t.Fatal("the pending image has no visible loading animation")
	}
	app.setMarkdownMode(markdownview.Source)
	_ = app.View()
	if app.liveMotion(false) {
		t.Fatal("a hidden preview requested fast frames")
	}
	app.setMarkdownMode(markdownview.Preview)
	_ = app.View()
	if !app.liveMotion(true) {
		t.Fatal("returning to the pending image did not resume animation")
	}
	// The caret starts on the heading, so the image line shows its picture.
	// Without terminal graphics the picture is drawn with half blocks.
	pumpMarkdown(t, app, sink, func() bool { return strings.ContainsAny(liveText(app, md), "▀▄") })
	text := liveText(app, md)
	if app.liveMotion(false) || strings.Contains(text, "![") || strings.Contains(text, "img/diagram.png") || !strings.Contains(text, "The text after it.") {
		t.Fatalf("the live view shows the image's Markdown or lost its text:\n%s", text)
	}
	// The Markdown itself did not change. A watcher invalidates the path,
	// not the pixels of the last version or an unrelated file.
	path := filepath.Join(ws.RootPath, "img", "diagram.png")
	generation := app.images.pictures.generation
	app.reloadCoreModelFiles([]coreprotocol.FileChange{{Path: filepath.Join(ws.RootPath, "other.png")}})
	if generation != app.images.pictures.generation {
		t.Fatal("unrelated file invalidated the pictures")
	}
	if err := os.WriteFile(path, richTestPNG(t, 160, 32), 0600); err != nil {
		t.Fatal(err)
	}
	count := strings.Count(text, "▀") + strings.Count(text, "▄")
	app.reloadCoreModelFiles([]coreprotocol.FileChange{{Path: path}})
	app.presentImmediateFrame()
	pumpMarkdown(t, app, sink, func() bool {
		after := liveText(app, md)
		return strings.Count(after, "▀")+strings.Count(after, "▄") > count
	})
}

// Every spelling of a path with spaces shows its picture, in the preview of a
// document whose own folder and name have spaces too.
func TestPicturePathsWithSpaces(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	dir := filepath.Join(ws.RootPath, "my docs")
	if err := os.MkdirAll(filepath.Join(dir, "my pictures"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "my pictures", "full size (1).png")
	if err := os.WriteFile(file, richTestPNG(t, 64, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(file)
	for i, image := range []string{
		"![Map](my pictures/full size (1).png)",
		"![Map](my pictures/full size (1).png \"A title\")",
		"![Map](<my pictures/full size (1).png>)",
		"![Map](my%20pictures/full%20size%20(1).png)",
		"![Map](" + slash + ")",
		"![Map](" + strings.ReplaceAll(slash, " ", "%20") + ")",
		`<img src="my pictures/full size (1).png" alt="Map">`,
		`<p align="center"><img src="my%20pictures/full%20size%20(1).png" alt="Map"></p>`,
	} {
		t.Run(image, func(t *testing.T) {
			md, sink := openMarkdownFile(t, app, dir, fmt.Sprintf("my guide %d.md", i), "Introduction\n\n"+image+"\n\nEnd.")
			pumpMarkdown(t, app, sink, func() bool { return strings.ContainsAny(liveText(app, md), "▀▄") })
			if text := liveText(app, md); strings.Contains(text, "![") || strings.Contains(text, "full") {
				t.Fatalf("the preview shows the image's Markdown:\n%s", text)
			}
			clickRenderedPicture(t, app, app.mainScreenRect(md.PreviewRect()))
			tab := app.Win.ActiveTab()
			if tab.Resource.ID != file {
				t.Fatalf("the picture opened %q, want %q", tab.Resource.ID, file)
			}
			runAppCommand(t, app, app.closePopupWindowByID(string(paneWindowID(tab.Group))))
		})
	}
}

const svgDiagram = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 320">
<defs>
  <linearGradient id="sky" x2="0" y2="100%"><stop stop-color="#113261"/><stop offset="1" stop-color="#285382"/></linearGradient>
  <pattern id="grid" width="32" height="32" patternUnits="userSpaceOnUse"><path d="M32 0H0V32" stroke="#abd8ff" opacity=".3" fill="none"/></pattern>
  <marker id="tip" markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto"><path d="M0 0L6 3L0 6Z" fill="#ffcc66"/></marker>
  <clipPath id="frame"><rect width="640" height="320" rx="28"/></clipPath>
  <filter id="shadow"><feDropShadow dx="0" dy="5" stdDeviation="3" flood-opacity=".5"/></filter>
</defs>
<g clip-path="url(#frame)">
  <rect width="640" height="320" fill="url(#sky)"/>
  <rect width="640" height="320" fill="url(#grid)"/>
  <path d="M186 211C310 211 320 147 445 147" stroke="#ffcc66" stroke-width="6" fill="none" marker-end="url(#tip)"/>
  <g fill="#e1f8ff" filter="url(#shadow)"><circle cx="123" cy="211" r="63"/><rect x="454" y="103" width="156" height="88" rx="20"/></g>
  <g text-anchor="middle" font-family="Arial, sans-serif" font-weight="bold">
    <text x="320" y="65" font-size="46" fill="white">Build <tspan fill="#ffcc66">pipeline</tspan></text>
    <g fill="#113261" font-size="31"><text x="123" y="222">Test</text><text x="532" y="158">Ship</text></g>
  </g>
</g></svg>`

// Initialize the process-wide compiler before starting a timed UI journey.
// Under -race compilation alone can exceed the event pump's deadline. No
// picture, workspace cache or view is shared with the journey. The native
// file capture and the decoder suite also exercise a cold start.
func initTestSVGRenderer(t *testing.T) {
	t.Helper()
	_, err := imagepreview.Fit(t.Context(), []byte(`<svg width="1" height="1"/>`),
		imagepreview.FitOptions{MaxCols: 1, MaxRows: 1, Protocol: tea.ImageNone})
	if err != nil {
		t.Fatal(err)
	}
}

// BenchmarkSVGDiagramDesktop measures the drawing work on a cache miss at
// the native desktop capture size, including text, pattern and shadow.
func BenchmarkSVGDiagramDesktop(b *testing.B) {
	opts := imagepreview.FitOptions{MaxCols: 88, MaxRows: 25, CellWidth: 12, CellHeight: 26, Fill: true, Protocol: tea.ImageSixel}
	data := []byte(svgDiagram)
	if _, err := imagepreview.Fit(b.Context(), data, opts); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := imagepreview.Fit(b.Context(), data, opts); err != nil {
			b.Fatal(err)
		}
	}
}

// An SVG file opens like a Markdown file: its drawing in the preview, and
// the editor for its source.
func TestSVGFileOpensWithItsDrawing(t *testing.T) {
	initTestSVGRenderer(t)
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
	app.refreshPaneImageGraphics()
	md, sink := openMarkdownFile(t, app, ws.RootPath, "logo.svg", svgDiagram)
	if md.Kind() != markdownview.SVG {
		t.Fatal("the SVG file did not open its drawing")
	}
	pumpMarkdown(t, app, sink, func() bool { return !md.Document().Refining && len(contentImages(app.View())) == 1 })
	mode, ok := app.screenRectOf(ui.NewID(ui.NewID(md.ID(), "toolbar"), string(markdownview.Preview)))
	zoom, found := app.screenRectOf(ui.NewID(md.Viewer().ID(), "zoom-in"))
	if !ok || !found || mode.Empty() || zoom.Empty() || mode.X != zoom.X || mode.Y+mode.H > zoom.Y {
		t.Fatalf("SVG controls are not on one strip: %v, %v", mode, zoom)
	}
	if _, width := ui.ContentInset(md.PreviewRect().W, app.Theme.Spacing.PadLR); md.Document().Width != width {
		t.Fatalf("the first SVG render used %d of %d columns", md.Document().Width, width)
	}
	if text := screenText(app, ui.Rect{W: app.width, H: app.height}); !strings.Contains(text, "640 × 320 pixels") || strings.Contains(text, "does not show") {
		t.Fatalf("the preview lost its size or part of the drawing:\n%s", text)
	}
	before := contentImages(app.View())[0]
	gesture := func(msg tea.Msg) tea.ImagePlacement {
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
		app.presentImmediateFrame()
		view := app.View()
		if len(contentImages(view)) != 1 || contentImages(view)[0].Image != before.Image {
			t.Fatal("lost or re-encoded SVG during navigation")
		}
		return contentImages(view)[0]
	}
	zoomed := gesture(tea.KeyPressMsg{Code: '+', Text: "+"})
	if zoomed.Columns <= before.Columns {
		t.Fatal("SVG did not zoom")
	}
	if fit := gesture(tea.KeyPressMsg{Code: '0', Text: "0"}); fit.Columns != before.Columns {
		t.Fatal("SVG fit did not reset the view")
	}
	gesture(tea.MouseClickMsg{X: zoom.X + 1, Y: zoom.Y, Button: tea.MouseLeft})
	if clicked := gesture(tea.MouseReleaseMsg{X: zoom.X + 1, Y: zoom.Y, Button: tea.MouseLeft}); clicked.Columns <= before.Columns {
		t.Fatal("shared toolbar did not deliver the zoom action")
	}
	gesture(tea.KeyPressMsg{Code: '0', Text: "0"})
	r := app.mainScreenRect(md.PreviewRect())
	if zoom := gesture(tea.MouseWheelMsg{X: r.X + r.W/2, Y: r.Y + r.H/2, Button: tea.MouseWheelUp}); zoom.Columns <= before.Columns {
		t.Fatal("SVG wheel did not zoom")
	}
	if app.EditorState.Editor.Value() != svgDiagram || app.EditorState.Editor.Modified() {
		t.Fatal("navigation changed the SVG source")
	}
	if !app.setMarkdownMode(markdownview.Source) {
		t.Fatal("the SVG tab has no Source view")
	}
	app.View()
	if len(contentImages(app.View())) != 0 {
		t.Fatal("SVG image remained over the source")
	}
	if text := screenText(app, ui.Rect{W: app.width, H: app.height}); !strings.Contains(text, "<rect") {
		t.Fatalf("Source does not show the SVG text:\n%s", text)
	}
}

func TestChatReplyUsesDocumentHeadings(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	sink := make(markdownSink, 64)
	app.eventBus = eventbus.New()
	app.eventBus.SetSink(sink)
	app.terminals.textSizing = true
	app.resetPictures()
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "scaled", Role: conversation.RoleAssistant, Content: "### Heading rendering\n\n| Choice | Use |\n|---|---|\n| Standard | Text |\n\n```go\nfunc main() {}\n```"})
	app.paintShellFrame()
	buf := app.mainSurf.Buffer()
	text := bufferPlain(buf)
	if strings.Contains(text, "###") || !strings.Contains(text, "┌") || !strings.Contains(text, "func main()") {
		t.Fatalf("not shared document layout: %s", text)
	}
	found := false
	for y := range buf.Height() - 1 {
		for x := range buf.Width() - 1 {
			g := buf.Get(x, y)
			if g.Char == 'H' && g.TextSize == 13 && buf.Get(x+1, y+1).TextSize == 255 {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("missing sized H3: %q", text)
	}
	settings := app.editor.settings
	settings.MarkdownHeadings = "text"
	app.applyEditorSettings(settings)
	app.paintShellFrame()
	if got := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(got, "### Heading rendering") {
		t.Fatalf("retained stale heading %q", got)
	}
}
