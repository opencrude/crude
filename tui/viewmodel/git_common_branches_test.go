package viewmodel

import (
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestGitCommonBranchesOpensWorktreeReviewBeforeSwitch(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	for _, repo := range []string{a, b} {
		syncGit(t, repo, "branch", "shared")
	}
	syncGit(t, a, "branch", "alpha-only")
	syncGit(t, b, "pack-refs", "--all", "--prune")
	app := gitSyncApp(t, root)
	messages := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	receive := func() tea.Msg {
		t.Helper()
		select {
		case msg := <-messages:
			return msg
		case <-time.After(5 * time.Second):
			t.Fatal("no Git response")
			return nil
		}
	}
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("%s unavailable", label)
		}
		app.closeContextMenu()
		item.Action()
	}
	openRepoActionsForTest(t, app)
	app.closeContextMenu()
	app.openBranchSwitcher()
	choose("Common branches…")
	msg := receive().(gitCommonBranchesMsg)
	if msg.err != nil || !slices.Equal(msg.names, []string{"main", "shared"}) {
		t.Fatalf("common branches %v: %v", msg.names, msg.err)
	}
	app.Update(msg)
	choose("shared")
	plan := receive().(gitGroupPlanMsg)
	if len(plan.rows) != 2 {
		t.Fatalf("review has %d worktrees", len(plan.rows))
	}
	app.Update(plan)
	findGitRefMenuItem(t, app, "Check out selected repositories…")
	for _, repo := range []string{a, b} {
		if got := gitGroupFixtureSnapshot(t, repo).Branch; got != "main" {
			t.Fatalf("switched %s before confirmation", repo)
		}
	}
}
