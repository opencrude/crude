package viewmodel

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/gitrepo"
)

// The right half of a wide History shows the selected commit. It reads the
// message and the names of the files; a comparison is read when the person
// opens a file.

// gitCommitDetailsState owns the read for the selected commit and keeps the
// last commits, which never change, so that a walk back is immediate.
type gitCommitDetailsState struct {
	cancel   context.CancelFunc
	sequence uint64
	root     string
	kept     map[string]gitCommitDetailsMsg
	order    []string
}

const (
	gitCommitDetailsKept = 64
	// gitCommitDetailsRest lets a fast walk pass commits without a read.
	gitCommitDetailsRest = 60 * time.Millisecond
)

type gitCommitDetailsMsg struct {
	owner, sequence uint64
	root, commit    string
	key             string // of the kept result: a pull starts with its base
	whole           bool   // the view is of a whole pull
	view            gitrepo.CommitOverview
	files           gitpanel.CommitFiles
	refs            []string
	refsOnly        bool
	err             error
}

func (g *gitFeature) cancelCommitDetails() {
	if g.details.cancel != nil {
		g.details.cancel()
		g.details.cancel = nil
	}
}

// drainGitCommitDetails starts the read that the panel waits for.
func (m *App) drainGitCommitDetails() tea.Cmd {
	if m.git.panel == nil || !m.gitLogVisible() {
		return nil
	}
	state, root := &m.git.details, m.git.panel.Snapshot().RepositoryRoot
	if state.root != root {
		m.git.cancelCommitDetails()
		state.root, state.kept, state.order = root, nil, nil
		m.git.panel.ResetCommitDetails()
	}
	service, ok := m.gitPanelService().(shellport.GitCommitDetails)
	if !ok {
		return nil
	}
	pulls, _ := m.gitPanelService().(shellport.GitPulls)
	pull, whole := m.git.panel.WantedPullDetails()
	commit, wanted := m.git.panel.WantedCommitDetails()
	switch {
	case whole && pulls != nil:
		m.git.cancelCommitDetails()
		m.git.panel.BeginPullDetails(pull)
		commit = m.git.panel.CommitOnShow()
	case wanted:
		m.git.cancelCommitDetails()
		m.git.panel.BeginCommitDetails(commit)
	default:
		return nil
	}
	state.sequence++
	base := gitCommitDetailsMsg{owner: m.workspaces.switchGen.Load(), sequence: state.sequence, root: root, commit: commit.Hash, key: pull.Base + commit.Hash}
	kept, known := state.kept[base.key]
	if known {
		m.git.panel.SetCommitDetails(kept.view, kept.files)
		m.git.panel.SetCommitDetailsRefs(commit.Hash, kept.refs)
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.cancel = cancel
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		msg := base
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(gitCommitDetailsRest):
		}
		ctx, done := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer done()
		if whole {
			if known {
				return nil // two commits always differ in the same files
			}
			msg.whole = true
			if msg.view, msg.err = pulls.RangeOverview(ctx, pull.Base, pull.Tip); msg.err == nil {
				msg.files = gitpanel.PrepareCommitFiles(msg.view.Files)
			}
			return msg
		}
		if known {
			// A branch can move over a commit that was read before.
			msg.refsOnly = true
			msg.refs, _ = service.CommitRefs(ctx, commit.Hash)
			return msg
		}
		if msg.view, msg.err = service.CommitOverview(ctx, commit.Hash); msg.err == nil {
			msg.files = gitpanel.PrepareCommitFiles(msg.view.Files)
		}
		return msg
	})
}

