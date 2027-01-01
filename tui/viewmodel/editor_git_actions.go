package viewmodel

import (
	"errors"
	"path"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The annotation is authoritative even when the Git pane was never opened.
// While it loads, use the same repository index as the workspace file watcher.
func (m *App) editorHasGit(ed *editor.Editor) bool {
	if ed == nil || !ed.IsOpen() || ed.FilePath() == "" {
		return false
	}
	if ed.HasGitAnnotation() || ed.BlameShown() {
		return true
	}
	for dir := gitRepositoryPathKey(ed.FilePath()); dir != path.Dir(dir); dir = path.Dir(dir) {
		if root, known := m.git.repositoryCatalog.paths[dir]; known {
			return root != ""
		}
	}
	if m.git.panel == nil {
		return false
	}
	_, ok := gitPathScope(m.git.panel.Snapshot().RepositoryRoot, ed.FilePath())
	return ok
}

func (m *App) toggleEditorBlame(ed *editor.Editor) {
	if m.EditorState == nil || ed != m.EditorState.Editor || !m.editorHasGit(ed) {
		return
	}
	ed.SetBlameShown(!ed.BlameShown())
	if host := m.hostFor(m.editor.screen.ID()); host != nil {
		host.MarkComponentPaint(m.editor.screen.ID())
	}
}

// An editor command belongs to its file, not to whichever repository was
// last selected in the dock. Resolve on the core host before opening a view.
type editorGitResolvedMsg struct {
	owner, sequence, repositoryGen uint64
	ed                             *editor.Editor
	token, filename, root, scope   string
	service                        shellport.GitService
	commit                         gitrepo.CommitSummary
	action                         func(gitRefTarget, string) tea.Cmd
	err                            error
}

func (m *App) resolveEditorGit(ed *editor.Editor, commit gitrepo.CommitSummary, action func(gitRefTarget, string) tea.Cmd) tea.Cmd {
	resolver, ok := m.ws.(shellport.GitFileRepository)
	repos, canBind := m.ws.(shellport.GitRepositories)
	if !ok || !canBind || m.EditorState == nil || m.EditorState.Editor != ed || !ed.IsOpen() {
		return nil
	}
	m.ws.EnsureGit()
	m.git.cancelExplorerReview()
	ctx, cancel := m.git.sourceControlContext()
	m.git.explorerReviewCancel = cancel
	msg := editorGitResolvedMsg{owner: m.workspaces.switchGen.Load(), sequence: m.git.explorerReviewGen, repositoryGen: m.git.repositoryGen, ed: ed, token: ed.ActionToken(), filename: ed.FilePath(), commit: commit, action: action}
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		msg.root, msg.scope, msg.err = resolveExplorerGit(ctx, resolver, msg.filename)
		if msg.err == nil && commit.Hash != "" {
			msg.service, msg.err = repos.ResolveGitRepository(msg.root)
			if msg.err == nil && msg.service == nil {
				msg.err = errors.New("Git repository is unavailable")
			}
		}
		return msg
	})
}

func (m *App) editorGitCurrent(msg editorGitResolvedMsg) bool {
	return msg.owner == m.workspaces.switchGen.Load() && msg.sequence == m.git.explorerReviewGen && m.EditorState != nil && m.EditorState.Editor == msg.ed && msg.ed.IsOpen() && msg.ed.FilePath() == msg.filename && msg.ed.ActionToken() == msg.token
}

func (m *App) applyEditorGitResolved(msg editorGitResolvedMsg) tea.Cmd {
	if msg.sequence != m.git.explorerReviewGen || m.git.explorerReviewCancel == nil {
		return nil
	}
	m.git.explorerReviewCancel = nil
	if !m.editorGitCurrent(msg) {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyFailure("Could not find the Git repository", msg.err)
		return nil
	}
	if msg.commit.Hash != "" {
		return m.openGitCommitReviewAt(msg.service, msg.root, msg.commit)
	}
	if msg.repositoryGen != m.git.repositoryGen || m.git.panel == nil {
		return nil
	}
	if msg.root != m.git.panel.Snapshot().RepositoryRoot {
		cmd := m.selectGitWorktreeTarget(msg.root, false, "", "")
		if cmd == nil {
			m.notifyGitRepositoryBusy()
			return nil
		}
		return func() tea.Msg {
			result := cmd()
			if selected, ok := result.(gitRepositorySelectedMsg); ok {
				selected.editorAction = &msg
				return selected
			}
			return result
		}
	}
	return m.runEditorGitAction(msg)
}

func (m *App) runEditorGitAction(msg editorGitResolvedMsg) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || !m.gitPushCurrent(msg.owner, msg.root) {
		return nil
	}
	return msg.action(gitRefTarget{owner: msg.owner, root: msg.root, repositoryGen: m.git.repositoryGen, port: port}, msg.scope)
}

