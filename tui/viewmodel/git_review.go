package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitreview"
	"crude/tui/ui"
	"crude/tui/window"
)

// gitReviewView owns a review screen and its repository. Working tabs share
// comparisons with the panel only while it shows their repository.
type gitReviewView struct {
	tab           window.TabID
	returnTab     window.TabID
	screen        *gitreview.Screen
	commit        string // full hash for commit tabs; "" for working changes
	revisions     *gitrepo.RevisionFile
	revisionNames string
	canExtract    bool                  // one commit, never a range or a project file
	reading       bool                  // project browser, not a comparison
	commitFile    gitrepo.CommitSummary // of a tab with one file of a commit
	reveal        string                // change key to reveal once its diff is prepared
	root, scope   string
	service       shellport.GitService
	// evidenceSequence identifies this tab's latest independent read.
	evidenceSequence uint64
}

type gitReviewLoadedMsg struct {
	workspace, sequence, widthGen uint64
	tab                           window.TabID // zero for Explorer path resolution
	root, scope, branch           string
	service                       shellport.GitService
	revealFile                    bool
	files                         []gitdiff.File
	err                           error
	expectedRoot                  string
	write                         func()
}

// gitReviewResource names a tab's identity: reopening the same scope or
// commit activates the existing tab instead of creating a duplicate.
func gitReviewResource(scope, commit string) window.Resource {
	if commit != "" {
		return window.Resource{Kind: window.ResourceGitReview, ID: "commit:" + commit}
	}
	return window.Resource{Kind: window.ResourceGitReview, ID: "changes:" + scope}
}

func (m *App) activeGitReview() *gitReviewView {
	if m.Win == nil {
		return nil
	}
	if tab := m.Win.ActiveTab(); tab != nil && tab.Resource.Kind == window.ResourceGitReview {
		return m.git.reviews[tab.ID]
	}
	return nil
}

func (m *App) isGitReviewActive() bool { return m.activeGitReview() != nil }

// gitReviewForScreen maps an action's screen back to its live tab.
func (m *App) gitReviewForScreen(screen *gitreview.Screen) *gitReviewView {
	for _, view := range m.git.reviews {
		if view.screen == screen && m.Win.IndexOf(view.tab) >= 0 {
			return view
		}
	}
	return nil
}

// openGitReviewTab activates (or creates) the tab for a resource and its screen.
func (m *App) openGitReviewTab(resource window.Resource, title string) *gitReviewView {
	returnTab := window.TabID(0)
	if active := m.Win.ActiveTab(); active != nil && active.Resource.Kind != window.ResourceGitReview {
		returnTab = active.ID
	}
	tab := m.Win.OpenResource(resource, title, true)
	if m.git.reviews == nil {
		m.git.reviews = make(map[window.TabID]*gitReviewView)
	}
	view := m.git.reviews[tab.ID]
	if view == nil {
		screen := gitreview.NewWithID(m.Theme, ui.ComponentID(fmt.Sprintf("%s/%d", gitreview.ScreenPrefix, tab.ID)))
		screen.SetFocusHandler(m.rootHost.Focus, m.rootHost.Focused)
		screen.Document().SetBandPictures(&m.images.pictures)
		if m.git.presentation != "" {
			screen.SetPresentation(m.git.presentation)
		}
		screen.SetWhole(!m.git.changesOnly)
		view = &gitReviewView{tab: tab.ID, returnTab: returnTab, screen: screen}
		m.git.reviews[tab.ID] = view
	} else if returnTab != 0 {
		view.returnTab = returnTab
	}
	return view
}