func (m *App) applyGitCommitDetails(msg gitCommitDetailsMsg) tea.Cmd {
	state := &m.git.details
	if m.git.panel == nil || msg.owner != m.workspaces.switchGen.Load() || msg.root != state.root || msg.sequence != state.sequence {
		return nil
	}
	state.cancel = nil
	panel := m.git.panel
	defer m.hostFor(gitpanel.HistoryID).MarkLayout()
	if msg.refsOnly {
		if kept, ok := state.kept[msg.key]; ok {
			kept.refs = msg.refs
			state.kept[msg.key] = kept
		}
		panel.SetCommitDetailsRefs(msg.commit, msg.refs)
		return nil
	}
	if msg.err != nil {
		panel.SetCommitDetailsError(msg.commit, gitReason(msg.err))
		return nil
	}
	if state.kept == nil {
		state.kept = make(map[string]gitCommitDetailsMsg, gitCommitDetailsKept)
	}
	if len(state.order) == gitCommitDetailsKept {
		delete(state.kept, state.order[0])
		state.order = state.order[1:]
	}
	state.kept[msg.key], state.order = msg, append(state.order, msg.key)
	panel.SetCommitDetails(msg.view, msg.files)
	if msg.whole {
		return nil
	}
	// Git walks every branch for the names, so the files show first.
	service, ok := m.gitPanelService().(shellport.GitCommitDetails)
	if !ok {
		return nil
	}
	refs := gitCommitDetailsMsg{owner: msg.owner, sequence: msg.sequence, root: msg.root, commit: msg.commit, key: msg.key, refsOnly: true}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSourceControlTimeout)
	state.cancel = cancel
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		refs.refs, _ = service.CommitRefs(ctx, refs.commit)
		return refs
	})
}

// gitCommitFileRevision selects one file of a commit against its first parent.
func gitCommitFileRevision(intent gitpanel.CommitFileIntent) gitrepo.RevisionFile {
	if intent.Whole {
		return gitrepo.RevisionFile{Base: intent.Commit.Hash, Target: intent.Commit.Hash, Change: gitrepo.BranchChange{Path: intent.File.Path, Code: "M"}}
	}
	base := intent.Parent
	if base == "" {
		base = intent.Commit.Hash // a file of the first commit has no older side
	}
	return gitrepo.RevisionFile{Base: base, Target: intent.Commit.Hash, Change: intent.File.Change()}
}

// openGitCommitFile shows one file of a commit in the main area. The files of
// a commit share one tab, so that a walk through them does not fill the strip;
// apart opens the file in a tab of its own. The panel keeps the focus.
func (m *App) openGitCommitFile(intent gitpanel.CommitFileIntent, apart bool) tea.Cmd {
	if intent.Commit.Hash == "" {
		return nil
	}
	root := m.git.panel.Snapshot().RepositoryRoot
	file := gitCommitFileRevision(intent)
	canExtract := !intent.Range && !intent.Whole && intent.File.OriginalPath == ""
	id := []string{"commit-file", root}
	if apart {
		id = append(id, file.Target, file.Change.Path)
	}
	view := m.gitCommitFileTab(strings.Join(id, "\x00"), intent)
	if view.revisions != nil && *view.revisions == file && view.root == root && view.reading == intent.Whole && view.canExtract == canExtract {
		m.showGitCommitFileTab(view)
		return nil // it is there, or on its way
	}
	view.revisions, view.root, view.service = &file, root, m.gitPanelService()
	view.canExtract = canExtract
	view.commitFile, view.reading = intent.Commit, intent.Whole
	view.screen.ShowCommitFile(intent.Commit, nil)
	view.screen.SetLoading(true)
	m.showGitCommitFileTab(view)
	return m.inspectGitCommitInto(gitrepo.CommitSummary{}, view)
}

// gitCommitFileTab is the tab with this identity, named after the file.
func (m *App) gitCommitFileTab(id string, intent gitpanel.CommitFileIntent) *gitReviewView {
	title := gitRefStashSubject(filepath.Base(intent.File.Path))
	view := m.openGitReviewTab(window.Resource{Kind: window.ResourceGitReview, ID: id}, title)
	m.Win.SetTabTitleByIndex(m.Win.IndexOf(view.tab), title)
	return view
}

// showGitCommitFileTab puts the tab on the screen and gives the focus back to
// the list, so that the arrow keys and Enter go on through the files.
func (m *App) showGitCommitFileTab(view *gitReviewView) {
	if m.phoneChrome() || !m.gitPanelOpen() {
		m.activateGitReviewTab(view)
		return
	}
	m.handleTabSwitch()
	m.setTermDockFocused(true)
	m.focusGitPanelControl(gitpanel.CommitFilesID)
}

