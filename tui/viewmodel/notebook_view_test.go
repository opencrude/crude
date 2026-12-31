package viewmodel

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/internal/termstream"
	"crude/tui/filetree"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/document"
	"crude/workspace/kernelruntime"
)

// notebookJupyterPath is the kernel search path of the developer's machine.
// It is read before any test replaces HOME, so the real-kernel journey finds
// the installed Python kernel.
var notebookJupyterPath = func() string {
	var dirs []string
	if env := os.Getenv("JUPYTER_PATH"); env != "" {
		dirs = append(dirs, env)
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "jupyter"), filepath.Join(home, "Library", "Jupyter"))
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "jupyter"))
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}()

// oneCellNotebook is a valid nbformat 4 notebook with one code cell.
const oneCellNotebook = `{
 "cells": [
  {
   "cell_type": "code",
   "execution_count": null,
   "id": "first",
   "metadata": {},
   "outputs": [],
   "source": [
    "print(40 + 2)"
   ]
  }
 ],
 "metadata": {
  "kernelspec": {
   "display_name": "Python 3",
   "language": "python",
   "name": "python3"
  }
 },
 "nbformat": 4,
 "nbformat_minor": 5
}
`

func writeNotebookFixture(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(oneCellNotebook), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func openNotebookFromTree(t *testing.T, app *App, path string) {
	t.Helper()
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	_ = app.View()
}

func pressNotebookKey(t *testing.T, app *App, key tea.KeyPressMsg) {
	t.Helper()
	_, command := app.Update(key)
	runAppCommand(t, app, command)
	_ = app.View()
}

func typeNotebookText(t *testing.T, app *App, text string) {
	t.Helper()
	for _, r := range text {
		pressNotebookKey(t, app, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func activeNotebookText(t *testing.T, app *App) string {
	t.Helper()
	tab := app.Win.ActiveTab()
	if tab == nil {
		t.Fatal("no active tab")
	}
	ed := app.editorForTab(tab.ID)
	if ed == nil {
		t.Fatal("the notebook tab has no editor")
	}
	return ed.Value()
}

func TestNotebookTextEditKeepsTheChangeSmall(t *testing.T) {
	cases := []struct{ old, text string }{
		{"", ""},
		{"", "abc"},
		{"abc", ""},
		{"abc", "abc"},
		{"abc", "abcd"},
		{"abcd", "abc"},
		{"print(1)", "print(12)"},
		{"aéb", "aèb"},
		{"x😀y", "x😃y"},
		{"日本", "日本語"},
		{"日本語", "日本"},
		{"aaa", "aaaa"},
	}
	for _, tc := range cases {
		edit := document.MinimalEdit(tc.old, tc.text)
		got := tc.old[:edit.Start] + edit.Text + tc.old[edit.End:]
		if got != tc.text {
			t.Fatalf("%q -> %q: edit %+v gives %q", tc.old, tc.text, edit, got)
		}
		if !utf8.ValidString(edit.Text) || !utf8.ValidString(tc.old[:edit.Start]) || !utf8.ValidString(tc.old[edit.End:]) {
			t.Fatalf("%q -> %q: edit %+v splits a character", tc.old, tc.text, edit)
		}
		if tc.old == tc.text && (edit.Start != edit.End || edit.Text != "") {
			t.Fatalf("equal text gave a change: %+v", edit)
		}
	}
	if edit := document.MinimalEdit("print(1)", "print(12)"); edit.Start != 7 || edit.End != 7 || edit.Text != "2" {
		t.Fatalf("one typed key changed more than one character: %+v", edit)
	}
}

func TestNotebookTreeJourneyEditsCellsThroughTheEditor(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	path := writeNotebookFixture(t, ws.RootPath, "analysis.ipynb")
	app.composer.input.SetInput("keep this draft")

	openNotebookFromTree(t, app, path)
	nb := app.activeNotebook()
	if nb == nil {
		t.Fatal("the tree did not open the notebook view")
	}
	if nb.Path() != path || nb.Mode() != "command" || nb.SelectedCell() == "" {
		t.Fatalf("notebook state: path=%q mode=%q cell=%q", nb.Path(), nb.Mode(), nb.SelectedCell())
	}
	paint := ansi.Strip(app.View().RenderContent())
	if !strings.Contains(paint, "print(40 + 2)") {
		t.Fatalf("the cell source is not on the screen:\n%s", paint)
	}
	place, _, _ := app.activeHeaderContext()
	header := ""
	for _, segment := range app.statusHeaderRightSegments() {
		header += segment.Text + "|"
	}
	if place != "Cell 1 of 1" || header != "Cell 1 of 1|" {
		t.Fatalf("the header tells about the file of the notebook: %q", header)
	}
	hints := app.compactContextHelpSegments()
	if len(hints) == 0 || hints[0].Key != "Enter" {
		t.Fatalf("notebook focus displayed unrelated hints: %+v", hints)
	}

	// b adds a code cell below; the editor document receives it.
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'b', Text: "b"})
	if text := activeNotebookText(t, app); strings.Count(text, `"cell_type"`) != 2 {
		t.Fatalf("the new cell did not reach the editor:\n%s", text)
	}
	if app.composer.input.Value() != "keep this draft" {
		t.Fatalf("a notebook key reached the composer: %q", app.composer.input.Value())
	}

	// Enter edits the new cell, typed text becomes its source and Esc goes
	// back to command mode.
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if nb.Mode() != "edit" {
		t.Fatalf("Enter did not start edit mode: %q", nb.Mode())
	}
	typeNotebookText(t, app, "x = 1")
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEscape})
	if nb.Mode() != "command" {
		t.Fatalf("Esc did not end edit mode: %q", nb.Mode())
	}
	if text := activeNotebookText(t, app); !strings.Contains(text, `"x = 1"`) {
		t.Fatalf("the typed source did not reach the editor:\n%s", text)
	}
	if app.composer.input.Value() != "keep this draft" {
		t.Fatalf("typed text reached the composer: %q", app.composer.input.Value())
	}

	// Alt+V shows the JSON source in the editor, and again shows the cells.
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	if app.activeNotebook() != nil {
		t.Fatal("Alt+V did not show the notebook source")
	}
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, `"cell_type"`) {
		t.Fatalf("the source view does not show the JSON:\n%s", paint)
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModAlt})
	if app.activeNotebook() == nil {
		t.Fatal("Alt+V did not show the cells again")
	}

	// Save writes the edited notebook through the editor's save path.
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), `"x = 1"`) {
			if strings.Count(string(data), `"cell_type"`) != 2 {
				t.Fatalf("the saved notebook lost a cell:\n%s", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("save did not write the notebook: %v\n%s", err, data)
		}
		time.Sleep(20 * time.Millisecond)
		_ = app.View()
	}

	app.closeEditorTabForce(path)
	_ = app.View()
	if app.activeNotebook() != nil {
		t.Fatal("the closed notebook is still active")
	}
}

