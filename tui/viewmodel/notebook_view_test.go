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
	"crude/tui/filetree"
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
		return len(v.Images) == 1 && v.Images[0].Protocol == tea.ImageSixel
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
				images := app.View().Images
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
