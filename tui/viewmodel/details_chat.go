package viewmodel

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/details"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// A chat follows the selected tab, not the last composer to have the keys.
type detailsChat struct {
	node    *agentstate.Node
	owner   *workspace.Session
	changes detailsChanges
	jobs    map[string]backgroundjobs.Job
}

func (m *App) currentDetailsChat() detailsChat {
	id := m.activeAgentTabID()
	if pick := m.details.pick; pick != nil {
		id = ""
		if pick.node != nil {
			id = pick.node.ID
		} else if tab := m.detailsTab(); tab != nil && m.isAgentTabTitle(tab.Title) {
			id = m.agentIDFromTabTitle(tab.Title)
		}
	}
	if id == "" {
		return detailsChat{}
	}
	return detailsChat{node: m.ws.AgentMgr().Node(id), owner: m.ws.SessionForAgent(id)}
}

func (m *App) detailsChatChanged() bool {
	old, now := &m.details.chat, m.currentDetailsChat()
	return old.node != now.node || old.owner != now.owner
}

func detailTime(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	at = at.In(now.Location())
	switch at.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return at.Format("Today 15:04")
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return at.Format("Yesterday 15:04")
	default:
		return at.Format("Jan 2, 2006 15:04")
	}
}

func detailState(node *agentstate.Node, status statuscenter.AgentStatusSnapshot, now time.Time) (string, bool) {
	at := status.UpdatedAt.Local()
	switch status.Phase {
	case statuscenter.AgentQuestion, statuscenter.AgentNeedsAttention:
		return "Waits for your answer", false
	case statuscenter.AgentApproval:
		return "Waits for your approval", false
	case statuscenter.AgentInterrupted, statuscenter.AgentCancelled:
		return "Stopped", false
	case statuscenter.AgentFailed:
		return "Stopped with an error", true
	}
	if node.IsActive() || stateOfAgentPhase(status).working {
		if status.StartedAt.IsZero() {
			return "Working", false
		}
		elapsed := now.Sub(status.StartedAt)
		if elapsed < time.Minute {
			return "Working for " + rendering.FormatDuration(max(time.Second, elapsed)), false
		}
		return fmt.Sprintf("Working for %d min", int(elapsed.Minutes())), false
	}
	if node.IsCompleted() || status.Phase == statuscenter.AgentCompleted {
		if at.IsZero() {
			return "Finished", false
		}
		if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
			return at.Format("Finished at 15:04"), false
		}
		return at.Format("Finished Jan 2"), false
	}
	if node.State == nil || node.State.Messages == nil || node.State.Messages.Empty() {
		return "New chat", false
	}
	if at.IsZero() {
		return "Idle", false
	}
	return at.Format("Idle since 15:04"), false
}

// detailRows omits absent facts before measuring the common value column.
type detailRows []details.Row

func (r *detailRows) add(id, label, value string, action bool) {
	if value != "" {
		*r = append(*r, details.Row{ID: id, Label: label, Value: value, Action: action})
	}
}
func (r *detailRows) group(data *details.Data, label string) {
	if len(*r) > 0 {
		data.Groups = append(data.Groups, details.Group{Title: label, Rows: *r})
		*r = nil
	}
}

