package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/text/indentation"
	"crude/tui/editor"
	"crude/workspace"
)

func abbreviationEditor(t *testing.T, source string, width int) (*App, *editor.Editor) {
	t.Helper()
	return automationEditor(t, "index.html", source, width)
}

func automationEditor(t *testing.T, name, source string, width int) (*App, *editor.Editor) {
	t.Helper()
	app := newDiagnosticsTreeApp(t, t.TempDir())
	path := filepath.Join(app.ws.RootPath(), name)
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.openEditorTab(path); err != nil {
		t.Fatal(err)
	}
	app.Update(tea.WindowSizeMsg{Width: width, Height: 24})
	app.setFocusEditor()
	app.View()
	return app, app.EditorState.Editor
}

func TestEditorAbbreviationTabUsesSnippetAndUndo(t *testing.T) {
	for _, width := range []int{160, 50} {
		app, ed := abbreviationEditor(t, "!", width)
		ed.SetCursorPosition(0, 1)
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		if cmd == nil || ed.Value() != "!" {
			t.Fatal("expansion did not run off the input goroutine")
		}
		runAppCommand(t, app, cmd)
		if !strings.HasPrefix(ed.Value(), "<!DOCTYPE html>\n") || strings.Contains(ed.Value(), "css/style.css") || !ed.SnippetActive() {
			t.Fatalf("Tab did not expand in the mounted editor: %q", ed.Value())
		}
		selection := ed.SelectedText()
		_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		runAppCommand(t, app, cmd)
		if !ed.SnippetActive() || ed.SelectedText() == selection {
			t.Fatal("Tab did not give the next field to the existing snippet owner")
		}
		ed.Undo()
		if ed.Value() != "!" {
			t.Fatal("expansion was not one Undo step")
		}
	}
}

