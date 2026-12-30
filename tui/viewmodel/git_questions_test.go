package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// paintedDialog is the text of an open dialog on its own, one line a row.
func paintedDialog(t *testing.T, app *App, id ui.OverlayID) string {
	t.Helper()
	window := app.overlayHost.Window(id)
	if window == nil {
		t.Fatalf("%s is not open", id)
	}
	w, h := window.Size()
	host := window.Content.(interface{ Host() *ui.Host }).Host()
	host.Resize(w, h)
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	// Without its edges, so that a sentence on two rows reads as one.
	return strings.NewReplacer("▏", " ", "▕", " ", "│", " ").Replace(bufferPlain(buf))
}

// answerGitQuestion checks that the open question says want and gives the
// answer with this label, as a person does with the keyboard.
func answerGitQuestion(t *testing.T, app *App, want, label string) tea.Cmd {
	t.Helper()
	window := app.overlayHost.Window(gitQuestionOverlay)
	if window == nil {
		t.Fatalf("no question is open for %q", label)
	}
	painted := paintedDialog(t, app, gitQuestionOverlay)
	if !strings.Contains(painted, want) {
		t.Fatalf("the question does not say %q:\n%s", want, painted)
	}
	frame := window.Content.(*ui.ComponentWidget)
	for i := range ui.ConfirmButtonCount(frame) {
		button := frame.Host().Component(ui.ConfirmButtonID(i)).(*ui.Button)
		if button.Label() == label {
			ui.SetConfirmFocus(frame, i)
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			if app.overlayHost.IsOpen(gitQuestionOverlay) {
				t.Fatalf("%q left the question open", label)
			}
			return cmd
		}
	}
	t.Fatalf("the question has no answer %q", label)
	return nil
}

func openGitFormForTest(t *testing.T, app *App) *gitForm {
	t.Helper()
	window := app.overlayHost.Window(gitFormOverlay)
	if window == nil {
		t.Fatal("no form is open")
	}
	return window.Content.(*ui.WindowFrameWidget).Body().(*gitForm)
}

func gitFormText(t *testing.T, app *App) string {
	t.Helper()
	return paintedDialog(t, app, gitFormOverlay)
}

func fillGitForm(t *testing.T, app *App, values map[string]string) {
	t.Helper()
	form := openGitFormForTest(t, app)
	for id, value := range values {
		form.spec.model.Field(id).Value = ui.StringValue(value)
	}
	app.handleGitForm(actionGitFormSubmit)
}

func submitGitForm(t *testing.T, app *App, values map[string]string) {
	t.Helper()
	fillGitForm(t, app, values)
	if app.overlayHost.IsOpen(gitFormOverlay) {
		t.Fatalf("the form stays open:\n%s", gitFormText(t, app))
	}
}

// gitFormProblem submits values that the form refuses and returns what it says.
func gitFormProblem(t *testing.T, app *App, values map[string]string) string {
	t.Helper()
	fillGitForm(t, app, values)
	return gitFormText(t, app)
}

