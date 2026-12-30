package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A person comments a JSX tag out in a connected shell and takes it back. The
// core reads the syntax there, so the places come over the connection.
func TestConnectedCommentToggleBetweenJSXTags(t *testing.T) {
	root := t.TempDir()
	const source = "export const Menu = () => (\n  <SubMenu>\n    <MenuItemLink\n      to=\"/Traffic\"\n    />\n  </SubMenu>\n);\n"
	for name, text := range map[string]string{"Menu.jsx": source, "data.json": "{}\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	open := func(name string) {
		t.Helper()
		runAppCommand(t, app, app.openPaneFilesChecked(t.Context(), []string{filepath.Join(root, name)}, app.Win.ActiveGroup(), true))
		if app.EditorState.Editor == nil || !strings.HasSuffix(app.EditorState.Editor.FilePath(), name) {
			t.Fatalf("%s did not open", name)
		}
	}
	toggle := func() {
		t.Helper()
		_, command := app.Update(tea.KeyPressMsg{Code: '/', Mod: tea.ModCtrl})
		runAppCommand(t, app, command)
	}
	until := func(want string) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			_ = app.View()
			return app.EditorState.Editor.Value() == want
		})
	}
	open("Menu.jsx")
	ed := app.EditorState.Editor
	ed.SetCursorPosition(2, 4)
	commented := strings.Replace(source, "<MenuItemLink", "{/* <MenuItemLink */}", 1)
	toggle() // possibly before the core read the file
	until(commented)
	toggle()
	until(source)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		_ = app.View()
		state, _ := ed.InsightStatus()
		return state == "current"
	})
	toggle()
	until(commented)
	open("data.json")
	toggle()
	if text := app.EditorState.Editor.Value(); text != "{}\n" {
		t.Fatalf("JSON got a comment: %q", text)
	}
	if page := app.View().RenderContent(); !strings.Contains(page, "JSON has no comments.") {
		t.Fatal("nothing says why the key did nothing")
	}
}
