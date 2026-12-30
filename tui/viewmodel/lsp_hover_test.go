package viewmodel

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/screens/shellchat"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/insight"
	"crude/types/setting"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
)

// Only the language server is fake. Pointer routing, the editor, the shared
// reader, the overlay host and the asynchronous result path are the product's.
const symbolHoverSource = "package main\n\nfunc main() { Answer() }\n"

const symbolHoverDocs = "```go\nfunc Answer() int\n```\n\nAnswer returns the **HOVER_SENTINEL** value."

func (s *signatureTestService) RequestHover(_ context.Context, _ string, line, col int) (insight.LSPHover, error) {
	s.hoverCalls.Add(1)
	s.hoverAt.Store(&[2]int{line, col})
	return s.hover, s.hoverErr
}

func (s *signatureTestService) Settings() setting.LSP {
	out := s.LSPService.Settings()
	if s.hoverOff {
		out.Hover = false
	}
	return out
}

func symbolHoverTestApp(t *testing.T, width, height int) (*App, *signatureTestService) {
	t.Helper()
	app, service := signatureTestApp(t, width)
	ed := app.EditorState.Editor
	snapshot := ed.DocumentSnapshot()
	snapshot.Text, snapshot.Saved = []byte(symbolHoverSource), []byte(symbolHoverSource)
	snapshot.DiskHash = sha256.Sum256(snapshot.Saved)
	if err := ed.InstallDocument(snapshot); err != nil {
		t.Fatal(err)
	}
	ed.SetCursorPosition(0, 0)
	service.assistance = &insight.LSPAssistanceCapabilities{Hover: true,
		Producer: insight.Producer{InstanceID: "instance", Provider: "fixture-server"}}
	service.hover = insight.LSPHover{Text: symbolHoverDocs, Markdown: true}
	app.width, app.height = width, height
	app.paintShellFrame()
	return app, service
}

// symbolHoverCell is the screen cell of a source position, projected the way
// the mounted editor paints it.
func symbolHoverCell(t *testing.T, app *App, line, col int) (int, int) {
	t.Helper()
	app.paintShellFrame()
	rect, mounted := app.screenRectOf(app.editor.screen.ID())
	x, y, visible := app.EditorState.Editor.PositionScreenPosition(editor.Position{Line: line, Col: col}, rect.X, rect.Y)
	if !mounted || !visible {
		t.Fatalf("source %d:%d is not on screen", line, col)
	}
	return x, y
}

func symbolHoverMove(t *testing.T, app *App, line, col int) tea.Cmd {
	t.Helper()
	x, y := symbolHoverCell(t, app, line, col)
	_, cmd := app.Update(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseNone})
	return cmd
}

// symbolHoverRest moves the pointer onto the source and delivers the elapsed
// rest delay, then runs the request and its reply through the product path.
func symbolHoverRest(t *testing.T, app *App, line, col int) {
	t.Helper()
	symbolHoverMove(t, app, line, col)
	r := app.lsp.hover
	if r == nil || !r.pointer {
		t.Fatalf("resting on %d:%d did not start a pointer question", line, col)
	}
	_, cmd := app.Update(symbolHoverDueMsg{r})
	runAppCommand(t, app, cmd)
}

func hoverCardWindow(t *testing.T, app *App) *wm.FloatingWindow {
	t.Helper()
	fw := app.overlayHost.Window(ui.OverlaySymbolHover)
	if fw == nil {
		t.Fatal("symbol documentation card is not open")
	}
	return fw
}

func symbolHoverPaint(app *App, fw *wm.FloatingWindow) (string, *surface.CellBuffer) {
	app.advanceReveals(time.Now().Add(2 * revealDuration))
	app.View()
	w, h := fw.Size()
	surf := surface.NewSurface("symbol-hover-test", w, h, app.mainSurf.Buffer().Get(0, 0))
	fw.Content.Render(surf, app.renderCtx)
	var text strings.Builder
	for y := range h {
		text.WriteString(shellchat.PlainRow(surf.Buffer(), y, w))
		text.WriteByte('\n')
	}
	return text.String(), surf.Buffer()
}