// Ctrl+F and Ctrl+H search the cells with the same window as every document.
// Replace all is one change, which Ctrl+Z takes back.
func TestNotebookFindAndReplaceJourney(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	path := writeNotebookFixture(t, ws.RootPath, "find.ipynb")
	openNotebookFromTree(t, app, path)
	nb := app.activeNotebook()
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'b', Text: "b"})
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	typeNotebookText(t, app, "print(1)")
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEscape})
	before := activeNotebookText(t, app)

	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'h', Mod: tea.ModCtrl})
	if app.find.target != ui.FindTarget(nb) || !app.find.replace.ReplaceMode {
		t.Fatalf("Ctrl+H searches %T", app.find.target)
	}
	typeNotebookText(t, app, "print")
	if state := nb.FindState(); state.Count != 2 || nb.Mode() != "command" {
		t.Fatalf("state %+v in mode %q", state, nb.Mode())
	}
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "2 of 2") {
		t.Fatalf("the window does not count from the selected cell:\n%s", paint)
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyTab})
	typeNotebookText(t, app, "show")
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl | tea.ModAlt})
	if text := activeNotebookText(t, app); strings.Contains(text, "print") || strings.Count(text, "show(") != 2 {
		t.Fatalf("Replace all left:\n%s", text)
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEscape})
	if app.find.target != nil {
		t.Fatal("Esc did not close Find")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if text := activeNotebookText(t, app); text != before {
		t.Fatalf("Ctrl+Z did not take Replace all back:\n%s", text)
	}
}

