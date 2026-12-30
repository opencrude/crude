package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/window"
)

// A person walks the log, reads the files of a commit beside it and opens two
// of them, all through a connected shell.
func TestConnectedHistoryShowsTheFilesOfTheSelectedCommit(t *testing.T) {
	root := newGitRepoFixture(t)
	put := func(name, text string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("app/deep/one.go", "package deep\n")
	put("app/deep/two.go", "package deep\n\nvar two int\n")
	put("top.md", "# Top\n")
	runGitFixture(t, root, "add", "--all")
	runGitFixture(t, root, "commit", "-m", "Add three files\n\nThe body of the message.")
	runGitFixture(t, root, "commit", "--allow-empty", "-m", "Nothing here")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 190, Height: 50})
	event := func(msg tea.Msg) {
		t.Helper()
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
		_ = app.View()
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.git.panel.Snapshot().RepositoryRoot != "" })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.log.entries) == 3 })
	paint := func() string {
		t.Helper()
		_ = app.View()
		return ansi.Strip(app.View().RenderContent())
	}
	_ = paint()
	if !app.git.panel.CommitDetailsShown() {
		t.Fatal("a wide History has no commit half")
	}
	press := func(id ui.ComponentID, row int) {
		t.Helper()
		_ = app.View()
		r, ok := app.screenRectOf(id)
		if !ok || row >= r.H {
			t.Fatalf("%s row %d is not on the screen: %+v", id, row, r)
		}
		event(tea.MouseClickMsg{X: r.X + 6, Y: r.Y + row, Button: tea.MouseLeft})
		event(tea.MouseReleaseMsg{X: r.X + 6, Y: r.Y + row, Button: tea.MouseLeft})
	}
	press(gitpanel.HistoryID, 1)
	if tabs := gitReviewTabs(app); len(tabs) != 0 {
		t.Fatalf("one click on a commit opened %v", tabs)
	}
	for _, want := range []string{"4 files", "app/deep", "one.go", "two.go", "top.md", "Add three files", "The body of the message."} {
		if text := paint(); !strings.Contains(text, want) {
			t.Fatalf("no %q beside the log:\n%s", want, text)
		}
	}
	files := app.git.panel.CommitFileRows()
	index := func(id string) int {
		for i, row := range files.Items() {
			if row.ID == id {
				return i
			}
		}
		t.Fatalf("no row %q", id)
		return -1
	}
	press(gitpanel.CommitFilesID, index("app/deep/two.go"))
	if text := paint(); !strings.Contains(text, "var two int") {
		t.Fatalf("the file did not open:\n%s", text)
	}
	press(gitpanel.CommitFilesID, index("top.md"))
	if tabs := gitReviewTabs(app); len(tabs) != 1 || tabs[0] != "top.md" {
		t.Fatalf("two files of one commit opened tabs %v", tabs)
	}
	if text := paint(); !strings.Contains(text, "# Top") || strings.Contains(text, "var two int") {
		t.Fatalf("the tab kept the first file:\n%s", text)
	}
	// Left closes the folder, and its files leave the list.
	press(gitpanel.CommitFilesID, index("app/deep/"))
	if len(files.Items()) != 3 {
		t.Fatalf("a closed folder shows its files: %+v", files.Items())
	}
	press(gitpanel.HistoryID, 0)
	if text := paint(); !strings.Contains(text, "No files changed") || strings.Contains(text, "The body of the message.") {
		t.Fatalf("the empty commit shows the files of the other one:\n%s", text)
	}
	// The whole commit opens from the row that is selected already.
	press(gitpanel.HistoryID, 0)
	if tabs := gitReviewTabs(app); len(tabs) != 2 {
		t.Fatalf("the second click did not open the commit: %v", tabs)
	}
}

func gitReviewTabs(app *App) []string {
	var titles []string
	for _, tab := range app.Win.Tabs() {
		if tab.Resource.Kind == window.ResourceGitReview {
			titles = append(titles, tab.Title)
		}
	}
	return titles
}
