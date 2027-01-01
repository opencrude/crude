package viewmodel

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/details"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/projectstore"
)

type detailsFacts struct {
	title, folder, branch string
	changes, chats        int
	history               int64
	nerd                  bool
}

func (f detailsFacts) workspace() details.Data {
	var rows []details.Row
	if f.folder != "" {
		rows = append(rows, details.Row{ID: "folder", Label: "Folder", Value: f.folder, Action: true, Path: true})
	}
	add := func(id, label, value string) {
		if value != "" {
			rows = append(rows, details.Row{ID: id, Label: label, Value: value, Action: true})
		}
	}
	add("branch", "Branch", f.branch)
	if f.changes > 0 {
		add("changes", "Changes", gitCountNoun(f.changes, "file"))
	}
	if f.chats > 0 {
		add("chats", "Chats", strconv.Itoa(f.chats))
	}
	if f.history > 0 {
		add("history", "History", rendering.FormatBytes(f.history))
	}
	settings := details.Row{ID: "settings", Label: "Workspace settings", Icon: ui.SettingsIcon.ForFont(f.nerd), Action: true}
	return details.Data{Title: f.title, Subtitle: "Workspace", Icon: ui.WorkspaceIcon.ForFont(f.nerd), Groups: []details.Group{{Rows: rows}, {Rows: []details.Row{settings}}}}
}

func (m *App) syncDetailsSubject() {
	d := &m.details
	if m.detailsSubjectChanged() {
		if m.detailsPickExpired() {
			d.pick = nil
		}
		d.other = m.currentDetailsOther()
		d.review = detailsReviewState{}
		d.cancelRead()
		d.chat = m.currentDetailsChat()
		d.file = detailsFile{target: m.currentDetailsFile()}
		d.next = time.Time{}
	}
}

// refreshDetails runs only on open and at a bounded cadence, not on each
// paint. A new measurement cannot replace a live selection with the first row.
func (m *App) refreshDetails(now time.Time) {
	d := &m.details
	if !d.open || d.mount == nil || m.ws == nil {
		return
	}
	d.nerd = m.rootHost.Tokens().NerdFont()
	m.syncDetailsSubject()
	if d.chat.node != nil {
		m.publishDetails(m.chatDetails(now))
	} else if d.file.target.valid() {
		m.publishDetails(m.fileDetails(now))
	} else if d.other != (detailsOther{}) {
		m.publishDetails(m.otherDetails(now))
	} else {
		m.refreshWorkspaceDetails()
	}
	d.next = now.Add(time.Second / 2)
}

func (m *App) publishDetails(data details.Data) {
	d := &m.details
	if !d.mount.screen.SetData(data) {
		return
	}
	if d.drawer != nil {
		windowContentHost(d.drawer).MarkLayout()
		d.drawer.MarkContentDirty()
	} else {
		m.rootHost.MarkLayout()
	}
}

func (m *App) refreshWorkspaceDetails() {
	d := &m.details
	f := detailsFacts{title: m.workspaceName(), folder: m.ws.RootPath(), nerd: m.rootHost.Tokens().NerdFont(), history: d.history}
	if panel := m.git.panel; panel != nil {
		snapshot := panel.Snapshot()
		if !snapshot.Detached && snapshot.Branch != "No commits" && !strings.HasPrefix(snapshot.Branch, "detached@") {
			f.branch = snapshot.Branch
		}
		f.changes = len(snapshot.Changes)
	}
	f.chats = d.saved.count(m)
	if d.next.IsZero() || d.facts != f {
		d.facts = f
		m.publishDetails(f.workspace())
	}
}

// Count the same registry and unimported entries as Chats, without building
// or sorting the sidebar. Only open sessions need a lookup between revisions.
type detailsSavedChats struct {
	registry, foreign uint64
	total             int
	ready             bool
}

func (c *detailsSavedChats) count(m *App) int {
	cache, foreign := &m.workspaces.sessions, &m.agents.foreign
	if !c.ready || c.registry != cache.revision || c.foreign != foreign.revision {
		*c = detailsSavedChats{registry: cache.revision, foreign: foreign.revision, ready: true}
		if cache.root == m.ws.RootPath() && cache.db == m.ws.WorkspaceDB() {
			for i := range cache.sessions {
				if hasChatHistory(&cache.sessions[i]) {
					c.total++
				}
			}
		}
		if foreign.owner == m.ws {
			for i := range foreign.entries {
				if foreign.entries[i].Imported == "" {
					c.total++
				}
			}
		}
	}
	n := c.total
	for id, session := range m.ws.SessionsByID() {
		if meta, ok := m.savedSession(id); ok && hasChatHistory(&meta) {
			n--
		}
		if session != nil && !workspace.SessionIsErrand(session) {
			n++
		}
	}
	return n
}

