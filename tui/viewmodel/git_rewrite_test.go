package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// gitJourney is a real repository in a shell that is connected to a core.
type gitJourney struct {
	t     *testing.T
	root  string
	shell remoteJourneyShell
	app   *App
}

// newGitJourney makes the commits of setup and opens the repository.
func newGitJourney(t *testing.T, setup func(commit func(message string, files ...string))) *gitJourney {
	t.Helper()
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "config", "user.name", "Crude Test")
	runGitFixture(t, root, "config", "user.email", "crude@example.test")
	runGitFixture(t, root, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(func(message string, files ...string) { gitJourneyCommit(t, root, message, files...) })
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	j := &gitJourney{t: t, root: root, shell: shell, app: shell.app}
	j.app.Update(tea.WindowSizeMsg{Width: 190, Height: 50})
	j.until("the repository", func() bool { return j.app.git.panel.Snapshot().Head != "" })
	return j
}

// gitJourneyCommit writes name=text files and commits them.
func gitJourneyCommit(t *testing.T, root, message string, files ...string) {
	t.Helper()
	for _, file := range files {
		name, text, _ := strings.Cut(file, "=")
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, root, "add", "--all")
	runGitFixture(t, root, "commit", "--quiet", "-m", message)
}

func (j *gitJourney) git(args ...string) string { return visualGitRead(j.t, j.root, args...) }

func (j *gitJourney) paint() string {
	_ = j.app.View()
	return ansi.Strip(j.app.View().RenderContent())
}

func (j *gitJourney) until(what string, done func() bool) {
	j.t.Helper()
	end := time.Now().Add(7 * time.Second)
	remoteJourneyUntil(j.t, []remoteJourneyShell{j.shell}, func() bool {
		if done() {
			return true
		}
		j.paint()
		if time.Now().After(end) {
			for _, notice := range j.app.ws.Status().Notifications(true) {
				j.t.Logf("notice: %s %s", notice.Summary, notice.Detail)
			}
			j.t.Fatalf("no %s:\n%s", what, j.paint())
		}
		return false
	})
}

func (j *gitJourney) shows(words ...string) {
	j.t.Helper()
	j.until(strings.Join(words, ", "), func() bool {
		text := j.paint()
		for _, word := range words {
			if !strings.Contains(text, word) {
				return false
			}
		}
		return true
	})
}

func (j *gitJourney) run(cmd tea.Cmd) { j.t.Helper(); runAppCommand(j.t, j.app, cmd) }

// history opens the log and goes to the commit with a subject.
func (j *gitJourney) history(subject string) gitrepo.CommitSummary {
	j.t.Helper()
	j.run(j.app.openGitPanel(gitpanel.ModeHistory))
	return j.commit(subject)
}

func (j *gitJourney) commit(subject string) gitrepo.CommitSummary {
	j.t.Helper()
	var commit gitrepo.CommitSummary
	j.until("the commit "+subject, func() bool {
		for _, row := range j.app.git.panel.HistoryRows().Items() {
			if at, ok := row.Payload.(gitrepo.CommitSummary); ok && at.Subject == subject {
				commit = at
				return true
			}
		}
		return false
	})
	selectRow(j.t, j.app.git.panel.HistoryRows(), commit.Hash)
	j.step()
	j.until("the files of "+subject, func() bool { return j.app.git.panel.CommitOnShow().Hash == commit.Hash })
	return commit
}

// fileRow is the row of a path beside the log.
func (j *gitJourney) fileRow(path string) ui.ListItem {
	j.t.Helper()
	var found ui.ListItem
	j.until("the row "+path, func() bool {
		for _, row := range j.app.git.panel.CommitFileRows().Items() {
			if row.Label == path {
				found = row
				return true
			}
		}
		return false
	})
	return found
}

// answer waits for the question of a Git action and chooses a button.
func (j *gitJourney) answer(question, label string) {
	j.t.Helper()
	j.shows(question, label)
	// The buttons are below the title and the text, which can have the same word.
	rows := strings.Split(j.paint(), "\n")
	for y, row := range slices.Backward(rows) {
		if at := strings.LastIndex(row, " "+label); at >= 0 && !strings.Contains(row, question) {
			questionDockClick(j.t, j.app, ansi.StringWidth(row[:at])+2, y)
			j.run(func() tea.Msg { return nil })
			return
		}
	}
	j.t.Fatalf("no button %q", label)
}

// step lets the shell start the reads that its new state needs.
func (j *gitJourney) step() {
	j.paint()
	_, cmd := j.app.Update(struct{}{})
	j.run(cmd)
}

func selectRow(t *testing.T, list *ui.List, id string) {
	t.Helper()
	for i, row := range list.Items() {
		if row.ID == id {
			list.SelectIndex(i)
			return
		}
	}
	t.Fatalf("no row %q", id)
}

func (j *gitJourney) subjects(revision string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(j.git("log", "--format=%s", revision), " ", "_")), " ")
}

