package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/tui/screens/gitpanel"
)

func (j *gitJourney) pick(title, label string) {
	j.t.Helper()
	j.until(title, func() bool { return j.app.LastContextMenu != nil && j.app.LastContextMenu.Title == title })
	item := menuItem(j.t, j.app.LastContextMenu, label)
	j.app.closeContextMenu()
	item.Action()
}

func (j *gitJourney) target() gitRefTarget {
	j.t.Helper()
	j.run(j.app.openGitPanel(gitpanel.ModeChanges))
	j.until("repository actions", func() bool { return j.app.git.panel.Snapshot().RepositoryRoot != "" && j.app.git.readsInFlight == 0 })
	target, ok := j.app.gitRefTargetNow()
	if !ok {
		j.t.Fatal("no repository")
	}
	return target
}

func TestConnectedTagRecovery(t *testing.T) {
	j := newGitJourney(t, nil)
	server := filepath.Join(t.TempDir(), "origin.git")
	runGitFixture(t, j.root, "init", "--bare", server)
	runGitFixture(t, j.root, "remote", "add", "origin", server)
	runGitFixture(t, j.root, "tag", "-a", "v1", "-m", "First")
	hash := j.git("rev-parse", "v1")
	runGitFixture(t, j.root, "push", "origin", "v1")
	runGitFixture(t, j.root, "tag", "-d", "v1")
	target := j.target()
	tags := func() { j.run(j.app.readGitRefList(target, gitTagList)) }
	tags()
	j.pick("Tags", "Tags on a remote…")
	j.pick("Tags on origin", "v1")
	j.pick("v1 on origin", "Delete on origin…")
	j.answer("Delete the tag v1 from origin?", "Delete remote tag")
	j.until("restore action", func() bool { return len(j.app.git.deletedTags[target.root]) == 1 })
	if got := j.git("ls-remote", "--tags", "origin"); got != "" {
		t.Fatal(got)
	}
	tags()
	j.pick("Tags", "Restore v1 on origin…")
	j.answer("Restore v1 on origin?", "Restore tag")
	j.until("restored tag", func() bool { return len(j.app.git.deletedTags[target.root]) == 0 })
	if got := j.git("ls-remote", "--tags", "origin"); !strings.Contains(got, hash+"\trefs/tags/v1") {
		t.Fatal(got)
	}
	if j.git("tag", "--list", "v1") != "" {
		t.Fatal("created a local tag")
	}
}

func TestConnectedRepositorySigning(t *testing.T) {
	j := newGitJourney(t, nil)
	target := j.target()
	j.run(j.app.readGitSigning(target))
	j.until("signing", func() bool {
		return j.app.LastContextMenu != nil && j.app.LastContextMenu.Title == "Repository signing"
	})
	format := menuItem(t, j.app.LastContextMenu, "Signature format")
	ssh := menuItem(t, format.Submenu, "SSH")
	j.app.closeContextMenu()
	ssh.Action()
	j.until("signing change", func() bool { return j.app.git.readsInFlight == 0 })
	if got := j.git("config", "--local", "--get", "gpg.format"); got != "ssh" {
		t.Fatal(got)
	}
}

func TestConnectedWorktreeCopiesReviewedFiles(t *testing.T) {
	t.Setenv("CRUDE_SYNC_ROOT", t.TempDir())
	j := newGitJourney(t, func(commit func(string, ...string)) {
		commit("Ignore", ".gitignore=*.local", ".worktreeinclude=*.local")
	})
	if err := os.WriteFile(filepath.Join(j.root, "notes.local"), []byte("only here"), 0600); err != nil {
		t.Fatal(err)
	}
	target := j.target()
	j.app.newGitWorktree(target)
	submitGitForm(t, j.app, map[string]string{"branch": "topic", "folder": "../topic"})
	j.pick("Files to copy to ../topic", "Create and copy 1 file…")
	j.answer("Create the branch topic in ../topic?", "Create worktree")
	dst := filepath.Join(filepath.Dir(j.root), "topic")
	j.until("copied file", func() bool {
		data, err := os.ReadFile(filepath.Join(dst, "notes.local"))
		return err == nil && string(data) == "only here"
	})
	if got := visualGitRead(t, dst, "branch", "--show-current"); got != "topic" {
		t.Fatal(got)
	}
}

func TestConnectedUpdateSubmodule(t *testing.T) {
	j := newGitJourney(t, nil)
	child := filepath.Join(j.root, "child")
	runGitFixture(t, j.root, "clone", "--quiet", j.root, child)
	gitJourneyCommit(t, child, "Next", "next.txt=next")
	pin := visualGitRead(t, child, "rev-parse", "HEAD")
	runGitFixture(t, child, "checkout", "--quiet", "--detach", "HEAD~1")
	runGitFixture(t, j.root, "update-index", "--add", "--cacheinfo", "160000,"+pin+",child")
	runGitFixture(t, j.root, "commit", "-m", "Pin child")
	target := j.target()
	j.run(j.app.reviewSubmodules(target, false))
	j.pick("Submodules", "Update 1 submodule…")
	j.answer("Update 1 submodule to the commits", "Update 1 submodule")
	j.until("child checkout", func() bool { return visualGitRead(t, child, "rev-parse", "HEAD") == pin })
}

func TestConnectedBlameWhitespace(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) {
		commit("Content", "a.txt=hello")
		commit("Indent", "a.txt=    hello")
	})
	m := j.app
	cmd, err := m.openEditorTab(filepath.Join(j.root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	j.run(cmd)
	j.run(m.drainLiveEditorCommands())
	m.setFocusEditor()
	j.paint()
	j.run(m.refreshEditorGitCmd())
	ed := m.EditorState.Editor
	if b, ok := ed.BlameAtLine(0); !ok || b.Subject != "Indent" {
		t.Fatal(b)
	}
	menu := m.editorGitMenu(ed, ed.ActionToken(), 0)
	menuItem(t, menuItem(t, menu, "Blame options").Submenu, "Ignore spaces and tabs").Action()
	j.until("original author", func() bool { b, ok := ed.BlameAtLine(0); return ed.BlameShown() && ok && b.Subject == "Content" })
}
