package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func TestGitRefMenuJourney(t *testing.T) {
	root := t.TempDir()
	syncGit(t, root, "init", "-b", "main")
	syncGit(t, root, "config", "user.name", "T")
	syncGit(t, root, "config", "user.email", "t@example.test")
	path := filepath.Join(root, "file.txt")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base\n")
	syncGit(t, root, "add", "file.txt")
	syncGit(t, root, "commit", "-m", "base")
	app := gitSyncApp(t, root)
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	receive := func() tea.Msg {
		t.Helper()
		select {
		case msg := <-results:
			return msg
		case <-time.After(5 * time.Second):
			t.Fatal("No Git result arrived")
			return nil
		}
	}
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("%q is not selectable", label)
		}
		app.closeContextMenu()
		item.Action()
	}
	open := func(label string, list bool) {
		t.Helper()
		openRepoActionsForTest(t, app)

		choose(label)
		if list {
			msg, ok := receive().(gitRefListMsg)
			if !ok || msg.err != nil {
				t.Fatalf("Git list failed: %+v", msg)
			}
			app.Update(msg)
		}
	}
	settle := func() {
		t.Helper()
		msg, ok := receive().(sourceControlResultMsg)
		if !ok || msg.err != nil || !msg.completed {
			t.Fatalf("Git mutation did not complete successfully: %+v", msg)
		}
		app.Update(msg)
	}
	submit := func(value string) {
		t.Helper()
		if app.TextPrompt == nil {
			t.Fatal("Git text prompt did not open")
		}
		app.TextPrompt.Edit.SetValue(value)
		app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
		if app.TextPrompt != nil {
			t.Fatalf("Git prompt did not close: %s", app.TextPrompt.Error)
		}
		settle()
	}

	create := func(values map[string]string) {
		t.Helper()
		submitGitForm(t, app, values)
		settle()
	}
	read := func() {
		t.Helper()
		msg, ok := receive().(gitReadMsg)
		if !ok || msg.err != nil {
			t.Fatalf("Git did not read the branch: %+v", msg)
		}
		app.Update(msg)
	}

	open("Manage branches…", false)
	choose("New branch…")
	if text := gitFormText(t, app); !strings.Contains(text, "main") || !strings.Contains(text, "Switch to it") {
		t.Fatalf("The form does not say where the branch starts:\n%s", text)
	}
	create(map[string]string{"name": "topic"})
	if branch := app.git.panel.Snapshot().Branch; branch != "topic" {
		t.Fatalf("The new branch is not the current one: %q", branch)
	}
	open("Manage branches…", false)
	choose("main")
	choose("Switch to this branch")
	settle()
	open("Manage branches…", false)
	choose("topic")
	choose("Rename branch…")
	submit("renamed")
	open("Manage branches…", false)
	choose("renamed")
	choose("Delete branch…")
	read()
	// The question starts on Cancel: Enter alone deletes nothing.
	app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(app.git.panel.Snapshot().Branches) != 2 || app.overlayHost.IsOpen(gitQuestionOverlay) {
		t.Fatal("Enter on a new question did not cancel it")
	}
	open("Manage branches…", false)
	choose("renamed")
	choose("Delete branch…")
	read()
	answerGitQuestion(t, app, "Delete the branch renamed?", "Delete branch")
	settle()
	if branches := app.git.panel.Snapshot().Branches; len(branches) != 1 || branches[0].Name != "main" || !branches[0].Current {
		t.Fatalf("Unexpected branches after create, rename and delete: %+v", branches)
	}

	open("Manage local tags…", true)
	choose("New tag…")
	create(map[string]string{"name": "v1"})
	open("Manage local tags…", true)
	choose("v1")
	choose("Delete tag…")
	answerGitQuestion(t, app, "Delete the tag v1 here?", "Delete tag")
	settle()
	open("Manage local tags…", true)
	if item := findGitRefMenuItem(t, app, "No tags"); !item.Disabled {
		t.Fatal("Empty tag list contains a selectable placeholder")
	}
	app.closeContextMenu()

	write("stash me\n")
	open("Manage stashes…", true)
	choose("Stash tracked changes…")
	submit("Test stash")
	open("Manage stashes…", true)
	choose("Test stash")
	choose("Apply and keep stash")
	settle()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "stash me\n" {
		t.Fatalf("Apply did not restore the stashed change: %q, %v", data, err)
	}
	open("Manage stashes…", true)
	choose("Test stash")
	choose("Delete stash…")
	answerGitQuestion(t, app, "Test stash", "Delete stash")
	settle()
	open("Manage stashes…", true)
	findGitRefMenuItem(t, app, "No stashes")
}

func TestGitRefMenuRejectsStalePromptAndList(t *testing.T) {
	app := newFullTestApp(t)
	root := t.TempDir()
	app.git.panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: root, Head: "abcdef"})
	target := gitRefTarget{owner: app.workspaces.switchGen.Load(), repositoryGen: app.git.repositoryGen, root: root}
	moved := filepath.Join(root, "another")
	app.openGitRefBranches(target)
	item := findGitRefMenuItem(t, app, "New branch…")
	app.closeContextMenu()
	item.Action()
	app.git.panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: moved})
	problem := gitFormProblem(t, app, map[string]string{"name": "topic"})
	if !strings.Contains(problem, "The repository changed") || app.git.readsInFlight != 0 {
		t.Fatalf("A form for a different repository admitted a Git mutation:\n%s", problem)
	}
	app.overlayHost.Close(gitFormOverlay)
	app.applyGitRefList(gitRefListMsg{target: target, kind: gitTagList})
	if app.LastContextMenu != nil {
		t.Fatal("A list from a different repository opened")
	}
	app.git.panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: root})
	app.workspaces.switchGen.Add(1)
	app.applyGitRefList(gitRefListMsg{target: target, kind: gitTagList})
	if app.LastContextMenu != nil {
		t.Fatal("A list from a previous workspace opened")
	}
}

func findGitRefMenuItem(t *testing.T, app *App, label string) ui.ContextMenuItem {
	t.Helper()
	var find func(*ui.ContextMenuState) (ui.ContextMenuItem, bool)
	find = func(menu *ui.ContextMenuState) (ui.ContextMenuItem, bool) {
		if menu == nil {
			return ui.ContextMenuItem{}, false
		}
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				if item.Label == label {
					return item, true
				}
				if child, ok := find(item.Submenu); ok {
					return child, true
				}
			}
		}
		return ui.ContextMenuItem{}, false
	}
	if item, ok := find(app.LastContextMenu); ok {
		return item
	}
	t.Fatalf("Git menu item %q is missing from %+v", label, app.LastContextMenu)
	return ui.ContextMenuItem{}
}
