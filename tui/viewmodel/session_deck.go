package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/decision"
	"crude/tui/screens/sessionsettings"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/commandrun"
)

const (
	sessionBackgroundJobsPanelID = "session-background-jobs"
	sessionSettingsPanelID       = "session-settings"
	sessionDecisionPanelID       = "session-decision"
)

func sessionBackgroundJobsPanel(screen *backgroundjobs.Screen, ownerID string) ui.PanelEntry {
	return ui.PanelEntry{
		ID: sessionBackgroundJobsPanelID, Title: "Background jobs", OwnerID: ownerID,
		Content: screen, Closable: false, Attention: screen.NeedsAttention(), Policy: ui.PanelPassive,
	}
}

// A command notice replaces the complete inventory of its owning session.
// Background work never opens a panel or changes focus on its own.
func (m *App) updateSessionBackgroundJobs(agentID string, commands []commandrun.Info, now time.Time) {
	owner, projection := m.sessionProjectionForAgent(agentID)
	if projection == nil {
		return
	}
	r := m.sessions.projections
	name := m.agentLabel(m.ws.AgentMgr().Node(agentID))
	jobs := make([]backgroundjobs.Job, 0, len(commands))
	for _, c := range commands {
		jobs = append(jobs, backgroundjobs.Job{
			SessionID: owner.SessionID, OwnerID: agentID, OwnerName: name,
			TaskID: c.TaskID, Progress: c.Progress, Handle: c.Handle, Command: c.Command,
			PID: c.PID, Status: string(c.Status), StartedAt: c.StartedAt, EndedAt: c.EndedAt,
			Duration: c.Duration, ExitCode: c.ExitCode, Error: c.Error,
		})
	}
	if r.jobs.ReplaceSession(owner.SessionID, jobs, now) {
		m.jobsChanged()
	}
}

func (m *App) jobsChanged() {
	r := m.sessions.projections
	if p := r.jobsDock; p != nil {
		if r.jobs.VisibleCount() == 0 {
			m.closeProjectionPanel(p, sessionBackgroundJobsPanelID)
		} else {
			p.deckHost.MarkLayout()
		}
	}
	m.rootHost.MarkLayout()
}

func (m *App) refreshSessionBackgroundJobs(now time.Time) {
	r := m.sessions.projections
	if r == nil {
		return
	}
	before := r.jobs.VisibleCount()
	changed := r.jobs.Refresh(now)
	if before != r.jobs.VisibleCount() || r.jobsDock != nil && (changed || before == 0) {
		m.jobsChanged()
	}
}

// A palette command enters the list. A click on the activity line only
// discloses it, leaving the composer available for a follow-up.
func (m *App) focusWorkspaceJobs() {
	r := m.sessions.projections
	if r == nil || r.jobs.VisibleCount() == 0 {
		return
	}
	if m.activeAgentTabID() == "" {
		m.switchToAgentView(r.jobs.FirstOwner())
	}
	p := m.activeSessionDeck()
	if p == nil || m.sessionDeckBlocking() {
		return
	}
	if p != r.jobsDock || p.deck.Active() == nil || p.deck.Active().Content != r.jobs {
		m.toggleJobs()
	}
	if p.deck.Active() == nil || p.deck.Active().Content != r.jobs {
		return
	}
	m.setTermDockFocused(false)
	m.FocusStack.Clear()
	p.deckFocused, p.deckFocus = true, r.jobs.ID()
	p.deckHost.MarkLayout()
	m.forceFrame()
}

func (m *App) toggleJobs() {
	p := m.activeSessionDeck()
	r := m.sessions.projections
	if p == nil || r.jobs.VisibleCount() == 0 || m.sessionDeckBlocking() {
		return
	}
	if old := r.jobsDock; old != nil {
		closing := old == p && old.deck.Active() != nil && old.deck.Active().Content == r.jobs
		m.closeProjectionPanel(old, sessionBackgroundJobsPanelID)
		if closing {
			m.forceFrame()
			return
		}
	}
	r.jobsDock = p
	p.deck.Open(sessionBackgroundJobsPanel(r.jobs, m.activeAgentTabID()))
	p.deck.Activate(sessionBackgroundJobsPanelID)
	p.deckHost.MarkLayout()
	m.forceFrame()
}

