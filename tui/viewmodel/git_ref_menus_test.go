package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// gitMenuJourney is a repository with real commits and the results of the
// commands that its menus start.
type gitMenuJourney struct {
	t       *testing.T
	root    string
	app     *App
	results chan tea.Msg
}

func newGitMenuJourney(t *testing.T, setup func(git func(...string), write func(string, string))) *gitMenuJourney {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) { t.Helper(); syncGit(t, root, args...) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Kai Smith")
	git("config", "user.email", "kai@example.test")
	write("file.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "Base")
	setup(git, write)
	j := &gitMenuJourney{t: t, root: root, app: gitSyncApp(t, root), results: make(chan tea.Msg, 16)}
	j.app.registerOverlayHandlers()
	t.Cleanup(installDetachedMessageSinkForTest(j.app, func(msg tea.Msg) { j.results <- msg }))
	return j
}

func (j *gitMenuJourney) git(args ...string) string {
	j.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", j.root}, args...)...).CombinedOutput()
	if err != nil {
		j.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// settle applies the results of started commands until one of them is want.
func settle[T tea.Msg](j *gitMenuJourney) T {
	j.t.Helper()
	for {
		select {
		case msg := <-j.results:
			_, cmd := j.app.Update(msg)
			j.app.runDetachedAsyncCmd(cmd)
			if want, ok := msg.(T); ok {
				return want
			}
		case <-time.After(10 * time.Second):
			var want T
			j.t.Fatalf("no %T arrived", want)
			return want
		}
	}
}

func (j *gitMenuJourney) mutated() {
	j.t.Helper()
	if msg := settle[sourceControlResultMsg](j); msg.err != nil {
		j.t.Fatalf("Git refused: %v", msg.err)
	}
}

func (j *gitMenuJourney) openBranches() {
	j.t.Helper()
	j.app.closeContextMenu()
	j.app.paintShellFrame()
	_, cmd := j.app.Update(shellheader.ActionMsg{Action: "git-branch"})
	if cmd != nil {
		j.app.runDetachedAsyncCmd(cmd)
	}
	if j.app.LastContextMenu == nil {
		j.t.Fatal("the branch menu did not open")
	}
}

// branch opens the actions of one branch in the header menu.
func (j *gitMenuJourney) branch(name, label string) {
	j.t.Helper()
	j.openBranches()
	st, _, _ := j.app.contextMenuLevel(0)
	row := menuItem(j.t, st, name)
	if row.Submenu == nil {
		j.t.Fatalf("%s has no actions", name)
	}
	row.Submenu.Prepare(row.Submenu)
	item := menuItem(j.t, row.Submenu, label)
	if item.Disabled {
		j.t.Fatalf("%s is not available: %s", label, item.Detail)
	}
	j.app.closeContextMenu()
	item.Action()
}

func menuLabels(st *ui.ContextMenuState) string {
	var labels []string
	for _, section := range st.Sections {
		labels = append(labels, "["+section.SectionLabel+"]")
		for _, item := range section.Items {
			labels = append(labels, item.Label)
		}
	}
	return strings.Join(labels, " ")
}

// The branch in the header is where people switch, all day. Enter on a row
// switches, the last used branches are first, and the search finds actions too.
func TestHeaderBranchMenuSwitchesAtOnce(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		git("branch", "old")
		git("switch", "-c", "topic")
		git("switch", "-c", "second")
		git("switch", "main")
		write("file.txt", "edited\n")
	})
	j.openBranches()
	st, _, _ := j.app.contextMenuLevel(0)
	labels := menuLabels(st)
	for _, order := range []string{"Pull Fetch Commit… Push…", "New branch… Check out tag or revision…", "[Recent] second topic", "[Local] main old", "Review all changes Open Git panel"} {
		if !strings.Contains(labels, order) {
			t.Fatalf("the menu does not have %q in this order: %s", order, labels)
		}
	}
	if pull := menuItem(t, st, "Pull"); !pull.Disabled || pull.Detail != "No upstream" {
		t.Fatalf("Pull does not say why it cannot run: %+v", pull)
	}
	if commit := menuItem(t, st, "Commit…"); commit.Detail != "1 file" {
		t.Fatalf("Commit does not say what it takes: %+v", commit)
	}
	for _, r := range "topic" {
		menuKey(j.app, r)
	}
	if text := paneMenuText(t, j.app); !strings.Contains(text, "topic") || strings.Contains(text, "No matches") || strings.Contains(text, "Pull") {
		t.Fatalf("the search does not leave only what matches:\n%s", text)
	}
	menuKey(j.app, tea.KeyEnter)
	j.mutated()
	if branch := j.git("branch", "--show-current"); branch != "topic" || j.app.git.panel.Snapshot().Branch != "topic" {
		t.Fatalf("Enter did not switch the branch: %s", branch)
	}
	if data, _ := os.ReadFile(filepath.Join(j.root, "file.txt")); string(data) != "edited\n" {
		t.Fatal("the switch lost an edit")
	}
}

// Deleting a branch says which commits go with it, and the menu brings the
// branch back with all of them.
func TestDeletedBranchCanComeBack(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		git("branch", "same")
		git("switch", "-c", "topic")
		write("file.txt", "one\n")
		git("commit", "-am", "First idea")
		write("file.txt", "two\n")
		git("commit", "-am", "Second idea")
		git("switch", "main")
	})
	j.branch("same", "Delete branch…")
	settle[gitReadMsg](j)
	answerGitQuestion(t, j.app, "Other branches have all of its commits", "Delete branch")
	j.mutated()

	tip := j.git("rev-parse", "topic")
	j.branch("topic", "Delete branch…")
	settle[gitReadMsg](j)
	text := paintedDialog(t, j.app, gitQuestionOverlay)
	for _, want := range []string{"Delete the branch topic?", "First idea", "Second idea", "No other branch has these 2 commits"} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), want) {
			t.Fatalf("the question does not say %q:\n%s", want, text)
		}
	}
	answerGitQuestion(t, j.app, "topic", "Delete branch")
	j.mutated()
	if out := j.git("branch", "--list", "topic"); out != "" {
		t.Fatalf("the branch is still there: %s", out)
	}
	j.openBranches()
	st, _, _ := j.app.contextMenuLevel(0)
	item := menuItem(t, st, "Restore topic")
	j.app.closeContextMenu()
	item.Action()
	j.mutated()
	if back := j.git("rev-parse", "topic"); back != tip {
		t.Fatalf("the branch came back at %s, want %s", back, tip)
	}
	j.openBranches()
	if st, _, _ := j.app.contextMenuLevel(0); strings.Contains(menuLabels(st), "Restore topic") {
		t.Fatal("the menu offers to restore a branch that exists")
	}
}

