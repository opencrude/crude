package viewmodel

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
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
	rows := signatureHelpRows(help, true, 60, th, nil)
	problems, _ := diagnosticRows([]insight.LSPDiagnostic{{Severity: 1, Message: "undefined: Answer; see https://example.test/errors"}}, 60, false)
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
	pumpMarkdown(t, app, sink, func() bool { app.paintShellFrame(); return len(app.View().Images) == 1 })
}

// pictureRows counts the picture rows of a rendered document.
func pictureRows(doc *markdownview.Document) int {
	count := 0
	if doc == nil {
		return 0
	}
	for _, row := range doc.Rows {
		for _, line := range row.Native {
			if picture, _, _ := line.Picture(); picture != nil {
				count++
			}
		}
	}
	return count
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
	pumpMarkdown(t, app, sink, func() bool { return pictureRows(md.Document()) > 0 })
	text := screenText(app, ui.Rect{W: app.width, H: app.height})
	if !strings.Contains(text, "The diagram") || !strings.Contains(text, "The text after it.") {
		t.Fatalf("the preview lost its text:\n%s", text)
	}
}

// An SVG file opens like a Markdown file: its drawing in the preview, and
// the editor for its source.
func TestSVGFileOpensWithItsDrawing(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><rect width="40" height="20" fill="#08a"/></svg>`
	md, sink := openMarkdownFile(t, app, ws.RootPath, "logo.svg", svg)
	if md.Kind() != markdownview.SVG {
		t.Fatal("the SVG file did not open its drawing")
	}
	pumpMarkdown(t, app, sink, func() bool { return pictureRows(md.Document()) > 0 })
	if text := screenText(app, ui.Rect{W: app.width, H: app.height}); !strings.Contains(text, "40 × 20 pixels") {
		t.Fatalf("the preview does not state the image's size:\n%s", text)
	}
	if !app.setMarkdownMode(markdownview.Source) {
		t.Fatal("the SVG tab has no Source view")
	}
	app.View()
	if text := screenText(app, ui.Rect{W: app.width, H: app.height}); !strings.Contains(text, "<rect") {
		t.Fatalf("Source does not show the SVG text:\n%s", text)
	}
}