func (m *App) openBlameCommit(hit editor.BlameClick) tea.Cmd {
	ed := hit.Editor
	if ed == nil || !ed.IsOpen() || ed.Revision() != hit.Revision || hit.Hash == "" || hit.Uncommitted {
		return nil
	}
	if current, ok := ed.BlameAtLine(hit.Line - 1); !ok || current.Hash != hit.Hash {
		return nil
	}
	return m.resolveEditorGit(ed, gitrepo.CommitSummary{Hash: hit.Hash, ShortHash: hit.ShortHash, Author: hit.Author, When: hit.When, Subject: hit.Subject}, nil)
}

func (m *App) editorFileHistory(_ gitRefTarget, scope string) tea.Cmd {
	m.git.cancelLog()
	m.git.log = gitLogState{owner: m.currentGitLogOwner(), sequence: m.git.log.sequence + 1, query: gitrepo.LogQuery{Path: scope}}
	return tea.Batch(m.openGitPanel(gitpanel.ModeHistory), m.syncGitLog())
}

// withMenuIcon puts the icon of the action before its label.
func (m *App) withMenuIcon(icon ui.ActionIcon, item ui.ContextMenuItem) ui.ContextMenuItem {
	item.Mark = m.menuMark(icon)
	return item
}

// menuMark is the icon of a menu row in the font of this terminal.
// Without icons the words are enough.
func (m *App) menuMark(icon ui.ActionIcon) string {
	if !panelchrome.NerdFont(m.Theme) {
		return ""
	}
	return icon.Nerd
}

func (m *App) editorGitItem(ed *editor.Editor, token, label string, action func(gitRefTarget, string) tea.Cmd) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: label, Action: func() {
		if ed.IsOpen() && ed.ActionToken() == token {
			m.runDetachedAsyncCmd(m.resolveEditorGit(ed, gitrepo.CommitSummary{}, action))
		}
	}}
}

func (m *App) blameMenu(hit editor.BlameClick) *ui.ContextMenuState {
	ed := hit.Editor
	menu := &ui.ContextMenuState{Title: "Git blame"}
	if hit.Hash != "" {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			m.withMenuIcon(ui.CommitIcon, ui.ContextMenuItem{Label: "Open commit", Detail: hit.ShortHash, Action: func() { m.runDetachedAsyncCmd(m.openBlameCommit(hit)) }}),
			m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: "Copy commit hash", Action: func() { m.copyToClipboard(hit.Hash) }}),
			m.withMenuIcon(ui.HistoryIcon, m.editorGitItem(ed, ed.ActionToken(), "File history", m.editorFileHistory)),
		}})
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{m.blameOptionsItem(ed, ed.ActionToken()), {Label: "Hide blame", Action: func() {
		if ed.BlameShown() {
			m.toggleEditorBlame(ed)
		}
	}}}})
	return menu
}

