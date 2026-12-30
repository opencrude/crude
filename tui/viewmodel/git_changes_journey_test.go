package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

func openGitChangesJourney(t *testing.T) (string, *App) {
	t.Helper()
	root := newGitRepoFixture(t)
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("other.txt", "original")
	runGitFixture(t, root, "add", "other.txt")
	runGitFixture(t, root, "commit", "-m", "Add other file")
	write("other.txt", "working edit")
	write("staged.txt", "already staged")
	runGitFixture(t, root, "add", "staged.txt")
	write("untracked.txt", "not staged")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(app.git.panel.Snapshot().Changes) == 4
	})
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeChanges))
	return root, app
}

// gitPanelJourney drives the painted Git panel with the mouse.
type gitPanelJourney struct {
	t   *testing.T
	app *App
}

func (j gitPanelJourney) rect(id ui.ComponentID) ui.Rect {
	j.t.Helper()
	r, ok := j.app.screenRectOf(id)
	if !ok || r.Empty() {
		j.t.Fatalf("missing %s:\n%s", id, j.text())
	}
	return r
}

func (j gitPanelJourney) click(x, y int) {
	j.t.Helper()
	for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
		_, cmd := j.app.Update(msg)
		runAppCommand(j.t, j.app, cmd)
	}
	_ = j.app.View()
}

func (j gitPanelJourney) press(id ui.ComponentID) {
	j.t.Helper()
	r := j.rect(id)
	j.click(r.X+r.W/2, r.Y)
}

func (j gitPanelJourney) text() string { return bufferPlain(j.app.mainSurf.Buffer()) }