// Someone else moves the branch while the question is open. What the person
// did not see is not deleted.
func TestDeleteRefusesABranchThatMoved(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), _ func(string, string)) { git("branch", "topic") })
	j.branch("topic", "Delete branch…")
	settle[gitReadMsg](j)
	moved := j.git("commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "Later work")
	j.git("update-ref", "refs/heads/topic", moved)
	answerGitQuestion(t, j.app, "Delete the branch topic?", "Delete branch")
	if msg := settle[sourceControlResultMsg](j); msg.err == nil {
		t.Fatal("the deletion took a commit that nobody reviewed")
	}
	if tip := j.git("rev-parse", "topic"); tip != moved {
		t.Fatalf("the branch is at %s", tip)
	}
}

func TestRebaseOntoABranchKeepsEdits(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		git("switch", "-c", "topic")
		write("topic.txt", "topic\n")
		git("add", ".")
		git("commit", "-m", "Topic work")
		git("switch", "main")
		write("main.txt", "main\n")
		git("add", ".")
		git("commit", "-m", "Main work")
		git("switch", "topic")
		write("topic.txt", "topic and an edit\n")
	})
	j.branch("main", "Rebase topic onto this…")
	settle[gitReadMsg](j)
	j.app.runDetachedAsyncCmd(answerGitQuestion(t, j.app, "Put 1 commit of topic on top of main?", "Rebase and keep my edits"))
	j.mutated()
	if log := j.git("log", "--format=%s", "topic"); log != "Topic work\nMain work\nBase" {
		t.Fatalf("topic is not on top of main: %q", log)
	}
	if data, _ := os.ReadFile(filepath.Join(j.root, "topic.txt")); string(data) != "topic and an edit\n" {
		t.Fatalf("the rebase lost the edit: %q", data)
	}
}

// ---- commit menu --------------------------------------------------------------

func (j *gitMenuJourney) commit(revision, label string) {
	j.t.Helper()
	hash := j.git("rev-parse", revision)
	var commit gitrepo.CommitSummary
	for _, entry := range j.app.git.log.entries {
		if entry.Hash == hash {
			commit = entry.CommitSummary
		}
	}
	if commit.Hash == "" {
		j.t.Fatalf("%s is not in the list", revision)
	}
	menu := j.app.gitCommitMenu(commit)
	item := menuItem(j.t, menu, label)
	if item.Disabled || item.Action == nil {
		j.t.Fatalf("%s is not available: %s", label, item.Detail)
	}
	item.Action()
}

