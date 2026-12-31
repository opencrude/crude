package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
)

// workspaceSessionCache is the shell's one read of the saved-session
// registry, shared by the Agents view's Previous agents and the Workspace
// panel's Agents page. It caches the lightweight registry, not an
// enrichment scan that opens every session database.
type workspaceSessionCache struct {
	db       shellport.WorkspaceStore
	root     string
	readAt   time.Time
	sessions []sessiondb.SessionMeta
	byID     map[string]int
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
	// The panel looks up the facts for every visible saved agent. Index
	// the registry once per refresh rather than scanning it for each row.
	cache.byID = make(map[string]int, len(cache.sessions))
	for i := range cache.sessions {
		cache.byID[cache.sessions[i].ID] = i
	}
	cache.revision++
	m.activity.agents.known = false // the rail leads with the account used last
}

// savedSession is a registry entry of the current workspace. A queued click
// from a different workspace finds nothing.
func (m *App) savedSession(id string) (sessiondb.SessionMeta, bool) {
	cache := &m.workspaces.sessions
	if id == "" || cache.db != m.ws.WorkspaceDB() || cache.root != m.ws.RootPath() {
		return sessiondb.SessionMeta{}, false
	}
	if index, ok := cache.byID[id]; ok {
		return cache.sessions[index], true
	}
	return sessiondb.SessionMeta{}, false
}

// openWorkspaceAgent reopens a saved agent from the Workspace panel. Once
// it shows, the keyboard moves to its composer.
func (m *App) openWorkspaceAgent(id string) tea.Cmd {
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
