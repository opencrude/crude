package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/core/shellport/remote"
	"crude/tui/filetree"
	"crude/tui/imagepreview"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
)

type markdownSink chan any

func (s markdownSink) Send(msg any) { s <- msg }

// openMarkdownFile opens a Markdown or SVG file from the tree. A Markdown
// file's live view draws at once; an SVG waits for its first drawing.
func openMarkdownFile(t *testing.T, app *App, root, name, text string) (*markdownview.Screen, markdownSink) {
	t.Helper()
	md, sink := startMarkdownFile(t, app, root, name, text)
	if md.Kind() == markdownview.SVG {
		pumpMarkdown(t, app, sink, func() bool { return md.Document() != nil })
	}
	_ = app.View()
	return md, sink
}

func startMarkdownFile(t *testing.T, app *App, root, name, text string) (*markdownview.Screen, markdownSink) {
	t.Helper()
	sink := make(markdownSink, 64)
	app.eventBus.SetSink(sink)
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	_ = app.View()
	md := app.activeMarkdown()
	if md == nil {
		t.Fatalf("%s did not open as a Markdown tab", name)
	}
	return md, sink
}

// pumpMarkdown delivers finished renderings and pictures through Update until done.
func pumpMarkdown(t *testing.T, app *App, sink markdownSink, done func() bool) {
	t.Helper()
	// The deadline finds a rendering that never arrives; it is not a speed
	// limit. Under the race detector a loaded CI runner needs more than a
	// minute for the first math and diagram drawings.
	limit := time.Minute
	if raceDetector {
		limit = 3 * time.Minute
	}
	deadline := time.After(limit)
	for !done() {
		select {
		case msg := <-sink:
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
			_ = app.View()
		case <-deadline:
			t.Fatal("the Markdown rendering did not arrive")
		}
	}
}

// liveText is the painted text of a Markdown tab's live view.
func liveText(app *App, md *markdownview.Screen) string {
	_ = app.View()
	return screenText(app, app.mainScreenRect(md.PreviewRect()))
}

func screenText(app *App, r ui.Rect) string { return paneJourneyText(app, r) }

// drawNatively gives the app a terminal that draws pictures.
func drawNatively(app *App) {
	app.terminals.images = terminalImageState{started: true, sixel: true, cellWidth: 10, cellHeight: 20}
	app.refreshPaneImageGraphics()
}

// drawnCells is how many cells of the frame hold pictures.
func drawnCells(app *App) int {
	cells := 0
	for _, image := range app.View().Images {
		cells += image.Columns * image.Rows
	}
	return cells
}

func markdownFixture(sections int) string {
	var b strings.Builder
	b.WriteString("# Guide\n\nIntro paragraph with **bold** text.\n\n")
	for i := range sections {
		fmt.Fprintf(&b, "## Section %d\n\nBody %d says hello.\n\n- item %d\n\n", i, i, i)
	}
	return b.String()
}

func TestMarkdownEscapeEndsLiveEdit(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 26)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "escape.md", "start\n\n## **Heading**\n")
	paneJourneyKey(app, tea.KeyDown, 0)
	paneJourneyKey(app, tea.KeyDown, 0)
	paneJourneyKey(app, tea.KeyEsc, 0)
	_ = app.View()
	if app.activeMarkdown() != md || strings.Contains(liveText(app, md), "**") {
		t.Fatal("Esc should leave the rendered tab open")
	}
	paneJourneyKey(app, tea.KeyRight, 0)
	if !strings.Contains(liveText(app, md), "## **Heading**") {
		t.Fatal("movement did not resume marker editing")
	}
}

