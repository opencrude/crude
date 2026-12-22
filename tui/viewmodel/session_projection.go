package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/composer"
	"crude/tui/screens/decision"
	"crude/tui/screens/sessionsettings"
	"crude/tui/screens/textoverlay"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// sessionProjection retains all TUI interaction objects that belong to one
// workspace session. The workspace owns only the corresponding domain data;
// projections are keyed by the stable Session object so switching tabs cannot
// leak dialog, form, or text-input state between conversations.
type sessionProjection struct {
	decision        *decision.Screen
	decisionAgentID string
	decisionOffer   func(focus bool)
	// decisionData is what the pending decision acts on (a new objective).
	decisionData string
	textOverlay  *textoverlay.Screen
	composer     *composer.Screen
	settings     *sessionsettings.Screen
	deck         *ui.PanelDeck
	deckHost     *ui.Host
	deckFocused  bool
	deckFocus    ui.ComponentID
}

type sessionProjectionRegistry struct {
	theme    *theme.Theme
	copyText func(string) tea.Cmd
	items    map[*workspace.Session]*sessionProjection
	// The workspace has one live jobs view. Only its chosen deck mounts it.
	jobs     *backgroundjobs.Screen
	jobsDock *sessionProjection
}

func newSessionProjectionRegistry(th *theme.Theme, copyText func(string) tea.Cmd) *sessionProjectionRegistry {
	return &sessionProjectionRegistry{
		theme:    th,
		copyText: copyText,
		items:    make(map[*workspace.Session]*sessionProjection),
		jobs:     backgroundjobs.New(th),
	}
}

func (r *sessionProjectionRegistry) Theme() *theme.Theme {
	if r == nil {
		return nil
	}
	return r.theme
}

func (r *sessionProjectionRegistry) Get(session *workspace.Session) *sessionProjection {
	if session == nil {
		return nil
	}
	if projection := r.items[session]; projection != nil {
		projection.settings.SetIncognito(session.Incognito)
		return projection
	}

	var effective, base = sessionSettingsSnapshot(session)
	settings := sessionsettings.New(r.theme, effective, base, sessionSettingsOverrides(session))
	settings.SetIncognito(session.Incognito)
	deck := ui.NewPanelDeck("session-deck", ui.NewTokenSet(r.theme))
	projection := &sessionProjection{
		decision:    decision.New(r.theme),
		textOverlay: textoverlay.New(r.theme),
		composer:    composer.New(r.theme),
		settings:    settings,
		deck:        deck,
		deckHost:    ui.NewHost(r.theme, deck),
	}
	projection.deckHost.SetPointerTextSelection(true)
	projection.deckHost.SetClipboardCopy(r.copyText)
	r.items[session] = projection
	return projection
}

func (m *App) sessionProjectionForAgent(agentID string) (*workspace.Session, *sessionProjection) {
	if m == nil || m.ws.AgentMgr() == nil || agentID == "" {
		return nil, nil
	}
	orchestrator := m.ws.AgentMgr().OrchestratorFor(agentID)
	if orchestrator == nil {
		return nil, nil
	}
	session := m.ws.SessionsByAgent()[orchestrator.ID]
	if session == nil {
		return nil, nil
	}
	if m.sessions.projections == nil {
		m.sessions.projections = newSessionProjectionRegistry(m.Theme, m.clipboardCopyCommand)
	}
	return session, m.sessions.projections.Get(session)
}

func (m *App) activeSessionProjection() *sessionProjection {
	if m == nil || m.ActiveSession == nil {
		return nil
	}
	if m.sessions.projections == nil {
		m.sessions.projections = newSessionProjectionRegistry(m.Theme, m.clipboardCopyCommand)
	}
	return m.sessions.projections.Get(m.ActiveSession)
}

func (m *App) sessionTextOverlay() *textoverlay.Screen {
	if projection := m.activeSessionProjection(); projection != nil {
		return projection.textOverlay
	}
	return nil
}

func (m *App) sessionComposer() *composer.Screen {
	if projection := m.activeSessionProjection(); projection != nil {
		return projection.composer
	}
	return nil
}

func (m *App) sessionSettings() *sessionsettings.Screen {
	if projection := m.activeSessionProjection(); projection != nil {
		return projection.settings
	}
	return nil
}