func TestRestingPointerShowsRenderedSymbolDocumentation(t *testing.T) {
	app, service := symbolHoverTestApp(t, 160, 32)
	ed := app.EditorState.Editor
	cmd := symbolHoverMove(t, app, 2, 16)
	if service.hoverCalls.Load() != 0 || app.lsp.hover == nil || !app.lsp.hover.pointer {
		t.Fatalf("pointer motion must schedule one question and send nothing: calls=%d", service.hoverCalls.Load())
	}
	if target, ok := ed.PointerTarget(); !ok || target.Pos != (editor.Position{Line: 2, Col: 16}) || target.Start != 14 || target.End != 20 {
		t.Fatalf("pointer target = %+v %t, want Answer at 2:14-20", target, ok)
	}
	runAppCommand(t, app, cmd) // the real 300 ms rest delay, request and reply
	fw := hoverCardWindow(t, app)
	if at := service.hoverAt.Load(); service.hoverCalls.Load() != 1 || at == nil || *at != [2]int{2, 16} {
		t.Fatalf("hover request = %d calls at %v, want one at 2:16", service.hoverCalls.Load(), at)
	}
	if app.focusedPopup() == fw || app.focusTarget() != FocusEditor || app.composer.input.Value() != "keep the private draft" {
		t.Fatal("a pointer card must stay passive and keep editor focus and the private draft")
	}
	paint, buf := symbolHoverPaint(app, fw)
	for _, want := range []string{"Symbol documentation", "func Answer() int", "Answer returns the HOVER_SENTINEL value."} {
		if !strings.Contains(paint, want) {
			t.Fatalf("card is missing %q:\n%s", want, paint)
		}
	}
	if strings.Contains(paint, "**") || strings.Contains(paint, "```") {
		t.Fatalf("server Markdown was shown as source:\n%s", paint)
	}
	bold := false
	for y, row := range strings.Split(paint, "\n") {
		if before, _, ok := strings.Cut(row, "HOVER_SENTINEL"); ok {
			bold = buf.Get(len([]rune(before)), y).Attr&cell.AttrBold != 0
		}
	}
	if !bold {
		t.Fatal("Markdown emphasis was not painted")
	}
	sx, sy := symbolHoverCell(t, app, 2, 14)
	x, y := fw.Position()
	w, h := fw.Size()
	if x > sx || x+w <= sx || (y != sy+1 && y+h != sy) {
		t.Fatalf("card at %d,%d %dx%d does not belong to the symbol at %d,%d", x, y, w, h, sx, sy)
	}

	// Motion inside the same symbol neither asks again nor starts to hide.
	runAppCommand(t, app, symbolHoverMove(t, app, 2, 19))
	if service.hoverCalls.Load() != 1 || app.lsp.hoverCard == nil || app.lsp.hoverCard.hiding {
		t.Fatal("motion inside the symbol changed the card or asked again")
	}
}

func TestSymbolDocumentationStaysOnTheCardAndClosesAfterThePointerLeaves(t *testing.T) {
	app, service := symbolHoverTestApp(t, 160, 32)
	symbolHoverRest(t, app, 2, 16)
	fw := hoverCardWindow(t, app)
	symbolHoverMove(t, app, 2, 22) // the space after the call
	if app.lsp.hoverCard == nil || !app.lsp.hoverCard.hiding {
		t.Fatal("leaving the symbol did not start the hiding delay")
	}
	expired := symbolHoverHideMsg{app.lsp.hoverHideSequence}
	x, y := fw.Position()
	app.Update(tea.MouseMotionMsg{X: x + 2, Y: y + 1, Button: tea.MouseNone})
	app.Update(expired)
	if app.overlayHost.Window(ui.OverlaySymbolHover) != fw || app.lsp.hoverCard.hiding {
		t.Fatal("moving onto the card did not keep it")
	}
	runAppCommand(t, app, symbolHoverMove(t, app, 2, 22)) // the real hiding delay
	if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || app.lsp.hoverCard != nil || service.hoverCalls.Load() != 1 {
		t.Fatal("the card did not close after the pointer left the symbol and the card")
	}
}

func TestSymbolDocumentationClosesAfterThePointerLeavesTheEditor(t *testing.T) {
	app, _ := symbolHoverTestApp(t, 160, 32)
	symbolHoverRest(t, app, 2, 16)
	hoverCardWindow(t, app)
	if app.classifyShellRegion(0, 0, true) == regionEditor || app.windowManager.WindowAt(0, 0) != nil {
		t.Fatal("the header cell is not outside the editor")
	}
	_, cmd := app.Update(tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseNone})
	runAppCommand(t, app, cmd) // the real hiding delay
	if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || app.lsp.hoverCard != nil {
		t.Fatal("the card stayed open after the pointer left the editor")
	}
}