type sessionSettingsModelsResultMsg struct {
	target     *sessionsettings.Screen
	providerID string
	accountID  string
	generation uint64
	models     []setting.ModelEntry
	err        error
}

type sessionSettingsSaveResultMsg struct {
	target     *sessionsettings.Screen
	workspace  shellport.Workspace
	generation uint64
	result     workspace.SessionSettingsResult
}

func sessionSettingsPanel(screen *sessionsettings.Screen) ui.PanelEntry {
	return ui.PanelEntry{
		ID: sessionSettingsPanelID, Title: "Session Settings", Content: screen, FocusID: screen.InitialFocus(),
		Closable: true, Policy: ui.PanelInteractive, PreferredHeight: 12,
		// Wide-readable so the "inherited from workspace" trailing column on
		// each agent row stays visible without stretching to the deck edge.
		Width: ui.PanelWideReadable,
	}
}

// sessionDecisionPanel is an interactive dock, never a shell modal: the session
// change applies only on its explicit answer, so an unanswered offer (goal
// resume, plan implementation, YOLO) stays retained while every other IDE
// surface, the composer included, remains usable.
func sessionDecisionPanel(screen *decision.Screen, title string) ui.PanelEntry {
	return ui.PanelEntry{ID: sessionDecisionPanelID, Title: title, Content: screen, FocusID: screen.InitialFocus(), Closable: false, Policy: ui.PanelInteractive, PreferredHeight: 12}
}

// openProjectionPanel retains an actively used panel when a new one arrives
// automatically. The new tab is visible and marked for attention at once.
func (m *App) openProjectionPanel(projection *sessionProjection, panel ui.PanelEntry, focus bool) {
	if !focus && projection == m.activeSessionDeck() && projection.deckFocused {
		projection.deck.OpenBackground(panel)
		return
	}
	projection.deck.Open(panel)
	if focus {
		projection.deck.Activate(panel.ID)
	}
}

// openSessionDecision asks the active session one docked yes/no question
// about agentID's session; a newer question replaces an unanswered one. An
// explicit command focuses its decision; an automatic offer passes
// focus=false while the user types, so the caret and keys stay put.
func (m *App) openSessionDecision(agentID, title string, spec decision.Spec, focus bool) {
	projection := m.activeSessionProjection()
	if projection == nil || projection.decision == nil {
		return
	}
	projection.decisionOffer = nil
	projection.decision.Show(spec)
	projection.decisionAgentID, projection.decisionData = agentID, ""
	projection.deck.Close(sessionDecisionPanelID)
	m.openProjectionPanel(projection, sessionDecisionPanel(projection.decision, title), focus)
	if panel := projection.deck.Active(); panel == nil || panel.ID != sessionDecisionPanelID {
		projection.deckHost.MarkLayout()
		return
	}
	if focus && m.activeSessionDeck() == projection {
		projection.deckFocused = true
		projection.deckFocus = projection.decision.InitialFocus()
	}
	projection.deckHost.MarkLayout()
}

// Automatic offers open without taking focus. An explicit user command opens
// and focuses its own decision. The offer rechecks its source at display.
func (m *App) offerSessionDecision(present func(focus bool)) {
	if projection := m.activeSessionProjection(); projection != nil {
		projection.decisionOffer = present
		m.tickSessionDecision()
	}
}

func (m *App) tickSessionDecision() {
	if m.sessions.projections == nil {
		return
	}
	projection := m.sessions.projections.items[m.ActiveSession]
	if projection == nil || projection.decisionOffer == nil || projection.decisionAgentID != "" ||
		m.agents.prompt != nil || m.sessionDecisionPending() || !m.pointerSettled() {
		return
	}
	present := projection.decisionOffer
	projection.decisionOffer = nil
	present(false)
}