// gitCommitFileMenu is what a person can do with a file of a commit, with the
// checked files, or with a folder.
func (m *App) gitCommitFileMenu(row ui.ListItem) *ui.ContextMenuState {
	list := m.git.panel.CommitFileRows()
	selection := m.selectionSection(list.SelectionItems(row.ID))
	rows := list.ActionRows(row.ID)
	paths := make([]string, len(rows))
	for i, r := range rows {
		paths[i] = strings.TrimSuffix(r.ID, "/")
	}
	copyPaths := m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: "Copy path", Action: func() { m.copyToClipboard(strings.Join(paths, "\n")) }})
	intent, file := m.git.panel.CommitFileAt(row)
	if len(rows) > 1 || !file {
		title := gitRefStashSubject(filepath.Base(paths[0]))
		if len(rows) > 1 {
			title, copyPaths.Label = gitCountNoun(len(rows), "file"), "Copy paths"
		}
		items := []ui.ContextMenuItem{copyPaths}
		if takeOut, ok := m.gitTakeOutItem(rows); ok {
			items = append(items, takeOut)
		}
		if len(rows) > 1 {
			root := m.git.panel.Snapshot().RepositoryRoot
			var onDisk []string
			for i, r := range rows {
				if _, file := m.git.panel.CommitFileAt(r); file {
					onDisk = append(onDisk, filepath.Join(root, filepath.FromSlash(paths[i])))
				}
			}
			if len(onDisk) > 0 {
				items = append([]ui.ContextMenuItem{m.withMenuIcon(ui.OpenFileIcon, ui.ContextMenuItem{Label: "Open " + countNoun(len(onDisk), "file"), Action: func() { m.runDetachedAsyncCmd(m.openPaneFiles(onDisk, m.Win.ActiveGroup())) }})}, items...)
			}
		}
		return &ui.ContextMenuState{Title: title, Sections: []ui.ContextMenuSection{{Items: items}, selection}}
	}
	root := m.git.panel.Snapshot().RepositoryRoot
	onDisk := filepath.Join(root, filepath.FromSlash(intent.File.Path))
	open := func() {
		m.openFileAtLine(onDisk, 1)
	}
	look := []ui.ContextMenuItem{
		m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Show the change", Action: func() { m.runDetachedAsyncCmd(m.openGitCommitFile(intent, false)) }}),
		{Label: "Show the change in a new tab", Action: func() { m.runDetachedAsyncCmd(m.openGitCommitFile(intent, true)) }},
		{Label: "Compare with the file on disk", Action: func() {
			m.runDetachedAsyncCmd(m.openGitRevisionFile(root, intent.Commit.ShortHash+" → Working tree", gitrepo.RevisionFile{Base: intent.Commit.Hash, WorkingTree: true, Change: gitrepo.BranchChange{Path: intent.File.Path}}))
		}},
	}
	if intent.File.Code == "D" {
		look = look[:2]
	}
	if intent.Whole {
		look[0].Label, look[0].Mark = "Show the file", m.menuMark(ui.OpenFileIcon)
		look[1].Label = "Show the file in a new tab"
	}
	places := []ui.ContextMenuItem{{Label: "Open the file", Action: open},
		m.desktopRevealItem(onDisk, false), m.openInTerminalItem(onDisk, false),
		m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "History of this file", Action: func() { m.runDetachedAsyncCmd(m.editorFileHistory(gitRefTarget{}, intent.File.Path)) }})}
	menu := &ui.ContextMenuState{Title: gitRefStashSubject(filepath.Base(intent.File.Path)), Sections: []ui.ContextMenuSection{{Items: look}, {Items: places}, {Items: []ui.ContextMenuItem{copyPaths}}, selection}}
	if takeOut, ok := m.gitTakeOutItem(rows); ok {
		menu.Sections[2].Items = append(menu.Sections[2].Items, takeOut)
	}
	menu.Sections[0].SectionLabel = gitRefStashSubject(filepath.Base(intent.File.Path))
	return menu
}
