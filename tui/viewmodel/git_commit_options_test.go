package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestGitCommitOptionsReviewUsesOnlyStagedBytes(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "project")
	syncGit(t, root, "config", "user.name", "Reviewer")
	syncGit(t, root, "config", "user.email", "reviewer@example.invalid")
	file := filepath.Join(root, "change.txt")
	if err := os.WriteFile(file, []byte("TODO staged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "add", "change.txt")
	if err := os.WriteFile(file, []byte("different working edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app := gitSyncApp(t, root)
	messages := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	receive := func() tea.Msg {
		t.Helper()
		select {
		case msg := <-messages:
			return msg
		case <-time.After(5 * time.Second):
			t.Fatal("commit review did not settle")
			return nil
		}
	}
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("%s not selectable", label)
		}
		app.closeContextMenu()
		item.Action()
	}
	openRepoActionsForTest(t, app)
	app.git.panel.SetMessage("Reviewed changes")
	choose("Commit with options…")
	msg := receive().(gitCommitWorkflowMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	app.Update(msg)
	if painted := gitFormText(t, app); !strings.Contains(painted, "has a new TODO") || !strings.Contains(painted, "Reviewed changes") || !strings.Contains(painted, "change.txt") {
		t.Fatalf("the form does not show what it commits:\n%s", painted)
	}
	if problem := gitFormProblem(t, app, map[string]string{"author": "nobody"}); !strings.Contains(problem, "Name <email>") {
		t.Fatalf("a wrong author gave %q", problem)
	}
	submitGitForm(t, app, map[string]string{"author": "Contributor <contributor@example.invalid>", "sign-off": "on"})
	result := receive().(sourceControlResultMsg)
	if result.err != nil || !result.completed || result.pushAfterCommit {
		t.Fatalf("commit outcome %+v", result)
	}
	read := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if got := read("log", "-1", "--format=%an <%ae>%n%B"); !strings.Contains(got, "Contributor <contributor@example.invalid>") || !strings.Contains(got, "Signed-off-by: Reviewer <reviewer@example.invalid>") {
		t.Fatal(got)
	}
	if got := read("show", "HEAD:change.txt"); got != "TODO staged\n" {
		t.Fatalf("committed %q", got)
	}
}