func (j *gitMenuJourney) openHistory() {
	j.t.Helper()
	runAppCommand(j.t, j.app, openTestGitLog(j.t, j.app))
	if len(j.app.git.log.entries) == 0 {
		j.t.Fatal("the history is empty")
	}
	j.app.paintShellFrame()
}

// A reset says what leaves the branch and where it stays. Nothing is lost.
func TestResetKeepsTheCommitsThatLeave(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		for _, name := range []string{"one", "two", "three"} {
			write("file.txt", name+"\n")
			git("commit", "-am", "Work "+name)
		}
	})
	j.openHistory()
	head := j.git("rev-parse", "HEAD")
	menu := j.app.gitCommitMenu(j.app.git.log.entries[2].CommitSummary)
	reset := menuItem(t, menu, "Reset main to here")
	if reset.Submenu == nil || !strings.Contains(menuLabels(reset.Submenu), "keep my edits… Keep files, stage the difference… Keep files, stage nothing… Move files, set my edits aside…") {
		t.Fatalf("the reset does not offer the safe way first: %+v", reset)
	}
	if last := menuItem(t, j.app.gitCommitMenu(j.app.git.log.entries[0].CommitSummary), "Reset main to here"); !last.Disabled || last.Detail == "" {
		t.Fatal("the latest commit offers a reset to itself")
	}
	menuItem(t, reset.Submenu, "Keep files, stage nothing…").Action()
	settle[gitCommitActionPreviewMsg](j)
	text := strings.Join(strings.Fields(paintedDialog(t, j.app, gitCommitActionOverlay)), " ")
	for _, want := range []string{"2 commits leave the branch", "recovery/reset-" + head[:12], "Your files stay as they are"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the question does not say %q: %s", want, text)
		}
	}
	window := j.app.overlayHost.Window(gitCommitActionOverlay)
	frame := window.Content.(*ui.ComponentWidget)
	for i := range ui.ConfirmButtonCount(frame) {
		if button := frame.Host().Component(ui.ConfirmButtonID(i)).(*ui.Button); strings.HasPrefix(button.Label(), "Reset") {
			ui.SetConfirmFocus(frame, i)
		}
	}
	_, cmd := j.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	j.app.runDetachedAsyncCmd(cmd)
	j.mutated()
	if log := j.git("log", "--format=%s"); log != "Work one\nBase" {
		t.Fatalf("the branch is at %q", log)
	}
	if kept := j.git("rev-parse", "recovery/reset-"+head[:12]); kept != head {
		t.Fatalf("the commits stay at %s, want %s", kept, head)
	}
	if data, _ := os.ReadFile(filepath.Join(j.root, "file.txt")); string(data) != "three\n" {
		t.Fatalf("the files changed: %q", data)
	}
}

func TestCommitMenuWalksAndTags(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		write("file.txt", "one\n")
		git("commit", "-am", "Work one")
	})
	j.openHistory()
	j.commit("HEAD", "Go to parent commit")
	if commit, _ := j.app.git.panel.SelectedCommit(); commit.Subject != "Base" {
		t.Fatalf("the parent is %q", commit.Subject)
	}
	if child := menuItem(t, j.app.gitCommitMenu(j.app.git.log.entries[0].CommitSummary), "Go to child commit"); !child.Disabled || child.Detail != "None in this list" {
		t.Fatalf("the latest commit has a child: %+v", child)
	}
	j.commit("HEAD~1", "New tag here…")
	if problem := gitFormProblem(t, j.app, map[string]string{"name": " "}); !strings.Contains(problem, "Enter a name for the tag") {
		t.Fatalf("a tag without a name: %s", problem)
	}
	submitGitForm(t, j.app, map[string]string{"name": "v1", "message": "First version"})
	j.mutated()
	if kind := j.git("cat-file", "-t", "v1"); kind != "tag" || j.git("rev-parse", "v1^{commit}") != j.git("rev-parse", "HEAD~1") {
		t.Fatalf("the tag is a %s at the wrong commit", kind)
	}
	j.commit("HEAD~1", "New branch here…")
	submitGitForm(t, j.app, map[string]string{"name": "from-base", "switch": "off"})
	j.mutated()
	if j.git("branch", "--show-current") != "main" || j.git("rev-parse", "from-base") != j.git("rev-parse", "HEAD~1") {
		t.Fatal("the branch does not start at the commit, or the person was switched to it")
	}
}

