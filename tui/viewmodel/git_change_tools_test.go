package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/workspace/gitrepo"
)

// A conflict in which each side changed other words needs no decision. The
// dialog says how many there are, writes them after one answer, and leaves the
// real conflict on show.
func TestSimpleConflictsResolveTogether(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		write("easy.txt", "top\nname = one, size = small\nend\n")
		write("hard.txt", "value = 1\n")
		git("add", ".")
		git("commit", "-m", "Files")
		git("switch", "-c", "topic")
		write("easy.txt", "top\nname = two, size = small\nend\n")
		write("hard.txt", "value = 2\n")
		git("commit", "-am", "Theirs")
		git("switch", "main")
		write("easy.txt", "top\nname = one, size = large\nend\n")
		write("hard.txt", "value = 3\n")
		git("commit", "-am", "Ours")
	})
	if err := exec.Command("git", "-C", j.root, "merge", "topic").Run(); err == nil {
		t.Fatal("the merge has no conflict")
	}
	pumpGit(t, j.app, j.app.refreshSourceControl())
	pumpGit(t, j.app, j.app.openGitMergeDialog())
	resolver := j.app.git.merge.resolver
	if got := resolver.Conflicts(); len(got) != 2 {
		t.Fatalf("conflicts = %v", got)
	}
	j.app.paintShellFrame()
	_, cmd := j.app.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	j.app.runDetachedAsyncCmd(cmd)
	settle[gitSimpleConflictsMsg](j)
	painted := strings.Join(strings.Fields(strings.ReplaceAll(paintedDialog(t, j.app, gitQuestionOverlay), "│", " ")), " ")
	for _, want := range []string{"Resolve 1 simple conflict?", "easy.txt", "You decide 1 other conflict."} {
		if !strings.Contains(painted, want) {
			t.Fatalf("the question does not say %q: %s", want, painted)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(j.root, "easy.txt")); !strings.Contains(string(data), "<<<<<<<") {
		t.Fatalf("the preview wrote the file: %q", data)
	}
	j.app.runDetachedAsyncCmd(answerGitQuestion(t, j.app, "simple conflict", "Resolve"))
	if msg := settle[gitSimpleConflictsMsg](j); msg.err != nil || !msg.applied {
		t.Fatalf("apply: %+v", msg)
	}
	if data, _ := os.ReadFile(filepath.Join(j.root, "easy.txt")); string(data) != "top\nname = two, size = large\nend\n" {
		t.Fatalf("easy.txt = %q", data)
	}
	if got := resolver.Conflicts(); len(got) != 1 || got[0] != "hard.txt" {
		t.Fatalf("left over: %v", got)
	}
	// Only a real conflict is left: nothing to do, and the dialog says so.
	j.app.runDetachedAsyncCmd(j.app.gitSimpleConflicts(j.app.git.merge, nil))
	settle[gitSimpleConflictsMsg](j)
	if j.app.overlayHost.IsOpen(gitQuestionOverlay) {
		t.Fatal("a question without an answer")
	}
	if text := paintedDialog(t, j.app, gitMergeOverlay); !strings.Contains(text, "needs your decision") {
		t.Fatalf("no reason:\n%s", text)
	}
}

// The patch of the menu has the checked files and nothing else.
func TestCopyPatchOfTheCheckedFiles(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		write("other.txt", "other\n")
		git("add", ".")
		git("commit", "-m", "Other")
		write("file.txt", "changed\n")
		write("other.txt", "not in the patch\n")
	})
	runAppCommand(t, j.app, j.app.openGitPanel(gitpanel.ModeChanges))
	j.app.paintShellFrame()
	j.app.git.panel.SelectChange(gitChangeKeyOf(t, j.app, "file.txt"))
	row, ok := j.app.git.panel.SelectedChange()
	if !ok {
		t.Fatal("no selected change")
	}
	items := j.app.gitPatchItems(gitpanel.ChangeRow{Change: row, Sets: []gitpanel.RepositoryChangeSet{{Changes: []gitrepo.Change{row}}}})
	if len(items) != 2 || items[0].Label != "Copy as patch" {
		t.Fatalf("items = %+v", items)
	}
	items[0].Action()
	msg := settle[gitPatchReadMsg](j)
	if patch := string(msg.patch); msg.err != nil || !strings.Contains(patch, "+changed") || strings.Contains(patch, "other.txt") {
		t.Fatalf("patch = %q %v", patch, msg.err)
	}
	two := gitpanel.ChangeRow{Change: row, Sets: []gitpanel.RepositoryChangeSet{{Root: "a", Changes: []gitrepo.Change{row}}, {Root: "b", Changes: []gitrepo.Change{row}}}}
	if items = j.app.gitPatchItems(two); len(items) != 1 || !items[0].Disabled || items[0].Detail == "" {
		t.Fatalf("two repositories share a patch: %+v", items)
	}
}

// A commit is compared with the files on disk, saved edits included.
func TestCompareCommitWithDisk(t *testing.T) {
	j := newGitMenuJourney(t, func(git func(...string), write func(string, string)) {
		write("file.txt", "one\n")
		git("commit", "-am", "Work one")
		write("file.txt", "on disk\n")
		write("new.txt", "new\n")
	})
	j.openHistory()
	j.commit("HEAD~1", "Compare with files on disk")
	settle[gitBranchComparisonMsg](j)
	menu, _, _ := j.app.contextMenuLevel(0)
	if labels := menuLabels(menu); !strings.Contains(labels, "file.txt") || !strings.Contains(labels, "new.txt") || strings.Contains(labels, "Only on") {
		t.Fatalf("menu = %s", labels)
	}
	menuItem(t, menu, "file.txt").Action()
	if view := j.app.activeGitReview(); view == nil || view.revisions == nil || !view.revisions.WorkingTree {
		t.Fatalf("the file did not open against the disk: %+v", view)
	}
}

// Deleting a tag on a remote names the remote and keeps the tag here.
func TestDeleteTagOnARemote(t *testing.T) {
	origin := filepath.Join(t.TempDir(), "origin.git")
	j := newGitMenuJourney(t, func(git func(...string), _ func(string, string)) {
		git("init", "--bare", origin)
		git("remote", "add", "origin", origin)
		git("tag", "v1")
		git("push", "origin", "main", "v1")
	})
	target := gitRefTarget{owner: j.app.workspaces.switchGen.Load(), repositoryGen: j.app.git.repositoryGen, root: j.app.git.panel.Snapshot().RepositoryRoot, port: j.app.ws.(shellport.GitRepositories)}
	j.app.runDetachedAsyncCmd(j.app.deleteGitRemoteTag(target, gitrepo.Tag{Name: "v1", Hash: j.git("rev-parse", "v1")}))
	settle[gitReadMsg](j) // the remotes
	settle[gitReadMsg](j) // the tag there
	j.app.runDetachedAsyncCmd(answerGitQuestion(t, j.app, "Delete the tag v1 from origin?", "Delete remote tag"))
	settle[sourceControlResultMsg](j)
	if left := j.git("ls-remote", "--tags", "origin"); left != "" {
		t.Fatalf("the remote keeps %q", left)
	}
	if j.git("tag", "--list", "v1") != "v1" {
		t.Fatal("the local tag is gone")
	}
}
