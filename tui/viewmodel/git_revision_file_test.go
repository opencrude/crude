package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/gitreview"
	"crude/tui/ui"
)

func invoiceBranches(t *testing.T) (string, gitrepo.BranchSummary) {
	t.Helper()
	root := gitGroupFixtureRepo(t, t.TempDir(), "billing")
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("invoice.txt", "Invoice settings\nCurrency: USD\nPayment due: 30 days\n")
	write("guide.txt", "Billing guide\n")
	syncGit(t, root, "add", ".")
	syncGit(t, root, "commit", "-m", "Set invoice terms")
	syncGit(t, root, "switch", "-c", "net-15")
	write("invoice.txt", "Invoice settings\nCurrency: USD\nPayment due: 15 days\n")
	syncGit(t, root, "mv", "guide.txt", "billing-guide.txt")
	syncGit(t, root, "commit", "-am", "Shorten payment terms")
	syncGit(t, root, "switch", "main")
	write("invoice.txt", "Private draft that must not appear in the comparison\n")
	for _, b := range gitGroupFixtureSnapshot(t, root).Branches {
		if b.Name == "net-15" {
			return root, b
		}
	}
	t.Fatal("missing comparison branch")
	return "", gitrepo.BranchSummary{}
}

func TestConnectedGitBranchFileReviewPinsBothTips(t *testing.T) {
	root, branch := invoiceBranches(t)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	runAppCommand(t, m, m.openGitPanel(gitpanel.ModeBranches))
	msg := m.compareGitBranches(m.git.panel.Snapshot(), branch)().(gitBranchComparisonMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m.applyGitBranchComparison(msg)
	item := findGitRefMenuItem(t, m, "invoice.txt")
	if item.FilePath != "invoice.txt" || findGitRefMenuItem(t, m, "billing-guide.txt").FilePath != "billing-guide.txt" {
		t.Error("revision menu lost the file identities or used the old name for a rename")
	}
	m.closeContextMenu()
	// A ref moves while its review is open. Do not silently use its new tip.
	syncGit(t, root, "branch", "-f", "net-15", "main")
	results := make(chan tea.Msg, 16)
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { results <- msg }))
	item.Action()
	select {
	case msg := <-results:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatal("file comparison did not arrive")
	}
	v := m.activeGitReview()
	if v == nil || v.screen.Source() != gitreview.SourceRevisions {
		t.Fatal("no historical review tab")
	}
	check := func() {
		t.Helper()
		files := v.screen.Document().Files()
		if len(files) != 1 || !files[0].Historical || !strings.Contains(string(files[0].Comparison.Before), "30 days") || !strings.Contains(string(files[0].Comparison.After), "15 days") || strings.Contains(string(files[0].Comparison.Before), "Private draft") {
			t.Fatalf("wrong versions in review: %+v", files)
		}
		if m.git.reviewFollowsPanel(v) {
			t.Fatal("branch comparison gained working-tree write access")
		}
	}
	check()
	cmd, _ := m.handleGitReviewScreenAction(ui.Action{ID: gitreview.ActionRefresh, Payload: v.screen})
	runAppCommand(t, m, cmd)
	check()
}

func TestGitHistoryComparesSelectedCommitWithAnotherRevision(t *testing.T) {
	root, branch := invoiceBranches(t)
	m := gitSyncApp(t, root)
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { results <- msg }))
	runAppCommand(t, m, openTestGitLog(t, m))
	base, ok := m.git.panel.SelectedCommit()
	if !ok {
		t.Fatal("History did not select a commit")
	}
	m.paintShellFrame()
	rows, _ := m.screenRectOf(gitpanel.HistoryID)
	m.Update(tea.MouseClickMsg{X: rows.X + 2, Y: rows.Y, Button: tea.MouseRight})
	item := findGitRefMenuItem(t, m, "Compare with revision…")
	m.closeContextMenu()
	item.Action()
	m.TextPrompt.Edit.SetValue(branch.Name)
	m.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	deliver := func() {
		t.Helper()
		select {
		case msg := <-results:
			_, cmd := m.Update(msg)
			runAppCommand(t, m, cmd)
		case <-time.After(5 * time.Second):
			t.Fatal("comparison did not open")
		}
	}
	deliver()
	item = findGitRefMenuItem(t, m, "invoice.txt")
	m.closeContextMenu()
	item.Action()
	deliver()
	v := m.activeGitReview()
	if v == nil || v.revisions == nil || v.revisions.Base != base.Hash || v.revisions.Target != branch.Tip || m.git.reviewFollowsPanel(v) {
		t.Fatal("the diff did not pin the two selected commits")
	}
	files := v.screen.Document().Files()
	if len(files) != 1 || !strings.Contains(string(files[0].Comparison.Before), "30 days") || !strings.Contains(string(files[0].Comparison.After), "15 days") {
		t.Fatal("the historical diff showed the wrong files")
	}
}

func TestGitStashPickerKeepsWindowAndSelectedFile(t *testing.T) {
	root, _ := invoiceBranches(t)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	runAppCommand(t, m, m.openGitPanel(gitpanel.ModeChanges))
	openRepoActionsForTest(t, m)
	m.closeContextMenu()
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: root, port: m.ws.(shellport.GitRepositories)}
	m.chooseGitStashFiles(target)
	window := m.overlayHost.Window(ui.OverlayContextMenu)
	if window == nil {
		t.Fatal("no file picker")
	}
	x, y := window.Position()
	w, h := window.Size()
	frame := window.Content.(*ui.ComponentWidget)
	for _, label := range []string{"[x]", "[ ]"} {
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		row, ok := ui.ContextMenuList(frame).Selected()
		item, _ := row.Payload.(ui.ContextMenuPayload).Item()
		if !ok || item.Mark != label || m.overlayHost.Window(ui.OverlayContextMenu) != window {
			t.Fatalf("toggle moved the selection or replaced the picker: %q", item.Mark)
		}
		nx, ny := window.Position()
		nw, nh := window.Size()
		if nx != x || ny != y || nw != w || nh != h {
			t.Fatal("toggle changed picker geometry")
		}
	}
}