func TestGitCommitPage(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/opencrude/crude.git":           "https://github.com/opencrude/crude/commit/abc",
		"https://user:secret@github.com/opencrude/crude":   "https://github.com/opencrude/crude/commit/abc",
		"git@github.com:opencrude/crude.git":               "https://github.com/opencrude/crude/commit/abc",
		"ssh://git@gitlab.example.com:2222/team/app/x.git": "https://gitlab.example.com/team/app/x/commit/abc",
		"git@bitbucket.org:team/app.git":                   "https://bitbucket.org/team/app/commits/abc",
		"http://git.local:3000/team/app":                   "http://git.local:3000/team/app/commit/abc",
		"C:/work/app.git":                                  "",
		"/srv/git/app.git":                                 "",
		"../app":                                           "",
		"file:///srv/app.git":                              "",
	} {
		if page, ok := gitCommitURL(remote, "abc"); page != want || ok != (want != "") {
			t.Errorf("%s: %q", remote, page)
		}
	}
	for subject, want := range map[string]string{
		"Fix: the/path & \"quotes\"": "Fix-the-path-quotes.patch", "…": gitRefCommitDetail("0123456789abcdef") + ".patch",
		strings.Repeat("long word ", 20): "long-word-long-word-long-word-long-word-long.patch",
	} {
		if got := gitPatchFileName(gitrepo.CommitSummary{Hash: "0123456789abcdef", Subject: subject}); got != want {
			t.Errorf("%q: %q", subject, got)
		}
	}
}

// Several checked branches go after one question, also when one of them stands
// on another and the first deletion changes what the second one would lose.
func TestCheckedBranchesGoTogether(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		git("switch", "-c", "lower")
		write("file.txt", "one\n")
		git("commit", "-am", "Lower")
		git("switch", "-c", "upper")
		write("file.txt", "two\n")
		git("commit", "-am", "Upper")
		git("switch", "main")
	})
	target, ok := j.app.gitRefTargetNow()
	if !ok {
		t.Fatal("no repository")
	}
	var branches []gitrepo.BranchSummary
	for _, branch := range j.app.git.panel.Snapshot().Branches {
		if !branch.Current {
			branches = append(branches, branch)
		}
	}
	j.app.runDetachedAsyncCmd(j.app.deleteGitBranches(target, branches))
	settle[gitReadMsg](j)
	answerGitQuestion(t, j.app, "Delete 2 branches?", "Delete 2 branches")
	j.mutated()
	if left := j.git("branch", "--format=%(refname:short)"); left != "main" {
		t.Fatalf("branches left: %s", left)
	}
	if kept := j.app.git.deletedBranches[target.root]; len(kept) != 2 {
		t.Fatalf("%d branches can come back", len(kept))
	}
}

// Checked commits are reverted together, the newest first, after one question
// that names them.
func TestCheckedCommitsAreRevertedTogether(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		for _, name := range []string{"One", "Two", "Three"} {
			write("file.txt", name+"\n")
			git("commit", "-am", name)
		}
	})
	target, ok := j.app.gitRefTargetNow()
	if !ok {
		t.Fatal("no repository")
	}
	three, two := j.git("rev-parse", "HEAD"), j.git("rev-parse", "HEAD~1")
	rows := []ui.ListItem{{ID: two, Label: "Two"}, {ID: three, Label: "Three"}}
	menu := j.app.gitCommitsMenu(target, j.app.git.panel.Snapshot(), rows, func(action func()) func() { return action }, nil)
	menuItem(t, menu, "Cherry-pick 2 commits…")
	menuItem(t, menu, "Revert 2 commits…").Action()
	settle[gitCommitActionPreviewMsg](j)
	text := strings.Join(strings.Fields(paintedDialog(t, j.app, gitCommitActionOverlay)), " ")
	if first, second := strings.Index(text, "Three"), strings.Index(text, "Two"); !strings.Contains(text, "Create 2 commits that reverse these changes on main?") || first < 0 || second < first {
		t.Fatalf("the question says %s", text)
	}
	frame := j.app.overlayHost.Window(gitCommitActionOverlay).Content.(*ui.ComponentWidget)
	ui.SetConfirmFocus(frame, 0)
	_, cmd := j.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	j.app.runDetachedAsyncCmd(cmd)
	j.mutated()
	if data, _ := os.ReadFile(filepath.Join(j.root, "file.txt")); string(data) != "One\n" {
		t.Fatalf("the file has %q", data)
	}
	if log := j.git("log", "--format=%s", "-2"); log != "Revert \"Two\"\nRevert \"Three\"" {
		t.Fatalf("the log has %s", log)
	}
}
