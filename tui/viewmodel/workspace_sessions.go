package viewmodel

import (
	"fmt"
	"strings"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// workspaceSessionCache is the shell's one read of the saved-session
// registry, shared by the Agents view's Previous agents and the Workspace
// panel's Sessions page. It caches the lightweight registry, not an
// enrichment scan that opens every session database.
type workspaceSessionCache struct {
	db       shellport.WorkspaceStore
	root     string
	readAt   time.Time
	sessions []sessiondb.SessionMeta
	err      error
	// revision advances with every read, so derived rows rebuild only when
	// the registry was read again. stale asks the next refresh to read.
	revision uint64
	stale    bool
}

// refreshWorkspaceSessions reads the registry when the cache belongs to
// another workspace, when force is set, or when it may be old. A connected
// shell's registry is a replica the core pushes; it is read again only after
// the core publishes a change. An in-process workspace is read at most once
// a second while a surface shows it.
func (m *App) refreshWorkspaceSessions(force bool) {
	cache := &m.workspaces.sessions
	if cache.db != m.ws.WorkspaceDB() || cache.root != m.ws.RootPath() {
		*cache = workspaceSessionCache{db: m.ws.WorkspaceDB(), root: m.ws.RootPath(), revision: cache.revision + 1}
	}
	if !force && !cache.stale && !cache.readAt.IsZero() {
		if _, replica := m.ws.(shellport.Replica); replica || time.Since(cache.readAt) < time.Second {
			return
		}
	}
	cache.readAt, cache.stale = time.Now(), false
	cache.sessions, cache.err = nil, nil
	if cache.db != nil {
		cache.sessions, cache.err = cache.db.ListSessions()
	}
	cache.revision++
}

// savedSession is a registry entry of the current workspace. A queued click
// from a different workspace finds nothing.
func (m *App) savedSession(id string) (sessiondb.SessionMeta, bool) {
	cache := &m.workspaces.sessions
	if id == "" || cache.db != m.ws.WorkspaceDB() || cache.root != m.ws.RootPath() {
		return sessiondb.SessionMeta{}, false
	}
	for _, meta := range cache.sessions {
		if meta.ID == id {
			return meta, true
		}
	}
	return sessiondb.SessionMeta{}, false
}

// sessionDayGroup is the sessions last used on one calendar day.
type sessionDayGroup struct {
	label    string
	sessions []sessiondb.SessionMeta
}

// sessionDayGroups buckets sessions, most recently used first as the registry lists
// them, by calendar day: today, yesterday, then the date.
func sessionDayGroups(sessions []sessiondb.SessionMeta, now time.Time) []sessionDayGroup {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	yesterday := today.AddDate(0, 0, -1)
	var groups []sessionDayGroup
	key := ""
	for _, meta := range sessions {
		day, label := "unknown", "unknown"
		if meta.LastUsedAt > 0 {
			at := time.Unix(0, meta.LastUsedAt).In(now.Location())
			start := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, now.Location())
			day, label = start.Format("2006-01-02"), start.Format("Mon Jan 2, 2006")
			switch {
			case start.Equal(today):
				label = "today"
			case start.Equal(yesterday):
				label = "yesterday"
			}
		}
		if len(groups) == 0 || day != key {
			groups = append(groups, sessionDayGroup{label: label})
			key = day
		}
		groups[len(groups)-1].sessions = append(groups[len(groups)-1].sessions, meta)
	}
	return groups
}

