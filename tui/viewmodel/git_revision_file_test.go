package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/gitreview"
	"crude/tui/ui"
	"crude/workspace"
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

// TestGitDailyVisual drives the real Git controls in a dedicated capture terminal.
func TestGitDailyVisual(t *testing.T) {
	if os.Getenv("CRUDE_GIT_DAILY_VISUAL") != "1" {
		t.Skip("requires native tuishot")
	}
	root, branch := invoiceBranches(t)
	if err := os.WriteFile(filepath.Join(root, "invoice-export.csv"), []byte("example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	child := gitGroupFixtureRepo(t, root, "billing-web")
	gitGroupFixtureRepo(t, root, "receipts")
	app := gitSyncApp(t, root)
	wsOf(app).Logger = noopLogger{}
	db, err := workspace.OpenWorkspaceDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	wsOf(app).WorkspaceDB = db
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	openRepoActionsForTest(t, app)
	app.closeContextMenu()
	model := &gitDailyVisual{App: app, child: child, branch: branch}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	view := app.activeGitReview()
	if view == nil || view.revisions == nil || len(view.screen.Document().Files()) != 1 {
		t.Fatal("capture did not open the selected historical file")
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

type gitDailyVisual struct {
	captureShell
	child  string
	branch gitrepo.BranchSummary
	marked string
}

// TestGitReviewDecisionsVisual captures reviewed history edits and a lease push without executing either.
func TestGitReviewDecisionsVisual(t *testing.T) {
	if os.Getenv("CRUDE_GIT_DAILY_VISUAL") != "1" {
		t.Skip("requires native tuishot")
	}
	root := divergedClone(t, true)
	syncGit(t, root, "switch", "-c", "billing")
	syncGit(t, root, "commit", "--allow-empty", "-m", "Describe the billing change")
	syncGit(t, root, "push", "origin", "refs/remotes/origin/main:refs/heads/billing")
	syncGit(t, root, "fetch", "origin")
	app := gitSyncApp(t, root)
	wsOf(app).Logger = noopLogger{}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	runAppCommand(t, app, openTestGitLog(t, app))
	app.git.log.query.Message = "base"
	runAppCommand(t, app, app.refreshGitLog())
	commit, _ := app.git.panel.SelectedCommit()
	plan := app.openGitRebasePlan(commit)().(gitRebasePlanMsg)
	if plan.err != nil || len(plan.plan.Rows) != 2 {
		t.Fatal("could not load both commits", plan.err)
	}
	steps := gitRebaseSteps(plan.plan.Rows)
	steps[1].Action = gitrepo.RebaseFixup
	runAppCommand(t, app, app.readGitRebasePlan(plan, steps))
	if app.LastContextMenu == nil || app.LastContextMenu.Title != "Review rebase plan" {
		t.Fatal("review did not open")
	}
	model := &gitDailyVisual{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if app.TextPrompt == nil || app.TextPrompt.Title != "Replace origin/billing" || gitGroupFixtureSnapshot(t, root).Head != plan.selection.Head {
		t.Fatal("the typed confirmation did not open or the history changed")
	}
}

func (*gitDailyVisual) Init() tea.Cmd { return tickCmd() }
func (m *gitDailyVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			for _, c := range m.App.git.panel.Snapshot().Changes {
				if c.Path == "invoice-export.csv" {
					if it, ok := m.App.gitIgnoreItem(c); ok {
						it.Action()
						break
					}
				}
			}
			return m, nil
		case tea.KeyF3:
			target := gitRefTarget{owner: m.App.workspaces.switchGen.Load(), repositoryGen: m.App.git.repositoryGen, root: m.App.git.panel.Snapshot().RepositoryRoot, port: m.App.ws.(shellport.GitRepositories)}
			m.App.chooseGitStashFiles(target)
			return m, nil
		case tea.KeyF4:
			return m, m.App.openGitRepositoryActions(m.child)
		case tea.KeyF6:
			m.App.closeContextMenu()
			return m, m.App.readGitPushMode("origin", "billing", false, true)
		case tea.KeyF8:
			return m, m.App.compareGitBranches(m.App.git.panel.Snapshot(), m.branch)
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		mark := ""
		switch {
		case m.App.LastContextMenu != nil && m.App.LastContextMenu.Title == "Review force-with-lease":
			mark = "lease"
		case m.App.LastContextMenu != nil && m.App.LastContextMenu.Title == "Review rebase plan":
			mark = "plan"
		case m.child != "" && m.marked == "":
			mark = "repositories"
		}
		if mark != "" && mark != m.marked {
			m.marked = mark
			return m, tea.Batch(cmd, func() tea.Msg { return os.WriteFile(path, []byte(mark+"\n"), 0600) })
		}
	}
	return m, cmd
}
