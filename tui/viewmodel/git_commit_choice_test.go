package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

// The person checks files and commits. The commit holds what was staged and
// checked, and nothing else; the other changes stay as they are.
func TestCommitTakesOnlyTheChosenFiles(t *testing.T) {
	for _, c := range []struct {
		name          string
		stage, check  []string
		button        string
		commit, stays []string
	}{
		{"checked", nil, []string{"a.txt", "new.txt"}, "Stage and commit 2 files", []string{"a.txt", "new.txt"}, []string{"b.txt", "tracked.txt"}},
		{"staged and checked", []string{"b.txt"}, []string{"a.txt"}, "Stage 1 and commit 2 files", []string{"a.txt", "b.txt"}, []string{"new.txt", "tracked.txt"}},
		{"no choice", nil, nil, "Stage and commit all 4 files", []string{"a.txt", "b.txt", "new.txt", "tracked.txt"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newGitRepoFixture(t)
			write := func(name, text string) {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("a.txt", "a\n")
			write("b.txt", "b\n")
			runGitFixture(t, root, "add", "a.txt", "b.txt")
			runGitFixture(t, root, "commit", "-m", "files", "--", "a.txt", "b.txt")
			runGitFixture(t, root, "config", "user.name", "Crude Test")
			runGitFixture(t, root, "config", "user.email", "crude@example.test")
			write("a.txt", "a changed\n")
			write("b.txt", "b changed\n")
			write("new.txt", "new\n")
			for _, path := range c.stage {
				runGitFixture(t, root, "add", path)
			}
			shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
			app := shell.app
			app.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.panel.Snapshot().Changes) == 4 })
			runAppCommand(t, app, app.openGitPanel(gitpanel.ModeChanges))
			for _, path := range c.check {
				if !app.git.panel.SelectChange(gitChangeKeyOf(t, app, path)) {
					t.Fatalf("no row for %s", path)
				}
				app.paintShellFrame()
				app.rootHost.Focus(gitpanel.ListID)
				_, command := app.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
				runAppCommand(t, app, command)
			}
			app.git.panel.SetMessage("Chosen files")
			if screen := ansi.Strip(app.View().RenderContent()); !strings.Contains(screen, c.button) {
				t.Errorf("no %q:\n%s", c.button, screen)
			}
			result := app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: gitpanel.ActionCommit})
			if result.Action == nil {
				t.Fatal("Commit did nothing")
			}
			command, _ := app.handleGitPanelAction(*result.Action)
			runAppCommand(t, app, command)
			list := func(args ...string) []string {
				out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
				if err != nil {
					t.Fatal(err)
				}
				return strings.Fields(string(out))
			}
			if got := list("show", "--name-only", "--format=", "HEAD"); !slices.Equal(got, c.commit) {
				t.Errorf("the commit has %v, want %v\n%s", got, c.commit, ansi.Strip(app.View().RenderContent()))
			}
			var stays []string
			for i, field := range list("status", "--porcelain") {
				if i%2 == 1 {
					stays = append(stays, field)
				}
			}
			slices.Sort(stays)
			if !slices.Equal(stays, c.stays) {
				t.Errorf("still changed: %v, want %v", stays, c.stays)
			}
			if app.git.panel.Message() != "" {
				t.Error("the message of the commit stays in the field")
			}
		})
	}
}

// A renamed file is one change after Git stages it. Commit still records it.
func TestCommitAllWithARenamedFile(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "config", "user.name", "Crude Test")
	runGitFixture(t, root, "config", "user.email", "crude@example.test")
	runGitFixture(t, root, "checkout", "--", "tracked.txt")
	if err := os.Rename(filepath.Join(root, "tracked.txt"), filepath.Join(root, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.panel.Snapshot().Changes) == 2 })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeChanges))
	app.git.panel.SetMessage("Move it")
	result := app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: gitpanel.ActionCommit})
	if result.Action == nil {
		t.Fatal("Commit did nothing")
	}
	command, _ := app.handleGitPanelAction(*result.Action)
	runAppCommand(t, app, command)
	out, err := exec.Command("git", "-C", root, "status", "--porcelain").Output()
	if err != nil || len(out) != 0 || app.git.panel.Message() != "" {
		t.Errorf("the rename is not committed: %s %v\n%s", out, err, ansi.Strip(app.View().RenderContent()))
	}
}