func TestNotebookAskCrudeUsesCellNotJSON(t *testing.T) {
	for _, editing := range []bool{false, true} {
		app, ws := newRealShellApp(t)
		paneJourneySize(app, 160, 40)
		path := writeNotebookFixture(t, ws.RootPath, "analysis.ipynb")
		openNotebookFromTree(t, app, path)
		want := "print(40 + 2)"
		if editing {
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
			app.activeNotebook().Editor().SyntaxEditor().SetSelection(0, 6, 0, 12)
			want = "40 + 2"
		}
		pressAskCrude(t, app)
		ref := askComposerRef(t, app)
		if ref.SourcePath != path || ref.Content != want || ref.NotebookCell() != "first" || !strings.Contains(ref.Title, "cell 1") {
			t.Fatalf("wrong cell reference: %q, %q", ref.Title, ref.Content)
		}
		runAppCommand(t, app, app.openAttachment(ref.ID, false))
		_ = app.View()
		if nb := app.activeNotebook(); nb == nil || nb.SelectedCell() != "first" {
			t.Fatal("the chip did not open its cell")
		}
	}
}

func TestNotebookGraphicsAfterFirstPaint(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 32)
	sink := make(sceneSink, 256)
	app.eventBus.SetSink(sink)
	path := filepath.Join(ws.RootPath, "image.ipynb")
	output := `"outputs": [{"output_type":"display_data","metadata":{},"data":{"image/png":"` + strings.TrimPrefix(testPNGData(t), "data:image/png;base64,") + `"}}]`
	if err := os.WriteFile(path, []byte(strings.Replace(oneCellNotebook, `"outputs": []`, output, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	openNotebookFromTree(t, app, path)
	pumpScene(t, app, sink, func() bool { return strings.ContainsRune(app.View().RenderContent(), '▀') })
	app.terminals.images = terminalImageState{sixel: true, cellWidth: 8, cellHeight: 16}
	app.refreshPaneImageGraphics()
	pumpScene(t, app, sink, func() bool {
		v := app.View()
		return len(contentImages(v)) == 1 && contentImages(v)[0].Protocol == tea.ImageSixel
	})
}

func TestNotebookRunsACellOnTheCoreKernel(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real Jupyter kernel")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the kernel fixture is a Unix Python install")
	}
	t.Setenv("JUPYTER_PATH", notebookJupyterPath)
	core := remoteJourneyRuntime(t, "http://127.0.0.1:9", func(w *workspace.Workspace) { grantSemanticFixture(t, w) })
	root := t.TempDir()
	path := writeNotebookFixture(t, root, "run.ipynb")
	shell := newRemoteJourneyShell(t, core, root)
	app := shell.app
	kernels, ok := app.ws.(shellport.NotebookKernels)
	if !ok {
		t.Fatal("the connected workspace has no kernel service")
	}
	specs, err := kernels.KernelSpecs(t.Context(), kernelruntime.SourceRequest{})
	if err != nil || !hasPythonSpec(specs) {
		t.Skipf("no python3 Jupyter kernel is installed: %v %+v", err, specs)
	}
	paneJourneySize(app, 120, 40)

	openNotebookFromTree(t, app, path)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.activeNotebook() != nil })
	nb := app.activeNotebook()

	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 60*time.Second, func() bool {
		_ = app.View()
		text := activeNotebookText(t, app)
		return strings.Contains(text, "42") && strings.Contains(text, `"execution_count": 1`)
	})
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "42") {
		t.Fatalf("the output is not on the screen:\n%s", paint)
	}
	if !strings.Contains(nb.Status(), "Python") {
		t.Fatalf("kernel status = %q", nb.Status())
	}
}

func hasPythonSpec(specs []kernelruntime.Spec) bool {
	for _, spec := range specs {
		if spec.Name == "python3" {
			return true
		}
	}
	return false
}

