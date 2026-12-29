package viewmodel

import (
	"encoding/json"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/decision"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/agentstate"
)

// stopAgentOverlay asks before a run stops.
const stopAgentOverlay ui.OverlayID = "stop-agent-confirm"

// Each question owns a fresh screen, so a delayed answer cannot settle a
// replacement question or displace another session decision.
type stopPrompt struct {
	target     stopTarget
	projection *sessionProjection // nil when the agent has no visible deck
}

func (p stopPrompt) panelID() string { return "stop-agent/" + p.target.agent }

// stopTarget binds consent to one run, not to whatever work the agent
// happens to own when the user answers.
type stopTarget struct {
	agent, operation, incident, block string
	workspace, turn, recovery         uint64
}

func (target stopTarget) key() string {
	if target.agent == "" {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%q:%q:%q:%q", target.workspace, target.turn, target.recovery, target.agent, target.operation, target.incident, target.block)
}

func (m *App) currentStopTarget(id string) stopTarget {
	if !m.canCancelAgent(id) {
		return stopTarget{}
	}
	state := m.ws.AgentMgr().Node(id).State
	target := stopTarget{agent: id, workspace: m.workspaces.switchGen.Load(),
		turn: state.TurnIdentity.Generation, operation: state.ActiveCompaction.OperationID, block: state.PendingBlockID}
	if incident, ok := state.ActionableRecovery(); ok {
		target.incident, target.recovery = incident.ID, incident.Generation
	}
	return target
}

// handleCancel runs the composer's Esc ladder. Esc frees the text area before
// it cancels anything: an active selection is dropped first, then a visible
// command list closes, then the draft is cleared, and only then does Esc ask
// to stop the turn of the selected agent, the one whose tab or pane has focus.
// Agents in other tabs and panes keep running: each is stopped from its own
// pane or with Stop current run. Esc with nothing to stop is a no-op: it
// reports nothing and never re-enters a stopping boundary.
func (m *App) handleCancel() tea.Cmd {
	if m.composer.input.HasInputSelection() {
		m.composer.input.ClearInputSelection()
		return nil
	}
	if m.composer.input.DismissMentions() {
		if m.rootHost != nil {
			m.rootHost.MarkLayout()
		}
		return nil
	}
	if m.composer.input.DismissSlashSuggestions() {
		return nil
	}
	if m.composer.input.Value() != "" {
		m.composer.input.ClearDraft()
		return nil
	}
	if n := m.AgentView.ActiveNode(); n != nil {
		m.requestStopAgent(n.ID)
	}
	return nil
}

// Esc and every Stop current run item share this exact-run decision.
func (m *App) requestStopAgent(agentID string) {
	target := m.currentStopTarget(agentID)
	if target.agent == "" {
		return
	}
	m.closeFinishedStopPrompt()
	prompt := stopPrompt{target: target}
	if m.agentPromptInlineEligible(agentID) && !m.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		_, prompt.projection = m.sessionProjectionForAgent(agentID)
	}
	for screen, previous := range m.agents.stopping {
		if previous.target != target {
			continue
		}
		if previous.projection != prompt.projection {
			// A repeated request can come from another tab. Retire the
			// hidden question and its result before presenting a new one.
			m.closeStopPrompt(screen, previous)
			break
		}
		if prompt.projection != nil && prompt.projection.deck.Activate(prompt.panelID()) {
			m.focusStopPrompt(prompt.projection, screen)
		}
		return
	}
	if m.ws.AppDefaults().UI.SkipAgentStopConfirmation {
		m.stopAgentRun(target)
		return
	}
	keep := "Keep running"
	if target.incident != "" {
		keep = "Keep for retry"
	}
	hint := "This ends the run. You can still read the conversation and send a new message."
	if target.operation != "" && agentstate.IsSessionCompactionTrigger(m.ws.AgentMgr().Node(agentID).State.ActiveCompaction.Trigger) {
		hint = "This stops compaction and cancels all waiting messages. You can still read them in chat."
	}
	screen := decision.New(m.Theme)
	screen.Show(decision.Spec{
		Purpose: "stop-agent", Title: "Stop " + m.promptOwnerLabel(agentID) + "?",
		Hint:    hint,
		Confirm: decision.Answer{Label: "Stop"}, Cancel: decision.Answer{Label: keep},
		RememberLabel: "Stop and do not ask again", ConfirmDanger: true, ReadingLayout: true,
		SemanticsLabel: "Stop agent",
	})
	if m.agents.stopping == nil {
		m.agents.stopping = make(map[*decision.Screen]stopPrompt)
	}
	m.agents.stopping[screen] = prompt
	if projection := prompt.projection; projection != nil {
		panel := sessionDecisionPanel(screen, "Stop agent")
		panel.ID, panel.OwnerID, panel.FocusID = prompt.panelID(), agentID, screen.InitialFocus()
		if active := projection.deck.Active(); active != nil && active.Policy == ui.PanelBlocking {
			// Esc on a permission request must preserve the unanswered request.
			panel.Policy = active.Policy
		}
		projection.deck.Open(panel)
		projection.deck.Activate(panel.ID)
		m.focusStopPrompt(projection, screen)
		return
	}

	screen.SetSurfaceBackground(ui.PlacementSurface(true))
	w, h := fitFloatingSize(m.width, m.height, 68, 12, 32, 8)
	frame := ui.NewWindowFrameWidget(m.Theme, "stop-agent/frame", ui.FrameDialog, "Stop agent", screen, nil, false, w, h)
	frame.Frame().SetIcon(ui.ConfirmPromptWarning.Icon(m.rootHost.Tokens().NerdFont()))
	frame.Frame().SetBorderAccent(ui.ColorWarning)
	frame.Host().Focus(screen.InitialFocus())
	fw := wm.NewFloatingWindow(string(stopAgentOverlay), "Stop agent", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.RegisterContentHandler(stopAgentOverlay, func(_ *ui.OverlayHost, window *wm.FloatingWindow, _, _ int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(window, msg)
	})
	m.overlayHost.Open(stopAgentOverlay, fw, ui.ModalDialogPolicy(), func() { delete(m.agents.stopping, screen) })
	m.forceFrame()
}

func (m *App) focusStopPrompt(projection *sessionProjection, screen *decision.Screen) {
	if projection == m.activeSessionDeck() {
		m.setTermDockFocused(false)
		m.FocusStack.Clear()
		projection.deckFocused, projection.deckFocus = true, screen.InitialFocus()
	}
	projection.deckHost.MarkLayout()
	m.forceFrame()
}

func (m *App) closeStopPrompt(screen *decision.Screen, prompt stopPrompt) {
	delete(m.agents.stopping, screen)
	if prompt.projection != nil {
		m.closeProjectionPanel(prompt.projection, prompt.panelID())
	} else {
		m.overlayHost.Close(stopAgentOverlay)
	}
	m.forceFrame()
}

func (m *App) resolveStopAgent(msg decision.ResultMsg) tea.Cmd {
	prompt, ok := m.agents.stopping[msg.Target]
	if !ok {
		return nil
	}
	m.closeStopPrompt(msg.Target, prompt)
	if !msg.Confirmed || !m.stopAgentRun(prompt.target) || !msg.Remember {
		return nil
	}
	// Stop immediately. Saving the preference must neither delay nor replay it.
	return m.saveRememberedChoice("skip_agent_stop_confirmation", json.RawMessage("true"),
		func() bool { return !m.asyncIOStopped.Load() }, func() tea.Cmd { return nil }, func() {})
}

func (m *App) stopAgentRun(target stopTarget) bool {
	if target != m.currentStopTarget(target.agent) || !m.cancelAgentTurn(target.agent) {
		return false
	}
	m.dismissAgentPromptFor(target.agent)
	if target.agent == m.voice.agentID {
		m.voice.stopped = target.turn
	}
	return true
}

// closeFinishedStopPrompt removes the question when the run ended by itself.
func (m *App) closeFinishedStopPrompt() {
	for screen, prompt := range m.agents.stopping {
		if prompt.target != m.currentStopTarget(prompt.target.agent) {
			m.closeStopPrompt(screen, prompt)
		}
	}
}

// canCancelAgent is the single cancel precondition for every entry point
// (Esc, palette, menus, prompts): live work, or a recovery parked for retry.
func (m *App) canCancelAgent(agentID string) bool {
	node := m.ws.AgentMgr().Node(agentID)
	return node != nil && node.State.CanStop()
}

// cancelAgentTurn stops agentID's current work and reports whether there was
// any. An idle, stopping or finished agent is left untouched: entering the
// stopping presentation without a run would never receive the terminal
// acknowledgement that clears it.
func (m *App) cancelAgentTurn(agentID string) bool {
	if agentID == "" || !m.canCancelAgent(agentID) {
		return false
	}
	state := m.ws.AgentMgr().Node(agentID).State
	if status, ok := state.ActionableRecovery(); ok {
		if cancel := m.ws.PrepareCancelAgentRecovery(agentID, status.ID, status.Generation); cancel != nil {
			m.ws.BeginAgentCancellation(agentID)
			m.dropThinkingPresentation(state)
			m.syncAgentMessages(agentID, true)
			generation := m.workspaces.switchGen.Load()
			m.runDetachedAsyncCmd(func() tea.Msg {
				return recoveryCancelResultMsg{agentID: agentID, incidentID: status.ID, generation: generation, err: cancel()}
			})
			return true
		}
	}
	m.ws.BeginAgentCancellation(agentID)
	m.dropThinkingPresentation(state)
	m.syncAgentMessages(agentID, true)
	m.ws.CancelAgent(agentID)
	return true
}