func TestEditorAbbreviationTabExpandsColdStylesheet(t *testing.T) {
	const abbreviation = "m10-20"
	app, ed := automationEditor(t, "layout.css", abbreviation, 50)
	ed.SetCursorPosition(0, len(abbreviation))
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	runAppCommand(t, app, cmd)
	if ed.Value() != "margin: 10px 20px;" {
		t.Fatalf("the first stylesheet expansion did not insert the property: %q", ed.Value())
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	if ed.Value() != abbreviation {
		t.Fatalf("Undo did not restore the typed abbreviation: %q", ed.Value())
	}
}

func TestEditorAbbreviationTabLeavesCommentAndRejectsLateResult(t *testing.T) {
	app, ed := abbreviationEditor(t, "<!-- ! -->", 80)
	ed.SetCursorPosition(0, 6)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	runAppCommand(t, app, cmd)
	if strings.Contains(ed.Value(), "DOCTYPE") || ed.SnippetActive() || !strings.Contains(ed.Value(), "!") {
		t.Fatalf("comment expanded: %q", ed.Value())
	}
	app, ed = abbreviationEditor(t, "ul>li*3", 80)
	ed.SetCursorPosition(0, 7)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if cmd == nil {
		t.Fatal("no worker for expansion")
	}
	_, typed := app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runAppCommand(t, app, typed)
	before := ed.Value()
	runAppCommand(t, app, cmd)
	if !strings.HasPrefix(before, "ul>li*3") || !strings.HasSuffix(before, "x") || ed.Value() != before {
		t.Fatalf("late worker changed newer source: before=%q after=%q", before, ed.Value())
	}
}

func TestEditorLocalSnippetTabPreservesOrdinaryInputOrder(t *testing.T) {
	for _, next := range []tea.Msg{tea.KeyPressMsg{Code: 'x', Text: "x"}, tea.PasteMsg{Content: "x"}} {
		t.Run(fmt.Sprintf("%T", next), func(t *testing.T) {
			// A real Go prefix still needs the worker to reject the comment.
			const source = "// fori"
			app, ed := automationEditor(t, "main.go", source, 80)
			if err := ed.SetIndentationChoices(indentation.Choices{Style: indentation.Tabs, Size: 4, TabWidth: 4}); err != nil {
				t.Fatal(err)
			}
			ed.SetCursorPosition(0, len(source))
			_, lookup := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			if app.editor.abbreviation.tab == nil {
				t.Fatal("fixture did not hold Tab for an exact template candidate")
			}
			_, input := app.Update(next)
			runAppCommand(t, app, input)
			runAppCommand(t, app, lookup)
			if got, want := ed.Value(), source+"\tx"; got != want {
				t.Fatalf("plain Tab followed by input: got %q, want %q", got, want)
			}
		})
	}
}

func TestEditorLocalSnippetTabUsesExactPrefixAndUndo(t *testing.T) {
	app, _, ed := lspJourneyEditor(t, "fori")
	app.setFocusEditor()
	ed.SetCursorPosition(0, 4)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	runAppCommand(t, app, cmd)
	if !strings.HasPrefix(ed.Value(), "for ") || !strings.Contains(ed.Value(), "++") || !ed.SnippetActive() {
		t.Fatalf("Tab did not use the installed language template: %q", ed.Value())
	}
	ed.Undo()
	if ed.Value() != "fori" {
		t.Fatalf("template Undo did not restore the typed prefix: %q", ed.Value())
	}
}

func TestEditorLocalSnippetTabDoesNotEditAfterCaretChanges(t *testing.T) {
	const source = "fori"
	app, ed := automationEditor(t, "main.go", source, 80)
	ed.SetCursorPosition(0, len(source))
	_, lookup := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if lookup == nil || app.editor.abbreviation.tab == nil {
		t.Fatal("fixture did not start a pending template lookup")
	}
	ed.SetCursorPosition(0, 0)
	_, input := app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runAppCommand(t, app, input)
	runAppCommand(t, app, lookup)
	if got, want := ed.Value(), "x"+source; got != want {
		t.Fatalf("a pending Tab edited after the caret changed: got %q, want %q", got, want)
	}
}

func TestEditorLocalTagTypingAndLinks(t *testing.T) {
	app, ed := abbreviationEditor(t, "<section", 50)
	ed.SetCursorPosition(0, 8)
	_, cmd := app.Update(tea.KeyPressMsg{Code: '>', Text: ">"})
	runAppCommand(t, app, cmd)
	if ed.Value() != "<section></section>" || ed.CursorCol() != 9 {
		t.Fatalf("closing edit and caret: %q, %d", ed.Value(), ed.CursorCol())
	}
	ed.Undo()
	if ed.Value() != "<section" {
		t.Fatal("automatic closing was not one Undo step")
	}

	app, ed = abbreviationEditor(t, "<section></section>", 160)
	ed.SetSelection(0, 1, 0, 8)
	_, cmd = app.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	runAppCommand(t, app, cmd)
	if ed.Value() != "<p></p>" {
		t.Fatalf("linked rename did not update both tags: %q", ed.Value())
	}
	ed.Undo()
	if ed.Value() != "<section></section>" {
		t.Fatal("linked rename was not one Undo step")
	}

	app, ed = abbreviationEditor(t, "<section><", 80)
	ed.SetCursorPosition(0, 10)
	_, cmd = app.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	runAppCommand(t, app, cmd)
	if ed.Value() != "<section></section>" {
		t.Fatalf("slash did not complete the matching close: %q", ed.Value())
	}
}

func TestEditorWrapAbbreviationUsesSelectionAndOneUndo(t *testing.T) {
	for _, width := range []int{160, 50} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app, ed := abbreviationEditor(t, "sample", width)
			key := func(key tea.KeyPressMsg) {
				t.Helper()
				_, cmd := app.Update(key)
				runAppCommand(t, app, cmd)
			}
			ed.SetSelection(0, 0, 0, 6)
			key(tea.KeyPressMsg{Code: '/', Mod: tea.ModAlt})
			for _, r := range "wrap with abbreviation" {
				key(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			key(tea.KeyPressMsg{Code: tea.KeyEnter})
			if text := frameText(app); app.TextPrompt == nil || !strings.Contains(text, "Wrap with abbreviation") || !strings.Contains(text, "enter wrap") {
				t.Fatalf("wrap did not open a visible editor prompt: %s", text)
			}
			key(tea.KeyPressMsg{Code: tea.KeyEnter})
			if app.TextPrompt == nil || app.TextPrompt.Error != "Enter an abbreviation." || ed.Value() != "sample" {
				t.Fatal("empty abbreviation did not leave the prompt open for correction")
			}
			key(tea.KeyPressMsg{Code: 'p', Text: "p"})
			key(tea.KeyPressMsg{Code: tea.KeyEnter})
			if app.TextPrompt != nil || ed.Value() != "<p>sample</p>" {
				t.Fatalf("selection did not wrap: %q", ed.Value())
			}
			key(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
			if ed.Value() != "sample" {
				t.Fatal("wrap was not one Undo step")
			}
		})
	}
}

func TestEditorLocalSnippetPickerInConnectedDocument(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.LSP.Enabled = false
		w.SetAppDefaults(settings)
		restrictFixture(t, w)
	})
	root := t.TempDir()
	path := filepath.Join(root, "index.html")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	app := one.app
	ed, peer := liveTestOpen(t, app, path), liveTestOpen(t, two.app, path)
	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	app.setFocusEditor()
	app.View()
	key := func(key tea.KeyPressMsg) {
		t.Helper()
		_, cmd := app.Update(key)
		runAppCommand(t, app, cmd)
	}
	typeText := func(text string) {
		for _, r := range text {
			key(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	key(tea.KeyPressMsg{Code: '/', Mod: tea.ModAlt})
	typeText("insert snippet")
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if text := frameText(app); !strings.Contains(text, "Insert snippet") || !strings.Contains(text, "search snippets") {
		t.Fatalf("no visible snippet picker: %s", text)
	}
	// This pinned HTML template is distinct from the dynamic Emmet trigger.
	typeText("!")
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	liveTestPump(t, []*App{app, two.app}, nil)
	if !strings.HasPrefix(ed.Value(), "<!DOCTYPE html>") || !strings.Contains(ed.Value(), "css/style.css") || peer.Value() != ed.Value() {
		t.Fatalf("compiled template did not reach both views: %q / %q", ed.Value(), peer.Value())
	}
	if peer.SnippetActive() {
		t.Fatal("template navigation leaked to the peer view")
	}
	key(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	liveTestPump(t, []*App{app, two.app}, nil)
	if ed.Value() != "" || peer.Value() != "" || ed.SnippetActive() {
		t.Fatalf("one author Undo did not remove the complete insertion: %q / %q", ed.Value(), peer.Value())
	}
}
