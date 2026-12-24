package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/gitreview"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func gitDockSnapshot(root string, changes ...gitrepo.Change) gitrepo.Snapshot {
	for index := range changes {
		changes[index].AbsolutePath = filepath.Join(root, filepath.FromSlash(changes[index].Path))
	}
	return gitrepo.Snapshot{RepositoryRoot: root, Branch: "main", Changes: changes}
}

// Git lives in the bottom dock: the rail has no Git destination, the footer
// owns the toggle, and opening it lands keyboard focus on the change list.
func TestGitIsADockDestinationNotARailView(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 140, 44
	for _, view := range app.activity.toolLayout.Rail {
		if view == "git" {
			t.Fatal("Git still has a rail destination")
		}
	}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), gitrepo.Change{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}))
	app.toggleGitPanel()
	if !app.gitPanelOpen() || app.terminals.dock.ActivePanel() != termdock.PanelGit {
		t.Fatal("Git panel did not open in the dock")
	}
	app.paintShellFrame()
	if focused := app.rootHost.Focused(); focused != gitpanel.ListID {
		t.Fatalf("focus=%s want the change list", focused)
	}
	plain := bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"Changes 1", "a.go", "Commit"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("dock missing %q:\n%s", want, plain)
		}
	}
	segments := app.footerStatusSegments()
	found := false
	for _, segment := range segments {
		if segment.Action == "git" {
			found = segment.Active
		}
	}
	if !found {
		t.Fatal("footer Git pill is not marked active while the panel is open")
	}
	app.toggleGitPanel()
	if app.gitPanelOpen() {
		t.Fatal("a second toggle with focus inside must hide the panel")
	}
}

// The Explorer context menu offers the changes under a folder or file, and
// View Changes opens the review scoped to exactly that path.
func TestExplorerContextMenuViewsChangesForAPath(t *testing.T) {
	app := newFullTestApp(t)
	root := t.TempDir()
	wsOf(app).RootPath = root
	app.ws = struct{ shellport.Workspace }{app.ws}
	app.git.panel.SetSnapshot(gitDockSnapshot(root,
		gitrepo.Change{Path: "src/a.go", Area: gitrepo.AreaWorking, Code: "M"},
		gitrepo.Change{Path: "src/b.go", Area: gitrepo.AreaStaged, Code: "A"},
		gitrepo.Change{Path: "notes/c.md", Area: gitrepo.AreaWorking, Code: "M"},
	))
	section, ok := app.explorerGitSection(filepath.Join(root, "src"), true)
	if !ok || section.SectionLabel != "Git" {
		t.Fatal("folder has no Git section")
	}
	var view ui.ContextMenuItem
	labels := []string{}
	for _, item := range section.Items {
		labels = append(labels, item.Label+"|"+item.Detail)
		if item.Label == "Show changes" {
			view = item
		}
	}
	if view.Disabled || view.Detail != "2 files" {
		t.Fatalf("folder menu=%v", labels)
	}
	view.Action()
	if view := app.activeGitReview(); view == nil || view.screen.Scope() != "src" {
		t.Fatal("View Changes did not open the review scoped to src")
	}
	clean, ok := app.explorerGitSection(filepath.Join(root, "unchanged.go"), false)
	if !ok || !clean.Items[0].Disabled || clean.Items[0].Detail != "no changes" {
		t.Fatalf("clean file menu=%+v", clean.Items[0])
	}
	if _, ok := app.explorerGitSection(filepath.Join(filepath.Dir(root), "outside"), false); ok {
		t.Fatal("a path outside the repository offered Git actions")
	}
}