func (m *App) editorGitMenu(ed *editor.Editor, token string, line int) *ui.ContextMenuState {
	selection, hasSelection := m.gitLineHistoryItem(ed)
	if !m.editorHasGit(ed) && !hasSelection {
		return nil
	}
	menu := &ui.ContextMenuState{Title: "Git"}
	add := func(items ...ui.ContextMenuItem) {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
	}
	_, changes, _ := m.gitChangesUnder(ed.FilePath())
	canDiscard := false
	for _, change := range changes {
		if change.Area == gitrepo.AreaWorking {
			canDiscard = true
			break
		}
	}
	changed := len(changes) > 0 || len(ed.GitHunks()) > 0
	saved := gitLineHistorySaved(ed)
	commit := m.withMenuIcon(ui.CommitIcon, m.editorGitItem(ed, token, "Commit file…", m.openGitFileCommit))
	commit.Disabled = !m.editorFileChanged(ed.FilePath(), changes, saved && changed)
	file := []ui.ContextMenuItem{
		commit,
		m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Show changes", Disabled: len(changes) == 0 && (!changed || !saved), Action: func() {
			if m.EditorState.Editor == ed && ed.IsOpen() && ed.ActionToken() == token {
				m.runDetachedAsyncCmd(m.explorerGitAction(ed.FilePath(), false, "", nil, nil))
			}
		}}),
		m.editorGitItem(ed, token, "Compare with revision…", m.chooseGitFileRevision),
		m.editorGitItem(ed, token, "Compare with branch or tag…", m.chooseGitFileRef),
		m.withMenuIcon(ui.BranchIcon, ui.ContextMenuItem{Label: "Annotate with blame", Checked: ed.BlameShown(), Action: m.editorMenuCommand(ed, token, "edit.blame")}),
		m.blameOptionsItem(ed, token),
		m.withMenuIcon(ui.HistoryIcon, m.editorGitItem(ed, token, "File history", m.editorFileHistory)),
	}
	if hasSelection {
		file = append(file, selection)
	}
	if blame, ok := ed.BlameAtLine(line); ok && !blame.Uncommitted && blame.Hash != "" {
		file = append(file, m.copyBlameCommitItem(blame.Hash))
	}
	if changed {
		_, _, hasHunk := ed.GitHunkAtLine(line)
		withHunks := len(ed.GitHunks()) > 0
		file = append(file, ui.MenuGroup("Line changes",
			ui.ContextMenuItem{Label: "Inspect change", Disabled: !hasHunk, Action: m.editorSourceMenu(ed, token, "git.lineChanges", func() { m.inspectEditorChange(ed, line) })},
			ui.ContextMenuItem{Label: "Next change", Disabled: !withHunks, Action: m.editorSourceMenu(ed, token, "git.lineChanges", func() { m.jumpEditorChange(1) })},
			ui.ContextMenuItem{Label: "Previous change", Disabled: !withHunks, Action: m.editorSourceMenu(ed, token, "git.lineChanges", func() { m.jumpEditorChange(-1) })},
		))
	}
	rollback := m.editorGitItem(ed, token, "Roll back changes…", func(target gitRefTarget, scope string) tea.Cmd {
		if !gitLineHistorySaved(ed) {
			return nil
		}
		for _, c := range m.git.panel.Snapshot().Changes {
			if c.Path == scope && c.Area == gitrepo.AreaWorking {
				m.startDiscardGitChangeAt(target.root, c)
				return nil
			}
		}
		m.Feedback.NotifyInfo("There are no unstaged changes to roll back.")
		return nil
	})
	rollback.Action = m.editorSourceMenu(ed, token, "git.rollback", rollback.Action)
	rollback.Disabled, rollback.Danger = !saved || !canDiscard, true
	if hunk, _, ok := ed.GitHunkAtLine(ed.CursorLine()); ok && !ed.ReadOnly() {
		file = append(file, m.withMenuIcon(ui.DiscardIcon, ui.ContextMenuItem{Label: "Roll back this change", Action: m.editorSourceMenu(ed, token, "git.rollback", func() { m.revertEditorHunk(ed, hunk) })}))
	}
	add(append(file, m.withMenuIcon(ui.DiscardIcon, rollback))...)
	syncItem := func(icon ui.ActionIcon, op string) ui.ContextMenuItem {
		return m.withMenuIcon(icon, m.editorGitItem(ed, token, op+"…", func(gitRefTarget, string) tea.Cmd { return m.openGitSyncRemotes(op) }))
	}
	add(syncItem(ui.PushIcon, "Push"), syncItem(ui.PullIcon, "Pull"), m.withMenuIcon(ui.FetchIcon, m.editorGitItem(ed, token, "Fetch", func(gitRefTarget, string) tea.Cmd {
		cmd, _ := m.handleGitSyncAction(ui.Action{ID: gitpanel.ActionFetch})
		return cmd
	})))
	add(m.withMenuIcon(ui.BranchIcon, m.editorGitItem(ed, token, "Branches…", func(target gitRefTarget, _ string) tea.Cmd { m.openGitRefBranches(target); return nil })),
		m.editorGitItem(ed, token, "New branch…", func(target gitRefTarget, _ string) tea.Cmd {
			if snapshot := m.git.panel.Snapshot(); snapshot.Head == "" {
				m.Feedback.NotifyInfo("Commit a change before you create a branch.")
			} else {
				m.openGitNewBranch(target, snapshot.Head, snapshot.Branch)
			}
			return nil
		}),
		m.withMenuIcon(ui.StashIcon, m.editorGitItem(ed, token, "Stash…", func(target gitRefTarget, _ string) tea.Cmd { return m.readGitRefList(target, gitStashList) })))
	return menu
}

// blameOptionsItem changes the attribution rules for this shell. The editor
// keeps the same document, cursor and selection while the new blame loads.
func (m *App) blameOptionsItem(ed *editor.Editor, token string) ui.ContextMenuItem {
	options := m.editor.blameOptions
	var items []ui.ContextMenuItem
	add := func(label string, checked bool, toggle func(*gitrepo.BlameOptions)) {
		items = append(items, ui.ContextMenuItem{Label: label, Checked: checked, Action: func() {
			if m.EditorState == nil || m.EditorState.Editor != ed || !ed.IsOpen() || ed.ActionToken() != token {
				return
			}
			toggle(&m.editor.blameOptions)
			if !ed.BlameShown() {
				m.toggleEditorBlame(ed)
			}
			m.runDetachedAsyncCmd(m.refreshEditorGitCmd())
		}})
	}
	add("Ignore spaces and tabs", options.IgnoreWhitespace, func(o *gitrepo.BlameOptions) { o.IgnoreWhitespace = !o.IgnoreWhitespace })
	add("Follow moved lines", options.DetectMoves, func(o *gitrepo.BlameOptions) { o.DetectMoves = !o.DetectMoves })
	add("Follow copies from other files", options.DetectCopies, func(o *gitrepo.BlameOptions) { o.DetectCopies = !o.DetectCopies })
	add("Use the Git ignore list", !options.DisableIgnoreRevsFile, func(o *gitrepo.BlameOptions) { o.DisableIgnoreRevsFile = !o.DisableIgnoreRevsFile })
	item := ui.MenuGroup("Blame options", items...)
	if m.editor.blameSkipped != "" && m.editor.blameSkipped == ed.FilePath() {
		item.Detail = "Git could not read the ignore list. Check blame.ignoreRevsFile."
	}
	return item
}
