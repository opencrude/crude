package viewmodel

import "crude/workspace"

// MinimizeAgent changes only this shell's tab choice; backend work is untouched.
func (m *App) MinimizeAgent(id string) { m.AgentView.SetHidden(id, true) }

// RestoreAgent reveals the selected path, preserving archived siblings and
// ancestors whose tabs were independently minimized.
func (m *App) RestoreAgent(id string) { m.AgentView.Restore(id) }

// AgentTabViews returns the current agent tabs in forest order. Window IDs,
// layout, hover, and close interaction remain TUI concerns.
func (m *App) AgentTabViews() []workspace.TabView {
	if m == nil {
		return nil
	}
	nodes := m.AgentView.VisibleNodes()
	views := make([]workspace.TabView, 0, len(nodes))
	active := m.AgentView.ActiveID()
	for _, node := range nodes {
		state := ""
		if node.State != nil {
			state = node.State.Status
		}
		kind := "orchestrator"
		if node.Parent != nil {
			kind = "sub-agent"
		}
		label := m.agentLabel(node)
		views = append(views, workspace.TabView{
			ID:           node.ID,
			Title:        "agent:" + node.ID,
			DisplayTitle: label,
			Kind:         kind,
			State:        state,
			Closable:     true,
			Active:       node.ID == active,
		})
	}
	return views
}