// activateGitReviewTab focuses the review document, making room on short
// terminals where the dock would leave only a few readable rows.
func (m *App) activateGitReviewTab(view *gitReviewView) {
	m.FocusStack.Clear()
	switch {
	case m.phoneChrome():
		// A phone shows one screen: the review takes it, and Changes in
		// the tab bar goes back to the open panel.
		m.showPhoneMain()
	case m.gitPanelOpen() && m.reviewRowsBesideDock() < gitReviewMinRows:
		// The review is what was asked for; the pill brings the dock back.
		m.hideWorkspacePanel()
	}
	m.setTermDockFocused(false)
	m.setSessionDeckFocused(false)
	m.handleTabSwitch()
	if m.rootHost != nil {
		m.rootHost.Focus(view.screen.DocumentID())
	}
}

// gitReviewMinRows is the shortest review body worth reading beside the dock.
const gitReviewMinRows = 14

// reviewRowsBesideDock estimates the main-area rows left while the dock is open.
func (m *App) reviewRowsBesideDock() int {
	return m.height - m.shellTopRow() - m.chromeBottomRows() - m.terminals.dockHeight
}

// openGitReview opens the working-change review for scope ("" = every
// change, a folder, or one file) in its own tab, revealing a change key.
func (m *App) openGitReview(scope, reveal string) tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	m.ws.EnsureGit()
	return m.openGitReviewAt(m.gitPanelService(), m.git.panel.Snapshot().RepositoryRoot, scope, reveal, false, false)
}

func (m *App) openGitReviewAt(service shellport.GitService, root, scope, reveal string, revealFile, exact bool) tea.Cmd {
	scope = strings.Trim(scope, "/")
	title := gitreview.ScopeTitle(scope)
	if root != "" && root != m.ws.RootPath() {
		label, ok := gitPathScope(m.ws.RootPath(), root)
		if !ok {
			label = filepath.Base(root)
		}
		title += " · " + label
	}
	resource := gitReviewResource(scope, "")
	// The path separator cannot be confused with the end of the repository field.
	resource.ID = fmt.Sprintf("changes:%d:%s:%s", len(root), root, scope)
	view := m.openGitReviewTab(resource, title)
	view.root, view.scope, view.service = root, scope, service
	view.screen.SetScope(scope)
	view.reveal = reveal
	m.activateGitReviewTab(view)
	if exact && (m.git.panel == nil || root != m.git.panel.Snapshot().RepositoryRoot) {
		m.showGitReviewChanges(view, nil, "")
		return m.loadGitWorkingReview(view, revealFile)
	}
	// The panel's repository: the changes loader fills this review with the
	// files in view first, like the panel itself.
	return m.loadGitPanelReview(view)
}

func (m *App) loadGitPanelReview(view *gitReviewView) tea.Cmd {
	var files []gitdiff.File
	branch := ""
	if m.git.panel != nil {
		// A copy: the changes loader updates its list in place.
		files = slices.Clone(m.git.panel.PreparedList())
		branch = m.git.panel.Snapshot().Branch
	}
	m.showGitReviewChanges(view, files, branch)
	if m.git.panel != nil {
		// Before the first publication the list is still being read.
		view.screen.SetLoading(len(files) == 0 && len(m.git.panel.Snapshot().Changes) > 0)
		if err := m.git.panel.PreparationError(); err != "" {
			view.screen.SetError(errors.New(err))
		}
	}
	m.git.changes.dirty = true
	return m.refreshSourceControl()
}

func (m *App) loadGitWorkingReview(view *gitReviewView, revealFile bool) tea.Cmd {
	if view.service == nil {
		view.screen.SetError(errors.New("Git repository is unavailable"))
		return nil
	}
	if m.git.evidenceCancel == nil {
		m.git.evidenceCancel = make(map[window.TabID]context.CancelFunc)
	}
	if cancel := m.git.evidenceCancel[view.tab]; cancel != nil {
		cancel()
	}
	ctx, cancel := m.git.sourceControlContext()
	m.git.evidenceCancel[view.tab] = cancel
	view.screen.SetLoading(true)
	m.git.evidenceSequence++
	view.evidenceSequence = m.git.evidenceSequence
	service := view.service
	request := gitReviewLoadedMsg{workspace: m.workspaces.switchGen.Load(), tab: view.tab, sequence: view.evidenceSequence,
		widthGen: m.comparison.widthGen, root: view.root, scope: view.scope, revealFile: revealFile}
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		msg := request
		snapshot, err := service.Snapshot(ctx)
		if err != nil {
			msg.err = err
			return msg
		}
		if snapshot.RepositoryRoot != msg.root {
			msg.err = errors.New("this Git repository is no longer available")
			return msg
		}
		msg.branch = snapshot.Branch
		changes := gitChangesInScope(snapshot.Changes, msg.scope)
		if len(changes) == 0 {
			return msg
		}
		items, err := service.CompareChanges(ctx, changes)
		if err != nil {
			msg.err = err
			return msg
		}
		msg.files, msg.err = gitdiff.PrepareChangesContext(ctx, items)
		return msg
	})
}

