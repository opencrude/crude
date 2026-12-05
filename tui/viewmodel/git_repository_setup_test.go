package viewmodel

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestGitRepositorySetupFromEmptyWorkspace(t *testing.T) {
	root := t.TempDir()
	src := gitGroupFixtureRepo(t, t.TempDir(), "source")
	syncGit(t, src, "commit", "--allow-empty", "-m", "next")
	app := gitSyncApp(t, root)
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("%s is unavailable", label)
		}
		app.closeContextMenu()
		item.Action()
	}
	submit := func(value string) {
		t.Helper()
		if app.TextPrompt == nil {
			t.Fatal("missing input")
		}
		app.TextPrompt.Edit.SetValue(value)
		app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
		if app.TextPrompt != nil {
			t.Fatal(app.TextPrompt.Error)
		}
	}
	settle := func() gitSetupResultMsg {
		t.Helper()
		select {
		case msg := <-results:
			result, ok := msg.(gitSetupResultMsg)
			if !ok {
				t.Fatalf("unexpected result %T", msg)
			}
			_, next := app.Update(msg)
			pumpGit(t, app, next)
			return result
		case <-time.After(10 * time.Second):
			t.Fatal("no repository setup result")
			return gitSetupResultMsg{}
		}
	}

	local := filepath.Join(root, "local.txt")
	if err := os.WriteFile(local, []byte("existing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	openRepoActionsForTest(t, app)
	choose("Create Git repository…")
	choose("Create Git repository")
	if msg := settle(); msg.result.err != nil || app.git.panel.Snapshot().RepositoryRoot != root {
		t.Fatalf("did not open initialized workspace: %+v", msg)
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "existing\n" {
		t.Fatalf("Init changed an existing file: %q, %v", got, err)
	}
	openRepoActionsForTest(t, app)
	choose("Clone repository…")
	choose("Source…")
	submit(src)
	choose("Destination…")
	submit("copy")
	choose("History depth…")
	submit("1")
	choose("Clone repository")
	if msg := settle(); msg.result.err != nil {
		t.Fatal(msg.result.err)
	}
	if got := app.git.panel.Snapshot(); got.RepositoryRoot != filepath.Join(root, "copy") || !got.Shallow || got.Head != gitGroupFixtureSnapshot(t, src).Head {
		t.Fatalf("Clone did not open the shallow checkout: %+v", got)
	}
}