func TestSymbolDocumentationKeysWheelAndClicks(t *testing.T) {
	t.Run("escape closes only the card", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		ed := app.EditorState.Editor
		symbolHoverRest(t, app, 2, 16)
		hoverCardWindow(t, app)
		app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || app.EditorState.Editor != ed || !ed.IsOpen() ||
			app.focusTarget() != FocusEditor || app.composer.input.Value() != "keep the private draft" {
			t.Fatal("Escape did more than close the passive card")
		}
	})
	t.Run("typing closes the card and edits", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		ed := app.EditorState.Editor
		symbolHoverRest(t, app, 2, 16)
		app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || ed.Value() != "x"+symbolHoverSource {
			t.Fatalf("typing did not close the card and reach the source: %q", ed.Value())
		}
	})
	t.Run("wheel over source closes the card", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		symbolHoverRest(t, app, 2, 16)
		x, y := symbolHoverCell(t, app, 0, 2)
		app.Update(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) {
			t.Fatal("scrolling the source left the card behind")
		}
	})
	t.Run("wheel over the card scrolls it passively", func(t *testing.T) {
		app, service := symbolHoverTestApp(t, 160, 32)
		paragraphs := make([]string, 30)
		for i := range paragraphs {
			paragraphs[i] = fmt.Sprintf("Paragraph %02d.", i+1)
		}
		service.hover = insight.LSPHover{Text: strings.Join(paragraphs, "\n\n"), Markdown: true}
		symbolHoverRest(t, app, 2, 16)
		fw := hoverCardWindow(t, app)
		symbolHoverPaint(app, fw)
		area := fw.Content.(*ui.WindowFrameWidget).Body().(*richReader)
		x, y := fw.Position()
		// A real wheel gesture first moves the pointer onto the card's text.
		_, cmd := app.Update(tea.MouseMotionMsg{X: x + 5, Y: y + 2, Button: tea.MouseNone})
		runAppCommand(t, app, cmd)
		for range 2 {
			_, cmd = app.Update(tea.MouseWheelMsg{X: x + 5, Y: y + 2, Button: tea.MouseWheelDown})
			runAppCommand(t, app, cmd)
		}
		after, _ := symbolHoverPaint(app, fw)
		if app.overlayHost.Window(ui.OverlaySymbolHover) != fw || app.focusedPopup() == fw || app.focusTarget() != FocusEditor {
			t.Fatal("wheel over the card closed it or took focus")
		}
		if area.ScrollModel().Offset() == 0 || strings.Contains(after, "Paragraph 01.") {
			t.Fatalf("wheel did not scroll the card: offset=%d\n%s", area.ScrollModel().Offset(), after)
		}
	})
	t.Run("click focuses the card for reading", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		ed := app.EditorState.Editor
		symbolHoverRest(t, app, 2, 16)
		fw := hoverCardWindow(t, app)
		x, y := fw.Position()
		app.Update(tea.MouseClickMsg{X: x + 2, Y: y + 1, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: x + 2, Y: y + 1, Button: tea.MouseLeft})
		if app.focusedPopup() != fw {
			t.Fatal("a click did not focus the card")
		}
		app.Update(tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseNone})
		app.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		if app.overlayHost.Window(ui.OverlaySymbolHover) != fw || ed.Value() != symbolHoverSource {
			t.Fatal("a focused card closed on pointer departure or let a key edit the source")
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || !ed.IsOpen() {
			t.Fatal("Escape did not close the focused card")
		}
	})
	t.Run("click outside closes the card", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		symbolHoverRest(t, app, 2, 16)
		x, y := symbolHoverCell(t, app, 0, 2)
		app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) {
			t.Fatal("a click outside left the card open")
		}
	})
}

