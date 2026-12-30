package viewmodel

import (
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// A revision choice follows the editor that asked, not the current selection
// in Git. Its history pages all walk the same tip. Choices carry object IDs,
// never names that could move before the user clicks.
type gitFileTarget struct {
	repo               gitRefTarget
	editor             *editor.Editor
	token, scope, head string
	sequence           uint64
}

func (m *App) gitFileTargetCurrent(t gitFileTarget) bool {
	if !m.gitRefTargetCurrent(t.repo) || t.sequence != m.git.explorerReviewGen || m.paletteEditor() != t.editor || t.editor == nil || t.editor.ActionToken() != t.token {
		return false
	}
	scope, ok := gitPathScope(t.repo.root, t.editor.FilePath())
	return ok && scope == t.scope
}

type gitFileChoicesMsg struct {
	target gitFileTarget
	refs   bool
	tags   []gitrepo.Tag
	page   gitrepo.LogPage
	err    error
}

func (m *App) chooseGitFileRevision(repo gitRefTarget, scope string) tea.Cmd {
	return m.chooseGitFileVersion(repo, scope, false)
}

func (m *App) chooseGitFileRef(repo gitRefTarget, scope string) tea.Cmd {
	return m.chooseGitFileVersion(repo, scope, true)
}

func (m *App) chooseGitFileVersion(repo gitRefTarget, scope string, refs bool) tea.Cmd {
	ed := m.EditorState.Editor
	target := gitFileTarget{repo: repo, scope: scope, editor: ed, token: ed.ActionToken(), head: m.git.panel.Snapshot().Head, sequence: m.git.explorerReviewGen}
	return m.readGitFileChoices(target, refs, 0)
}

func (m *App) readGitFileChoices(target gitFileTarget, refs bool, offset int) tea.Cmd {
	if !m.gitFileTargetCurrent(target) {
		return nil
	}
	m.git.cancelExplorerReview()
	target.sequence = m.git.explorerReviewGen
	ctx, cancel := m.git.sourceControlContext()
	m.git.explorerReviewCancel = cancel
	service := m.gitPanelService()
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		msg := gitFileChoicesMsg{target: target, refs: refs}
		if refs {
			var reader shellport.GitRefActions
			reader, msg.err = target.repo.resolve()
			if msg.err == nil {
				msg.tags, msg.err = reader.Tags(ctx)
			}
		} else if history, ok := service.(shellport.GitHistory); ok {
			msg.page, msg.err = history.Log(ctx, gitrepo.LogQuery{Path: target.scope, Ref: target.head, FollowFile: true, Limit: gitLogPageSize, Offset: offset})
			if msg.err == nil && (msg.page.RepositoryRoot != target.repo.root || msg.page.HasMore && msg.page.NextOffset <= offset) {
				msg.err = gitrepo.ErrReviewStale
			}
		} else {
			msg.err = errors.New("the history of this file is not available")
		}
		return msg
	})
}

