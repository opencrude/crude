package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

func TestConnectedExplainCommitAndPull(t *testing.T) {
	root := newGitRepoFixture(t)
	base := visualGitRead(t, root, "rev-parse", "HEAD")
	gitJourneyCommit(t, root, "First change", "guide.txt=FIRST_ADDITION")
	gitJourneyCommit(t, root, "Second change", "note.txt=SECOND_ADDITION")
	server := providersim.New(t, providersim.WithModelCatalog(providersim.Chat, providersim.Model{ID: "test-model"}))
	calls := make(chan string, 4)
	server.Respond(func(r providersim.Request) providersim.Turn {
		calls <- string(r.Raw)
		return simulatedAnswer("Explained the change.")
	})
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	j := &gitJourney{t: t, root: root, app: one.app, shell: one}
	j.app.Update(tea.WindowSizeMsg{Width: 150, Height: 38})
	j.target()
	first := j.history("initial")
	menuItem(t, j.app.gitCommitMenu(first), "Explain commit…").Action()
	j.answer("Ask Errand about", "Explain")
	j.shows("Explained the change.")
	select {
	case content := <-calls:
		if !strings.Contains(content, "New file tracked.txt") || !strings.Contains(content, "+one") || strings.Contains(content, "SECOND_ADDITION") {
			t.Fatal("root must compare against an empty file, not the current checkout")
		}
	case <-time.After(time.Second):
		t.Fatal("missing root request")
	}
	rowJourneyKey(t, j.app, tea.KeyEscape)
	c := j.history("Second change")
	menuItem(t, j.app.gitCommitMenu(c), "Explain commit…").Action()
	j.answer("Ask Errand about", "Cancel")
	if len(calls) != 0 {
		t.Fatal("sent code before consent")
	}
	for _, pull := range []bool{false, true} {
		if pull {
			j.run(j.app.showGitPull(gitrepo.Pull{Base: base, Tip: c.Hash, Commits: 2}))
			j.step()
			menuItem(t, j.app.gitPullMenu(gitLogOwner{}, nil, time.Now()), "Explain this pull…").Action()
		} else {
			menuItem(t, j.app.gitCommitMenu(c), "Explain commit…").Action()
		}
		j.answer("Ask Errand about", "Explain")
		j.shows("Explained the change.")
		select {
		case content := <-calls:
			if !strings.Contains(content, "SECOND_ADDITION") || strings.Contains(content, "FIRST_ADDITION") != pull {
				t.Fatalf("wrong evidence: pull=%v", pull)
			}
		case <-time.After(time.Second):
			t.Fatal("no model call")
		}
		rowJourneyKey(t, j.app, tea.KeyEscape)
		if j.app.git.help != nil {
			t.Fatal("request survived close")
		}
	}
	if j.git("status", "--porcelain") != "" {
		t.Fatal("read changed the worktree")
	}
}

func TestConnectedReviewConflictSuggestion(t *testing.T) {
	root := conflictingClones(t)
	server := providersim.New(t, providersim.WithModelCatalog(providersim.Chat, providersim.Model{ID: "test-model"}))
	calls := make(chan string, 2)
	server.Respond(func(r providersim.Request) providersim.Turn {
		calls <- string(r.Raw)
		return simulatedAnswer(`["incoming"]`)
	})
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	j := &gitJourney{t: t, root: root, app: one.app, shell: one}
	j.app.Update(tea.WindowSizeMsg{Width: 142, Height: 36})
	j.target()
	cmd, _ := j.app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPull})
	j.run(cmd)
	j.until("merge conflict", func() bool {
		if j.app.git.merge == nil {
			return false
		}
		_, ok := j.app.git.merge.resolver.File()
		return ok
	})
	read := func() string {
		data, err := os.ReadFile(filepath.Join(root, "app.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read()
	j.shows("Suggest choices")
	rowJourneyKey(t, j.app, 's')
	j.shows("Ask Errand about the conflicts in app.txt?", "Cancel")
	if len(calls) != 0 {
		t.Fatal("sent conflict text before confirmation")
	}
	// The underlying resolver also has a Suggest button. Move from the safe
	// default to the confirmation's action with the keyboard.
	rowJourneyKey(t, j.app, tea.KeyLeft)
	rowJourneyKey(t, j.app, tea.KeyEnter)
	j.until("review the suggested change", func() bool {
		choices := j.app.git.merge.resolver.Choices()
		return len(choices) == 1 && choices[0] == gitrepo.ChooseIncoming
	})
	if read() != before || !strings.Contains(j.git("status", "--porcelain"), "UU app.txt") {
		t.Fatal("suggestion wrote the file or index")
	}
	if len(calls) != 1 || !strings.Contains(<-calls, "value = 2") {
		t.Fatal("wrong model evidence")
	}
}