// plotlyNotebook is a notebook whose one cell holds a saved Plotly mesh3d
// figure, as `fig.show()` leaves it in a Jupyter notebook.
const plotlyNotebook = `{
 "cells": [
  {
   "cell_type": "code",
   "execution_count": 1,
   "id": "plot",
   "metadata": {},
   "outputs": [
    {
     "data": {
      "application/vnd.plotly.v1+json": {"data": [{"type": "mesh3d", "x": [0, 1, 0, 0], "y": [0, 0, 1, 0], "z": [0, 0, 0, 1], "i": [0, 0, 0, 1], "j": [1, 1, 2, 2], "k": [2, 3, 3, 3]}], "layout": {"title": {"text": "Tetra"}}},
      "text/html": ["<div>plot</div>"]
     },
     "metadata": {},
     "output_type": "display_data"
    }
   ],
   "source": ["fig.show()"]
  }
 ],
 "metadata": {},
 "nbformat": 4,
 "nbformat_minor": 5
}
`

func TestNotebookPlotlyFigureTurnsInTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    terminalImageState
		protocol tea.ImageProtocol
	}{
		{"kitty", terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}, tea.ImageKitty},
		{"sixel", terminalImageState{sixel: true, cellWidth: 9, cellHeight: 20}, tea.ImageSixel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 120, 40)
			app.terminals.images = tc.state
			app.refreshPaneImageGraphics()
			path := filepath.Join(ws.RootPath, "plot.ipynb")
			if err := os.WriteFile(path, []byte(plotlyNotebook), 0o600); err != nil {
				t.Fatal(err)
			}
			sink := make(sceneSink, 256)
			app.eventBus.SetSink(sink)
			openNotebookFromTree(t, app, path)
			nb := app.activeNotebook()
			if nb == nil {
				t.Fatal("the tree did not open the notebook view")
			}
			pumpScene(t, app, sink, func() bool {
				images := contentImages(app.View())
				return len(images) == 1 && images[0].Protocol == tc.protocol
			})
			if text := activeNotebookText(t, app); text != plotlyNotebook {
				t.Fatal("showing the figure changed the notebook text")
			}

			// F gives the keys to the figure: Left turns it and a new frame
			// replaces the old picture. Esc gives the keys back.
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'f', Text: "f"})
			before := shownImage(app)
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyLeft})
			pumpScene(t, app, sink, func() bool {
				after := shownImage(app)
				return after != nil && after != before
			})
			if nb.SelectedCell() == "" || nb.Mode() != "command" {
				t.Fatalf("turning the figure changed the notebook: cell=%q mode=%q", nb.SelectedCell(), nb.Mode())
			}
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEscape})
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'b', Text: "b"})
			if text := activeNotebookText(t, app); strings.Count(text, `"cell_type"`) != 2 {
				t.Fatal("after Esc the notebook did not take its keys back")
			}
		})
	}
}

// notebookWithText has code, Markdown and an output that all wrap on a phone.
const notebookWithText = `{
 "cells": [
  {"cell_type": "markdown", "id": "note", "metadata": {}, "source": ["Read **these** results before you change the model again."]},
  {"cell_type": "code", "execution_count": 2, "id": "calc", "metadata": {}, "source": ["total = first_value + second_value + third_value"],
   "outputs": [{"output_type": "stream", "name": "stdout", "text": ["alpha beta gamma delta epsilon zeta eta theta\\n"]}]}
 ],
 "metadata": {},
 "nbformat": 4,
 "nbformat_minor": 5
}
`

func openNotebookWithText(t *testing.T, w, h int) *App {
	t.Helper()
	app := askCrudeApp(t, w, h, nil)
	path := filepath.Join(app.ws.RootPath(), "text.ipynb")
	if err := os.WriteFile(path, []byte(notebookWithText), 0o600); err != nil {
		t.Fatal(err)
	}
	openNotebookFromTree(t, app, path)
	if app.activeNotebook() == nil {
		t.Fatal("the notebook did not open")
	}
	return app
}

