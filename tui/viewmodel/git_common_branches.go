package viewmodel

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

type gitCommonBranchesMsg struct {
	target  gitGroupTarget
	rows    []gitGroupRow
	waiting *ui.ContextMenuState
	names   []string
	err     error
}

func (m *App) readGitCommonBranches(port shellport.GitBranchCatalog, target gitGroupTarget, rows []gitGroupRow) {
	waiting := m.openGitGroupMenu("Reading common branches", []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{{Label: "Cancel"}}}}, 0)
	ctx, cancel := context.WithCancel(context.Background())
	waiting.OnClose = cancel
	m.runDetachedAsyncCmd(m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		roots := make([]string, len(rows))
		for i, row := range rows {
			roots[i] = row.root
		}
		names, err := port.CommonLocalBranches(ctx, roots)
		return gitCommonBranchesMsg{target: target, rows: rows, waiting: waiting, names: names, err: err}
	}))
}

func (m *App) applyGitCommonBranches(msg gitCommonBranchesMsg) {
	if !m.gitGroupCurrent(msg.target) || m.LastContextMenu != msg.waiting || m.overlayHost.Top() == nil || m.overlayHost.Top().ID != ui.OverlayContextMenu {
		return
	}
	items := []ui.ContextMenuItem{{Label: "Cancel"}}
	if msg.err != nil {
		items = append(items, ui.ContextMenuItem{Label: "Could not read branches", Detail: msg.err.Error(), Disabled: true})
	} else if len(msg.names) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No local branch exists in every repository", Disabled: true})
	}
	var branches []ui.ContextMenuItem
	for _, name := range msg.names {
		branches = append(branches, ui.ContextMenuItem{Label: name, Action: func() {
			rows := slices.Clone(msg.rows)
			for i := range rows {
				rows[i].branch = name
			}
			m.loadGitGroup(msg.target, rows, false)
		}})
	}
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-30), Y: m.shellTopRow()}, &ui.ContextMenuState{Title: "Common branches", SearchPlaceholder: "Find a branch", Sections: []ui.ContextMenuSection{{SectionLabel: "All repositories", Searchable: true, Items: branches}, {Items: items}}})
}