func (m *App) applyGitReviewLoaded(msg gitReviewLoadedMsg) tea.Cmd {
	if msg.workspace != m.workspaces.switchGen.Load() {
		return nil
	}
	if msg.tab == 0 {
		if msg.sequence != m.git.explorerReviewGen || m.git.explorerReviewCancel == nil {
			return nil
		}
		m.git.explorerReviewCancel = nil
		if msg.err != nil {
			m.Feedback.NotifyFailure("Could not load the review", msg.err)
			return nil
		}
		if msg.write != nil {
			if m.git.panel != nil && msg.root == msg.expectedRoot && msg.root == m.git.panel.Snapshot().RepositoryRoot {
				msg.write()
			} else {
				m.Feedback.NotifyError("Select the repository for this path and try again.")
			}
			return nil
		}
		return m.openGitReviewAt(msg.service, msg.root, msg.scope, "", msg.revealFile, true)
	}
	view := m.git.reviews[msg.tab]
	if view == nil || view.evidenceSequence != msg.sequence {
		return nil
	}
	delete(m.git.evidenceCancel, msg.tab)
	if msg.err != nil {
		view.screen.SetError(errors.New(gitReason(msg.err)))
		return nil
	}
	if msg.revealFile && len(msg.files) > 0 {
		view.reveal = msg.files[0].Key
	}
	m.showGitReviewChanges(view, msg.files, msg.branch)
	if msg.widthGen != m.comparison.widthGen {
		m.comparison.reflow = true
	}
	return nil
}

func (g *gitFeature) reviewFollowsPanel(view *gitReviewView) bool {
	return view.revisions == nil && view.commit == "" && g.panel != nil && view.root == g.panel.Snapshot().RepositoryRoot
}

func (g *gitFeature) syncReviewWriteAccess() {
	for _, view := range g.reviews {
		view.screen.Document().SetReadOnly(!g.reviewFollowsPanel(view))
	}
}

func (m *App) showGitReviewChanges(view *gitReviewView, files []gitdiff.File, branch string) {
	view.screen.ShowChanges(files, branch)
	view.screen.Document().SetReadOnly(!m.git.reviewFollowsPanel(view))
	if view.reveal != "" && view.screen.Reveal(view.reveal) {
		view.reveal = ""
	}
}

// openGitFileReview opens one changed file in its own tab.
func (m *App) openGitFileReview(change gitrepo.Change) tea.Cmd {
	return m.openGitReview(change.Path, gitdiff.ChangeKey(change))
}

// openGitCommitReview opens one commit, read-only, in its own tab.
func (m *App) openGitCommitReview(commit gitrepo.CommitSummary) tea.Cmd {
	return m.openGitCommitReviewAt(m.gitPanelService(), m.git.panel.Snapshot().RepositoryRoot, commit)
}

func (m *App) openGitCommitReviewAt(service shellport.GitService, root string, commit gitrepo.CommitSummary) tea.Cmd {
	resource := gitReviewResource("", commit.Hash)
	resource.ID += "\x00" + root
	view := m.openGitReviewTab(resource, commit.ShortHash)
	view.commit = commit.Hash
	view.root, view.service = root, service
	view.screen.ShowCommit(gitrepo.CommitEvidence{Commit: commit}, nil)
	view.screen.SetLoading(true)
	m.activateGitReviewTab(view)
	return m.inspectGitCommitInto(commit, view)
}

