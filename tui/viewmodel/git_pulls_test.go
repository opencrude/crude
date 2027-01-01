package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A person pulls with History open. The commits that came show at once, with the
// files of all of them beside the log. Each commit still shows its own files,
// and the Pull field finds the pull again later.
func TestConnectedPullShowsWhatItBrought(t *testing.T) {
	root := newGitRepoFixture(t)
	branch := visualGitRead(t, root, "branch", "--show-current")
	server := filepath.Join(t.TempDir(), "server")
	runGitFixture(t, root, "clone", "--quiet", root, server)
	runGitFixture(t, server, "config", "user.name", "Ada Cole")
	runGitFixture(t, server, "config", "user.email", "ada@example.test")
	runGitFixture(t, root, "remote", "add", "origin", server)
	runGitFixture(t, root, "fetch", "--quiet", "origin")
	runGitFixture(t, root, "branch", "--set-upstream-to=origin/"+branch)
	serve := func(name, message string) {
		t.Helper()
		path := filepath.Join(server, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package "+strings.TrimSuffix(filepath.Base(name), ".go")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, server, "add", "--all")
		runGitFixture(t, server, "commit", "--quiet", "-m", message)
	}
	serve("app/first.go", "Add the first file")
	serve("app/second.go", "Add the second file")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 190, Height: 50})
	until := func(done func() bool) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, done)
	}
	paint := func() string {
		_ = app.View()
		return ansi.Strip(app.View().RenderContent())
	}
	shows := func(words ...string) func() bool {
		return func() bool {
			text := paint()
			for _, word := range words {
				if !strings.Contains(text, word) {
					return false
				}
			}
			return true
		}
	}
	press := func(id ui.ComponentID, row int) {
		t.Helper()
		_ = app.View()
		r, ok := app.screenRectOf(id)
		if !ok || row >= r.H {
			t.Fatalf("%s row %d is not on the screen: %+v", id, row, r)
		}
		for _, msg := range []tea.Msg{tea.MouseClickMsg{X: r.X + 6, Y: r.Y + row, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: r.X + 6, Y: r.Y + row, Button: tea.MouseLeft}} {
			_, command := app.Update(msg)
			runAppCommand(t, app, command)
		}
	}
	until(func() bool { return app.git.panel.Snapshot().Upstream != "" })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	until(func() bool { return len(app.git.log.entries) == 1 })

	command, _ := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPull})
	runAppCommand(t, app, command)
	until(shows("2 commits pulled from origin/"+branch, "2 files", "first.go", "second.go"))
	if got := len(app.git.log.entries); got != 2 {
		t.Fatalf("the log of the pull has %d commits", got)
	}
	notices := app.ws.Status().Notifications(true)
	if len(notices) == 0 || notices[0].Summary != "Pulled 2 commits with 2 changed files" || len(notices[0].Actions) != 1 {
		t.Fatalf("notices = %+v", notices)
	}

	// Going to a commit shows its files only, and the button brings the rest back.
	press(gitpanel.HistoryID, 1)
	until(func() bool {
		text := paint()
		return strings.Contains(text, "1 file") && !strings.Contains(text, "second.go")
	})
	press(gitpanel.CommitPullID, 0)
	until(shows("2 files", "second.go"))
	press(gitpanel.CommitFilesID, 2)
	until(shows("package second"))

	// The field names the pull and lists it with the rest of the history.
	if text := paint(); !strings.Contains(text, "Today ") {
		t.Fatalf("no field says which pull this is:\n%s", text)
	}
	press(gitpanel.HistoryPullID, 0)
	until(func() bool { return app.LastContextMenu != nil && app.LastContextMenu.Title == "Pull" })
	findGitRefMenuItem(t, app, "All commits").Action()
	until(func() bool { return len(app.git.log.entries) == 3 })

	// Work that was only fetched is there to read before the pull.
	serve("app/third.go", "Add the third file")
	runGitFixture(t, root, "fetch", "--quiet", "origin")
	app.closeContextMenu()
	press(gitpanel.HistoryPullID, 0)
	until(func() bool {
		return app.LastContextMenu != nil && len(app.LastContextMenu.Sections) == 2 && len(app.LastContextMenu.Sections[0].Items) == 2
	})
	findGitRefMenuItem(t, app, "Not pulled yet").Action()
	until(shows("1 commit to pull from origin/"+branch, "third.go"))

	// The counts in the header open the commits that they count.
	if err := os.WriteFile(filepath.Join(root, "mine.go"), []byte("package mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, root, "add", "--all")
	runGitFixture(t, root, "commit", "--quiet", "-m", "Add my own file")
	runAppCommand(t, app, app.refreshSourceControl())
	clickCount := func(text string) {
		t.Helper()
		until(shows(text))
		x := ansi.StringWidth(strings.SplitN(strings.SplitN(paint(), "\n", 2)[0], text, 2)[0])
		for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Button: tea.MouseLeft}} {
			_, command := app.Update(msg)
			runAppCommand(t, app, command)
		}
	}
	clickCount("↑1")
	until(shows("1 commit · To push", "mine.go"))
	clickCount("↓1")
	until(shows("1 commit to pull from origin/"+branch, "third.go"))
	if text := paint(); strings.Contains(text, "Add my own file") {
		t.Fatalf("the commits to pull have a commit of this computer:\n%s", text)
	}
}

func TestGitPullTimeReadsLikeADay(t *testing.T) {
	now := time.Date(2026, 12, 31, 9, 30, 0, 0, time.Local)
	for want, at := range map[string]time.Time{
		"Today 08:05":     time.Date(2026, 12, 31, 8, 5, 0, 0, time.Local),
		"Yesterday 23:59": time.Date(2026, 12, 30, 23, 59, 0, 0, time.Local),
		"Dec 28 23:53":    time.Date(2026, 12, 28, 23, 53, 0, 0, time.Local),
		"Dec 28, 2025":    time.Date(2025, 12, 28, 23, 53, 0, 0, time.Local),
	} {
		if got := gitPullTime(gitrepo.Pull{When: at}, now); got != want {
			t.Errorf("%v = %q, want %q", at, got, want)
		}
	}
}