func (m *App) applyGitFileChoices(msg gitFileChoicesMsg) {
	t := msg.target
	if t.sequence != m.git.explorerReviewGen || m.git.explorerReviewCancel == nil {
		return
	}
	m.git.explorerReviewCancel = nil
	if !m.gitAnswer(m.gitFileTargetCurrent(t), "Could not list the versions", msg.err) {
		return
	}
	choose := func(hash, name string) { m.runDetachedAsyncCmd(m.readGitWorkingRevision(t, hash, name)) }
	menu := &ui.ContextMenuState{Title: "Compare with revision", SearchPlaceholder: "Find a commit"}
	if msg.refs {
		menu.Title, menu.SearchPlaceholder = "Compare with branch or tag", "Find a branch or tag"
		menu.Sections = m.branchSections(m.git.panel.Snapshot().Branches, true, func(branch gitrepo.BranchSummary) ui.ContextMenuItem {
			return m.branchRow(branch, func(b gitrepo.BranchSummary) { choose(b.Tip, b.Name) })
		})
		if len(msg.tags) > 0 {
			tags := ui.ContextMenuSection{SectionLabel: "Tags", Searchable: true}
			for _, tag := range msg.tags {
				tags.Items = append(tags.Items, ui.ContextMenuItem{Label: tag.Name, Detail: gitRefCommitDetail(tag.Target), Action: func() { choose(tag.Target, tag.Name) }})
			}
			menu.Sections = append(menu.Sections, tags)
		}
	} else {
		now := time.Now()
		history := ui.ContextMenuSection{SectionLabel: "File history", Searchable: true}
		for _, entry := range msg.page.Entries {
			history.Items = append(history.Items, ui.ContextMenuItem{Label: entry.ShortHash + " " + gitRefStashSubject(entry.Subject), Detail: ui.RelativeAge(entry.When, now), SearchText: entry.Hash + " " + entry.Author + " " + entry.Subject, Action: func() { choose(entry.Hash, entry.ShortHash) }})
		}
		if len(history.Items) > 0 {
			menu.Sections = append(menu.Sections, history)
		}
		if msg.page.HasMore {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "More commits", Action: func() { m.runDetachedAsyncCmd(m.readGitFileChoices(t, false, msg.page.NextOffset)) }}}})
		}
	}
	if len(menu.Sections) == 0 {
		m.Feedback.NotifyInfo("There are no versions to compare.")
		return
	}
	m.openContextMenuState(m.gitMenuAnchor(), menu)
}

type gitWorkingRevisionMsg struct {
	target   gitFileTarget
	revision gitrepo.RevisionFile
	name     string
	evidence gitEvidenceMsg
}

// Resolve the working-file comparison before creating a tab. Missing files
// leave the editor in place. Refresh uses the same pinned RevisionFile.
func (m *App) readGitWorkingRevision(t gitFileTarget, hash, name string) tea.Cmd {
	if !m.gitFileTargetCurrent(t) {
		return nil
	}
	reader, ok := m.gitPanelService().(shellport.GitRevisionFiles)
	if !ok {
		m.Feedback.NotifyError("This repository cannot compare file versions.")
		return nil
	}
	m.git.cancelExplorerReview()
	t.sequence = m.git.explorerReviewGen
	ctx, cancel := m.git.sourceControlContext()
	m.git.explorerReviewCancel = cancel
	revision := gitrepo.RevisionFile{Base: hash, WorkingTree: true, Change: gitrepo.BranchChange{Path: t.scope}}
	widthGen := m.comparison.widthGen
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		file, err := reader.CompareRevisionFile(ctx, revision)
		if err == nil && (file.RepositoryRoot != t.repo.root || file.Path != t.scope || !file.Historical) {
			err = gitrepo.ErrReviewStale
		}
		evidence := gitEvidenceMsg{workspace: t.repo.owner, widthGen: widthGen, err: err}
		if err == nil {
			evidence.files, evidence.err = gitdiff.PrepareComparisonsContext(ctx, []gitrepo.Comparison{file})
		}
		return gitWorkingRevisionMsg{target: t, revision: revision, name: name, evidence: evidence}
	})
}

func (m *App) applyGitWorkingRevision(msg gitWorkingRevisionMsg) {
	if msg.target.sequence != m.git.explorerReviewGen || m.git.explorerReviewCancel == nil {
		return
	}
	m.git.explorerReviewCancel = nil
	if !m.gitFileTargetCurrent(msg.target) {
		return
	}
	if msg.evidence.err != nil {
		m.Feedback.NotifyError(gitReason(msg.evidence.err))
		return
	}
	if !m.gitAnswer(true, "Could not compare the versions", nil) {
		return
	}
	view := m.gitRevisionTab(msg.target.repo.root, gitRefStashSubject(msg.name)+" → Working tree", msg.revision)
	if cancel := m.git.evidenceCancel[view.tab]; cancel != nil {
		cancel()
	}
	m.git.evidenceSequence++
	view.evidenceSequence = m.git.evidenceSequence
	msg.evidence.tab, msg.evidence.sequence = view.tab, view.evidenceSequence
	m.applyGitEvidence(msg.evidence)
	m.activateGitReviewTab(view)
}
