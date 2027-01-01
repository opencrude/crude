package viewmodel

import (
	"strings"
	"time"

	"crude/agent/sessionimport"
	"crude/tui/screens/details"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/agentstate"
)

// A menu may point at a resource without opening it. The next tab selection
// returns control to the active tab. A stale menu cannot target another owner.
type detailsPick struct {
	until, tab   window.TabID
	file         string
	node         *agentstate.Node
	saved, child string
	foreign      *sessionimport.Entry
	title        string
}

func (m *App) selectedDetailsTab() window.TabID {
	if m.Win != nil {
		if tab := m.Win.ActiveTab(); tab != nil {
			return tab.ID
		}
	}
	return 0
}

func (m *App) detailsPickExpired() bool {
	p := m.details.pick
	if p == nil {
		return false
	}
	if m.selectedDetailsTab() != p.until || p.tab != 0 && m.Win.TabByID(p.tab) == nil || p.node != nil && m.ws.AgentMgr().Node(p.node.ID) != p.node {
		return true
	}
	if p.saved != "" {
		_, ok := m.savedSession(p.saved)
		return !ok
	}
	return false
}

func (m *App) detailsTab() *window.Tab {
	if m.Win == nil {
		return nil
	}
	if pick := m.details.pick; pick != nil {
		return m.Win.TabByID(pick.tab)
	}
	return m.Win.ActiveTab()
}

func (m *App) detailsItem(target detailsPick, valid func() bool) ui.ContextMenuItem {
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	return ui.ContextMenuItem{Label: "Details", Mark: m.menuMark(ui.DetailsIcon), Action: func() {
		if m.ws != owner || gen != m.workspaces.switchGen.Load() || !valid() {
			return
		}
		pick := target
		pick.until = m.selectedDetailsTab()
		// Use the existing editor or viewer when Files points to an open
		// document. Prefer the selected view when it is open in two panes.
		if pick.file != "" && m.Win != nil {
			for i := range m.Win.TabCount() {
				tab, _ := m.Win.TabAt(i)
				if tab.Resource.Kind == window.ResourceDocument && tab.Resource.ID == pick.file {
					pick.tab = tab.ID
					if tab.ID == pick.until {
						break
					}
				}
			}
			if pick.tab != 0 {
				pick.file = ""
			}
		}
		m.details.pick = &pick
		if pick.tab != 0 && pick.tab == pick.until {
			m.details.pick = nil
		}
		m.details.next = time.Time{}
		if !m.details.open {
			m.menus.command = m.toggleDetails(false)
		} else {
			m.rootHost.MarkLayout()
			m.forceFrame()
		}
	}}
}

func (m *App) chatDetailsItem(item ui.ListItem, valid func() bool) (ui.ContextMenuItem, bool) {
	p := detailsPick{title: item.Label}
	switch {
	case strings.HasPrefix(item.ID, "agent:"):
		id := strings.TrimPrefix(item.ID, "agent:")
		p.node = m.ws.AgentMgr().Node(id)
		if p.node == nil {
			return ui.ContextMenuItem{}, false
		}
		return m.detailsItem(p, func() bool { return valid() && m.ws.AgentMgr().Node(id) == p.node }), true
	case strings.HasPrefix(item.ID, sidebarItemPreviousPrefix):
		p.saved = m.agentSessionOf(item)
	case strings.HasPrefix(item.ID, sidebarItemSavedChildPrefix):
		p.saved = m.agentSessionOf(item)
		p.child = strings.TrimPrefix(item.ID, sidebarItemSavedChildPrefix)
	default:
		entry, ok := item.Payload.(sessionimport.Entry)
		if !ok {
			return ui.ContextMenuItem{}, false
		}
		p.foreign = &entry
	}
	return m.detailsItem(p, func() bool {
		if !valid() {
			return false
		}
		if p.foreign != nil {
			return true
		}
		_, ok := m.savedSession(p.saved)
		return ok
	}), true
}

func (m *App) savedDetails(p *detailsPick, now time.Time) details.Data {
	data := details.Data{Subject: "saved:" + p.saved + ":" + p.child, Title: p.title, Subtitle: "Saved chat"}
	var rows detailRows
	var last time.Time
	if entry := p.foreign; entry != nil {
		data.Subject = "foreign:" + entry.ID
		if m.details.nerd {
			data.Icon = m.sourceLogo(entry.Source)
		}
		last = entry.Updated
		rows.add("account", "Account", historySourceName(entry.Source), false)
		rows.add("session", "Session ID", entry.ID, false)
	} else if meta, ok := m.savedSession(p.saved); ok {
		if p.child != "" {
			if m.details.nerd {
				data.Icon = ui.AgentIcon.Nerd
			}
			rows.add("parent", "Part of", chatTitle(meta), true)
			for _, child := range meta.HistoryChildren {
				if child.ID == p.child {
					data.Title = firstNonempty(agentLine(child.Name), p.title)
					if child.CreatedAt > 0 {
						rows.add("started", "Started", detailTime(time.Unix(0, child.CreatedAt), now), false)
					}
					break
				}
			}
			rows.group(&data, "")
			return data
		}
		data.Title = firstNonempty(chatTitle(meta), newChatTitle)
		if m.details.nerd {
			data.Icon = m.modelIcon(meta.AccountID, meta.Model)
		}
		rows.add("agent", "Agent", agentLine(meta.AgentName.String), false)
		rows.add("model", "Model", meta.Model, false)
		if meta.AccountID != "" {
			rows.add("account", "Account", m.ws.AccountName(meta.AccountID), false)
		}
		rows.group(&data, "")
		if meta.CreatedAt > 0 {
			rows.add("started", "Started", detailTime(time.Unix(0, meta.CreatedAt), now), false)
		}
		if meta.LastUsedAt > 0 {
			last = time.Unix(0, meta.LastUsedAt)
			rows.add("used", "Last used", detailTime(last, now), false)
		}
		if meta.Pinned {
			rows.add("pinned", "Pinned", "Yes", false)
		}
		if meta.ProjectPath != "" && !sameWorkspaceRoot(meta.ProjectPath, m.ws.RootPath()) {
			rows = append(rows, details.Row{ID: "folder", Label: "Folder", Value: meta.ProjectPath, Path: true})
		}
		rows.add("session", "Session ID", meta.ID, false)
	}
	if !last.IsZero() {
		data.Subtitle = "Last used " + detailTime(last, now)
	}
	rows.group(&data, "About")
	return data
}
