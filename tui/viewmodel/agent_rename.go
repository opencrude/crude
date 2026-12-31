package viewmodel

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

type agentRenamedMsg struct {
	owner      shellport.Workspace
	generation uint64
	err        error
}

func (m *App) liveRenameItem(id string) ui.ContextMenuItem {
	node := m.ws.AgentMgr().Node(id)
	if node == nil || m.isErrandAgent(id) || node.Category == setting.ErrandRoleID {
		return ui.ContextMenuItem{}
	}
	sid := m.agentSessionOf(ui.ListItem{ID: "agent:" + id})
	if sid == "" {
		return ui.ContextMenuItem{}
	}
	child := ""
	if node.Parent != nil {
		child = id
	}
	return m.renameAgentItem(sid, child, node.Label)
}

func (m *App) renameAgentItem(sid, child, previous string) ui.ContextMenuItem {
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool { return m.ws == owner && m.workspaces.switchGen.Load() == gen }
	return ui.ContextMenuItem{Label: "Rename agent…", Mark: m.menuMark(ui.RenameIcon), Disabled: sid == "" || previous == setting.ErrandName, Action: func() {
		if !valid() {
			return
		}
		initial := previous
		if child != "" {
			initial, _, _ = strings.Cut(previous, " sub ")
		}
		prompt := ui.NewTextPromptState(ui.TextPromptRename, "Rename agent", "Name", initial)
		prompt.SubmitLabel = "Rename"
		prompt.Edit.SelectAll()
		prompt.SubmitCommand = func(value string) (tea.Cmd, error) {
			name, err := session.RenameValue(value)
			if err != nil || name == initial {
				return nil, err
			}
			service, ok := owner.(shellport.AgentRenamer)
			if !ok || !valid() {
				return nil, errors.New("reopen the workspace and try again")
			}
			req := coreprotocol.AgentRenameRequest{SessionID: sid, ChildID: child, Previous: previous, Name: name}
			return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
				ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				return agentRenamedMsg{owner, gen, service.RenameAgent(ctx, req)}
			}), nil
		}
		m.mountTextPrompt(prompt)
	}}
}

func (m *App) applyAgentRename(msg agentRenamedMsg) {
	if m.ws != msg.owner || m.workspaces.switchGen.Load() != msg.generation {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail(usertext.ReasonOr(msg.err, "Could not confirm the rename. Check the agent name."), usertext.Detail(msg.err))
	}
	// Only the ordered workspace and registry publications change the name.
}
