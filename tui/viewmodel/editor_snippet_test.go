package viewmodel

import (
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/text/snippet"
	"crude/tui/editor"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/insight"
	"github.com/charmbracelet/x/ansi"
)

func snippetJourney(t *testing.T, width int) (*App, *editor.Editor) {
	t.Helper()
	app, _, ed := lspJourneyEditor(t, "pr")
	app.Update(tea.WindowSizeMsg{Width: width, Height: 24})
	app.setFocusEditor()
	app.composer.input.SetInput("keep the private composer draft")
	ed.SetCursorPosition(0, 2)
	text, plan, err := snippet.Parse("print(${1:value}, ${2|red,blue,green|}, $1)$0")
	if err != nil {
		t.Fatal(err)
	}
	if err := ed.ApplyCompletion(insight.CompletionItem{Label: "print", InsertText: text, Snippet: plan}); err != nil {
		t.Fatal(err)
	}
	app.adoptEditorSnippet(ed)
	app.View()
	if !ed.SnippetActive() || ed.SelectedText() != "value" || app.editor.snippet == nil {
		t.Fatalf("snippet did not adopt its first field: %q selected=%q state=%+v", ed.Value(), ed.SelectedText(), app.editor.snippet)
	}
	return app, ed
}

func TestEditorSnippetRenderedKeysChoicesAndFinalLanding(t *testing.T) {
	for _, width := range []int{160, 80} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			app, ed := snippetJourney(t, width)
			app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			if ed.Value() != "print(x, red, x)" || !ed.SnippetActive() {
				t.Fatal("normal editor input did not update mirrors", ed.Value())
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			if ed.SelectedText() != "red" {
				t.Fatal("Tab did not navigate to numeric stop two")
			}
			app.Update(tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
			if !app.overlayHost.IsOpen(ui.OverlaySnippetChoices) || !ed.SnippetActive() {
				t.Fatal("Ctrl+Space did not open existing stop choices")
			}
			frame := ansi.Strip(app.View().RenderContent())
			for _, want := range []string{"Snippet choices", "red", "blue", "green"} {
				if !strings.Contains(frame, want) {
					t.Fatalf("choice UI missing %q: %s", want, frame)
				}
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, app, cmd)
			if ed.Value() != "print(x, blue, x)" || app.overlayHost.IsOpen(ui.OverlaySnippetChoices) || !ed.SnippetActive() {
				t.Fatalf("native list activation lost editor interaction: %q", ed.Value())
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			if ed.SnippetActive() || ed.HasSelection() || ed.CursorCol() != 17 {
				t.Fatalf("final landing differs: active=%t col=%d", ed.SnippetActive(), ed.CursorCol())
			}
			if app.composer.input.Value() != "keep the private composer draft" {
				t.Fatal("snippet keys consumed composer input")
			}
		})
	}
}