// A Markdown file opens as its live view: the rendered document, edited in
// place. Keys move the caret and edit the file without revealing the heading
// markers, and the view scrolls with the caret.
func TestMarkdownFileOpensLiveAndEditable(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "guide.md", markdownFixture(40))
	ed := app.EditorState.Editor
	if md.Mode() != markdownview.Preview || md.Live() == nil {
		t.Fatalf("a Markdown file opened in %q, want the live preview", md.Mode())
	}
	text := liveText(app, md)
	if !strings.Contains(text, "## Section 1") || strings.Contains(text, "**bold**") {
		t.Fatalf("the live view shows raw Markdown away from the caret:\n%s", text)
	}
	for i, label := range []string{"Live preview", "Side by side", "Source"} {
		mode := []markdownview.Mode{markdownview.Preview, markdownview.Split, markdownview.Source}[i]
		button := app.rootHost.Component(ui.NewID(ui.NewID(md.ID(), "toolbar"), string(mode)))
		if button == nil || button.Semantics().Label != label || button.Semantics().Selected != (i == 0) {
			t.Fatalf("toolbar %s does not expose the selected state", label)
		}
	}
	if !md.SourceRect().Empty() {
		t.Fatal("the source editor is on screen in the live preview")
	}
	if app.focusTarget() != FocusEditor || app.mainHost().Focused() != md.Live().ID() || app.markdownPreviewOwnsKeys() {
		t.Fatal("the live view does not have the keyboard")
	}
	before := md.Live().TopOffset()
	paneJourneyKey(app, tea.KeyPgDown, 0)
	paneJourneyKey(app, tea.KeyPgDown, 0)
	_ = app.View()
	if md.Live().TopOffset() <= before {
		t.Fatal("Page Down did not move down the document")
	}
	paneJourneyKey(app, tea.KeyEnd, tea.ModCtrl)
	for _, r := range "Tail words" {
		paneJourneyKey(app, r, 0)
	}
	if !strings.HasSuffix(ed.Value(), "Tail words") || !ed.Modified() {
		t.Fatalf("typing did not edit the file: %q", ed.Value()[max(0, len(ed.Value())-40):])
	}
	if text := liveText(app, md); !strings.Contains(text, "Tail words") {
		t.Fatalf("the edit did not show at the caret:\n%s", text)
	}
	paneJourneyKey(app, tea.KeyHome, tea.ModCtrl)
	_ = app.View()
	if md.Live().TopOffset() != 0 {
		t.Fatal("Ctrl+Home did not return to the top")
	}
}

// A Typst file opens in the same live view: its markup hides away from the
// caret, its rules stay as quiet source and typing edits the file.
func TestTypstFileOpensLiveAndEditable(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	src := "#set text(size: 10pt)\n\n= Results\n\nThe *main* point.\n\n- first\n- second\n"
	md, _ := openMarkdownFile(t, app, ws.RootPath, "paper.typ", src)
	ed := app.EditorState.Editor
	if md.Kind() != markdownview.Typst || md.Mode() != markdownview.Preview || md.Live() == nil {
		t.Fatalf("a Typst file opened as %v in %q, want the live preview", md.Kind(), md.Mode())
	}
	if got := md.Semantics().Label; got != "Typst Live preview" {
		t.Fatalf("label %q", got)
	}
	paneJourneyKey(app, tea.KeyEnd, tea.ModCtrl)
	text := liveText(app, md)
	if !strings.Contains(text, "#set text(size: 10pt)") || !strings.Contains(text, "Results") || strings.Contains(text, "= Results") ||
		strings.Contains(text, "*main*") {
		t.Fatalf("the live view does not render Typst markup:\n%s", text)
	}
	for _, r := range "third" {
		paneJourneyKey(app, r, 0)
	}
	if !strings.HasSuffix(ed.Value(), "third") {
		t.Fatalf("typing did not edit the file: %q", ed.Value())
	}
}

func TestTypstPackageInLiveFileAndMarkdownFence(t *testing.T) {
	// Compile the engines before timing asynchronous presentation, including
	// on race builds. No preview content or package has been prepared.
	if err := imagepreview.WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	initTestSVGRenderer(t)
	const paper = `#import "@preview/charged-ieee:0.1.4": ieee

#ieee(title: [Preview], authors: ((name: "Ada"),))[A paper.]`
	for name, source := range map[string]string{
		"paper.typ": "= Preview\n\n" + paper + "\n\nAfter the example.",
		"guide.md":  "Guide\n\n```typst\n" + paper + "\n```\n\nAfter the example.",
		"article.typ": `= Preview

#import "@preview/charged-ieee:0.1.4": ieee
#show: ieee.with(title: [Preview], authors: ((name: "Ada"),))

Inline $x^2$ equation.

#box(fill: blue, inset: 3pt)[A result.]

After the example.`,
	} {
		t.Run(name, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 130, 42)
			drawNatively(app)
			md, sink := openMarkdownFile(t, app, ws.RootPath, name, source)
			pumpMarkdown(t, app, sink, func() bool { return !md.Live().PicturesPending() })
			text := liveText(app, md)
			if drawnCells(app) == 0 || strings.Contains(text, "#ieee(") || strings.Contains(text, "#show:") || strings.Contains(text, "access denied") || strings.Contains(text, "unknown variable") || !strings.Contains(text, "After the example.") {
				t.Fatalf("the package did not render in %s:\n%s", name, text)
			}
			if ed := app.EditorState.Editor; ed.Modified() || ed.Value() != source {
				t.Fatal("preview changed the source")
			}
		})
	}
}