// Staging reads disk: a file with unsaved editor bytes is refused rather than
// staging something the user is not looking at.
func TestGitStageRefusesUnsavedEditorBytes(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paths := openEditorTabs(t, app, "dirty.go")
	app.EditorState.Editor.ReplaceDocument("package dirty // unsaved\n")
	change := gitrepo.Change{Path: "dirty.go", AbsolutePath: paths[0], Area: gitrepo.AreaWorking, Code: "M"}
	if cmd := app.stageGitChanges([]gitrepo.Change{change}); cmd != nil {
		t.Fatal("staging a dirty buffer started a mutation")
	}
	intent := gitdiff.FileIntent{Op: gitdiff.OpStage, Change: change, Comparison: gitrepo.Comparison{Path: "dirty.go", Fingerprint: "fp"}}
	if cmd := app.handleGitFileIntent(intent); cmd != nil {
		t.Fatal("staging a dirty buffer from the review started a mutation")
	}
}

// The prepared change set flows to the panel and to an open review, and a
// reveal requested before preparation lands once the file exists.
func TestPreparedChangesReachPanelAndReview(t *testing.T) {
	app := newFullTestApp(t)
	change := gitrepo.Change{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), change))
	app.openGitFileReview(change)
	view := app.activeGitReview()
	if view == nil || view.reveal == "" {
		t.Fatal("reveal was consumed before the file was prepared")
	}
	listed := app.git.panel.Snapshot().Changes[0]
	files := gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: listed, Comparison: gitrepo.Comparison{Path: "a.go", Before: []byte("a\n"), After: []byte("b\n"), BeforePresent: true, AfterPresent: true}}})
	publishPreparedGitChanges(t, app, files)
	if list := app.git.panel.PreparedList(); len(list) != 1 || list[0].Pending() || view.screen.Source() != gitreview.SourceChanges {
		t.Fatal("prepared set did not reach the panel")
	}
	if total, _, _ := view.screen.Document().Stats(); total != 1 || view.reveal != "" {
		t.Fatalf("review files=%d pending reveal=%q", total, view.reveal)
	}
	stale := gitChangesLoadedMsg{workspace: app.workspaces.switchGen.Load(), generation: app.git.changes.generation + 7, root: app.git.changes.root}
	app.applyGitChangesLoaded(stale)
	if list := app.git.panel.PreparedList(); len(list) != 1 || list[0].Pending() {
		t.Fatal("a stale preparation replaced the current one")
	}
}

// Opening the review on a short terminal hides the dock instead of leaving a
// few unreadable rows; a tall terminal keeps both visible.
func TestGitReviewMakesRoomOnShortTerminals(t *testing.T) {
	for _, test := range []struct {
		height   int
		keepDock bool
	}{{30, false}, {60, true}} {
		app := newFullTestApp(t)
		app.width, app.height = 120, test.height
		app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), gitrepo.Change{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}))
		app.toggleGitPanel()
		app.openGitReview("", "")
		if app.gitPanelOpen() != test.keepDock {
			t.Fatalf("height=%d dock open=%v want %v", test.height, app.gitPanelOpen(), test.keepDock)
		}
	}
}

// Ctrl+F in a review opens the shared Find window over it, and Esc gives the
// keys back.
func TestGitReviewKeysReachTheReviewThroughTheShell(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 140, 44
	change := gitrepo.Change{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), change))
	app.openGitReview("", "")
	review := app.activeGitReview().screen
	review.ShowChanges(gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: change, Comparison: gitrepo.Comparison{Path: "a.go", Before: []byte("a\n"), After: []byte("b\n"), BeforePresent: true, AfterPresent: true, Fingerprint: "fp"}}}), "main")
	app.paintShellFrame()
	if app.rootHost.Focused() != review.DocumentID() {
		t.Fatalf("review focus=%s", app.rootHost.Focused())
	}
	app.Update(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	app.paintShellFrame()
	if app.find.target != ui.FindTarget(review) || app.windowManager.Window(string(ui.OverlayFindReplace)) == nil {
		t.Fatalf("Ctrl+F searches %T", app.find.target)
	}
	typeText(app, "b")
	if review.FindQuery().Text != "b" {
		t.Fatalf("the review searches %q", review.FindQuery().Text)
	}
	pressKey(app, tea.KeyEsc, "", 0)
	if app.find.target != nil || app.rootHost.Focused() != review.DocumentID() {
		t.Fatalf("Esc left the search open or the focus on %q", app.rootHost.Focused())
	}
}