func (m *App) openSessionYoloPanel() {
	m.openSessionDecision(m.AgentView.ActiveID(), "YOLO", decision.Spec{
		Purpose: "yolo", Title: "Enable Full Access (YOLO) for this session?", Hint: "Use /yolo to restore the previous approval mode.",
		Facts: []decision.Fact{
			{Label: "Approval prompts", Value: "Allow pending and future requests"},
			{Label: "Commands / edits", Value: "No confirmation"},
			{Label: "Hard blocks", Value: "Enforced"},
			{Label: "Restore safeguards", Value: "Enforced"},
		},
		Confirm:       decision.Answer{Label: "Enable YOLO", Shortcut: "y"},
		Cancel:        decision.Answer{Label: "Cancel", Shortcut: "n"},
		ConfirmDanger: true, SemanticsLabel: "YOLO mode confirmation",
	}, true)
}

func (m *App) activeSessionDeck() *sessionProjection {
	if m.Win != nil && m.activeAgentTabID() == "" {
		return nil
	}
	projection := m.activeSessionProjection()
	if projection == nil || projection.deck == nil || projection.deckHost == nil {
		return nil
	}
	return projection
}

func (m *App) openSessionSettingsPanel() {
	projection := m.activeSessionDeck()
	if projection == nil || projection.settings == nil {
		return
	}
	m.openProjectionPanel(projection, sessionSettingsPanel(projection.settings), true)
	if panel := projection.deck.Active(); panel == nil || panel.ID != sessionSettingsPanelID {
		return
	}
	projection.deckFocused = true
	projection.deckFocus = projection.settings.InitialFocus()
	projection.deckHost.MarkLayout()
}

func (m *App) openSessionAccountPicker() tea.Cmd {
	m.openSessionSettings()
	projection := m.activeSessionDeck()
	if projection == nil || projection.settings == nil {
		return nil
	}
	cmd := projection.settings.OpenAccountPicker("default")
	projection.deckFocus = sessionsettings.ScreenID
	projection.deckHost.MarkLayout()
	return cmd
}

func (m *App) closeProjectionPanel(projection *sessionProjection, id string) {
	if id == sessionBackgroundJobsPanelID && projection != nil && m.sessions.projections.jobsDock == projection {
		m.sessions.projections.jobsDock = nil
	}
	if projection == nil || !projection.deck.Close(id) {
		return
	}
	projection.deckHost.MarkLayout()
	if panel := projection.deck.Active(); panel != nil && panel.Policy == ui.PanelBlocking {
		// A remaining request changes the deck's local focus, not the user's
		// deliberate shell focus (for example an editor or workspace panel).
		projection.deckFocus = panel.FocusID
	}
	m.normalizeSessionDeckFocus(projection)
}

func (m *App) sessionDeckFocused() bool {
	projection := m.activeSessionDeck()
	return projection != nil && projection.deckFocused && projection.deck.IsOpen()
}

func (m *App) sessionDeckBlocking() bool {
	projection := m.activeSessionDeck()
	if projection == nil {
		return false
	}
	panel := projection.deck.Active()
	return panel != nil && panel.Policy == ui.PanelBlocking
}

// sessionDecisionPending reports an unanswered consequential decision (agent
// prompt or session decision) in the active session. It is not modality: the
// human keeps every surface. It gates only automation that could otherwise
// act around the decision, such as self-control effects, a core restart, or a
// remote shell receipt that must report the decision as pending.
func (m *App) sessionDecisionPending() bool {
	if m.sessionDeckBlocking() || m.activeFamilyHasAgentPrompt() {
		return true
	}
	projection := m.activeSessionDeck()
	if projection == nil {
		return false
	}
	for _, prompt := range m.agents.stopping {
		if prompt.projection == projection {
			return true
		}
	}
	return projection.decisionAgentID != "" && projection.deck.IsOpen()
}

// sessionDeckCapturesInput reports explicit deck focus. A docked panel is
// never a shell modal: blocking agent prompts hold their owner's continuation
// and composer submission, but keys and pointers may always move to other IDE
// content. Only floating OverlayHost windows can be modal.
func (m *App) sessionDeckCapturesInput() bool {
	return m.sessionDeckFocused()
}