func TestTypstConnectedImportTrustAndFileChanges(t *testing.T) {
	if err := imagepreview.WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	initTestSVGRenderer(t)
	root := t.TempDir()
	module := filepath.Join(root, "part.typ")
	file := filepath.Join(root, "paper.typ")
	const source = "Paper\n\n#import \"part.typ\": badge\n\n#badge\n\nEnd"
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	change := func(height string) {
		t.Helper()
		if err := os.WriteFile(module, []byte(`#let badge = rect(width: 50pt, height: `+height+`, fill: blue)`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	change("12pt")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(TickMsg{})
	drawNatively(app)
	host := app.ws.(*remote.Workspace)
	checkPolicy := func(trusted bool) {
		t.Helper()
		// An invalid spec can never leave the core, even if admission is broken.
		_, err := host.ReadTypstPackage(t.Context(), "@preview/../invalid")
		if err == nil || strings.Contains(err.Error(), "trusted workspaces") == trusted ||
			trusted && !strings.Contains(err.Error(), "invalid Typst package") {
			t.Fatalf("trusted=%v, unexpected bulk admission: %v", trusted, err)
		}
	}
	checkPolicy(false)
	ed := liveTestOpen(t, app, file)
	md := app.activeMarkdown()
	if md == nil || md.Live() == nil {
		t.Fatal("no live preview")
	}
	render := func(ready func(string) bool) string {
		t.Helper()
		var text string
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			text = liveText(app, md)
			return !md.Live().NeedsFrame() && ready(text)
		})
		return text
	}
	denied := func(text string) bool {
		return strings.Contains(text, "cannot read") && strings.Contains(text, "#badge")
	}
	render(denied)
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	checkPolicy(true)
	first := 0
	render(func(text string) bool {
		first = drawnCells(app)
		return first > 0 && !strings.Contains(text, "#badge")
	})
	change("60pt")
	_, cmd = app.Update(shellport.ClientFilesChangedMsg{Owner: app.ws, Changes: []coreprotocol.FileChange{{Path: module}}})
	runAppCommand(t, app, cmd)
	render(func(string) bool { return drawnCells(app) > first })
	for _, isolated := range []bool{false, true} {
		path := file
		if !isolated {
			path = filepath.Join(t.TempDir(), "outside.typ")
		}
		pictures := app.documentPicturesFor(path, !isolated)
		if _, _, err := pictures.Typst(t.Context(), "#badge", `#import "part.typ": badge`, true, 80, 16); err == nil || !strings.Contains(err.Error(), "this preview cannot read") {
			t.Fatalf("isolated preview could access the document folder: %v", err)
		}
	}
	app.openWorkspaceTrustPrompt()
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	checkPolicy(false)
	if text := render(denied); drawnCells(app) != 0 || ed.Modified() || ed.Value() != source {
		t.Fatalf("revoking trust kept a drawing or changed the source:\n%s", text)
	}
}

// A figure in a document below the project root shows its picture by the same
// path as on disk, also before the user trusts the workspace. A picture that
// is missing is named, and shows as soon as it exists.
func TestTypstFigureShowsProjectPicture(t *testing.T) {
	if err := imagepreview.WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	initTestSVGRenderer(t)
	root := t.TempDir()
	for _, dir := range []string{"paper", "shared"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	file, picture := filepath.Join(root, "paper", "main.typ"), filepath.Join(root, "shared", "plot.svg")
	const source = "= Results\n\n#figure(\n  image(\"../shared/plot.svg\", width: 100%),\n  caption: [Distance $d_i$, as in @method.],\n) <results>\n\nEnd\n"
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(TickMsg{})
	drawNatively(app)
	ed := liveTestOpen(t, app, file)
	md := app.activeMarkdown()
	if md == nil || md.Live() == nil {
		t.Fatal("no live preview")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter}) // open in restricted mode
	runAppCommand(t, app, cmd)
	render := func(ready func(string) bool) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			text := liveText(app, md) // paint first: only painted parts draw
			return !md.Live().NeedsFrame() && ready(text)
		})
	}
	render(func(text string) bool {
		return strings.Contains(text, "cannot read shared/plot.svg") && strings.Contains(text, "#figure(")
	})
	const plot = `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="160"><rect width="400" height="160" fill="#36c"/></svg>`
	if err := os.WriteFile(picture, []byte(plot), 0600); err != nil {
		t.Fatal(err)
	}
	_, cmd = app.Update(shellport.ClientFilesChangedMsg{Owner: app.ws, Changes: []coreprotocol.FileChange{{Path: picture}}})
	runAppCommand(t, app, cmd)
	render(func(text string) bool {
		return drawnCells(app) > 0 && !strings.Contains(text, "#figure(") && !strings.Contains(text, "cannot")
	})
	if ed.Modified() || ed.Value() != source {
		t.Fatal("the preview changed the source")
	}
}

