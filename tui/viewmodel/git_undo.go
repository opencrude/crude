package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// gitRecoveryList retains only the loaded part of one worktree's local log.
type gitRecoveryList struct {
	target     gitRefTarget
	menu       *ui.ContextMenuState
	lost, deep bool
	next       int
	busy       bool
	cancel     context.CancelFunc
}

type gitRecoveryPage struct {
	list    *gitRecoveryList
	actions gitrepo.UndoPage
	lost    gitrepo.LogPage
	err     error
}

func (m *App) openGitRecovery(target gitRefTarget, lost, deep bool) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	title := "What Git did"
	if lost {
		title = "Lost commits"
		if deep {
			title = "Lost commits in all objects"
		}
	}
	st := &ui.ContextMenuState{Title: title, SearchPlaceholder: "Find in loaded history"}
	list := &gitRecoveryList{target: target, menu: st, lost: lost, deep: deep}
	var tools []ui.ContextMenuItem
	if !lost {
		tools = append(tools, ui.ContextMenuItem{Label: "Find lost commits…", Action: func() { m.runDetachedAsyncCmd(m.openGitRecovery(target, true, false)) }})
	} else if !deep {
		tools = append(tools, ui.ContextMenuItem{Label: "Search all Git objects…", Action: func() { m.runDetachedAsyncCmd(m.openGitRecovery(target, true, true)) }})
	}
	st.Sections = []ui.ContextMenuSection{{Items: tools}, {SectionLabel: title, Searchable: true, Items: []ui.ContextMenuItem{{Label: "Reading history…", Disabled: true}}}}
	st.OnClose = func() {
		if list.cancel != nil {
			list.cancel()
		}
		if m.git.recovery == list {
			m.git.recovery = nil
		}
	}
	cmd := m.openMenuFor(ui.Rect{}, st)
	m.git.recovery = list
	return tea.Batch(cmd, m.readGitRecovery(list))
}

func (m *App) drainGitRecovery() tea.Cmd {
	list := m.git.recovery
	if list == nil || list.busy || list.next == 0 || list.menu != m.LastContextMenu || !m.gitRefTargetCurrent(list.target) {
		return nil
	}
	_, _, frame := m.contextMenuLevel(0)
	rows := ui.ContextMenuList(frame)
	if rows == nil || rows.Scroll().Viewport() == 0 || rows.Scroll().Offset()+3 < rows.Scroll().MaxOffset() {
		return nil
	}
	return m.readGitRecovery(list)
}

func (m *App) readGitRecovery(list *gitRecoveryList) tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), defaultSourceControlTimeout)
	list.busy, list.cancel = true, cancel
	offset := list.next
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		msg := gitRecoveryPage{list: list}
		refs, err := list.target.resolve()
		if err != nil {
			msg.err = err
			return msg
		}
		port, err := gitPort[shellport.GitUndo](refs)
		if err != nil {
			msg.err = err
			return msg
		}
		if list.lost {
			msg.lost, msg.err = port.LostCommits(ctx, offset, 50, list.deep)
		} else {
			msg.actions, msg.err = port.UndoActions(ctx, offset, 50)
		}
		return msg
	})
}

func (m *App) applyGitRecovery(msg gitRecoveryPage) {
	l := msg.list
	if l != m.git.recovery || m.LastContextMenu != l.menu || !m.gitRefTargetCurrent(l.target) {
		return
	}
	l.cancel, l.busy = nil, false
	_, _, frame := m.contextMenuLevel(0)
	if frame == nil {
		return
	}
	section := &l.menu.Sections[len(l.menu.Sections)-1]
	if l.next == 0 {
		section.Items = nil
	}
	l.next = msg.actions.Next
	if l.lost {
		l.next = msg.lost.NextOffset
	}
	for _, a := range msg.actions.Entries {
		label := gitRefStashSubject(a.Subject)
		if a.Undoes != "" {
			label = "Undo to " + gitRefCommitDetail(a.New)
		}
		if a.Kind == gitrepo.UndoCheckout {
			label = "Switched from " + a.PreviousBranch + " to " + a.Branch
		}
		detail := a.When.Local().Format("Jan 2 15:04") + "  " + a.Branch
		if a.UndoneBy != "" {
			detail = "Undone  ·  " + detail
		}
		section.Items = append(section.Items, ui.ContextMenuItem{ID: a.ID, Label: label, Detail: detail, SearchText: a.Old + " " + a.New + " " + label, Action: func() { m.openGitActionReview(l.target, a) }})
	}
	for _, c := range msg.lost.Entries {
		section.Items = append(section.Items, ui.ContextMenuItem{ID: c.Hash, Label: gitRefStashSubject(c.Subject), Detail: c.ShortHash, Action: func() {
			if !m.gitRefTargetCurrent(l.target) {
				return
			}
			m.openGitMenu(c.ShortHash, []ui.ContextMenuItem{{Label: "Open commit", Action: func() { m.runDetachedAsyncCmd(m.openGitCommitReview(c.CommitSummary)) }}, {Label: "New branch here…", Action: func() { m.openGitNewBranch(l.target, c.Hash, c.ShortHash) }}})
		}})
	}
	if msg.err != nil {
		l.next = 0
		section.Items = append(section.Items, ui.ContextMenuItem{Label: gitReason(msg.err), Disabled: true})
	} else if len(section.Items) == 0 {
		section.Items = []ui.ContextMenuItem{{Label: "No matching history", Disabled: true}}
	}
	l.menu.Build()
	ui.RefreshContextMenu(frame)
	m.fitContextMenuResults(0)
}