func (r *sessionProjectionRegistry) Remove(session *workspace.Session) {
	if session != nil {
		if p := r.items[session]; p != nil {
			if r.jobsDock == p {
				r.jobsDock = nil
			}
			r.jobs.ReplaceSession(session.SessionID, nil, time.Now())
			if r.jobsDock != nil {
				r.jobsDock.deckHost.MarkLayout()
			}
		}
		delete(r.items, session)
	}
}

func (r *sessionProjectionRegistry) SetTheme(th *theme.Theme) {
	if r == nil || th == nil || r.theme == th {
		return
	}
	r.theme = th
	tokens := ui.NewTokenSet(th)
	r.jobs.SetTokens(tokens)
	for _, projection := range r.items {
		if projection == nil {
			continue
		}
		if projection.deckHost != nil {
			projection.deckHost.SetTheme(th)
		}
		if projection.composer != nil {
			projection.composer.SetTokens(tokens)
		}
		if projection.textOverlay != nil {
			projection.textOverlay.SetTokens(tokens)
		}
		if projection.settings != nil {
			projection.settings.SetTokens(tokens)
		}
		if projection.decision != nil {
			projection.decision.SetTokens(tokens)
		}
	}
}

func (r *sessionProjectionRegistry) InvalidateWidthProfile() {
	if r == nil {
		return
	}
	for _, projection := range r.items {
		if projection != nil && projection.deckHost != nil {
			projection.deckHost.MarkLayout()
		}
	}
}

func (r *sessionProjectionRegistry) projectionForSettings(screen *sessionsettings.Screen) (*workspace.Session, *sessionProjection) {
	if r == nil || screen == nil {
		return nil, nil
	}
	for session, projection := range r.items {
		if projection != nil && projection.settings == screen {
			return session, projection
		}
	}
	return nil, nil
}

func (r *sessionProjectionRegistry) projectionForDecision(screen *decision.Screen) (*workspace.Session, *sessionProjection) {
	if r == nil || screen == nil {
		return nil, nil
	}
	for session, projection := range r.items {
		if projection != nil && projection.decision == screen {
			return session, projection
		}
	}
	return nil, nil
}

func (m *App) refreshSessionSettingsProjection(session *workspace.Session) {
	if session == nil {
		return
	}
	projection := m.activeSessionProjection()
	if projection == nil || m.ActiveSession != session {
		if m.sessions.projections == nil {
			m.sessions.projections = newSessionProjectionRegistry(m.Theme, m.clipboardCopyCommand)
		}
		projection = m.sessions.projections.Get(session)
	}
	effective, base := sessionSettingsSnapshot(session)
	projection.settings.ConfigureAccounts(m.ws.AllAccounts())
	projection.settings.SetInheritance(effective, base, sessionSettingsOverrides(session))
	// Refreshing retained settings must not select their tab over a decision.
	if projection.deck != nil && projection.deck.Active() != nil && projection.deck.Active().ID == sessionSettingsPanelID {
		projection.deckHost.MarkLayout()
	}
	m.refreshCapabilityPickerSession(session)
}

func (m *App) refreshAllSessionSettingsProjections() {
	for _, session := range m.ws.Sessions() {
		if m.sessions.projections != nil {
			if projection := m.sessions.projections.items[session]; projection != nil && projection.deck != nil {
				editing := false
				for _, panel := range projection.deck.Panels() {
					editing = editing || panel.ID == sessionSettingsPanelID
				}
				if editing {
					continue
				} // parent publication never consumes an open draft
			}
		}
		m.refreshSessionSettingsProjection(session)
	}
}

func sessionSettingsSnapshot(session *workspace.Session) (effective, base setting.Settings) {
	if session == nil || session.Settings == nil {
		return
	}
	return session.Settings.Effective, session.Settings.Base
}

func sessionSettingsOverrides(session *workspace.Session) map[string]setting.Category {
	if session == nil || session.Settings == nil {
		return nil
	}
	return session.Settings.Overrides
}

func (p *sessionProjection) editingSettings() bool {
	if p != nil && p.deck != nil {
		for _, panel := range p.deck.Panels() {
			if panel.ID == sessionSettingsPanelID {
				return true
			}
		}
	}
	return false
}