// Alt+V moves through the three views. Side by side shows the source and
// the live view; they share the caret, edits show on both sides at once, and
// a scroll on either side scrolls the other.
func TestMarkdownSideBySideFollowsEditsAndScrolling(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 140, 32)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "notes.md", markdownFixture(60))
	paneJourneyKey(app, 'v', tea.ModAlt)
	if md.Mode() != markdownview.Split {
		t.Fatalf("Alt+V from the live preview showed %q, want side by side", md.Mode())
	}
	if md.SourceRect().Empty() || md.PreviewRect().Empty() {
		t.Fatal("side by side does not show both the source and the live view")
	}
	ed, live := app.EditorState.Editor, md.Live()
	ed.ScrollToLine(120)
	_ = app.View()
	if got, want := live.TopOffset(), ed.LineOffset(int(ed.TopLine())); got < want-120 || got > want+120 {
		t.Fatalf("the live view starts at byte %d; the editor's top line starts at %d", got, want)
	}
	// The live view leads when the user scrolls it.
	live.ScrollToOffset(ed.LineOffset(10))
	_ = app.View()
	if line := ed.TopLine(); line < 9 || line > 11 {
		t.Fatalf("scrolling the live view to line 10 put the editor at line %g", line)
	}
	paneJourneyKey(app, tea.KeyHome, tea.ModCtrl)
	for _, r := range "Fresh words " {
		paneJourneyKey(app, r, 0)
	}
	if text := liveText(app, md); !strings.Contains(text, "Fresh words") {
		t.Fatalf("the edit did not reach the live view:\n%s", text)
	}
	if source := screenText(app, app.mainScreenRect(md.SourceRect())); !strings.Contains(source, "Fresh words") {
		t.Fatalf("the edit did not reach the source:\n%s", source)
	}
	paneJourneyKey(app, 'v', tea.ModAlt)
	if md.Mode() != markdownview.Source || !md.PreviewRect().Empty() || md.SourceRect().Empty() {
		t.Fatalf("Alt+V from side by side showed %q", md.Mode())
	}
	paneJourneyKey(app, 'v', tea.ModAlt)
	if md.Mode() != markdownview.Preview {
		t.Fatalf("Alt+V from the source showed %q", md.Mode())
	}
}

func TestMarkdownSplitSourceDoesNotRevealMarkup(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 140, 32)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "side.md", "## A1\n\n**Check:** note\n\n| A | B |\n|---|---|\n| x | y |\n")
	app.setMarkdownMode(markdownview.Split)
	_ = app.View()
	r := app.mainScreenRect(md.SourceRect())
	app.Update(tea.MouseClickMsg{X: r.X + 8, Y: r.Y, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: r.X + 8, Y: r.Y, Button: tea.MouseLeft})
	ed := app.EditorState.Editor
	for _, at := range []int{0, strings.Index(ed.Value(), "**"), strings.Index(ed.Value(), "---")} {
		ed.PlaceCaret(at, false)
		text := liveText(app, md)
		if app.activeLive() != nil || !strings.Contains(text, "## A1") || !strings.Contains(text, "Check:") || strings.Contains(text, "**") || strings.Contains(text, "---") {
			t.Fatalf("source caret at %d leaked syntax into preview:\n%s", at, text)
		}
	}
	ed.PlaceCaret(strings.Index(ed.Value(), "Check"), false)
	paneJourneyKey(app, 'X', 0)
	if got := liveText(app, md); !strings.Contains(got, "XCheck:") || strings.Contains(got, "**") || !strings.Contains(ed.Value(), "**XCheck:**") {
		t.Fatalf("edit not rendered: %s\n%s", ed.Value(), got)
	}
}