// A finger selects text in every part of a notebook, gives it to a chat, and
// reaches the commands of a cell without a key.
func TestPhoneNotebookSelectsAndOpensTheCellMenu(t *testing.T) {
	app := openNotebookWithText(t, 160, 40)
	f := onPhone(t, app)
	nb := app.activeNotebook()
	for _, word := range []string{"results", "second_value", "gamma"} {
		f.press(word)
		f.selected(word, "a long press on "+word)
		if nb.Mode() != "command" {
			t.Fatalf("a long press on %q started to edit", word)
		}
	}
	// The finger goes on to the next row of a wrapped output.
	x, y := f.at("alpha")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: x + 1, Y: y})
	x, y = f.at("theta")
	f.gesture(termstream.Gesture{Name: termstream.GesturePickMove, X: x + 1, Y: y})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
	f.selected("alpha beta gamma delta epsilon zeta eta theta", "a drag over two rows")
	messages := make(chan tea.Msg, 16)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	before := len(app.ws.Sessions())
	received := false
	checkPublication := func(msg tea.Msg) {
		if _, ready := msg.(remoteSessionReadyMsg); ready {
			received = true
			if len(app.ws.Sessions()) != before {
				t.Fatal("the worker published the chat before Update received it")
			}
		}
	}
	f.command("Ask Crude")
	for len(app.composerAttachments()) == 0 {
		select {
		case msg := <-messages:
			checkPublication(msg)
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd, checkPublication)
			app.View()
		case <-time.After(5 * time.Second):
			t.Fatal("Ask Crude gave the chat nothing")
		}
	}
	if !received || app.ActiveSession == nil || len(app.ws.Sessions()) != before+1 ||
		app.ws.SessionsByAgent()[app.AgentView.ActiveID()] != app.ActiveSession {
		t.Fatal("the selected chat does not own the new session")
	}
	if ref := askComposerRef(t, app); !strings.HasSuffix(ref.Content, "\nalpha beta gamma delta epsilon zeta eta theta") {
		t.Fatalf("the chat got %q", ref.Content)
	}

	// Beside the text a long press opens the menu of the cell as a sheet.
	app.showPhoneMain()
	openNotebookFromTree(t, app, nb.Path())
	_, y = f.at("[2]")
	f.gesture(termstream.Gesture{Name: termstream.GesturePick, X: phoneTestCols - 5, Y: y})
	f.gesture(termstream.Gesture{Name: termstream.GesturePickEnd})
	st, win, frame := app.contextMenuLevel(0)
	if st == nil || st.Title != "Cell 2" || !st.Sheet {
		t.Fatalf("no menu of cell 2:\n%s", shellText(app))
	}
	for _, section := range st.Sections {
		for _, item := range section.Items {
			if item.Detail != "" {
				t.Fatalf("%q shows the key %q to a finger", item.Label, item.Detail)
			}
		}
	}
	wx, wy := win.Position()
	col, lines := menuRowLines(t, frame, wx, wy, "Move up")
	f.tap(col, lines[len(lines)/2])
	if text := activeNotebookText(t, app); strings.Index(text, `"calc"`) > strings.Index(text, `"note"`) {
		t.Fatalf("Move up did not move the cell:\n%s", text)
	}
}