// showPreparedGitChanges hands the shared set to reviews of this repository.
func (m *App) showPreparedGitChanges(files []gitdiff.File, branch string) {
	for _, view := range m.git.reviews {
		if !m.git.reviewFollowsPanel(view) {
			continue
		}
		m.git.cancelWorkingReviewRead(view)
		m.showGitReviewChanges(view, files, branch)
	}
}

// cancelWorkingReviewRead prevents a pending exact read from replacing a
// newly prepared panel comparison of the same repository.
func (g *gitFeature) cancelWorkingReviewRead(view *gitReviewView) {
	if cancel := g.evidenceCancel[view.tab]; cancel != nil {
		cancel()
		delete(g.evidenceCancel, view.tab)
		view.evidenceSequence = 0
	}
}

// gitChangeReviewOpen reports whether any live review uses the panel's changes.
func (m *App) gitChangeReviewOpen() bool {
	if m.Win == nil {
		return false
	}
	for _, view := range m.git.reviews {
		if m.git.reviewFollowsPanel(view) && m.Win.IndexOf(view.tab) >= 0 {
			return true
		}
	}
	return false
}

func (m *App) removeGitReview(id window.TabID, returnToSource bool) {
	if cancel := m.git.evidenceCancel[id]; cancel != nil {
		cancel()
		delete(m.git.evidenceCancel, id)
	}
	view := m.git.reviews[id]
	if view != nil {
		view.screen.Document().StopSearch()
	}
	wasActive := m.Win.ActiveTab() != nil && m.Win.ActiveTab().ID == id
	delete(m.git.reviews, id)
	if view != nil {
		m.cancelOrphanedComparisonGeometry(view.screen.Document().SourceGeometry())
	}
	m.Win.CloseTabByID(id)
	if returnToSource && wasActive && view != nil {
		if index := m.Win.IndexOf(view.returnTab); index >= 0 {
			m.Win.SwitchTo(index)
		}
	}
	m.handleTabSwitch()
	if returnToSource {
		m.FocusStack.Clear()
	}
}

// returnFromGitReview leaves the review for the tab it was opened from,
// keeping the review tab open.
func (m *App) returnFromGitReview(view *gitReviewView) {
	if m.Win == nil || view == nil {
		return
	}
	if index := m.Win.IndexOf(view.returnTab); index >= 0 {
		m.Win.SwitchTo(index)
	} else {
		m.Win.Prev()
	}
	m.handleTabSwitch()
	m.FocusStack.Clear()
}

// handleGitReviewScreenAction routes the actions a review screen emits with
// itself as payload.
func (m *App) handleGitReviewScreenAction(action ui.Action) (tea.Cmd, bool) {
	screen, ok := action.Payload.(*gitreview.Screen)
	if !ok {
		return nil, false
	}
	view := m.gitReviewForScreen(screen)
	if view == nil {
		return nil, true
	}
	switch action.ID {
	case gitreview.ActionPresented:
		m.git.presentation, m.git.changesOnly = screen.Presentation(), !screen.Whole()
	case gitreview.ActionReturn:
		m.returnFromGitReview(view)
	case gitreview.ActionOpenAll:
		return m.openGitReviewAt(view.service, view.root, "", "", false, !m.git.reviewFollowsPanel(view)), true
	case gitreview.ActionRefresh:
		if view.revisions != nil || view.commit != "" {
			return m.inspectGitCommitInto(gitrepo.CommitSummary{Hash: view.commit, ShortHash: shortHash(view.commit)}, view), true
		}
		if m.git.reviewFollowsPanel(view) {
			return m.refreshGitComparisons(), true
		}
		return m.loadGitWorkingReview(view, false), true
	}
	return nil, true
}

func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}
