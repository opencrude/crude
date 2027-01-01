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
)

// The Branches tab says what each branch has. A comparison of two branches then
// shows the commits that only one of them has, with the files of these commits.
func TestConnectedBranchesShowTheirCommitsAndFiles(t *testing.T) {
	root := newGitRepoFixture(t)
	branch := visualGitRead(t, root, "branch", "--show-current")
	commit := func(name, message string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, root, "add", "--all")
		runGitFixture(t, root, "commit", "--quiet", "-m", message)
	}
	runGitFixture(t, root, "checkout", "--quiet", "-b", "feature/login")
	commit("login.go", "Ask for a password")
	commit("token.go", "Keep the token")
	runGitFixture(t, root, "checkout", "--quiet", branch)
	commit("other.go", "Work on something else")

	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 190, Height: 50})
	paint := func() string {
		_ = app.View()
		return ansi.Strip(app.View().RenderContent())
	}
	until := func(words ...string) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			text := paint()
			for _, word := range words {
				if !strings.Contains(text, word) {
					return false
				}
			}
			return true
		})
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.panel.Snapshot().Branches) == 2 })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeBranches))
	until("feature/login", "Keep the token", "Work on something else", "Only here")

	// A commit that another program makes moves the branch, and its row follows.
	commit("more.go", "Work some more")
	runAppCommand(t, app, app.refreshSourceControl())
	until("Work some more")

	snapshot := app.git.panel.Snapshot()
	for _, other := range snapshot.Branches {
		if other.Name == "feature/login" {
			runAppCommand(t, app, app.compareGitBranches(snapshot, other))
		}
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.LastContextMenu != nil && strings.HasPrefix(app.LastContextMenu.Title, "Compare revisions")
	})
	var only *ui.ContextMenuItem
	for _, section := range app.LastContextMenu.Sections {
		for i := range section.Items {
			if section.Items[i].Label == "Only on feature/login" {
				only = &section.Items[i]
			}
		}
	}
	if only == nil || only.Detail != "2 commits" {
		t.Fatalf("the comparison has no commits of the branch: %+v", only)
	}
	app.closeContextMenu()
	only.Action()
	runAppCommand(t, app, func() tea.Msg { return nil })
	until("2 commits · Only on feature/login", "login.go", "token.go")
	if text := paint(); strings.Contains(text, "Work on something else") || len(app.git.log.entries) != 2 {
		t.Fatalf("the range has work of the other branch:\n%s", text)
	}
}