// A branch switch is one step. Only changes that the other branch would
// overwrite need a question, and they are back after the switch.
func TestGitSwitchAsksOnlyWhenChangesAreInTheWay(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "project")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("shared.txt", "one\ntwo\nthree\nfour\nfive\n")
	write("calm.txt", "calm\n")
	syncGit(t, root, "add", ".")
	syncGit(t, root, "commit", "-m", "files")
	syncGit(t, root, "switch", "-c", "topic")
	write("shared.txt", "ONE\ntwo\nthree\nfour\nfive\n")
	syncGit(t, root, "commit", "-am", "topic")
	syncGit(t, root, "switch", "main")

	app := gitSyncApp(t, root)
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	branch := func(name string) gitrepo.BranchSummary {
		t.Helper()
		for _, b := range app.git.panel.Snapshot().Branches {
			if b.Name == name {
				return b
			}
		}
		t.Fatalf("no branch %s", name)
		return gitrepo.BranchSummary{}
	}
	switchTo := func(name string) sourceControlResultMsg {
		t.Helper()
		app.startGitCheckout(branch(name))
		if app.overlayHost.Top() != nil {
			t.Fatal("the switch asks before it tries")
		}
		select {
		case msg := <-results:
			app.Update(msg)
			return msg.(sourceControlResultMsg)
		case <-time.After(8 * time.Second):
			t.Fatal("the switch did not end")
			return sourceControlResultMsg{}
		}
	}

	write("calm.txt", "calm, but changed\n")
	pumpGit(t, app, app.refreshSourceControl())
	if msg := switchTo("topic"); msg.err != nil || app.overlayHost.Top() != nil || gitGroupFixtureSnapshot(t, root).Branch != "topic" {
		t.Fatalf("changes that are not in the way: %v", msg.err)
	}
	if msg := switchTo("main"); msg.err != nil {
		t.Fatal(msg.err)
	}

	write("shared.txt", "one\ntwo\nthree\nfour\nFIVE\n")
	pumpGit(t, app, app.refreshSourceControl())
	if msg := switchTo("topic"); msg.err == nil || gitGroupFixtureSnapshot(t, root).Branch != "main" {
		t.Fatal("Git switched over the change")
	}
	cmd := answerGitQuestion(t, app, "shared.txt", "Set aside and switch")
	msg := cmd().(sourceControlResultMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	app.Update(msg)
	data, err := os.ReadFile(filepath.Join(root, "shared.txt"))
	if err != nil || string(data) != "ONE\ntwo\nthree\nfour\nFIVE\n" {
		t.Fatalf("after the switch the file is %q, %v", data, err)
	}
	if snapshot := app.git.panel.Snapshot(); snapshot.Branch != "topic" || len(snapshot.Changes) != 2 {
		t.Fatalf("the panel shows %s with %d changes", snapshot.Branch, len(snapshot.Changes))
	}
}

// Push to… names the commits that go out. It asks nothing when there are none.
func TestGitPushToNamesItsCommits(t *testing.T) {
	root := divergedClone(t, true)
	syncGit(t, root, "switch", "-c", "topic")
	syncGit(t, root, "push", "-u", "origin", "topic")
	app := gitSyncApp(t, root)
	review := func() {
		t.Helper()
		app.Update(app.readGitPushPreview("origin", "topic", false)())
	}
	review()
	if app.overlayHost.Top() != nil {
		t.Fatal("a push of nothing asks a question")
	}
	for _, message := range []string{"first of ten", "2", "3", "4", "5", "6", "7", "8", "9", "last of ten"} {
		syncGit(t, root, "commit", "--allow-empty", "-m", message)
	}
	pumpGit(t, app, app.refreshSourceControl())
	review()
	painted := paintedDialog(t, app, gitQuestionOverlay)
	for _, want := range []string{"Push 10 commits to origin/topic?", "last of ten", "and 3 more"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("the question does not say %q:\n%s", want, painted)
		}
	}
	msg := answerGitQuestion(t, app, "Push 10 commits", "Push")().(sourceControlResultMsg)
	if msg.err != nil || !msg.completed {
		t.Fatalf("the push gave %+v", msg)
	}
	if snapshot := gitGroupFixtureSnapshot(t, root); snapshot.Ahead != 0 {
		t.Fatalf("%d commits are still here", snapshot.Ahead)
	}
}

func TestGitStashNamesReadLikeWords(t *testing.T) {
	for subject, want := range map[string][2]string{
		"On main: Half of the parser":          {"Half of the parser", "main"},
		"WIP on feature/x: 1a2b3c4 Fix: dates": {"Changes after Fix: dates", "feature/x"},
		"something else":                       {"something else", ""},
	} {
		if label, from := gitStashName(subject); label != want[0] || from != want[1] {
			t.Errorf("%q reads %q, %q", subject, label, from)
		}
	}
}