func TestMarkdownFormatToolbarKeepsSelectionAndUndo(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "format.md", "a phrase\n")
	ed := app.EditorState.Editor
	for _, size := range [][2]int{{120, 32}, {44, 18}} {
		paneJourneySize(app, size[0], size[1])
		ed.SelectOffsets(2, 8)
		_ = app.View()
		base := ui.NewID(md.Live().ID(), "format")
		for _, id := range []string{"heading", "italic", "link", "quote", "table", "block", "task", "bold"} {
			r, ok := app.rootHost.ScreenRect(ui.NewID(base, id))
			if !ok || r.Empty() {
				more, found := app.rootHost.ScreenRect(ui.NewID(md.ID(), "tools-more"))
				if !found {
					t.Fatalf("%v no more tools for %s", size, id)
				}
				app.Update(tea.MouseClickMsg{X: more.X + 1, Y: more.Y, Button: tea.MouseLeft})
				app.Update(tea.MouseReleaseMsg{X: more.X + 1, Y: more.Y, Button: tea.MouseLeft})
				_ = app.View()
				if app.LastContextMenu == nil {
					t.Fatalf("no overflow menu for %s", id)
				}
				var foundItem bool
				for _, item := range app.LastContextMenu.Sections[0].Items {
					if item.ID == string(ui.NewID(base, id)) && !item.Disabled && item.Label != "" && item.Action != nil {
						foundItem = true
						app.closeContextMenu()
						if id == "bold" {
							item.Action()
						}
						break
					}
				}
				if !foundItem {
					t.Fatalf("%v: missing %s in More tools", size, id)
				}
				continue
			}
			body := app.mainScreenRect(md.PreviewRect())
			if !ok || r.W < 3 || r.H < 1 || r.X < 0 || r.X+r.W >= body.X || r.Y < body.Y || r.Y+r.H > body.Y+body.H {
				t.Fatalf("%v: %s not reachable: %+v", size, id, r)
			}
			if id != "bold" {
				continue
			}
			app.Update(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
			app.Update(tea.MouseReleaseMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
		}
		if text := liveText(app, md); ed.Value() != "a **phrase**\n" || !strings.Contains(text, "a **phrase**") || app.activeLive() == nil {
			t.Fatalf("%v: bold changed %q; painted %q", size, ed.Value(), text)
		}
		paneJourneyKey(app, 'z', tea.ModCtrl)
		if ed.Value() != "a phrase\n" {
			t.Fatalf("undo: %q", ed.Value())
		}
	}
}

// The caret is shared, so switching views keeps the place: the source opens
// on the caret's line and the live view returns to it.
func TestMarkdownModeSwitchKeepsTheCaret(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 30)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "long.md", markdownFixture(80))
	ed := app.EditorState.Editor
	at := strings.Index(ed.Value(), "## Section 50")
	ed.PlaceCaret(at+3, false)
	if text := liveText(app, md); !strings.Contains(text, "Section 50") {
		t.Fatalf("the live view did not show the caret's line:\n%s", text)
	}
	line := ed.OffsetLine(at)
	if !app.setMarkdownMode(markdownview.Source) {
		t.Fatal("the Markdown tab did not change mode")
	}
	_ = app.View()
	if top := int(ed.TopLine()); line < top || line >= top+md.SourceRect().H {
		t.Fatalf("the source opened at line %d; the caret is on line %d", top, line)
	}
	app.setMarkdownMode(markdownview.Preview)
	if text := liveText(app, md); !strings.Contains(text, "Section 50") {
		t.Fatalf("the live view did not return to the caret:\n%s", text)
	}
}

// Ctrl+F in the live view opens the editor's find window: the live view
// shows the same text, and a match moves the shared caret.
func TestMarkdownLiveFind(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 30)
	openMarkdownFile(t, app, ws.RootPath, "find.md", markdownFixture(30))
	paneJourneyKey(app, 'f', tea.ModCtrl)
	if _, buffer := app.find.target.(bufferTarget); !buffer {
		t.Fatal("Ctrl+F did not open the editor's find window")
	}
	app.closeFindReplace()
}

