package viewmodel

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/screens/decision"
	"crude/tui/screens/sessionsettings"
	"crude/tui/screens/shellchat"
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
// The passive entry joins the existing deck, never selecting over a prompt.
func (m *App) updateSessionBackgroundJobs(agentID string, commands []commandrun.Info, now time.Time) {
	owner, projection := m.sessionProjectionForAgent(agentID)
	if projection == nil {
		return
	}
	r := m.sessions.projections
	name := m.agentLabel(m.ws.AgentMgr().Node(agentID))
	// A long session can retain thousands of finished commands. Do not copy or
	// sort their payloads on every notice after they have left both tables.
	var jobs []backgroundjobs.Job
	for i := range commands {
		c := &commands[i]
		if backgroundjobs.Expired(string(c.Status), c.EndedAt, now) {
			continue
		}
		duration := c.Duration
		// Elapsed time is painted from the shared clock, not a row change.
		if c.Status == commandrun.AsyncRunning && !c.StartedAt.IsZero() {
			duration = 0
		}
		jobs = append(jobs, backgroundjobs.Job{
			SessionID: owner.SessionID, OwnerID: agentID, OwnerName: name,
			TaskID: c.TaskID, Progress: c.Progress, Handle: c.Handle, Command: c.Command,
			PID: c.PID, Status: string(c.Status), StartedAt: c.StartedAt, EndedAt: c.EndedAt,
			Duration: duration, ExitCode: c.ExitCode, Error: c.Error, Stopping: c.Stopping,
		})
	}
	// The manager lists a map. Its iteration order alone must not churn
	// the workspace table or the shared deck on every poll.
	slices.SortFunc(jobs, func(a, b backgroundjobs.Job) int { return strings.Compare(a.Handle, b.Handle) })
	if !r.jobs.ReplaceSession(owner.SessionID, jobs, now) {
		return
	}
	if projection.backgroundJobs == nil {
		projection.backgroundJobs = backgroundjobs.New(r.theme)
	}
	projection.backgroundJobs.SetJobs(jobs, now)
	m.syncJobPanel(projection, agentID)
	m.jobsChanged()
}

// syncJobPanel keeps the table of the jobs in the deck. The compact chat view
// has one control in the activity row instead, which opens the table.
func (m *App) syncJobPanel(p *sessionProjection, agentID string) {
	p.jobsBrief = m.chatBrief()
	if p.backgroundJobs.VisibleCount() == 0 {
		p.jobsOpen = false
	}
	if p.backgroundJobs.VisibleCount() == 0 || p.jobsBrief && !p.jobsOpen {
		m.closeProjectionPanel(p, sessionBackgroundJobsPanelID)
		return
	}
	p.deck.Open(sessionBackgroundJobsPanel(p.backgroundJobs, agentID))
	p.deckHost.MarkLayout()
}

// jobsSummary is the work of an agent for the control in its activity row, in
// the compact view only.
func (m *App) jobsSummary(agentID string) shellchat.JobsSummary {
	_, p := m.sessionProjectionForAgent(agentID)
	if p == nil || p.backgroundJobs == nil || p.backgroundJobs.VisibleCount() == 0 || !m.chatBrief() {
		return shellchat.JobsSummary{}
	}
	return shellchat.JobsSummary{Target: agentID, Running: p.backgroundJobs.RunningCount(), Failed: p.backgroundJobs.FailedCount(), Open: p.jobsOpen}
}

// toggleJobs opens or closes the table of the jobs of a compact chat.
func (m *App) toggleJobs(agentID string) {
	if _, p := m.sessionProjectionForAgent(agentID); p != nil && p.backgroundJobs != nil && p.backgroundJobs.VisibleCount() > 0 {
		p.jobsOpen = !p.jobsOpen
		m.syncJobPanel(p, agentID)
		m.jobsChanged()
	}
}

func (m *App) refreshSessionBackgroundJobs(now time.Time) {
	r := m.sessions.projections
	if r == nil {
		return
	}
	before := r.jobs.VisibleCount()
	r.jobs.Refresh(now)
	relayout := r.jobs.TimeOutgrown()
	for session, p := range r.items {
		if jobs := p.backgroundJobs; jobs != nil && jobs.VisibleCount() > 0 {
			count := jobs.VisibleCount()
			jobs.Refresh(now)
			if count != jobs.VisibleCount() || p.jobsBrief != m.chatBrief() {
				m.syncJobPanel(p, session.AgentID)
			} else if jobs.TimeOutgrown() {
				p.deckHost.MarkLayout()
				relayout = true
			}
		}
	}
	if relayout || before != r.jobs.VisibleCount() {
		m.jobsChanged()
	}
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
		Closable: true, Policy: ui.PanelInteractive, PreferredHeight: 12, PhonePage: true,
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
	warning := ui.ConfirmPromptWarning.Icon(m.rootHost.Tokens().NerdFont())
	m.openSessionDecision(m.AgentView.ActiveID(), "YOLO", decision.Spec{
		Purpose: "yolo", Title: warning + " Enable Full Access (YOLO) for this session?", Hint: "Use /yolo to restore the previous approval mode.",
		Facts: []decision.Fact{
			{Label: "Approval prompts", Value: "Allow current and future requests"},
			{Label: "Commands / edits", Value: "No confirmation"},
			{Label: "Hard blocks", Value: "Enforced"},
			{Label: "Restore safeguards", Value: "Enforced"},
		},
		Confirm:        decision.Answer{Label: "Enable YOLO", Shortcut: "y"},
		Cancel:         decision.Answer{Label: "Cancel", Shortcut: "n"},
		SemanticsLabel: "YOLO mode confirmation",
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
		projection.backgroundJobs.ActionFocused(projection.deckHost.Focused()) {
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