func TestSymbolDocumentationDropsStaleAndQuietAnswers(t *testing.T) {
	pending := func(t *testing.T, app *App) tea.Msg {
		t.Helper()
		symbolHoverMove(t, app, 2, 16)
		_, cmd := app.Update(symbolHoverDueMsg{app.lsp.hover})
		if cmd == nil {
			t.Fatal("the rest delay did not send the question")
		}
		return cmd()
	}
	t.Run("pointer moved to another symbol", func(t *testing.T) {
		app, service := symbolHoverTestApp(t, 160, 32)
		reply := pending(t, app)
		symbolHoverMove(t, app, 2, 6)
		app.Update(reply)
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || service.hoverCalls.Load() != 1 {
			t.Fatal("a reply for the previous symbol opened a card")
		}
	})
	t.Run("source changed", func(t *testing.T) {
		app, _ := symbolHoverTestApp(t, 160, 32)
		reply := pending(t, app)
		app.EditorState.Editor.HandleEvent(tea.KeyPressMsg{Code: 'z', Text: "z"})
		app.Update(reply)
		if app.overlayHost.IsOpen(ui.OverlaySymbolHover) {
			t.Fatal("a reply for the previous source revision opened a card")
		}
	})
	t.Run("language generation reset", func(t *testing.T) {
		app, service := symbolHoverTestApp(t, 160, 32)
		symbolHoverMove(t, app, 2, 16)
		r := app.lsp.hover
		app.resetLSPRequestContext()
		if _, cmd := app.Update(symbolHoverDueMsg{r}); cmd != nil || service.hoverCalls.Load() != 0 || r.ctx.Err() == nil {
			t.Fatal("a retired question was still sent")
		}
	})
	for _, quiet := range []struct {
		name  string
		hover insight.LSPHover
		err   error
	}{{name: "empty answer"}, {name: "failed request", err: errors.New("server stopped")}} {
		t.Run(quiet.name, func(t *testing.T) {
			app, service := symbolHoverTestApp(t, 160, 32)
			service.hover, service.hoverErr = quiet.hover, quiet.err
			symbolHoverRest(t, app, 2, 16)
			frame := ansi.Strip(app.View().RenderContent())
			if app.overlayHost.IsOpen(ui.OverlaySymbolHover) || service.hoverCalls.Load() != 1 ||
				strings.Contains(frame, "No symbol documentation") || strings.Contains(frame, "Could not get information") {
				t.Fatal("passive hover showed a card or a notice without documentation")
			}
		})
	}
	t.Run("server without hover", func(t *testing.T) {
		app, service := symbolHoverTestApp(t, 160, 32)
		service.assistance.Hover = false
		symbolHoverMove(t, app, 2, 16)
		if app.lsp.hover != nil {
			t.Fatal("pointer asked a server that does not support hover")
		}
	})
	t.Run("hover setting off keeps Alt+K", func(t *testing.T) {
		app, service := symbolHoverTestApp(t, 160, 32)
		service.hoverOff = true
		symbolHoverMove(t, app, 2, 16)
		if app.lsp.hover != nil {
			t.Fatal("pointer asked with documentation on hover turned off")
		}
		app.EditorState.Editor.SetCursorPosition(2, 16)
		_, cmd := app.Update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModAlt})
		runAppCommand(t, app, cmd)
		if fw := hoverCardWindow(t, app); app.focusedPopup() != fw || service.hoverCalls.Load() != 1 {
			t.Fatal("Alt+K did not open the focused reader")
		}
	})
}

func TestSymbolDocumentationShowsProblemsFirst(t *testing.T) {
	app, _ := symbolHoverTestApp(t, 160, 32)
	ed := app.EditorState.Editor
	facts := editorDiagnosticFacts(ed, []insight.LSPDiagnostic{{Line: 2, Col: 14, EndLine: 2, EndCol: 20,
		Severity: editor.DiagError, Message: "PROBLEM_SENTINEL is not defined"}})
	ed.SetDiagnostics(facts)
	symbolHoverMove(t, app, 2, 16)
	if !app.overlayHost.IsOpen(ui.OverlayDiagHover) {
		t.Fatal("the problem card did not open at once")
	}
	_, cmd := app.Update(symbolHoverDueMsg{app.lsp.hover})
	runAppCommand(t, app, cmd)
	fw := hoverCardWindow(t, app)
	paint, _ := symbolHoverPaint(app, fw)
	problem, docs := strings.Index(paint, "PROBLEM_SENTINEL"), strings.Index(paint, "HOVER_SENTINEL")
	if app.overlayHost.IsOpen(ui.OverlayDiagHover) || !strings.Contains(paint, "Error") || problem < 0 || docs < problem {
		t.Fatalf("one card must show the problem, then the documentation:\n%s", paint)
	}
	symbolHoverMove(t, app, 2, 18)
	if app.overlayHost.IsOpen(ui.OverlayDiagHover) || app.overlayHost.Window(ui.OverlaySymbolHover) != fw {
		t.Fatal("the problem card opened over the combined card")
	}
	facts.ID = "test-republished-batch"
	ed.SetDiagnostics(facts)
	app.Update(struct{}{})
	if app.overlayHost.IsOpen(ui.OverlaySymbolHover) {
		t.Fatal("the card kept problems that were republished")
	}
}