// Clicking a toolbar icon switches the current document view.
func TestMarkdownToolbarClickSwitchesTheView(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 30)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "click.md", markdownFixture(5))
	r, ok := app.rootHost.ScreenRect(ui.NewID(ui.NewID(md.ID(), "toolbar"), string(markdownview.Source)))
	if !ok || r.Empty() || r.X != app.mainScreenRect(md.Bounds()).X {
		t.Fatalf("source icon not mounted at the left edge: %+v", r)
	}
	app.Update(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
	_ = app.View()
	if md.Mode() != markdownview.Source {
		t.Fatalf("clicking Source showed %q", md.Mode())
	}
	if app.focusTarget() != FocusEditor || app.markdownPreviewOwnsKeys() || app.activeLive() != nil {
		t.Fatal("the source did not take the keys after the switch")
	}
}

// Text stops a blank column before the scrollbar, which stays at the right
// edge of the live view.
func TestMarkdownLiveLeavesBoundaryBeforeScrollbar(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 80, 24)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "boundary.md", strings.Repeat(strings.Repeat("word ", 80)+"\n\n", 20))
	r := app.mainScreenRect(md.PreviewRect())
	bar := ui.Rect{X: r.X + r.W - 1, Y: r.Y, W: 1, H: r.H}
	if got := paneJourneyText(app, bar); !strings.ContainsAny(got, "│┃") {
		t.Fatalf("a long document painted no scrollbar: %q", got)
	}
	gap := ui.Rect{X: bar.X - 1, Y: bar.Y, W: 1, H: bar.H}
	if got := strings.TrimSpace(paneJourneyText(app, gap)); got != "" {
		t.Fatalf("text entered the boundary before the scrollbar: %q", got)
	}
}

func TestMarkdownSelectedIconStaysLitAfterPointerLeaves(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, width, 32)
			md, _ := openMarkdownFile(t, app, ws.RootPath, "modes.md", markdownFixture(6))
			modes := []markdownview.Mode{markdownview.Split, markdownview.Source, markdownview.Preview}
			button := func(mode markdownview.Mode) ui.ComponentID {
				return ui.NewID(ui.NewID(md.ID(), "toolbar"), string(mode))
			}
			for _, mode := range modes {
				r, ok := app.rootHost.ScreenRect(button(mode))
				if !ok {
					t.Fatalf("no %s button", mode)
				}
				app.Update(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
				app.Update(tea.MouseReleaseMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
				app.Update(tea.MouseMotionMsg{X: r.X, Y: r.Y + r.H})
				_ = app.View()
				for _, candidate := range modes {
					box, _ := app.rootHost.ScreenRect(button(candidate))
					// Highlight the icon row, not the gap between adjacent actions.
					box.Y += (box.H - 1) / 2
					selection := app.rootHost.Tokens().Color(ui.ColorSelection)
					buf := app.mainSurf.Buffer()
					lit := buf.Get(box.X, box.Y).BG == selection && buf.Get(box.X+box.W-1, box.Y).BG == selection &&
						buf.Get(box.X, box.Y).Char == '▎'
					if lit != (candidate == mode) || md.Mode() != mode {
						t.Fatalf("clicked %s, %s highlight=%v, current=%s", mode, candidate, lit, md.Mode())
					}
				}
			}
		})
	}
}

// A short document fills the view's width and shows no scrollbar.
func TestShortMarkdownShowsNoScrollbar(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 80, 24)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "short.md", "One paragraph.")
	r := app.mainScreenRect(md.PreviewRect())
	if got := strings.TrimSpace(paneJourneyText(app, ui.Rect{X: r.X + r.W - 1, Y: r.Y, W: 1, H: r.H})); got != "" {
		t.Fatalf("a short document painted a scrollbar: %q", got)
	}
	if text := liveText(app, md); !strings.Contains(text, "One paragraph.") {
		t.Fatalf("the short document is missing:\n%s", text)
	}
}

func TestMarkdownStripAdaptsToTableAndCollapses(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 30)
	const src = "start\n\n| A | B |\n|---|---|\n| x | y |\n\nend"
	md, _ := openMarkdownFile(t, app, ws.RootPath, "rows.md", src)
	ed := app.EditorState.Editor
	click := func(id ui.ComponentID) {
		t.Helper()
		r, ok := app.rootHost.ScreenRect(id)
		if !ok || r.Empty() {
			t.Fatalf("no %s", id)
		}
		app.Update(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
		_ = app.View()
	}
	initial := md.PreviewRect()
	toggle := ui.NewID(md.ID(), "tools-toggle")
	click(toggle)
	if md.PreviewRect().W != initial.W+4 {
		t.Fatalf("did not hide strip: %+v", md.PreviewRect())
	}
	click(toggle)
	if md.PreviewRect() != initial {
		t.Fatal("failed to restore the content")
	}
	for range 3 {
		paneJourneyKey(app, tea.KeyDown, 0)
		_ = app.View()
	}
	base := ui.NewID(md.Live().ID(), "format")
	click(ui.NewID(base, "column"))
	if !strings.Contains(ed.Value(), "| x |   | y |") {
		t.Fatalf("insert column: %q", ed.Value())
	}
	click(ui.NewID(base, "row"))
	if !strings.Contains(ed.Value(), "\n|   |   |   |") {
		t.Fatalf("insert row: %q", ed.Value())
	}
	for range 2 {
		paneJourneyKey(app, 'z', tea.ModCtrl)
	}
	if ed.Value() != src {
		t.Fatal(ed.Value())
	}
}