func (m *App) chatDetails(now time.Time) details.Data {
	d := &m.details.chat
	n, owner := d.node, d.owner
	status, _ := m.ws.Status().Agent(n.ID)
	data := details.Data{Subject: "agent:" + n.ID, Title: m.chatLabel(n)}
	data.Subtitle, data.Problem = detailState(n, status, now)
	if m.details.nerd {
		data.Icon = m.chatIcon(n)
	}
	var rows detailRows
	if n.Parent != nil {
		rows.add("parent", "Part of", m.chatLabel(n.Parent), true)
	}
	rows.add("agent", "Agent", m.agentName(n), false)
	identity := m.ws.AgentModelIdentity(n.ID)
	live := owner != nil && owner.Settings != nil && owner == m.ActiveSession && n.ID == m.activeAgentTabID()
	editable := live && canChooseConnection(n)
	if editable {
		identity = nextConnection(n, identity)
	}
	rows.add(shellheader.ModelAction, "Model", firstNonempty(identity.ModelID, n.Model), editable)
	if identity.AccountID != "" {
		rows.add(shellheader.AccountAction, "Account", m.ws.AccountName(identity.AccountID), editable)
	}
	if identity.ThinkingEffort != "" || editable {
		rows.add(shellheader.EffortAction, "Effort", agentEffort(n, owner, identity), editable)
	}
	if live {
		rows.add(shellheader.AccessAction, "Access", m.agentAccess(n.ID), true)
	}
	rows.group(&data, "")
	usage := (&agentHeaderMenu{node: n}).readUsage(m)
	if usage.ContextUsed.Known && usage.ContextUsed.Value > 0 && usage.ContextLimit.Known && usage.ContextLimit.Value > 0 {
		role := contextRole(usage)
		if role == ui.ColorFg {
			role = ui.ColorMuted
		}
		label := contextPercent(usage) + " of " + strings.ReplaceAll(rendering.FormatWindow(int(usage.ContextLimit.Value)), "K", "k")
		rows = append(rows, details.Row{ID: "context", Label: "Context", Value: label, Meter: max(1, int(usage.ContextUsed.Value*100/usage.ContextLimit.Value)), MeterRole: role})
		if m.canCompactDetails(n) {
			rows = append(rows, details.Row{ID: "compact", Label: "Compact now", Action: true})
		}
		rows.group(&data, "Context")
	}
	if n.Parent == nil {
		if goal, ok := m.ws.GoalForAgent(n.ID); ok {
			first, _, _ := strings.Cut(goal.Objective, "\n")
			rows.add("goal", "Goal", agentLine(first), true)
		}
	}
	if plan := m.ws.AgentActivity(n.ID).Plan; plan != nil && plan.Total > 0 && len(plan.Steps) > 0 {
		rows.add("plan", "Plan", fmt.Sprintf("%d of %d done", plan.Completed, plan.Total), n.ID == m.activeAgentTabID())
	}
	if n.Parent == nil {
		if loops := len(m.ws.LoopsForAgent(n.ID)); loops > 0 {
			rows.add("loops", "Loops", strconv.Itoa(loops), true)
		}
	}
	rows.group(&data, "")
	if len(d.changes.rows) > 0 {
		data.Groups = append(data.Groups, details.Group{Title: "Last change", Rows: d.changes.rows})
	}
	var children func(*agentstate.Node)
	children = func(parent *agentstate.Node) {
		for _, child := range parent.Children {
			if child == nil || m.agents.closing[child.ID] != nil {
				continue
			}
			state := m.liveAgentState(child)
			name := m.chatLabel(child)
			row := details.Row{ID: "child:" + child.ID, Label: name, Value: name, Compact: true, Action: true, EndRole: state.tone}
			if m.details.nerd {
				row.Icon = m.chatIcon(child)
				row.End = state.icon.Nerd
			}
			rows = append(rows, row)
			children(child)
		}
	}
	children(n)
	rows.group(&data, "Agents")
	clear(d.jobs)
	if owner != nil && m.sessions.projections != nil {
		for _, job := range m.sessions.projections.jobs.Running(owner.SessionID, n.ID) {
			if d.jobs == nil {
				d.jobs = make(map[string]backgroundjobs.Job)
			}
			key := "job:" + job.Handle
			d.jobs[key] = job
			label := strings.Join(strings.Fields(rendering.SanitizeForTerminal(job.Command)), " ")
			if label == "" {
				continue
			}
			elapsed := job.Duration
			if !job.StartedAt.IsZero() {
				elapsed = now.Sub(job.StartedAt)
			}
			rows = append(rows, details.Row{ID: key, Label: label, Value: label, Compact: true, Action: true, End: rendering.FormatDuration(elapsed), EndRole: ui.ColorMuted})
		}
	}
	rows.group(&data, "Running")
	if usage.Cost.USD > 0 && rendering.HasUsageCost(usage.Cost) {
		rows.add("cost", "This chat", rendering.FormatUsageCost(usage.Cost), false)
	}
	if usage.InputTotal.Known && usage.InputTotal.Value > 0 {
		rows.add("in", "Tokens in", formatUsageValue(usage.InputTotal), false)
	}
	if usage.Output.Known && usage.Output.Value > 0 {
		rows.add("out", "Tokens out", formatUsageValue(usage.Output), false)
	}
	if usage.CacheRead.Value > 0 {
		rows.add("cache", "From cache", latestCacheRate(statuscenter.RequestCacheUsage{Read: usage.CacheRead, InputTotal: usage.InputTotal}), false)
	}
	if usage.Requests > 0 {
		rows.add("requests", "Requests", strconv.Itoa(usage.Requests), false)
	}
	if len(n.Children) > 0 {
		if cost := m.familyUsage(n).Cost; cost.USD > 0 && rendering.HasUsageCost(cost) {
			rows.add("total", "With agents", rendering.FormatUsageCost(cost), false)
		}
	}
	if len(rows) > 0 && owner != nil {
		rows = append(rows, details.Row{ID: "usage", Label: "All usage", Action: true})
	}
	rows.group(&data, "Usage")
	if owner != nil {
		meta, _ := m.savedSession(owner.SessionID)
		started := owner.CreatedAt
		if meta.CreatedAt > 0 {
			started = time.Unix(0, meta.CreatedAt)
		}
		rows.add("started", "Started", detailTime(started, now), false)
		last := status.UpdatedAt
		if meta.LastUsedAt > 0 {
			last = time.Unix(0, meta.LastUsedAt)
		}
		rows.add("used", "Last used", detailTime(last, now), false)
		if meta.Pinned {
			rows.add("pinned", "Pinned", "Yes", false)
		}
		if n.State != nil && n.State.TurnIdentity.ExecutionID != "" {
			rows.add("folder", "Folder", "Own copy of the project", false)
		} else if meta.ProjectPath != "" && !sameWorkspaceRoot(meta.ProjectPath, m.ws.RootPath()) {
			rows = append(rows, details.Row{ID: "folder", Label: "Folder", Value: meta.ProjectPath, Path: true})
		}
		rows.add("session", "Session ID", owner.SessionID, false)
		rows.group(&data, "About")
	}
	return data
}

