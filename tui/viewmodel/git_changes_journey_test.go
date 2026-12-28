package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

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

// A single click on either side opens a main tab. Merely moving the cursor
// must not load a patch or replace the active tab.
func TestConnectedGitOverviewOpensIndependentReviews(t *testing.T) {
	root, app := openGitChangesJourney(t)
	app.Update(tea.WindowSizeMsg{Width: 164, Height: 48})
	app.setTermDockHeight(17)
	_ = app.View()
	runAppCommand(t, app, app.syncGitLog())
	_ = app.View()
	rect := func(id ui.ComponentID) ui.Rect {
		t.Helper()
		r, ok := app.screenRectOf(id)
		if !ok || r.Empty() {
			t.Fatalf("missing %s:\n%s", id, bufferPlain(app.mainSurf.Buffer()))
		}
		return r
	}
	click := func(x, y int) {
		t.Helper()
		for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
		}
		_ = app.View()
	}
	left, right := rect(gitpanel.ListID), rect(gitpanel.HistoryID)
	if left.X+left.W >= right.X || len(app.git.reviews) != 0 {
		t.Fatal("wrong layout or a review opened on its own")
	}
	item, ok := app.git.panel.CommitAt(0)
	if !ok {
		t.Fatalf("no tip in history:\n%s", bufferPlain(app.mainSurf.Buffer()))
	}
	click(left.X+10, left.Y+1)
	file := app.activeGitReview()
	if file == nil || file.scope != "staged.txt" || file.root != root {
		t.Fatalf("wrong file review: %+v", file)
	}
	right = rect(gitpanel.HistoryID)
	click(right.X+8, right.Y)
	commit := app.activeGitReview()
	if commit == nil || commit == file || commit.screen.Commit().Hash != item.Hash || len(app.git.reviews) != 2 {
		t.Fatalf("wrong commit review: %+v", commit)
	}
	left = rect(gitpanel.ListID)
	click(left.X+10, left.Y+1)
	if app.activeGitReview() != file || len(app.git.reviews) != 2 {
		t.Fatal("repeat click duplicated the file tab")
	}
	if got := visualGitRead(t, root, "diff", "--cached", "--name-only"); got != "staged.txt" {
		t.Fatalf("opening a review changed the index: %q", got)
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