func TestMarkdownFloatingStripAndEscape(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 130, 38)
	openEditorTabs(t, app, "left.go")
	md, _ := openMarkdownFile(t, app, ws.RootPath, "right.md", "## **Heading**\n\nNext")
	id := app.Win.ActiveTab().ID
	app.openTabInWindow(id)
	_ = app.View()
	g := app.Win.GroupOf(id)
	if !app.Win.IsFloating(g) {
		t.Fatal("expected floating Markdown document")
	}
	for i := range 2 {
		toggle, ok := app.screenRectOf(ui.NewID(md.ID(), "tools-toggle"))
		if !ok {
			t.Fatal("missing window toggle")
		}
		before := md.PreviewRect().W
		app.Update(tea.MouseClickMsg{X: toggle.X, Y: toggle.Y, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: toggle.X, Y: toggle.Y, Button: tea.MouseLeft})
		_ = app.View()
		if md.PreviewRect().W != before+4-8*i {
			t.Fatalf("window did not toggle tools %d: %v", i, md.PreviewRect())
		}
	}
	paneJourneyKey(app, tea.KeyRight, 0)
	_ = app.View()
	if !strings.Contains(paneWindowText(t, app, g), "## **Heading**") {
		t.Fatal("window did not start editing")
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
	_ = app.View()
	if !app.Win.IsFloating(g) || app.activeMarkdown() != md || strings.Contains(paneWindowText(t, app, g), "## **Heading**") {
		t.Fatal("Escape closed the window or left markup visible")
	}
}

func TestInlinePreviewSelectionAndEdit(t *testing.T) {
	for _, file := range []string{"math.md", "math.typ"} {
		t.Run(file, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 120, 32)
			app.terminals.images = terminalImageState{started: true, sixel: true, cellWidth: 10, cellHeight: 20}
			app.refreshPaneImageGraphics()
			initTestSVGRenderer(t)
			// Keep cold compiler setup outside the interaction deadline.
			// Neither formula has been rendered before opening the file.
			if strings.HasSuffix(file, ".typ") {
				if err := imagepreview.WarmTypst(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			const src = "Left $a^2$ and $b_i$ end."
			md, sink := openMarkdownFile(t, app, ws.RootPath, file, src)
			pictures := func() []tea.ImagePlacement {
				app.presentImmediateFrame()
				_ = app.View()
				return md.Live().AppendImagePlacements(nil)
			}
			pumpMarkdown(t, app, sink, func() bool { return len(pictures()) == 2 })
			initial := pictures()
			for _, size := range [][2]int{{120, 32}, {46, 16}} {
				paneJourneySize(app, size[0], size[1])
				if got := pictures(); !slices.Equal(got, initial) || md.Live().PicturesPending() {
					t.Fatalf("%v: resize restarted a finished drawing", size)
				}
				r := app.mainScreenRect(md.PreviewRect())
				line := paneJourneyText(app, ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 1})
				left := strings.Index(line, "Left ")
				if left < 0 {
					t.Fatalf("%v: no first line in %q", size, line)
				}
				x, y := r.X+left+len("Left "), r.Y
				end := x + initial[0].Columns + len(" and ")
				send := func(msg tea.Msg) {
					_, cmd := app.Update(msg)
					runAppCommand(t, app, cmd)
				}
				send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				if !slices.Equal(pictures(), initial) {
					t.Fatal("pointer press replaced a drawing")
				}
				send(tea.MouseMotionMsg{X: end, Y: y, Button: tea.MouseLeft})
				send(tea.MouseReleaseMsg{X: end, Y: y, Button: tea.MouseLeft})
				a, b := app.EditorState.Editor.CaretOffsets()
				if a != len("Left ") || b != strings.Index(src, " end.") || !slices.Equal(pictures(), initial) {
					t.Fatalf("%v: drag selected %d..%d or replaced a drawing", size, a, b)
				}
				send(tea.MouseClickMsg{X: end, Y: y, Button: tea.MouseLeft})
				send(tea.MouseReleaseMsg{X: end, Y: y, Button: tea.MouseLeft})
				if got := pictures(); len(got) != 1 || got[0] != initial[0] || !strings.Contains(liveText(app, md), "$b_i$") {
					t.Fatalf("%v: click did not open only the second formula", size)
				}
				paneJourneyKey(app, tea.KeyEsc, 0)
				if app.activeMarkdown() != md || !slices.Equal(pictures(), initial) || md.Live().NeedsFrame() {
					t.Fatalf("%v: Esc did not restore the drawings in this tab", size)
				}
			}
		})
	}
}