// focusPendingDeck answers Enter that could not send: a deck that opened
// while the user typed did not take focus, so Enter moves focus to it. Its
// choices still need Tab or a click before keys answer.
func (m *App) focusPendingDeck() {
	projection := m.activeSessionDeck()
	if projection == nil {
		return
	}
	if !m.sessionDeckBlocking() {
		for _, state := range m.agents.prompts {
			if state.inline && state.projection == projection && projection.deck.Activate(state.panelID()) {
				break
			}
		}
	}
	if !m.sessionDeckBlocking() {
		return
	}
	m.setTermDockFocused(false)
	m.FocusStack.Clear()
	projection.deckFocused, projection.deckFocus = true, projection.deck.Active().FocusID
	projection.deckHost.MarkLayout()
}

func (m *App) setSessionDeckFocused(focused bool) {
	if projection := m.activeSessionDeck(); projection != nil {
		projection.deckFocused = focused && projection.deck.IsOpen()
	}
}

func (m *App) handleSessionDeckEvent(msg tea.Msg) tea.Cmd {
	projection := m.activeSessionDeck()
	if projection == nil || !projection.deck.IsOpen() {
		return nil
	}
	before := m.deckPanelIDs()
	m.applyPendingSessionDeckFocus(projection)
	result := projection.deckHost.Handle(msg)
	if result.Action != nil {
		if m.handleTerminalAction(*result.Action) {
			m.normalizeSessionDeckFocus(projection)
			return result.Cmd
		}
		if result.Action.ID == "paneldeck.empty" {
			projection.deckFocused = false
			projection.deckFocus = ui.RootID
		}
	}
	m.reconcileClosedTerminalPanels(before)
	m.normalizeSessionDeckFocus(projection)
	return tea.Batch(result.Cmd, m.handleHostAction(result.Action))
}

func (m *App) normalizeSessionDeckFocus(projection *sessionProjection) {
	if projection == nil {
		return
	}
	panel := projection.deck.Active()
	if panel != nil && panel.Policy != ui.PanelPassive {
		return
	}
	if panel != nil && panel.ID == sessionBackgroundJobsPanelID && projection.deckFocused &&
		m.sessions.projections.jobs.ActionFocused(projection.deckHost.Focused()) {
		return
	}
	projection.deckFocused = false
	projection.deckFocus = ui.RootID
	projection.deckHost.Focus(ui.RootID)
}

func (m *App) applyPendingSessionDeckFocus(projection *sessionProjection) {
	if projection == nil || !projection.deckFocused || projection.deckFocus == ui.RootID {
		return
	}
	// Input can arrive before the first paint after a panel replacement.
	// Apply the new focus before a reused component ID can receive that key.
	projection.deckHost.Layout()
	if projection.deckHost.Focus(projection.deckFocus) {
		projection.deckFocus = ui.RootID
	}
}

func (m *App) resolveSessionDecision(msg decision.ResultMsg) tea.Cmd {
	if msg.Purpose == "stop-agent" {
		return m.resolveStopAgent(msg)
	}
	_, projection := m.sessions.projections.projectionForDecision(msg.Target)
	if projection == nil || projection.decisionAgentID == "" {
		return nil
	}
	agentID, data := projection.decisionAgentID, projection.decisionData
	if msg.Stay {
		// An answer such as Review acts and leaves the question open.
		if msg.Purpose == "implement_plan" {
			return m.resolvePlanDecision(agentID, data, msg)
		}
		return nil
	}
	projection.decisionAgentID, projection.decisionData = "", ""
	m.closeProjectionPanel(projection, sessionDecisionPanelID)
	if !msg.Confirmed {
		return nil
	}
	switch msg.Purpose {
	case "yolo":
		m.setAgentYolo(agentID, true)
	case "implement_plan":
		return m.resolvePlanDecision(agentID, data, msg)
	case "goal_replace":
		return m.goalAction(agentID, workspace.GoalReplace, data)
	case "goal_resume":
		return m.goalAction(agentID, workspace.GoalResume, "")
	}
	return nil
}

// setAgentYolo changes the owning session's policy; the session records the
// change's transcript row for every shell.
func (m *App) setAgentYolo(agentID string, enabled bool) {
	if !m.ws.SetYoloForAgent(agentID, enabled) {
		m.notifyStatus(statuscenter.SeverityError, "safety", "YOLO mode was not changed", "The owning session is no longer available.", statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: agentID})
	}
}
