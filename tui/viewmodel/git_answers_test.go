package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

// openHistoryMenu right-clicks the row of the History list that shows subject.
func openHistoryMenu(t *testing.T, shell remoteJourneyShell, row int, subject string) {
	t.Helper()
	app := shell.app
	app.paintShellFrame()
	rect, ok := app.screenRectOf(gitpanel.HistoryID)
	if !ok || rect.H <= row {
		t.Fatalf("History rows are not mounted: %+v", rect)
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: rect.X + 2, Y: rect.Y + row, Button: tea.MouseRight})
	runAppCommand(t, app, cmd)
	if app.LastContextMenu == nil || !strings.Contains(app.LastContextMenu.Sections[0].SectionLabel, subject) {
		t.Fatalf("the menu is not for %q", subject)
	}
}

func openHistoryJourney(t *testing.T, root string) remoteJourneyShell {
	t.Helper()
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.git.panel.Snapshot().RepositoryRoot != "" })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.git.log.started && app.git.log.cancel == nil })
	return shell
}

// A Git action that cannot run opens a window with the reason, through the
// connected core and also while the Git panel floats in a window of its own.
func TestConnectedGitRefusalSaysWhy(t *testing.T) {
	for _, floating := range []bool{false, true} {
		root := newGitRepoFixture(t)
		runGitFixture(t, root, "commit", "-am", "second commit")
		if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("not committed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		shell := openHistoryJourney(t, root)
		app := shell.app
		if floating {
			app.openPanelAsWindow(termdock.PanelGit)
		}
		openHistoryMenu(t, shell, 0, "second commit")
		clickGitHistoryMenuItem(t, app, "Revert…")
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.overlayHost.IsOpen(ui.OverlayOperationIssue) })
		painted := strings.Join(strings.Fields(strings.ReplaceAll(paintedDialog(t, app, ui.OverlayOperationIssue), "│", " ")), " ")
		for _, want := range []string{"Could not revert the commit", "clean working files", "Commit or stash your changes"} {
			if !strings.Contains(painted, want) {
				t.Fatalf("floating=%v: the refusal does not say %q:\n%s", floating, want, painted)
			}
		}
		if strings.Contains(painted, "service_failed") {
			t.Fatalf("the refusal shows an internal code:\n%s", painted)
		}
	}
}

// An older commit gets a new message from its row menu. Nobody else has it, so
// Save is the only question, and uncommitted work stays as it is.
func TestConnectedGitHistoryEditsAnOldMessage(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "typo in a message")
	runGitFixture(t, root, "commit", "--allow-empty", "-m", "newest commit")
	dirty := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(dirty, []byte("not committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := openHistoryJourney(t, root)
	app := shell.app
	openHistoryMenu(t, shell, 1, "typo in a message")
	clickGitHistoryMenuItem(t, app, "Edit message…")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.overlayHost.IsOpen(gitAmendEditorOverlay) })
	if text := paintedDialog(t, app, gitAmendEditorOverlay); !strings.Contains(text, "typo in a message") || !strings.Contains(text, "Edit commit message") {
		t.Fatalf("the editor does not hold the old message:\n%s", text)
	}
	head := app.git.panel.Snapshot().Head
	for _, msg := range []tea.Msg{tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}, tea.PasteMsg{Content: "typo in the message"}, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}} {
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	}
	if app.overlayHost.IsOpen(gitCommitActionOverlay) {
		t.Fatal("a commit that only this repository has asked for a second confirmation")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.git.panel.Snapshot().Head != head })
	var subjects []string
	for _, commit := range app.git.panel.Snapshot().RecentCommits {
		subjects = append(subjects, commit.Subject)
	}
	if len(subjects) != 3 || subjects[0] != "newest commit" || subjects[1] != "typo in the message" {
		t.Fatalf("history is %q", subjects)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "not committed\n" {
		t.Fatalf("uncommitted work became %q, %v", data, err)
	}
}