func (m *App) openGitActionReview(target gitRefTarget, a gitrepo.UndoAction) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	snapshot := m.git.panel.Snapshot()
	label := "Restore the state before this…"
	if a.Undoes != "" {
		label = "Redo…"
	} else if a.New == snapshot.Head {
		label = "Undo…"
	}
	reason := ""
	switch {
	case !a.Available:
		reason = "No earlier commit"
	case a.Branch != snapshot.Branch:
		reason = "Switch to " + a.Branch + " first"
	case a.Old == snapshot.Head && a.Kind != gitrepo.UndoCheckout:
		reason = "Already here"
	}
	items := []ui.ContextMenuItem{{Label: label, Disabled: reason != "", Detail: reason, Action: func() { m.runDetachedAsyncCmd(m.previewGitUndo(target, a, false)) }}}
	if a.Available {
		items = append(items, ui.ContextMenuItem{Label: "New branch from the earlier commit…", Detail: gitRefCommitDetail(a.Old), Action: func() { m.openGitNewBranch(target, a.Old, gitRefCommitDetail(a.Old)) }})
		if a.Old != a.New {
			items = append(items, ui.ContextMenuItem{Label: "Show the changes", Action: func() {
				if m.gitRefTargetCurrent(target) {
					m.runDetachedAsyncCmd(m.readGitComparison(snapshot, gitrepo.BranchCompareQuery{Base: a.Old, Target: a.New}, gitRefCommitDetail(a.Old), gitRefCommitDetail(a.New)))
				}
			}})
		}
	}
	items = append(items, ui.ContextMenuItem{Label: "Copy commit hash", Detail: gitRefCommitDetail(a.New), Action: func() { m.copyToClipboard(a.New) }})
	m.openGitMenu("Git action", items)
}

func (m *App) previewGitUndo(target gitRefTarget, a gitrepo.UndoAction, stash bool) tea.Cmd {
	return m.prepareGitQuestion("Could not restore the branch", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		port, err := gitPort[shellport.GitUndo](refs)
		if err != nil {
			return gitQuestion{}, err
		}
		p, err := port.PreviewUndo(ctx, a, stash)
		if err != nil {
			return gitQuestion{}, err
		}
		if p.Token == "" {
			if stash {
				return gitQuestion{}, errors.New("move these files first: " + strings.Join(p.Blockers[:min(len(p.Blockers), gitQuestionFacts)], ", "))
			}
			return gitQuestion{title: "Local changes", question: "Set these changes aside and review again?", facts: p.Blockers, note: "Git can try to put them back after the restore.", answers: []gitAnswer{{label: "Review with stash", run: func() tea.Cmd { return m.previewGitUndo(target, a, true) }}}}, nil
		}
		verb := "Restore"
		if a.Undoes != "" {
			verb = "Redo"
		}
		q := gitQuestion{title: verb, question: verb + " " + p.TargetBranch + " at " + gitRefCommitDetail(p.Target) + "?", danger: true}
		published := false
		for _, c := range p.Leaving {
			published = published || c.Published
			if len(q.facts) < gitQuestionFacts {
				q.facts = append(q.facts, "Leaves  "+gitRefCommitDetail(c.Hash)+"  "+gitRefStashSubject(c.Subject))
			}
		}
		for _, c := range p.Returning {
			if len(q.facts) < gitQuestionFacts {
				q.facts = append(q.facts, "Returns  "+gitRefCommitDetail(c.Hash)+"  "+gitRefStashSubject(c.Subject))
			}
		}
		q.total = len(p.Leaving) + len(p.Returning)
		q.note = "Files change too. " + p.RecoveryBranch + " keeps your current commits."
		if p.Branch != p.TargetBranch {
			q.note = "Git switches branches. It does not move either branch."
		}
		if published {
			q.note += " Some commits are on a server. This changes only your checkout."
		}
		if stash {
			q.note += " Git sets your edits aside and tries to put them back."
		}
		q.answers = []gitAnswer{{label: verb, danger: true, run: func() tea.Cmd {
			return m.runGitRemote(verb, "Restored "+p.TargetBranch+" at "+gitRefCommitDetail(p.Target), func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
				_, err := port.ApplyUndo(ctx, a, stash, p.Token)
				return gitrepo.SyncResult{}, err
			})
		}}}
		return q, nil
	})
}