// Changes and History are separate tabs. A single click in either opens a main
// tab with a short title, and does not touch the index.
func TestConnectedGitTabsOpenIndependentReviews(t *testing.T) {
	root, app := openGitChangesJourney(t)
	app.Update(tea.WindowSizeMsg{Width: 164, Height: 48})
	app.setTermDockHeight(17)
	_ = app.View()
	runAppCommand(t, app, app.syncGitLog())
	_ = app.View()
	j := gitPanelJourney{t, app}
	list, message := j.rect(gitpanel.ListID), j.rect(gitpanel.MessageID)
	if _, shown := app.screenRectOf(gitpanel.HistoryID); shown || list.X+list.W >= message.X || len(app.git.reviews) != 0 {
		t.Fatalf("the files, the message and the log share the tab wrongly:\n%s", j.text())
	}
	j.click(list.X+10, list.Y+1)
	file := app.activeGitReview()
	if file == nil || file.scope != "staged.txt" || file.root != root {
		t.Fatalf("wrong file review: %+v", file)
	}
	title := func() string { return app.Win.ActiveTab().Title }
	if title() != "staged.txt" {
		t.Fatalf("the file tab says %q", title())
	}
	tabs := j.rect(gitpanel.TabsID)
	line := []rune(strings.Split(j.text(), "\n")[tabs.Y])
	at := strings.Index(string(line[tabs.X:]), "History")
	j.click(tabs.X+at+2, tabs.Y)
	item, ok := app.git.panel.CommitAt(0)
	if !ok || app.git.panel.Mode() != gitpanel.ModeHistory {
		t.Fatalf("no tip in History:\n%s", j.text())
	}
	log := j.rect(gitpanel.HistoryID)
	if _, shown := app.screenRectOf(gitpanel.ListID); shown || log.X != list.X || !app.git.panel.CommitDetailsShown() && log.W < message.X+message.W-list.X-2 {
		t.Fatalf("the log does not have the whole panel: %+v", log)
	}
	// The first click shows the commit beside the log, the second one opens it.
	j.click(log.X+8, log.Y)
	j.click(log.X+8, log.Y)
	commit := app.activeGitReview()
	if commit == nil || commit == file || commit.screen.Commit().Hash != item.Hash || len(app.git.reviews) != 2 {
		t.Fatalf("wrong commit review: %+v", commit)
	}
	if title() != item.ShortHash {
		t.Fatalf("the commit tab says %q, want %q", title(), item.ShortHash)
	}
	// One column or two is a choice for the reviews after it too.
	if commit.screen.Presentation() != gitdiff.Split {
		t.Fatalf("a review opens as %q", commit.screen.Presentation())
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	runAppCommand(t, app, cmd)
	runAppCommand(t, app, app.openGitReview("other.txt", ""))
	if next := app.activeGitReview(); next == nil || next == commit || next.screen.Presentation() != gitdiff.Unified {
		t.Fatalf("the next review forgot the choice: %+v", next)
	}
	_ = app.View()
	j.click(tabs.X+2, tabs.Y)
	list = j.rect(gitpanel.ListID)
	j.click(list.X+10, list.Y+1)
	if app.activeGitReview() != file || len(app.git.reviews) != 3 {
		t.Fatal("repeat click duplicated the file tab")
	}
	if got := visualGitRead(t, root, "diff", "--cached", "--name-only"); got != "staged.txt" {
		t.Fatalf("opening a review changed the index: %q", got)
	}
}

// Amend in the panel replaces the last commit with the text in the box. It
// keeps the draft, stages only checked files, and asks only when another place
// has the commit.
func TestConnectedGitAmendInThePanel(t *testing.T) {
	root, app := openGitChangesJourney(t)
	app.Update(tea.WindowSizeMsg{Width: 164, Height: 48})
	app.setTermDockHeight(17)
	app.git.panel.SetMessage("my next commit")
	_ = app.View()
	j := gitPanelJourney{t, app}
	git := func(args ...string) string { return visualGitRead(t, root, args...) }
	count, old := git("rev-list", "--count", "HEAD"), git("rev-parse", "HEAD")
	runGitFixture(t, root, "config", "user.name", "Crude Test")
	runGitFixture(t, root, "config", "user.email", "crude@example.test")
	runGitFixture(t, root, "reset", "--quiet")
	runAppCommand(t, app, app.refreshSourceControl())
	_ = app.View()

	j.press(gitpanel.AmendID)
	if !app.git.panel.Amending() || app.git.panel.Message() != "Add other file" {
		t.Fatalf("Amend shows %q:\n%s", app.git.panel.Message(), j.text())
	}
	app.git.panel.SetMessage("Add the other file")
	_ = app.View()
	j.press(gitpanel.CommitID)
	if app.overlayHost.IsOpen(gitCommitActionOverlay) {
		t.Fatal("a commit that only this repository has asked again")
	}
	if git("log", "-1", "--format=%s") != "Add the other file" || git("rev-list", "--count", "HEAD") != count || git("rev-parse", "HEAD") == old {
		t.Fatalf("the last commit is %s, %s of %s:\n%s", git("log", "-1", "--format=%s"), git("rev-list", "--count", "HEAD"), count, j.text())
	}
	if git("show", "--name-only", "--format=", "HEAD") != "other.txt" {
		t.Fatalf("a message-only amend took files: %s", git("show", "--name-only", "--format=", "HEAD"))
	}
	if app.git.panel.Amending() || app.git.panel.Message() != "my next commit" {
		t.Fatalf("the draft after the amend is %q", app.git.panel.Message())
	}

	// A remote branch has the commit now, so its replacement is a decision. A
	// checked file is staged only with that decision.
	runGitFixture(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	_ = app.View()
	j.press(gitpanel.AmendID)
	for _, change := range app.git.panel.Snapshot().Changes {
		app.git.panel.SetChangeChecked(change, change.Path == "untracked.txt")
	}
	_ = app.View()
	j.press(gitpanel.CommitID)
	if !app.overlayHost.IsOpen(gitCommitActionOverlay) || git("diff", "--cached", "--name-only") != "" {
		t.Fatalf("no question before a published commit is replaced, or files staged early:\n%s", j.text())
	}
	if text := paintedDialog(t, app, gitCommitActionOverlay); !strings.Contains(text, "origin/main already has this commit") || !strings.Contains(text, "1 file") {
		t.Fatalf("the question does not say why:\n%s", text)
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, cmd)
	_ = app.View()
	if git("diff", "--cached", "--name-only") != "" || !app.git.panel.Amending() {
		t.Fatal("Esc staged the file or ended the amend")
	}
	j.press(gitpanel.CommitID)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if got := git("show", "--name-only", "--format=", "HEAD"); got != "other.txt\nuntracked.txt" || git("rev-list", "--count", "HEAD") != count {
		t.Fatalf("the amended commit has %q", got)
	}
	if app.git.panel.Amending() || app.git.panel.Message() != "my next commit" {
		t.Fatalf("the draft after the second amend is %q", app.git.panel.Message())
	}
}

func TestConnectedGitChangesCheckboxJourney(t *testing.T) {
	root, app := openGitChangesJourney(t)
	app.Update(tea.WindowSizeMsg{Width: 76, Height: 26})
	_ = app.View()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "Space check") || strings.Contains(text, "Space stage") {
		t.Fatalf("the footer does not describe the checkbox shortcut:\n%s", text)
	}
	rect := func(id ui.ComponentID) ui.Rect {
		t.Helper()
		r, ok := app.screenRectOf(id)
		if !ok || r.Empty() {
			t.Fatalf("%s was not painted", id)
		}
		return r
	}
	click := func(x, y int) {
		t.Helper()
		_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		_ = app.View()
	}
	control := func(id ui.ComponentID) {
		r := rect(id)
		click(r.X+r.W/2, r.Y)
	}
	index := func(want string) {
		t.Helper()
		if got := visualGitRead(t, root, "diff", "--cached", "--name-only"); got != want {
			t.Fatalf("index paths = %q, want %q", got, want)
		}
	}
	list := rect(gitpanel.ListID)
	control(gitpanel.SelectAllID)
	index("staged.txt")
	control(gitpanel.SelectAllID)
	click(list.X+2, list.Y+3) // The first working row, other.txt.
	index("staged.txt")
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "[-] Select all") {
		t.Fatalf("partial selection was not visible:\n%s", text)
	}
	control(gitpanel.StageSelectedID)
	index("other.txt\nstaged.txt")
	list = rect(gitpanel.ListID)
	click(list.X+2, list.Y+2) // The second staged row, staged.txt.
	control(gitpanel.UnstageSelectedID)
	index("other.txt")
	if got := visualGitRead(t, root, "diff", "--name-only"); got != "tracked.txt" {
		t.Fatalf("working edits changed: %q", got)
	}
}

func TestGitChangesCheckboxVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_GIT_CHANGES_VISUAL")
	if mode == "" {
		t.Skip("drive with the dedicated tuishot terminal")
	}
	root, app := openGitChangesJourney(t)
	model := &gitChangesVisual{App: app, evidence: os.Getenv("CRUDE_CAPTURE_EVIDENCE")}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.SetProgram(nil)
	app.StopAsyncIO()
	if model.err != nil {
		t.Fatal(model.err)
	}
	want := "staged.txt"
	if mode == "stage" {
		want = "other.txt\nstaged.txt"
	}
	if got := visualGitRead(t, root, "diff", "--cached", "--name-only"); got != want {
		t.Fatalf("native input produced index paths %q; want %q", got, want)
	}
}

type gitChangesVisual struct {
	captureShell
	evidence string
	err      error
}

func (*gitChangesVisual) Init() tea.Cmd { return nil }

func (m *gitChangesVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(message)
	if _, ok := message.(tea.WindowSizeMsg); ok && m.evidence != "" {
		m.App.paintShellFrame()
		list, _ := m.App.screenRectOf(gitpanel.ListID)
		all, _ := m.App.screenRectOf(gitpanel.SelectAllID)
		stage, _ := m.App.screenRectOf(gitpanel.StageSelectedID)
		if !list.Empty() && !all.Empty() && !stage.Empty() {
			text := fmt.Sprintf("changes-ready\nlist %d,%d %dx%d\nother %d,%d\nselect-all %d,%d\nstage %d,%d\n",
				list.X, list.Y, list.W, list.H, list.X+2, list.Y+3, all.X+2, all.Y, stage.X+2, stage.Y)
			m.err = os.WriteFile(m.evidence, []byte(text), 0o600)
		}
	}
	return m, cmd
}
