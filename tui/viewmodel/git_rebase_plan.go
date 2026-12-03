package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

const gitRebasePlanOverlay ui.OverlayID = "git-rebase-plan"

type gitRebasePlanMsg struct {
	target    gitRefTarget
	sequence  uint64
	selection workspace.GitRebaseSelection
	plan      workspace.GitRebasePlan
	review    bool
	err       error
}

// The History selection is the commit to keep as the base, not the first pick.
func (m *App) openGitRebasePlan(commit workspace.GitCommitSummary) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || !m.gitLogVisible() {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitRebasePlanner); !ok {
		return nil
	}
	snapshot := m.gitPanel.Snapshot()
	if commit.Hash == snapshot.Head {
		m.reportGitRefError(errors.New("select an earlier commit. The plan includes only the commits after it"))
		return nil
	}
	m.gitRebasePlanSeq++
	msg := gitRebasePlanMsg{
		target:    gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: snapshot.RepositoryRoot, port: port},
		sequence:  m.gitRebasePlanSeq,
		selection: workspace.GitRebaseSelection{Base: commit.Hash, Head: snapshot.Head, Branch: snapshot.Branch},
	}
	return m.readGitRebasePlan(msg, nil)
}

func resolveGitRebasePlanner(target gitRefTarget) (shellport.GitRebasePlanner, error) {
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return nil, err
	}
	planner, ok := service.(shellport.GitRebasePlanner)
	if !ok {
		return nil, errors.New("interactive rebase is unavailable for this repository")
	}
	return planner, nil
}

func (m *App) gitRebasePlanCurrent(msg gitRebasePlanMsg) bool {
	if msg.sequence != m.gitRebasePlanSeq || !m.gitRefTargetCurrent(msg.target) || !m.gitLogVisible() {
		return false
	}
	snapshot := m.gitPanel.Snapshot()
	return snapshot.Head == msg.selection.Head && snapshot.Branch == msg.selection.Branch
}

func (m *App) gitRebasePlanReady(msg gitRebasePlanMsg) bool {
	if !m.gitRebasePlanCurrent(msg) {
		m.reportGitRefError(workspace.ErrGitRebasePlanStale)
		return false
	}
	if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" || m.gitReadsInFlight != 0 {
		m.reportGitRefError(errors.New("finish the current Git action and try again"))
		return false
	}
	return true
}

func (m *App) readGitRebasePlan(msg gitRebasePlanMsg, steps []workspace.GitRebaseStep) tea.Cmd {
	if !m.gitRebasePlanReady(msg) {
		return nil
	}
	msg.review = len(steps) != 0
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		planner, err := resolveGitRebasePlanner(msg.target)
		if err == nil {
			msg.plan, err = planner.PreviewRebasePlan(ctx, msg.selection, steps)
			if err == nil && msg.review && !slices.Equal(steps, gitRebaseSteps(msg.plan.Rows)) {
				err = workspace.ErrGitRebasePlanStale
			}
		}
		msg.err = err
		return msg
	})
}

func gitRebaseSteps(rows []workspace.GitRebaseRow) []workspace.GitRebaseStep {
	steps := make([]workspace.GitRebaseStep, len(rows))
	for i, row := range rows {
		steps[i] = row.Step
	}
	return steps
}

func (m *App) applyGitRebasePlanMsg(msg gitRebasePlanMsg) tea.Cmd {
	if m.overlayHost == nil || !m.gitRebasePlanCurrent(msg) {
		return nil
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return nil
	}
	if msg.plan.RepositoryRoot != msg.target.root || msg.plan.Selection != msg.selection || msg.plan.Token == "" {
		m.reportGitRefError(workspace.ErrGitRebasePlanStale)
		return nil
	}
	if msg.review && !msg.plan.Changed {
		m.reportGitRefError(errors.New("change at least one step before starting the rebase"))
		msg.review = false
	}
	return m.showGitRebasePlan(msg, 0)
}