func (m *App) workspaceSessionItems() []statusoverview.Item {
	items := []statusoverview.Item{{ID: "previous-sessions", Label: "Previous Sessions", Header: true}}
	cache := &m.workspaces.sessions
	if cache.db != m.ws.WorkspaceDB() || cache.root != m.ws.RootPath() {
		return items
	}
	if cache.err != nil {
		return append(items, statusoverview.Item{ID: "sessions-error", Label: "Unable to load previous sessions", Summary: "Reopen Workspace to retry", Header: true})
	}
	sessions := make([]sessiondb.SessionMeta, 0, len(cache.sessions))
	for _, meta := range cache.sessions {
		if m.ws.SessionsByID()[meta.ID] == nil {
			sessions = append(sessions, meta)
		}
	}
	if len(sessions) == 0 {
		return append(items, statusoverview.Item{ID: "sessions-empty", Label: "No previous sessions yet", Header: true})
	}
	items[0].Label = fmt.Sprintf("Previous Sessions (%d)", len(sessions))
	costs := map[string]projectstore.SessionCost{}
	for _, cost := range m.hub.reads.usage.Sessions {
		costs[cost.SessionID] = cost
	}
	for _, group := range sessionDayGroups(sessions, time.Now()) {
		items = append(items, statusoverview.Item{ID: "sessions-date:" + group.label, Label: group.label, Header: true})
		for _, meta := range group.sessions {
			label := firstNonempty(meta.FirstPrompt.String, meta.LastPrompt.String, meta.ProjectName, "Untitled session")
			label = strings.Join(strings.Fields(label), " ")
			parts := []string{fmt.Sprintf("%d prompts", meta.TurnCount)}
			cost, priced := costs[meta.ID]
			if priced && cost.Requests > 0 {
				parts = append(parts, workspacehub.USD(cost.CostUSD))
			}
			if meta.LastUsedAt > 0 {
				parts = append(parts, time.Unix(0, meta.LastUsedAt).Format("15:04"))
			}
			items = append(items, statusoverview.Item{
				ID: "session:" + meta.ID, Label: firstNonempty(meta.AgentName.String, "Session"), Summary: "saved",
				Context: label, Compact: strings.Join(parts, " · "),
				Lines: []statusoverview.DetailLine{
					{Label: "First prompt", Value: meta.FirstPrompt.String},
					{Label: "Last prompt", Value: meta.LastPrompt.String},
					{Label: "Model", Value: meta.Model, Role: ui.ColorMuted},
					{Label: "Last used", Value: time.Unix(0, meta.LastUsedAt).Format("2006-01-02 15:04"), Role: ui.ColorMuted},
					{Label: "Created", Value: time.Unix(0, meta.CreatedAt).Format("2006-01-02 15:04"), Role: ui.ColorMuted},
					{Label: "Cost", Value: sessionCostText(cost, priced), Role: ui.ColorMuted},
					{Label: "Session ID", Value: meta.ID, Role: ui.ColorMuted},
				},
				PrimaryAction: "session:resume:" + meta.ID, PrimaryLabel: "Resume session", PrimaryEnabled: true,
				Actions: []statuscenter.Action{{ID: "session:clear:" + meta.ID, Label: "Clear session…", Enabled: true}},
			})
		}
	}
	return items
}

// sessionCostText is a session's recorded cost and use, sub-agents included.
func sessionCostText(cost projectstore.SessionCost, priced bool) string {
	if !priced || cost.Requests == 0 {
		return "No priced requests"
	}
	text := workspacehub.USD(cost.CostUSD) + " · " + countNoun(cost.Requests, "request")
	if span := workspacehub.DateRange(cost.First, cost.Last, time.Now()); span != "" {
		text += " · " + span
	}
	return text
}

func (m *App) resumeWorkspaceSession(id string) tea.Cmd {
	meta, ok := m.savedSession(id)
	if !ok {
		return nil
	}
	m.workspaces.resumeID = id
	cmd := m.launcherResumeSession(id, &meta)
	m.finishWorkspaceResume()
	return cmd
}

// finishWorkspaceResume hands the keyboard from the Workspace panel to the
// resumed session's composer once that session is shown. A connected shell
// shows it only after the core's inventory arrives, so this runs from tab
// activation rather than when the resume is requested.
func (m *App) finishWorkspaceResume() {
	if m.workspaces.resumeID == "" || m.ActiveSession == nil || m.ActiveSession.SessionID != m.workspaces.resumeID {
		return
	}
	m.workspaces.resumeID = ""
	if m.terminals.dock != nil {
		m.terminals.dock.ClosePanel()
	}
	m.setTermDockFocused(false)
	m.setFocusInput()
}