// A file leaves a commit that has a later one: into a commit of its own, or back
// to the changes. The later commit and the edits on disk stay.
func TestConnectedFilesLeaveACommit(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) {
		commit("Two things", "a/one.txt=one", "b/two.txt=two")
		commit("Later", "later.txt=later")
	})
	if err := os.WriteFile(filepath.Join(j.root, "mine.txt"), []byte("not committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.history("Two things")
	menuItem(t, j.app.gitCommitFileMenu(j.fileRow("b/two.txt")), "Take out of this commit…").Action()
	j.answer("What happens to 1 file of “Two things”?", "Make a new commit")
	j.shows("Enter the message of the new commit")
	for _, r := range "Second thing" {
		_, cmd := j.app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		j.run(cmd)
	}
	_, cmd := j.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	j.run(cmd)
	j.until("the new commit", func() bool { return strings.HasPrefix(j.subjects("HEAD"), "Later Second_thing Two_things") })
	if files := strings.Fields(j.git("show", "--name-only", "--format=", "HEAD~2")); len(files) != 1 || files[0] != "a/one.txt" {
		t.Fatalf("the first commit has %v", files)
	}

	j.history("Two things")
	menuItem(t, j.app.gitCommitFileMenu(j.fileRow("a/one.txt")), "Take out of this commit…")
	j.commit("Second thing")
	menuItem(t, j.app.gitCommitFileMenu(j.fileRow("b/two.txt")), "Take out of this commit…").Action()
	j.answer("What happens to 1 file of “Second thing”?", "Keep as my changes")
	j.until("the file as a change", func() bool {
		return strings.Contains(j.git("status", "--porcelain"), "A  b/two.txt")
	})
	if data, err := os.ReadFile(filepath.Join(j.root, "mine.txt")); err != nil || string(data) != "not committed\n" {
		t.Fatalf("an edit did not survive: %q, %v", data, err)
	}
}

// A rebase says what moves and can keep the merges. From History only the
// commits after one move.
func TestConnectedRebaseOntoABranch(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) { commit("Base", "base.txt=base") })
	branch := j.git("branch", "--show-current")
	runGitFixture(t, j.root, "checkout", "--quiet", "-b", "side")
	gitJourneyCommit(t, j.root, "Side work", "side.txt=side")
	runGitFixture(t, j.root, "checkout", "--quiet", "-b", "topic", branch)
	gitJourneyCommit(t, j.root, "First", "first.txt=1")
	gitJourneyCommit(t, j.root, "Second", "second.txt=2")
	j.run(j.app.refreshSourceControl())
	j.until("the branch topic", func() bool { return j.app.git.panel.Snapshot().Branch == "topic" })

	commit := j.history("First")
	menuItem(t, j.app.gitCommitMenu(commit), "Move the commits after this to…").Action()
	j.until("the branches", func() bool {
		return j.app.LastContextMenu != nil && strings.HasPrefix(j.app.LastContextMenu.Title, "Move the commits")
	})
	pick := menuItem(t, j.app.LastContextMenu, "side")
	j.app.closeContextMenu()
	pick.Action()
	j.answer("Put 1 commit of topic on top of side?", "Rebase")
	j.until("the rebase", func() bool { return strings.HasPrefix(j.subjects("topic"), "Second Side_work") })
	if kept := j.git("branch", "--list", "recovery/*"); !strings.Contains(kept, "recovery/rebase-") {
		t.Fatalf("no branch keeps the old state: %q", kept)
	}
}

// The half beside the log can show every file of the project at the commit, one
// folder at a time, and opens a file as it was.
func TestConnectedProjectAtACommit(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) {
		commit("Start", "docs/guide.txt=old words", "src/deep/main.txt=code")
		commit("Change", "docs/guide.txt=new words")
	})
	j.history("Start")
	j.fileRow("docs/guide.txt")
	j.app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: "gitpanel.commit-project"})
	j.step()
	docs := j.fileRow("docs")
	j.fileRow("tracked.txt") // the commit did not change it
	selectRow(t, j.app.git.panel.CommitFileRows(), docs.ID)
	j.app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: "gitpanel.commit-row"})
	j.step()
	guide := j.fileRow("docs/guide.txt")
	intent, ok := j.app.git.panel.CommitFileAt(guide)
	if !ok || !intent.Whole {
		t.Fatalf("the file opens as %+v, %v", intent, ok)
	}
	j.run(j.app.openGitCommitFile(intent, false))
	j.shows("1 old words")
	if text := j.paint(); strings.Contains(text, "No textual changes") || strings.Contains(text, "M guide.txt") {
		t.Fatal(text)
	}

	// The next commit keeps the open folder.
	j.commit("Change")
	j.fileRow("docs/guide.txt")
	j.fileRow("src")
}

// Two edits in the same display block must stay separate. Use the actual
// right-click route, not a hunk constructed by the test.
func TestConnectedOneChangeLeavesACommit(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) {
		commit("Start", "story.txt=before\nuntouched\nend")
		commit("Two edits", "story.txt=first change\nuntouched\nsecond change")
	})
	j.history("Two edits")
	intent, ok := j.app.git.panel.CommitFileAt(j.fileRow("story.txt"))
	if !ok {
		t.Fatal("missing file")
	}
	j.run(j.app.openGitCommitFile(intent, false))
	j.shows("first change", "second change", "Take out a change")
	for y, row := range strings.Split(j.paint(), "\n") {
		if before, _, ok := strings.Cut(row, "second change"); ok {
			x := ansi.StringWidth(before) + 1
			_, cmd := j.app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
			j.run(cmd)
			break
		}
	}
	j.until("the change menu", func() bool { return j.app.LastContextMenu != nil })
	take := menuItem(t, j.app.LastContextMenu, "Take out of this commit…")
	j.app.closeContextMenu()
	take.Action()
	j.shows("story.txt", "Line 3")
	j.answer("What happens to 1 change", "Keep as my changes")
	j.until("only the second edit staged", func() bool { return j.git("show", "HEAD:story.txt") == "first change\nuntouched\nend" })
	if got := j.git("show", ":story.txt"); got != "first change\nuntouched\nsecond change" {
		t.Fatal(got)
	}
}