func (m *App) canCompactDetails(n *agentstate.Node) bool {
	return n.Parent == nil && m.activeAgentTabID() == n.ID && n.ID == m.AgentView.ActiveID() &&
		!n.IsActive() && !m.agentCompacting(n.ID) && m.ws.SessionForAgent(n.ID) != nil
}

func (m *App) detailAnchor(id string) ui.Rect {
	r, _ := m.detailsRect()
	for y := range r.H {
		if row, ok := m.details.mount.screen.RowAt(y); ok && row.ID == id {
			return ui.Rect{X: r.X + 1, Y: r.Y + y, W: max(1, r.W-2), H: 1}
		}
	}
	return r
}

func (m *App) detailsDestination() {
	if m.details.mount.form == detailsDock {
		m.leaveDetails()
	} else {
		m.closeDetails()
	}
}

func (m *App) chatDetailAction(id string) tea.Cmd {
	d := m.details.chat
	n := d.node
	switch id {
	case shellheader.ModelAction, shellheader.AccountAction, shellheader.EffortAction, shellheader.AccessAction:
		return m.openAgentSelectorAt(shellheader.ActionMsg{Action: id, TargetID: "agent:" + n.ID}, m.detailAnchor(id))
	case "compact":
		if m.canCompactDetails(n) {
			return m.executeSlashCommandWithRefs("/compact", nil)
		}
		return nil
	case "goal":
		return m.goalCommand(n.ID, "")
	case "loops":
		return m.loopCommand(n.ID, "")
	case "plan":
		m.openPlanReader(nil, n.ID)
		return nil
	case "usage":
		m.detailsDestination()
		return m.showAgentDetails(n.ID)
	case "parent":
		if n.Parent != nil {
			m.detailsDestination()
			m.switchToAgentView(n.Parent.ID)
			m.setFocusInput()
		}
		return nil
	}
	if child, ok := strings.CutPrefix(id, "child:"); ok {
		for node := m.ws.AgentMgr().Node(child); node != nil; node = node.Parent {
			if node.Parent == n {
				m.detailsDestination()
				m.switchToAgentView(child)
				m.setFocusInput()
				break
			}
		}
		return nil
	}
	if job, ok := d.jobs[id]; ok {
		jobs := m.sessions.projections.jobs
		if !jobs.ContainsJob(job) {
			return nil
		}
		m.detailsDestination()
		target := jobs.Reveal(job)
		cmd := m.showWorkspacePage(workspacehub.TabJobs)
		if host := m.hostOf(jobs.ID()); host != nil {
			host.MarkLayout()
			host.Layout()
			host.Focus(target)
		}
		return cmd
	}
	return m.openDetailsChange(id)
}