func TestEditorSnippetNativeChoicePointerAndStaleInvocation(t *testing.T) {
	app, ed := snippetJourney(t, 100)
	app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !app.openSnippetChoices() {
		t.Fatal("choices missing")
	}
	first := app.editor.snippet.choice
	app.View()
	frame := first.window.Content.(*ui.WindowFrameWidget)
	rect, ok := frame.Host().ScreenRect(first.list.ID())
	if !ok {
		t.Fatal("native choice list not mounted")
	}
	x, y := first.window.Position()
	// A row chooses on click release; a press alone may still become a text drag.
	app.Update(tea.MouseClickMsg{X: x + rect.X + 2, Y: y + rect.Y + 1, Button: tea.MouseLeft})
	_, cmd := app.Update(tea.MouseReleaseMsg{X: x + rect.X + 2, Y: y + rect.Y + 1, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	if ed.Value() != "print(value, blue, value)" {
		t.Fatalf("native choice pointer selected wrong value: %q", ed.Value())
	}
	if !app.openSnippetChoices() {
		t.Fatal("choice interaction lost after applying first alternative")
	}
	current := app.editor.snippet.choice
	app.Update(editorSnippetChoiceMsg{choice: first, value: "green"})
	if ed.Value() != "print(value, blue, value)" || app.editor.snippet.choice != current {
		t.Fatal("an old callback edited or dismissed a later invocation")
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !ed.SnippetActive() || app.overlayHost.IsOpen(ui.OverlaySnippetChoices) {
		t.Fatal("Escape must leave only the choice picker, preserving accepted bytes")
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if ed.SnippetActive() || !ed.IsOpen() || ed.Value() != "print(value, blue, value)" {
		t.Fatal("Escape on snippet interaction closed the editor or changed text")
	}
}

func TestEditorSnippetTrueFocusBoundariesAndAutomaticCompletion(t *testing.T) {
	for _, mode := range []string{"tree", "popup", "dock", "blur", "workspace", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			app, ed := snippetJourney(t, 100)
			before := ed.Value()
			switch mode {
			case "tree":
				app.setFocusTree()
			case "popup":
				app.openFindReplace(false)
			case "dock":
				screen := app.ensureTermScreen("snippet-focus", "Snippet focus PTY")
				screen.SetControlled(true)
				app.terminals.dock.Mount("snippet-focus", screen)
				app.terminals.dock.ShowPanel(termdock.PanelTerminal)
				app.paintShellFrame()
				r, ok := app.rootHost.ScreenRect(screen.ID())
				if !ok || r.Empty() {
					t.Fatal("terminal input owner is not actually rendered")
				}
				app.Update(tea.MouseClickMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
				app.Update(tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
				if !app.terminalDockOwnsKeys() {
					t.Fatal("rendered terminal did not gain input ownership")
				}
			case "blur":
				app.Update(tea.BlurMsg{})
			case "workspace":
				app.workspaces.switchGen.Add(1)
			case "replacement":
				ed.Close()
			}
			app.syncEditorSnippet()
			if ed.SnippetActive() || app.editor.snippet != nil {
				t.Fatal("true owner departure retained snippet Tab ownership")
			}
			if mode != "replacement" && ed.Value() != before {
				t.Fatal("retiring private navigation changed accepted text")
			}
		})
	}
	// Typing in a field keeps the snippet. With no suggestion shown, Tab still
	// moves to the next field. Suggestions inside a field have their own
	// journey in lsp_completion_snippet_field_test.go.
	app, ed := snippetJourney(t, 100)
	app.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if !ed.SnippetActive() || ed.Value() != "print(n, red, n)" {
		t.Fatalf("typing in a field ended the snippet: %q", ed.Value())
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !ed.SnippetActive() || ed.SelectedText() != "red" || ed.Value() != "print(n, red, n)" {
		t.Fatalf("Tab did not move to the next field: %q selected=%q", ed.Value(), ed.SelectedText())
	}
}

func TestEditorSnippetLateAutomaticResultCannotStealIdenticalSourceInteraction(t *testing.T) {
	app, port := completionTestApp(t, 100, 32, "word")
	ed := app.EditorState.Editor
	ed.SetCursorPosition(0, 4)
	automatic := app.requestCompletion(true, insight.LSPCompletionContext{})
	if automatic == nil || app.lsp.completion == nil || !app.lsp.completion.automatic {
		t.Fatal("old automatic invocation was not really admitted")
	}
	old := app.lsp.completion
	late := automatic()
	text, plan, err := snippet.Parse("${1:word}$0")
	if err != nil {
		t.Fatal(err)
	}
	port.set.Entries = []insight.LSPCompletionEntry{{ID: "original-word", Insertion: insight.CompletionItem{Label: "word", InsertText: text, Snippet: plan}}}
	completionTestKey(t, app, tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
	completionTestKey(t, app, tea.KeyPressMsg{Code: tea.KeyTab})
	if !ed.SnippetActive() || ed.SelectedText() != "word" || ed.Revision() != old.revision || ed.Value() != "word" {
		t.Fatal("fixture did not retain identical source with a new private interaction")
	}
	app.Update(late)
	if app.lsp.completion != nil || !ed.SnippetActive() || ed.SelectedText() != "word" || ed.Value() != "word" {
		t.Fatal("late automatic result stole the identical-source snippet's Tab")
	}
	// A fresh explicit invocation remains permitted at the same source. An active
	// field with choices has its own Ctrl+Space priority in the preceding tests.
	completionTestKey(t, app, tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
	if app.lsp.completion == nil || app.lsp.completion.screen == nil || app.lsp.completion.automatic {
		t.Fatal("manual request was suppressed by a snippet without choices")
	}
	completionTestKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	// The chooser never takes focus from the editor, so closing it returns to
	// the same snippet field without changing accepted bytes.
	if !ed.SnippetActive() || ed.SelectedText() != "word" || ed.Value() != "word" {
		t.Fatal("closing the chooser lost the snippet field or changed accepted bytes")
	}
}