// hoverBaselineIcon is the shape of the MDN Baseline icon that HTML and CSS
// language servers embed in their documentation.
const hoverBaselineIcon = `<svg width="18" height="10" viewBox="0 0 540 300" fill="none" xmlns="http://www.w3.org/2000/svg">` +
	`<style>.green-shape { fill: #C4EED0; @media (prefers-color-scheme: dark) { fill: #125225; } }</style>` +
	`<path d="M0 0H540V300H0Z" class="green-shape"/></svg>`

// An image embedded in documentation is shown as an image with its
// description, never as its data address: as colored cells in any terminal,
// and as native graphics where the terminal draws images.
func TestSymbolDocumentationShowsEmbeddedImages(t *testing.T) {
	initTestSVGRenderer(t)
	icon := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(hoverBaselineIcon))
	docs := "The title element.\n\n![Baseline icon](" + icon + ") _Widely available across major browsers_"
	for _, protocol := range []tea.ImageProtocol{tea.ImageNone, tea.ImageKitty, tea.ImageSixel} {
		native := protocol != tea.ImageNone
		app, service := symbolHoverTestApp(t, 160, 32)
		service.hover = insight.LSPHover{Text: docs, Markdown: true}
		if native {
			app.terminals.images = terminalImageState{supported: protocol == tea.ImageKitty, sixel: protocol == tea.ImageSixel, cellWidth: 9, cellHeight: 20}
			app.refreshPaneImageGraphics()
		}
		symbolHoverRest(t, app, 2, 16)
		fw := hoverCardWindow(t, app)
		paint, buf := symbolHoverPaint(app, fw)
		if strings.Contains(paint, "data:") || strings.Contains(paint, "base64") || strings.Contains(paint, "PHN2Zy") {
			t.Fatalf("native=%t: the card shows the image address:\n%s", native, paint)
		}
		for _, want := range []string{"Baseline icon", "Widely available across major browsers"} {
			if !strings.Contains(paint, want) {
				t.Fatalf("native=%t: the card is missing %q:\n%s", native, want, paint)
			}
		}
		var pictures []*ui.Picture
		for _, row := range app.lsp.hoverCard.reader.Rows() {
			if picture, line, _ := row.Picture(); picture != nil && line == 0 {
				pictures = append(pictures, picture)
			}
		}
		if len(pictures) != 1 || pictures[0].Rows != 2 {
			t.Fatalf("native=%t: the card has pictures %+v, want one two-row icon", native, pictures)
		}
		w, h := fw.Size()
		blocks, placeholders := 0, 0
		for y := range h {
			for x := range w {
				switch c := buf.Get(x, y); {
				case strings.ContainsRune(c.Content, kitty.Placeholder):
					placeholders++
				case c.Char == '▀' || c.Content == "▀":
					blocks++
				}
			}
		}
		view := app.View()
		if native {
			if placeholders == 0 || blocks != 0 || len(contentImages(view)) != 1 || contentImages(view)[0].Protocol != protocol {
				t.Fatalf("protocol %v did not draw the icon natively: placeholders=%d blocks=%d placements=%d", protocol, placeholders, blocks, len(contentImages(view)))
			}
			app.closeSymbolHoverCard()
			if view := app.View(); len(contentImages(view)) != 0 {
				t.Fatal("a closed card kept its image placement")
			}
			continue
		}
		if blocks == 0 || placeholders != 0 || len(contentImages(view)) != 0 {
			t.Fatalf("a terminal without graphics did not paint the icon in cells: blocks=%d placeholders=%d", blocks, placeholders)
		}
	}
}