// chosenGitFixture has two changed files and a new one, with the panel open.
func chosenGitFixture(t *testing.T) (root string, app *App, receive func() tea.Msg) {
	t.Helper()
	root = gitGroupFixtureRepo(t, t.TempDir(), "project")
	syncGit(t, root, "config", "user.name", "Crude Test")
	syncGit(t, root, "config", "user.email", "crude@example.test")
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("one\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	syncGit(t, root, "add", "a.txt", "b.txt")
	syncGit(t, root, "commit", "-m", "files")
	for _, name := range []string{"a.txt", "b.txt", "new.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("two\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app = gitSyncApp(t, root)
	pumpGit(t, app, app.toggleGitPanel())
	app.paintShellFrame()
	messages := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	return root, app, func() tea.Msg {
		t.Helper()
		select {
		case msg := <-messages:
			return msg
		case <-time.After(10 * time.Second):
			t.Fatal("Git did not answer")
			return nil
		}
	}
}

func checkGitChange(t *testing.T, app *App, path string) {
	t.Helper()
	if !app.git.panel.SelectChange(gitChangeKeyOf(t, app, path)) {
		t.Fatalf("no row for %s", path)
	}
	app.paintShellFrame()
	app.rootHost.Focus(gitpanel.ListID)
	app.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
}

// Commit with options takes the checked files too. Nothing is staged before the
// person confirms, so Cancel leaves the index as it was.
func TestCommitWithOptionsTakesTheCheckedFiles(t *testing.T) {
	root, app, receive := chosenGitFixture(t)
	read := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		app.closeContextMenu()
		item.Action()
	}
	checkGitChange(t, app, "a.txt")
	checkGitChange(t, app, "new.txt")
	app.git.panel.SetMessage("Two of three")
	openRepoActionsForTest(t, app)
	choose("Commit with options…")
	msg := receive().(gitCommitWorkflowMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	app.Update(msg)
	if form := gitFormText(t, app); !strings.Contains(form, "Commit 2 files") || !strings.Contains(form, "a.txt") || !strings.Contains(form, "new.txt") || strings.Contains(form, "b.txt") {
		t.Fatalf("the form does not show the two files:\n%s", form)
	}
	if staged := read("diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("the form staged %q before the person confirmed", staged)
	}
	submitGitForm(t, app, nil)
	if result := receive().(sourceControlResultMsg); result.err != nil || !result.completed {
		t.Fatalf("commit outcome %+v", result)
	}
	if got := strings.Fields(read("show", "--name-only", "--format=", "HEAD")); !slices.Equal(got, []string{"a.txt", "new.txt"}) {
		t.Errorf("the commit has %v", got)
	}
	if got := read("status", "--porcelain"); got != "M b.txt" {
		t.Errorf("still changed: %q", got)
	}
}

// A press on Commit without a message goes to the message and says why.
func TestCommitWithoutAMessageSaysSo(t *testing.T) {
	_, app, _ := chosenGitFixture(t)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	screen := func() string { return ansi.Strip(app.View().RenderContent()) }
	screen()
	x, y, ok := presentedTextAt(app, "Stage and commit all 3 files")
	if !ok {
		t.Fatalf("no Commit button:\n%s", screen())
	}
	app.Update(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	if !strings.Contains(screen(), "Write a commit message first") {
		t.Fatalf("the press did nothing:\n%s", screen())
	}
	app.Update(tea.KeyPressMsg{Code: 'F', Text: "F"})
	if app.git.panel.Message() != "F" || strings.Contains(screen(), "Write a commit message first") {
		t.Fatalf("the message is %q:\n%s", app.git.panel.Message(), screen())
	}
}

// A changelist that is shown alone limits what Commit takes, and the panel
// says that it hides the other files.
func TestCommitTakesTheShownChangelist(t *testing.T) {
	_, app, _ := chosenGitFixture(t)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	key := app.gitChangelistKey(app.git.panel.Snapshot().RepositoryRoot)
	app.git.changelists = map[gitChangelistKey]*gitChangelistState{key: {
		lists: map[string]bool{"Work": true}, assignments: map[string]string{"a.txt": "Work", "b.txt": "Work"}, filter: "Work",
	}}
	app.syncGitChangelistFilter()
	if got := app.git.panel.CommitPaths(); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
		t.Errorf("Commit takes %v", got)
	}
	screen := ansi.Strip(app.View().RenderContent())
	if !strings.Contains(screen, "Stage and commit 2 files") || !strings.Contains(screen, "Only Work") {
		t.Errorf("the panel does not say what it shows and takes:\n%s", screen)
	}
}

// A list that asks for files starts with the files the person checked.
func TestFileSelectionStartsWithTheCheckedFiles(t *testing.T) {
	_, app, receive := chosenGitFixture(t)
	checkGitChange(t, app, "a.txt")
	target := gitRefTarget{owner: app.workspaces.switchGen.Load(), repositoryGen: app.git.repositoryGen, root: app.git.panel.Snapshot().RepositoryRoot, port: app.ws.(shellport.GitRepositories)}
	app.chooseGitStashFiles(target)
	if mark := findGitRefMenuItem(t, app, "a.txt").Mark; mark != "[x]" {
		t.Errorf("a.txt has the mark %q", mark)
	}
	if mark := findGitRefMenuItem(t, app, "b.txt").Mark; mark != "[ ]" {
		t.Errorf("b.txt has the mark %q", mark)
	}
	findGitRefMenuItem(t, app, "Continue with 1 file…")
	findGitRefMenuItem(t, app, "Select all 3 files").Action()
	findGitRefMenuItem(t, app, "Continue with 3 files…")
	findGitRefMenuItem(t, app, "Clear selection").Action()
	if !findGitRefMenuItem(t, app, "Select at least one file").Disabled {
		t.Error("the list goes on without a file")
	}
	_ = receive
}

// The menu of a checked file takes every checked file and says how many. The
// actions for the one file name it. Esc clears the checks and keeps the panel.
func TestChangeMenuTakesTheCheckedFiles(t *testing.T) {
	_, app, _ := chosenGitFixture(t)
	menuOf := func(name string) *ui.ContextMenuState {
		t.Helper()
		app.git.panel.SelectChange(gitChangeKeyOf(t, app, name))
		app.paintShellFrame()
		rect, _ := app.screenRectOf(gitpanel.ListID)
		for y := range rect.H {
			if change, ok := app.git.panel.ChangeAt(y); ok && change.Path == name {
				return app.gitChangeMenuAt(tea.Mouse{X: rect.X + 1, Y: rect.Y + y})
			}
		}
		t.Fatalf("no row for %s", name)
		return nil
	}
	labels := func(menu *ui.ContextMenuState) string {
		var out []string
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				out = append(out, item.Label)
			}
		}
		return strings.Join(out, ", ")
	}
	if got := labels(menuOf("a.txt")); got != "Review changes, Open file, "+desktopRevealLabel()+", Open in terminal, Stage, Copy path, Copy as patch, Save as patch…, Select, Select all, Discard changes" {
		t.Errorf("one file: %s", got)
	}
	checkGitChange(t, app, "a.txt")
	checkGitChange(t, app, "new.txt")
	if got := labels(menuOf("a.txt")); got != "Review a.txt, Open a.txt, Stage 2 files, Copy 2 paths, Copy as patch, Save as patch…, Deselect, Select all, Clear selection, Discard changes in a.txt" {
		t.Errorf("two checked files: %s", got)
	}
	if got := labels(menuOf("b.txt")); !strings.Contains(got, "Stage, Copy path, Copy as patch, Save as patch…, Select,") {
		t.Errorf("a file beside the checked ones: %s", got)
	}
	app.rootHost.Focus(gitpanel.ListID)
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.git.panel.AnyChecked() || !app.gitPanelOpen() {
		t.Error("Esc did not only clear the checks")
	}
}

// A branch is made, renamed and deleted where the branches are.
func TestBranchRowMenuManagesTheBranch(t *testing.T) {
	root, app, _ := chosenGitFixture(t)
	syncGit(t, root, "branch", "topic")
	pumpGit(t, app, app.refreshSourceControl())
	for _, branch := range app.git.panel.Snapshot().Branches {
		app.LastContextMenu = app.gitBranchMenu(branch)
		for _, label := range []string{"Copy branch name", "New branch from " + branch.Name + "…", "Rename branch…", "Delete branch…"} {
			if item := findGitRefMenuItem(t, app, label); item.Disabled != (label == "Delete branch…" && branch.Current) {
				t.Errorf("%s: %q disabled=%v", branch.Name, label, item.Disabled)
			}
		}
	}
	app.LastContextMenu = nil
}

func gitChangeKeyOf(t *testing.T, app *App, path string) string {
	t.Helper()
	for _, change := range app.git.panel.Snapshot().Changes {
		if change.Path == path {
			return gitdiff.ChangeKey(change)
		}
	}
	t.Fatalf("no change of %s", path)
	return ""
}