func TestMarkdownTabSwitchKeepsPreparedDrawing(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 100, 30)
	app.terminals.images = terminalImageState{started: true, supported: true, placeholders: true, cellWidth: 10, cellHeight: 20}
	app.refreshPaneImageGraphics()
	initTestSVGRenderer(t)
	md, sink := openMarkdownFile(t, app, ws.RootPath, "first.md", "Formula:\n\n$$x^2$$\n")
	images := func() []tea.ImagePlacement {
		app.presentImmediateFrame()
		var out []tea.ImagePlacement
		for _, p := range app.View().Images {
			if p.KeepUpload {
				out = append(out, p)
			}
		}
		return out
	}
	pumpMarkdown(t, app, sink, func() bool { return len(images()) == 1 })
	first := images()[0].Image
	openMarkdownFile(t, app, ws.RootPath, "second.md", "Other tab")
	if len(images()) != 0 {
		t.Fatal("hidden drawing leaked onto second tab")
	}
	_, cmd := app.Update(filetree.FileSelectedMsg{Path: filepath.Join(ws.RootPath, "first.md")})
	runAppCommand(t, app, cmd)
	got := images()
	if app.activeMarkdown() != md || len(got) != 1 || got[0].Image != first || md.Live().NeedsFrame() {
		t.Fatal("returning to the tab did not immediately present the same finished drawing")
	}
}

// The first return from chat matters: repeatedly switching between two small
// Markdown files does not exercise Typst imports, spacing, or session focus.
func TestFirstChatReturnKeepsSettledTypst(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 130, 38)
	runAppCommand(t, app, app.launcherNewSession())
	if app.Win.ActiveTab() == nil || app.activeAgentTabID() == "" {
		t.Fatal("the launcher did not open a chat before the Typst tab")
	}
	chat := app.Win.ActiveTab().ID
	app.terminals.images = terminalImageState{started: true, supported: true, placeholders: true, cellWidth: 10, cellHeight: 20}
	app.refreshPaneImageGraphics()
	initTestSVGRenderer(t)
	if err := imagepreview.WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	const src = `#import "@preview/fletcher:0.6.0": diagram

= End

#v(1em)
#align(center)[End of atlas]`
	md, sink := openMarkdownFile(t, app, ws.RootPath, "atlas.typ", src)
	atlas := app.Win.ActiveTab().ID
	pictures := func() []*tea.TerminalImage {
		app.presentImmediateFrame()
		var out []*tea.TerminalImage
		for _, p := range app.View().Images {
			if p.KeepUpload {
				out = append(out, p.Image)
			}
		}
		return out
	}
	pumpMarkdown(t, app, sink, func() bool {
		return len(pictures()) > 0 && strings.Contains(liveText(app, md), "#v(1em)") && !md.Live().PicturesPending()
	})
	drawn := pictures()
	top := md.Live().TopOffset()
	for round := 1; round <= 2; round++ {
		app.Win.SwitchTo(app.Win.IndexOf(chat))
		app.handleTabSwitch()
		app.presentImmediateFrame()
		_ = app.View()
		if round == 1 { // A late terminal report changes Markdown heading presentation, not Typst pixels.
			app.applyTerminalWidthProfile(tea.TerminalWidthProfileMsg{Measured: 1, TextSizing: true})
		}
		app.Win.SwitchTo(app.Win.IndexOf(atlas))
		app.handleTabSwitch()
		got := pictures()
		if !slices.Equal(drawn, got) || md.Live().PicturesPending() || md.Live().TopOffset() != top {
			t.Fatalf("return %d replaced a finished drawing or moved the view", round)
		}
	}
}
