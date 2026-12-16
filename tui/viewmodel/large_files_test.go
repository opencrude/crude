package viewmodel

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/screens/largeview"
	"crude/workspace/document"
)

func largeMarkdown() []byte {
	var b bytes.Buffer
	for i := 0; b.Len() <= document.MaxBytes+(1<<20); i++ {
		fmt.Fprintf(&b, "## Chapter %d\n\nThe text of chapter %d has **bold** words and `code`.\n\n", i, i)
	}
	return b.Bytes()
}

func largeText(app *App, s *largeview.Screen) string {
	_ = app.View()
	return screenText(app, app.mainScreenRect(s.Bounds()))
}

func largeKey(t *testing.T, app *App, msg tea.Msg) {
	t.Helper()
	_, cmd := app.Update(msg)
	runAppCommand(t, app, cmd)
}

// A Markdown file larger than the editor's limit opens in a large tab that
// edits and saves it through the core.
func TestLargeMarkdownFileOpensEditsAndSaves(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	data := largeMarkdown()
	path := filepath.Join(root, "huge.md")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{shell}
	app := shell.app
	largeKey(t, app, filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, app.drainLiveEditorCommands())
	var large *largeview.Screen
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool {
		large = app.activeLargeView()
		return large != nil && strings.Contains(largeText(app, large), "Chapter 0")
	})
	text := largeText(app, large)
	if strings.Contains(text, "**bold**") {
		t.Fatalf("the large tab does not render the Markdown:\n%s", text)
	}
	if lines := strings.Split(strings.TrimRight(text, "\n"), "\n"); !strings.Contains(lines[len(lines)-1], "huge.md · 17 MB") {
		t.Fatalf("the last row of the tab must be its status row:\n%s", text)
	}
	for _, r := range "Intro " {
		largeKey(t, app, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	largeKey(t, app, tea.PasteMsg{Content: "pasted "})
	if !large.Dirty() || !strings.Contains(largeText(app, large), "Intro pasted") {
		t.Fatalf("typing and paste did not change the large file:\n%s", largeText(app, large))
	}
	largeKey(t, app, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	remoteJourneyUntilWithin(t, shells, 60*time.Second, func() bool { return !large.Dirty() && !large.Doc().Saving() })
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte("Intro pasted ## Chapter 0")) || len(got) != len(data)+len("Intro pasted ") {
		t.Fatalf("the saved file starts %q and has %d bytes", got[:min(40, len(got))], len(got))
	}
	// Closing with unsaved changes asks first.
	largeKey(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	tab := app.Win.ActiveTab().ID
	runAppCommand(t, app, app.closeMainTab(app.Win.ActiveIndex(), false))
	if !app.overlayHost.IsOpen(largeCloseOverlay) || app.panes.largeView(tab) == nil {
		t.Fatal("closing a large tab with unsaved changes did not ask first")
	}
}