func (m *App) showGitRebasePlan(msg gitRebasePlanMsg, cursor int) tea.Cmd {
	if !m.gitRebasePlanCurrent(msg) {
		return nil
	}
	firstRow := 1
	if msg.review {
		firstRow = 2
	}
	var rows []ui.ContextMenuItem
	for i, row := range msg.plan.Rows {
		verb := map[workspace.GitRebaseAction]string{workspace.GitRebaseKeep: "Keep", workspace.GitRebaseDrop: "Drop", workspace.GitRebaseFixup: "Fix up", workspace.GitRebaseSquash: "Squash"}[row.Step.Action]
		rows = append(rows, ui.ContextMenuItem{Label: fmt.Sprintf("%2d. %-6s %s  %s", i+1, verb, gitRefCommitDetail(row.Step.Commit), gitRefStashSubject(row.Subject)),
			Action: func() {
				if msg.review {
					m.showGitRebasePlan(msg, i+firstRow)
					return
				}
				m.editGitRebaseRow(msg, i)
			}})
	}
	controls := make([]ui.ContextMenuItem, 0, firstRow)
	title := "Edit rebase plan"
	if msg.review {
		title = "Review rebase plan"
		controls = append(controls, ui.ContextMenuItem{Label: "Edit plan", Action: func() {
			draft := msg
			draft.review = false
			m.showGitRebasePlan(draft, 0)
		}}, ui.ContextMenuItem{Label: "Start rebase…", Action: func() { m.confirmGitRebasePlan(msg) }})
	} else {
		controls = append(controls, ui.ContextMenuItem{Label: "Review plan…", Action: func() {
			m.runDetachedAsyncCmd(m.readGitRebasePlan(msg, gitRebaseSteps(msg.plan.Rows)))
		}})
	}
	menu := &ui.ContextMenuState{Title: title, Cursor: cursor, Sections: []ui.ContextMenuSection{
		{SectionLabel: title, Items: controls},
		{SectionLabel: "After " + gitRefCommitDetail(msg.selection.Base) + " on " + msg.selection.Branch, Items: rows},
	}}
	return m.openContextMenuPlaced(menu, func(w, h int) (int, int) {
		return m.clampShellPopupPosition((m.width-w)/2, (m.height-h)/2, w, h)
	})
}

func (m *App) editGitRebaseRow(msg gitRebasePlanMsg, i int) {
	if !m.gitRebasePlanCurrent(msg) {
		return
	}
	revise := func(delta int, action workspace.GitRebaseAction) {
		changed := msg
		changed.plan.Rows = slices.Clone(msg.plan.Rows)
		if delta == 0 {
			changed.plan.Rows[i].Step.Action = action
		} else {
			rows := changed.plan.Rows
			rows[i], rows[i+delta] = rows[i+delta], rows[i]
		}
		m.showGitRebasePlan(changed, i+delta+1)
	}
	row := msg.plan.Rows[i]
	label, action := "Drop this commit", workspace.GitRebaseDrop
	if row.Step.Action != workspace.GitRebaseKeep {
		label, action = "Keep as a separate commit", workspace.GitRebaseKeep
	}
	canFold := slices.ContainsFunc(msg.plan.Rows[:i], func(r workspace.GitRebaseRow) bool { return r.Step.Action == workspace.GitRebaseKeep })
	m.openContextMenuPlaced(ui.QuickMenu(gitRefStashSubject(row.Subject),
		ui.ContextMenuItem{Label: "Back to plan", Action: func() { m.showGitRebasePlan(msg, i+1) }},
		ui.ContextMenuItem{Label: "Move earlier", Disabled: i == 0, Action: func() { revise(-1, row.Step.Action) }},
		ui.ContextMenuItem{Label: "Move later", Disabled: i == len(msg.plan.Rows)-1, Action: func() { revise(1, row.Step.Action) }},
		ui.ContextMenuItem{Label: label, Action: func() { revise(0, action) }},
		ui.ContextMenuItem{Label: "Fix up previous commit", Detail: "Keep its message", Disabled: !canFold, Action: func() { revise(0, workspace.GitRebaseFixup) }},
		ui.ContextMenuItem{Label: "Squash into previous commit", Detail: "Keep both messages", Disabled: !canFold, Action: func() { revise(0, workspace.GitRebaseSquash) }},
	), func(w, h int) (int, int) {
		return m.clampShellPopupPosition((m.width-w)/2, (m.height-h)/2, w, h)
	})
}

func (m *App) confirmGitRebasePlan(msg gitRebasePlanMsg) {
	if !msg.review || !msg.plan.Changed || !m.gitRebasePlanReady(msg) {
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Start rebase", Question: "Rewrite the history of " + msg.selection.Branch + "?",
		Detail:   "The base commit stays. Git removes the dropped commits from this branch. Do not rewrite commits others are using.",
		Severity: ui.ConfirmPromptWarning, Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Start rebase", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitRebasePlanOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || !m.gitRebasePlanReady(msg) {
			return nil
		}
		steps := gitRebaseSteps(msg.plan.Rows)
		return m.runGitRemote("Rebase", "Rebased "+msg.selection.Branch, func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
			if msg.target.owner != m.workspaceSwitchGen.Load() {
				return workspace.GitSyncResult{}, context.Canceled
			}
			planner, err := resolveGitRebasePlanner(msg.target)
			if err != nil {
				return workspace.GitSyncResult{}, err
			}
			return planner.ApplyRebasePlan(ctx, msg.selection, steps, msg.plan.Token)
		})
	})
}