type detailsHistoryMsg struct {
	owner            shellport.Workspace
	generation, read uint64
	bytes            int64
}

func historyBytes(report projectstore.StorageReport) int64 {
	for _, category := range report.Categories {
		if category.ID == projectstore.StorageHistory {
			return category.Bytes
		}
	}
	return 0
}

// Use Workspace's storage report and its cancellable port. Never walk the
// shell's disk, or start a periodic storage scan while the panel is open.
func (m *App) readDetailsHistory() tea.Cmd {
	d := &m.details
	if !d.open || m.ws == nil {
		return nil
	}
	if m.hub.storage != nil {
		data := m.hub.storage.Data()
		if data.Read.After(d.measured) {
			d.cancelRead()
			d.measured = data.Read
			d.history = historyBytes(data.Report)
			d.requested = true
			return nil
		}
	}
	// The unopened Storage page has a loading placeholder, not a pending read.
	if d.requested || m.hub.reads.storageBusy {
		return nil
	}
	data, ok := m.workspaceData()
	if !ok {
		return nil
	}
	d.requested = true
	d.read++
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	d.cancel = cancel
	msg := detailsHistoryMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), read: d.read}
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		report, err := data.WorkspaceStorage(ctx)
		if err != nil || ctx.Err() != nil {
			return nil
		}
		msg.bytes = historyBytes(report)
		return msg
	})
}

func (m *App) applyDetailsHistory(msg detailsHistoryMsg) {
	d := &m.details
	if !d.open || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || msg.read != d.read {
		return
	}
	d.cancel = nil
	d.history = msg.bytes
}

func (m *App) tickDetails(now time.Time) tea.Cmd {
	d := &m.details
	if !d.open || now.Before(d.next) {
		return nil
	}
	m.syncDetailsSubject()
	var cmd tea.Cmd
	switch {
	case d.chat.node != nil:
		cmd = m.readDetailsChanges()
	case d.file.target.valid():
		cmd = m.readFileDetails()
	case d.other == (detailsOther{}):
		cmd = m.readDetailsHistory()
	}
	m.refreshDetails(now)
	return cmd
}

func (m *App) detailsAction(action *ui.Action) (tea.Cmd, bool) {
	switch action.ID {
	case agentrail.ActionDetails:
		return m.toggleDetails(false), true
	case details.ActionClose:
		m.closeDetails()
		return nil, true
	case ui.ActionSplitResize:
		resize, ok := action.Payload.(ui.SplitResize)
		if !ok || resize.ID != detailsDivider {
			return nil, false
		}
		if d := &m.details; d.open && d.mount != nil && d.mount.form == detailsDock {
			d.width = min(detailsMax, max(detailsMin, d.mount.right-resize.First-1))
			m.rootHost.MarkLayout()
		}
		return nil, true
	case details.ActionOpen, details.ActionMenu:
		item, ok := action.Payload.(ui.VirtItem)
		if !ok || !m.details.open || m.details.mount == nil {
			return nil, true
		}
		if m.detailsSubjectChanged() {
			return nil, true
		}
		if action.ID == details.ActionMenu {
			screen := m.details.mount.screen
			r, _ := m.detailsRect()
			return m.openRowMenu(r, func(y int) bool { row, ok := screen.RowAt(y); return ok && row.ID == item.ID }, m.detailsMenu(item.ID)), true
		}
		if m.details.chat.node != nil {
			return m.chatDetailAction(item.ID), true
		}
		if m.details.file.target.valid() {
			return m.fileDetailAction(item.ID), true
		}
		if m.details.other != (detailsOther{}) {
			return m.otherDetailAction(item.ID), true
		}
		m.detailsDestination()
		switch item.ID {
		case "folder":
			return m.detailsFolder(m.ws.RootPath()), true
		case "branch", "changes":
			return m.openGitPanel(gitpanel.ModeChanges), true
		case "chats":
			m.setActivity(activityAgents, true)
			m.setFocusTree()
			m.rootHost.MarkLayout()
		case "history":
			return m.showWorkspacePage(workspacehub.TabStorage), true
		case "settings":
			m.openWorkspaceSettings()
		}
		return nil, true
	}
	return nil, false
}

func (m *App) detailsMenu(id string) *ui.ContextMenuState {
	data := m.details.mount.screen.Data()
	for _, g := range data.Groups {
		for _, row := range g.Rows {
			if row.ID == id {
				value := row.Value
				if value == "" {
					value = row.Label
				}
				return ui.QuickMenu(row.Label,
					ui.ContextMenuItem{Label: "Copy value", Action: func() { m.copyToClipboard(value) }},
					ui.ContextMenuItem{Label: "Copy all details", Action: func() { m.copyToClipboard(data.Text()) }},
				)
			}
		}
	}
	return nil
}
