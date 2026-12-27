package viewmodel

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/tui/filetree"
)

// gitDiffers compares what the shell shows of the repository with what git
// says: the branch, the changed files, and the marks of the files in the tree.
func gitDiffers(t *testing.T, app *App, root string) string {
	t.Helper()
	run := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"--no-optional-locks", "-C", root}, args...)...).Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return string(out)
	}
	changed := map[string]bool{}
	for line := range strings.Lines(run("status", "--porcelain", "-uall")) {
		name := strings.TrimSpace(line[3:])
		if _, to, renamed := strings.Cut(name, " -> "); renamed {
			name = to
		}
		changed[strings.Trim(name, `"`)] = true
	}
	snapshot := app.git.panel.Snapshot()
	shown := map[string]bool{}
	for _, change := range snapshot.Changes {
		shown[filepath.ToSlash(change.Path)] = true
	}
	list := func(set map[string]bool) string { return strings.Join(slices.Sorted(maps.Keys(set)), " ") }
	if branch := strings.TrimSpace(run("branch", "--show-current")); snapshot.Branch != branch {
		return "branch " + snapshot.Branch + ", git says " + branch
	}
	if !maps.Equal(shown, changed) {
		return "changes [" + list(shown) + "], git says [" + list(changed) + "]"
	}
	for file := range strings.SplitSeq(strings.TrimSpace(run("ls-files", "-co", "--exclude-standard", "--deduplicate")), "\n") {
		node := app.Tree.Model.NodeByPath(filepath.Join(root, filepath.FromSlash(file)))
		if node != nil && (node.GitStatus != filetree.GitNone) != changed[file] {
			return "the mark of " + file + " in the tree is wrong"
		}
	}
	return treeDiffers(t, app, root)
}

// Git and the tree get their news from one place. Edits, commits and branch
// switches by another program reach the header, the Git panel and the tree,
// and the three agree, also when the system reports nothing.
func TestGitFollowsOtherPrograms(t *testing.T) {
	eachNotificationMode(t, func(t *testing.T) {
		root, err := filepath.EvalSymlinks(newGitRepoFixture(t))
		if err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(root, "sub")
		write := func(name, text string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		write("sub/inner.txt", "one\n")
		runGitFixture(t, root, "add", "-A")
		runGitFixture(t, root, "commit", "-m", "second")
		shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
		app := shell.app
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return treeShows(app, root) != nil })
		openTreeFolder(t, shell, sub)
		agree := func(step string) {
			t.Helper()
			var next time.Time
			problem := ""
			defer func() {
				if t.Failed() {
					t.Logf("after %s: %s", step, problem)
				}
			}()
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
				if now := time.Now(); now.After(next) {
					next = now.Add(100 * time.Millisecond)
					if app.gitSnapshotReady(now) { // as the clock of the window does
						runAppCommand(t, app, app.startGitSnapshotRead())
					}
					problem = gitDiffers(t, app, root)
					// A read that still waits would hide a missing one in the next step.
					return problem == "" && app.git.snapshotEventAt.IsZero() && app.git.readsInFlight == 0
				}
				return false
			})
		}
		agree("opening")
		write("sub/inner.txt", "two\n")
		write("sub/fresh.txt", "new\n")
		agree("an edit and a new file")
		app.startNewFileInTree(sub)
		submitTreeName(t, app, "made here.txt")
		agree("a file made in the tree")
		// The core never listed these folders, so nothing but the change itself
		// tells it to look. A recovery from lost notifications can help one of
		// them: the next one comes half a minute later.
		for _, name := range []string{"closed", "shut", "locked"} {
			dir := filepath.Join(root, name)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.Tree.Model.NodeByPath(dir) != nil })
			agree("a new folder")
			if result := app.ws.CreateFile(filepath.Join(dir, "first.txt")); !result.Succeeded() {
				t.Fatal(result.Err)
			}
			agree("the first file of the closed folder " + name)
		}
		runGitFixture(t, root, "add", "-A")
		agree("staging")
		runGitFixture(t, root, "commit", "-m", "third")
		agree("a commit")
		runGitFixture(t, root, "switch", "-c", "other")
		agree("a new branch")
		runGitFixture(t, root, "mv", "sub/inner.txt", "sub/moved.txt")
		agree("a rename")
		runGitFixture(t, root, "commit", "-m", "fourth")
		if err := os.Remove(filepath.Join(root, "tracked.txt")); err != nil {
			t.Fatal(err)
		}
		agree("a commit and a deletion")
		runGitFixture(t, root, "checkout", "--force", "work")
		agree("the way back")
	})
}