// Every file, folder, commit and the all-changes review is its own tab, so
// several reviews stay open together and reopening activates the existing tab.
func TestGitReviewsAreIndependentTabs(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 50
	a := gitrepo.Change{Path: "src/a.go", Area: gitrepo.AreaWorking, Code: "M"}
	b := gitrepo.Change{Path: "src/b.go", Area: gitrepo.AreaWorking, Code: "M"}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), a, b))
	app.openGitFileReview(a)
	first := app.activeGitReview()
	app.openGitFileReview(b)
	second := app.activeGitReview()
	app.openGitReview("", "")
	all := app.activeGitReview()
	app.openGitCommitReview(gitrepo.CommitSummary{Hash: strings.Repeat("a", 40), ShortHash: "aaaaaaa"})
	commit := app.activeGitReview()
	if len(app.git.reviews) != 4 || first == second || second == all || all == commit {
		t.Fatalf("reviews=%d: each review must be its own tab", len(app.git.reviews))
	}
	if first.screen.DocumentID() == second.screen.DocumentID() {
		t.Fatal("two review tabs share a document identity")
	}
	app.openGitFileReview(a)
	if app.activeGitReview() != first || len(app.git.reviews) != 4 {
		t.Fatal("reopening a file review created a duplicate tab")
	}
	listed := app.git.panel.Snapshot().Changes
	files := gitdiff.PrepareChanges([]gitrepo.ChangeComparison{
		{Change: listed[0], Comparison: gitrepo.Comparison{Path: "src/a.go", Before: []byte("x\n"), After: []byte("y\n"), BeforePresent: true, AfterPresent: true}},
		{Change: listed[1], Comparison: gitrepo.Comparison{Path: "src/b.go", Before: []byte("x\n"), After: []byte("z\n"), BeforePresent: true, AfterPresent: true}},
	})
	publishPreparedGitChanges(t, app, files)
	for name, view := range map[string]*gitReviewView{"a": first, "b": second, "all": all} {
		want := 1
		if name == "all" {
			want = 2
		}
		if total, _, _ := view.screen.Document().Stats(); total != want {
			t.Fatalf("%s tab shows %d files, want %d", name, total, want)
		}
	}
	if commit.screen.Source() != gitreview.SourceCommit {
		t.Fatal("prepared working changes replaced a commit tab")
	}
	app.closeGitReview(second.tab)
	if _, open := app.git.reviews[second.tab]; open {
		t.Fatal("closed review kept its screen")
	}
}

// Streamed draft text and the final message apply only to the current run;
// a stopped or superseded run cannot overwrite a newer draft.
func TestCommitMessageWriterIgnoresStaleRuns(t *testing.T) {
	app := newFullTestApp(t)
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), gitrepo.Change{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}))
	app.git.commitWriteSequence = 2
	app.git.panel.BeginWriting()
	_, _ = app.Update(gitCommitDeltaMsg{sequence: 1, text: "stale"})
	_, _ = app.Update(gitCommitDeltaMsg{sequence: 2, text: "Fix "})
	_, _ = app.Update(gitCommitWrittenMsg{sequence: 1, message: "stale"})
	if !app.git.panel.Writing() || app.git.panel.Message() != "Fix " {
		t.Fatalf("stale run touched the draft: %q", app.git.panel.Message())
	}
	app.applyCommitMessageWritten(gitCommitWrittenMsg{sequence: 2, message: "Fix parser"})
	if app.git.panel.Writing() || app.git.panel.Message() != "Fix parser" {
		t.Fatalf("final message=%q", app.git.panel.Message())
	}
}
