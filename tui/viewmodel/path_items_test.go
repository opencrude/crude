package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/launcher"
	"crude/tui/ui"
)

// Everything with a path opens a terminal there: a folder in itself, a file in
// its folder.
func TestPathsOpenInTerminal(t *testing.T) {
	app, _ := newRealShellApp(t)
	root := app.ws.RootPath()
	paths := openEditorTabs(t, app, "main.go")
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	node := app.Tree.Model.VisibleNodes()[0]
	for name, menu := range map[string]*ui.ContextMenuState{
		"tree":      app.treeResourceMenu(node),
		"tab":       app.tabContextMenu(*app.Win.ActiveTab()),
		"workspace": app.workspaceResourceMenu(launcher.WorkspaceEntry{Name: "x", Path: root}),
	} {
		labels := joinedLabels(menu)
		for _, want := range []string{"Open in terminal", "Copy path", desktopRevealLabel()} {
			if !strings.Contains(labels, want) {
				t.Errorf("%s has no %q: %s", name, want, labels)
			}
		}
	}
	if got := pathFolder(paths[0]); got != filepath.Clean(root) {
		t.Errorf("the folder of %s is %s", paths[0], got)
	}
	if pathFolder("/srv/app/main.go") != "/srv/app" {
		t.Error("a path of another computer lost its separators")
	}
}

// Tab walks from the text of a small prompt to its buttons and back, and a key
// for the text returns to it.
func TestTextPromptButtonsHaveTheKeyboard(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	got := ""
	open := func() {
		app.openTextPrompt(ui.TextPromptRename, "Rename", "old.go", "a", func(value string) error { got = value; return nil })
	}
	key := func(code rune, text string) {
		_, command := app.Update(tea.KeyPressMsg{Code: code, Text: text})
		runAppCommand(t, app, command)
	}
	open()
	fw, _ := app.textPromptField()
	host := fw.Content.(interface{ Host() *ui.Host }).Host()
	if bar := host.Component(ui.TextPromptActionsID).(*ui.ActionBar); strings.Join(bar.ButtonLabels(), "|") != "Rename|Cancel" {
		t.Fatalf("buttons %v", bar.ButtonLabels())
	}
	key(tea.KeyTab, "")
	if host.Focused() != ui.TextPromptActionsID {
		t.Fatal("Tab did not reach the buttons")
	}
	key('b', "b")
	if host.Focused() != ui.TextPromptFieldID || app.TextPrompt.ValueText() != "ab" {
		t.Fatalf("typing gave %q with the focus on %s", app.TextPrompt.ValueText(), host.Focused())
	}
	key(tea.KeyTab, "")
	key(tea.KeyEnter, "")
	if got != "ab" || app.TextPrompt != nil {
		t.Fatalf("Enter on Rename gave %q", got)
	}
	open()
	key(tea.KeyTab, "")
	key(tea.KeyTab, "")
	key(tea.KeyEnter, "")
	if app.TextPrompt != nil || got != "ab" {
		t.Fatal("Enter on Cancel did not leave the prompt")
	}
}