// A mouse drags over any part of a notebook. Ask Crude and the menu then have
// that text, not the whole cell.
func TestNotebookDragSelectsForAskCrude(t *testing.T) {
	app := openNotebookWithText(t, 160, 40)
	drag := func(from, to string) {
		t.Helper()
		x0, y0 := shellTextCell(t, app, from)
		x1, y1 := shellTextCell(t, app, to)
		x1 += len(to) - 1
		app.Update(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
		app.Update(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
		app.View()
	}
	drag("beta", "delta")
	x, y := shellTextCell(t, app, "gamma")
	rowJourneyClick(t, app, x, y, tea.MouseRight)
	st, _, _ := app.contextMenuLevel(0)
	if st == nil || st.Sections[0].Items[0].Label != "Copy selection" {
		t.Fatalf("the menu does not copy the selection: %+v", st)
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEscape})
	drag("first_value", "second_value")
	pressAskCrude(t, app)
	if ref := askComposerRef(t, app); !strings.HasSuffix(ref.Content, "\nfirst_value + second_value") {
		t.Fatalf("Ask Crude got %q", ref.Content)
	}
}

// shellTextCell finds text on the shell's screen: the cell of its first
// character.
func shellTextCell(t *testing.T, app *App, text string) (x, y int) {
	t.Helper()
	for y := range app.height {
		if before, _, ok := strings.Cut(rowText(app, y), text); ok {
			return len([]rune(before)), y
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", text, shellText(app))
	return 0, 0
}

// Restart asks in the shared dialog, which a finger can answer.
func TestNotebookRestartAsksInADialog(t *testing.T) {
	app := askCrudeApp(t, 100, 30, nil)
	openNotebookFromTree(t, app, writeNotebookFixture(t, app.ws.RootPath(), "restart.ipynb"))
	nb, restarts := app.activeNotebook(), 0
	ask := func() {
		app.confirmKernelRestart(nb, true, func() { restarts++ })
		app.View()
		if fw := app.focusedPopup(); fw == nil || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Restart the kernel and run all cells?") {
			t.Fatal("no dialog asks about the restart")
		}
	}
	ask()
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	if restarts != 0 || app.focusedPopup() != nil {
		t.Fatalf("Esc restarted the kernel %d times or left the dialog", restarts)
	}
	ask()
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if restarts != 1 || app.focusedPopup() != nil {
		t.Fatalf("Restart restarted the kernel %d times or left the dialog", restarts)
	}
}

func TestNotebookOpenFullOutputAsText(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "diagnostics.ipynb")
	text := strings.Repeat("α failure\n", 1200) + "last diagnostic"
	data := strings.Replace(oneCellNotebook, `"outputs": []`, `"outputs": [{"output_type":"error","ename":"Error","evalue":"`+strings.ReplaceAll(text, "\n", `\n`)+`","traceback":["trace"]}]`, 1)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
	app := shell.app
	paneJourneySize(app, 120, 34)
	openNotebookFromTree(t, app, path)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.activeNotebook() != nil })
	nb := app.activeNotebook()
	original := app.EditorState.Editor
	menu, ok := app.notebookMenu(nb, func(deliver func(tea.Msg)) (*ui.ContextMenuState, bool) { return nb.Menu(deliver), true })
	if !ok || menu == nil {
		t.Fatal("missing notebook menu")
	}
	var open func()
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Open output as text" && !item.Disabled {
				open = item.Action
			}
		}
	}
	if open == nil {
		t.Fatal("the cell has no way to view the complete diagnostic as text")
	}
	// A completed read must not open another tab over the user's new view.
	group := app.Win.ActiveGroup()
	tabs := app.Win.GroupTabCount(group)
	open()
	if app.menus.command == nil {
		t.Fatal("the output action did not request a document")
	}
	late, ok := app.menus.command().(paneFilesOpenedMsg)
	if !ok || len(late.files) != 1 || late.files[0].err != nil || late.files[0].snapshot == nil {
		t.Fatal("the core did not prepare the output copy")
	}
	id := late.files[0].snapshot.ID
	if !app.toggleNotebookSource() {
		t.Fatal("could not switch to the JSON source")
	}
	_, cmd := app.Update(late)
	runAppCommand(t, app, cmd)
	if app.Win.GroupTabCount(group) != tabs || len(app.documentViews(id)) != 0 {
		t.Fatal("a stale notebook result opened over the JSON source")
	}
	if !app.toggleNotebookSource() {
		t.Fatal("could not return to the notebook")
	}
	app.View()
	open()
	runAppCommand(t, app, app.menus.command)
	ed := app.EditorState.Editor
	if ed == nil || ed == original || !document.IsUntitledID(ed.DocumentState().DocumentID) || ed.Value() != "Error: "+text+"\ntrace" {
		t.Fatal("the full output did not open in a separate unnamed editor")
	}
	if original.Value() != data || original.Modified() {
		t.Fatal("opening output changed the notebook")
	}
	target := bufferTarget{ed}
	target.SetFind(ui.FindQuery{Text: "last diagnostic"})
	if got := target.FindState(); got.Count != 1 {
		t.Fatalf("cannot search past the preview: %+v", got)
	}
	target.StepFind(true)
	if ed.CursorLine() != 1200 {
		t.Fatalf("Find reached line %d instead of the last diagnostic", ed.CursorLine()+1)
	}
}
