package viewmodel

import (
	"crude/core/shellport"
	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/workspace/commandrun"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/input"
	"crude/tui/screens/confirmation"
	"crude/tui/screens/question"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace"
)

type agentPromptKind uint8

const (
	agentPromptConfirmation agentPromptKind = iota
	agentPromptQuestions
)

type agentPromptRequest struct {
	access            *commandrun.AccessDecision
	kind              agentPromptKind
	agentID           string
	blockID           string
	question          string
	operation         string
	investigationPath bool
	choices           []string
	directory         string
	tool              string
	target            string
	risk              string
	reason            string
	suggestion        string
	autoReview        string
	questionsJSON     string
	needsPerson       bool // no permission mode answers for the person
	open              bool // a question that the agent does not wait for
}

type agentPromptState struct {
	request         agentPromptRequest
	inspected       bool
	offerAutoReview bool
	question        *question.Screen
	confirmation    *confirmation.Screen
	inline          bool
	hidden          bool // the person put an open question aside
	projection      *sessionProjection
}

// setFloating tells the retained screen where it is shown, so Inspect agent
// appears only in the floating request window.
func (s *agentPromptState) setFloating(floating bool) {
	if s.confirmation != nil {
		s.confirmation.SetFloating(floating)
	}
	if s.question != nil {
		s.question.SetFloating(floating)
	}
}

func (s *agentPromptState) panelID() string {
	return fmt.Sprintf("agent-prompt/%d/%q/%q", s.request.kind, s.request.agentID, s.request.blockID)
}

func (m *App) enqueueAgentConfirmation(req agentPromptRequest) {
	if !req.needsPerson && m.ws.YoloForAgent(req.agentID) {
		return
	}
	m.enqueueAgentPrompt(req)
}

func (m *App) enqueueAgentQuestions(req agentPromptRequest) {
	m.enqueueAgentPrompt(req)
}

func (m *App) enqueueAgentPrompt(req agentPromptRequest) {
	if m.ws.AgentMgr() == nil || m.ws.AgentMgr().Node(req.agentID) == nil || req.blockID == "" {
		return
	}
	for _, state := range m.agents.prompts {
		if state.request.agentID == req.agentID && state.request.blockID == req.blockID {
			return
		}
	}
	state := &agentPromptState{request: req}
	_, state.projection = m.sessionProjectionForAgent(req.agentID)
	if req.kind == agentPromptQuestions {
		state.question = question.New(m.Theme)
		// Each write-in is the session composer's engine bound to the asking
		// session's attachments, which can differ from the active session.
		var store input.ReferenceStore
		if owner := m.ws.SessionForAgent(req.agentID); owner != nil && owner.RefStore != nil {
			store = owner.RefStore
		}
		state.question.SetComposerFactory(func() input.Model {
			draft := m.composer.input.NewAnswerDraft()
			draft.SetReferenceStore(store)
			return draft
		})
		count, err := state.question.ResetWithError(req.questionsJSON)
		if err != nil || count == 0 {
			detail := "question payload could not be rendered"
			if err != nil {
				detail = err.Error()
			}
			m.ws.RejectQuestion(req.agentID, req.blockID, detail)
			return
		}
	} else {
		state.confirmation = confirmation.New(m.Theme)
		m.refreshConfirmationChoices(state, true)
	}
	m.agents.prompts = append(m.agents.prompts, state)
	m.openNextAgentPrompt()
	m.sayAgentPrompt("")
}

// refreshConfirmationChoices rebuilds a confirmation when the choice that
// opens Auto Review appears or disappears. Auto Review can be turned on while
// a request waits, so the choice is decided each time a request is shown.
func (m *App) refreshConfirmationChoices(state *agentPromptState, force bool) bool {
	if state == nil || state.confirmation == nil {
		return false
	}
	offer := !state.request.needsPerson && m.autoReviewSetupAvailable(state.request.agentID, state.request.risk)
	if !force && offer == state.offerAutoReview {
		return false
	}
	req := state.request
	state.offerAutoReview = offer
	state.confirmation.Reset(confirmation.Details{
		ShellAccess: req.access != nil, Question: req.question, Operation: req.operation, Tool: req.tool, Target: req.target,
		Risk: req.risk, Reason: req.reason, Suggestion: req.suggestion, AutoReview: req.autoReview,
		OfferAutoReview: offer, InvestigationPath: req.investigationPath, Offered: req.choices, Directory: req.directory, ReviewFirst: true,
	})
	return true
}

// autoReviewSetupAvailable reports whether this request may offer the choice
// that opens the Auto Review Agent: it is off and the request is not a hard
// block that no reviewer can approve.
func (m *App) autoReviewSetupAvailable(agentID, risk string) bool {
	// Editing global defaults cannot turn on a session that explicitly chose Manual.
	if m.ws.ReviewOverrideForAgent(agentID) != "" {
		return false
	}
	return confirmation.OffersAutoReview(m.ws.LoadAppSettings().Safety.AutoPermission.Enabled == "on", risk)
}

func (m *App) openNextAgentPrompt() {
	if len(m.agents.prompts) == 0 {
		m.syncAgentPromptBlocking()
		return
	}
	now := time.Now()
	canPresent := m.canPresentAgentPrompt(now)
	canDock := m.pointerSettled()
	// Registry order is arrival order. Docked requests stay retained in their
	// family when the user leaves; only never-docked requests enter the FIFO modal.
	// Errand starts in a modal, even on its own tab. Only an explicit
	// Inspect agent action moves that exact request into the ordinary deck.
	// A deck in the visible session opens without changing keyboard focus.
	for _, state := range append([]*agentPromptState(nil), m.agents.prompts...) {
		if m.ws.AgentMgr().Node(state.request.agentID) == nil {
			m.removeAgentPrompt(state)
			continue
		}
		if state.request.kind == agentPromptConfirmation && !state.request.needsPerson && m.ws.YoloForAgent(state.request.agentID) {
			// The session wakes its own waiters. Never send YOLO as a human answer.
			m.removeAgentPrompt(state)
			continue
		}
		if m.refreshConfirmationChoices(state, false) {
			if state.inline && state.projection != nil {
				state.projection.deckHost.MarkLayout()
			} else if m.agents.prompt == state {
				// The open modal shows the old choices; present it again.
				m.overlayHost.Close(ui.OverlayAgentPrompt)
				m.agents.prompt = nil
			}
		}
		if !state.inline && !state.hidden && m.agentPromptDockable(state) && (m.agents.prompt == state || canDock) {
			if m.agents.prompt == state {
				m.overlayHost.Close(ui.OverlayAgentPrompt)
				m.agents.prompt = nil
			}
			m.openInlineAgentPrompt(state, false)
		}
	}
	if canPresent && m.agents.prompt == nil && !m.inspectedPromptVisible() && m.overlayHost != nil {
		for _, state := range m.agents.prompts {
			if state.inline || state.hidden {
				continue
			}
			m.agents.prompt = state
			if state.request.kind == agentPromptQuestions {
				m.openAgentQuestionPrompt(state)
			} else {
				m.openAgentConfirmationPrompt(state)
			}
			break
		}
	}
	m.syncAgentPromptBlocking()
}

// Floating requests may take focus only after a pause in shell input, not a
// component's cursor state. Never preempt an existing modal or pointer drag.
func (m *App) canPresentAgentPrompt(now time.Time) bool {
	if !m.shellInputQuiet(now) || !m.pointerSettled() {
		return false
	}
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			if fw.Visible() && fw.Modal() && fw.ID != string(ui.OverlayAgentPrompt) {
				return false
			}
		}
	}
	return true
}

// pointerSettled reports that no drag or pointer capture is in progress, so a
// layout change cannot move content under the pointer.
func (m *App) pointerSettled() bool {
	if m.panes.dragActive() || m.rootHost != nil && m.rootHost.HasPointerCapture() {
		return false
	}
	if m.windowManager != nil {
		if m.windowManager.IsDragging() {
			return false
		}
		for _, fw := range m.windowManager.Windows() {
			if host := windowContentHost(fw); host != nil && host.HasPointerCapture() {
				return false
			}
		}
	}
	return true
}

// agentPromptDockable reports that a request belongs in its family's visible
// deck rather than the floating prompt.
func (m *App) agentPromptDockable(state *agentPromptState) bool {
	return state.projection != nil && (!m.isErrandAgent(state.request.agentID) || state.inspected) &&
		m.agentPromptInlineEligible(state.request.agentID)
}

func (m *App) tickAgentPrompts(now time.Time) {
	if m.agents.prompt != nil || len(m.agents.prompts) == 0 || !m.pointerSettled() {
		return
	}
	canPresent := m.canPresentAgentPrompt(now)
	for _, state := range m.agents.prompts {
		if !state.inline && !state.hidden && (canPresent || m.agentPromptDockable(state)) {
			m.openNextAgentPrompt()
			return
		}
	}
}

func (m *App) agentPromptInlineEligible(agentID string) bool {
	owner := m.ws.AgentMgr().OrchestratorFor(agentID)
	if owner == nil || m.Win == nil {
		return false
	}
	for _, group := range m.Win.AllGroupIDs() {
		if m.panes.layout != nil && m.panes.layout.compact && group != m.Win.ActiveGroup() && !m.Win.IsFloating(group) {
			continue
		}
		tab := m.Win.GroupActiveTab(group)
		if tab == nil || !m.isAgentTabTitle(tab.Title) {
			continue
		}
		visible := m.ws.AgentMgr().OrchestratorFor(m.agentIDFromTabTitle(tab.Title))
		if visible != nil && owner.ID == visible.ID {
			return true
		}
	}
	return false
}

// openInlineAgentPrompt docks the request in its family's deck. With
// takeFocus false the deck is shown but the caret and keys stay where they are.
func (m *App) openInlineAgentPrompt(state *agentPromptState, takeFocus bool) {
	projection := state.projection
	if projection == nil {
		return
	}
	state.inline = true
	var content ui.Component = state.confirmation
	var focus ui.ComponentID
	label := "Confirmation"
	phase := statuscenter.AgentApproval
	if state.request.operation == conversation.ModelSwitchOperation {
		label = "Change of model"
	}
	if state.question != nil {
		phase = statuscenter.AgentQuestion
		content, focus, label = state.question, state.question.InitialFocus(), "Questions"
	} else {
		focus = state.confirmation.InitialFocus()
	}
	policy := ui.PanelBlocking
	if state.request.open {
		policy = ui.PanelInteractive
	}
	state.setFloating(false)
	name := state.request.agentID
	if node := m.ws.AgentMgr().Node(name); node != nil && node.Label != "" {
		name = node.Label
	}
	m.openProjectionPanel(projection, ui.PanelEntry{
		ID: state.panelID(), Title: name + ": " + label, OwnerID: state.request.agentID, TabStatus: agentTabStatus(phase),
		Content: content, Closable: true, Policy: policy,
		CloseAction: "agent-prompt.close", PreferredHeight: 12,
		FocusID: focus,
	}, takeFocus)
	if takeFocus && projection.deck.Active().ID == state.panelID() {
		projection.deckFocused, projection.deckFocus = true, focus
		if projection == m.activeSessionDeck() {
			m.setTermDockFocused(false)
			m.FocusStack.Clear()
		}
	}
	projection.deckHost.MarkLayout()
}

// agentPromptChanged presents a change made to a request outside its own
// events, such as an attachment that finished storing: the chip row can change
// the write-in height and the choices. Its deck or its floating window lays it
// out again and paints the new state now, not at the next pointer move.
func (m *App) agentPromptChanged(state *agentPromptState) {
	if state.inline && state.projection != nil {
		state.projection.deckHost.MarkLayout()
	}
	if m.agents.prompt == state && m.overlayHost != nil {
		if fw := m.overlayHost.Window(ui.OverlayAgentPrompt); fw != nil {
			if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
				frame.Host().MarkLayout()
			}
			fw.MarkContentDirty()
		}
	}
	m.forceFrame()
}

func (m *App) syncAgentPromptBlocking() {
	if m.OverlayState != nil {
		m.OverlayState.SetBlocking(m.agents.prompt != nil || m.activeFamilyHasAgentPrompt() ||
			(m.agentPromptInlineEligible(m.AgentView.ActiveID()) && m.sessionDeckBlocking()))
	}
}

// Pending consent blocks submission to its family, not editing the draft.
// The fence starts on arrival, independently of when the shell can show it.
func (m *App) activeFamilyHasAgentPrompt() bool {
	return m.familyHasAgentPrompt(m.ActiveSession, "")
}

func (m *App) familyHasAgentPrompt(session *workspace.Session, agentID string) bool {
	if session == nil && agentID == "" {
		return false
	}
	for _, state := range m.agents.prompts {
		if state.request.open {
			continue // the agent goes on, and so does the person
		}
		if state.request.agentID == agentID || session != nil && m.ws.SessionForAgent(state.request.agentID) == session {
			return true
		}
	}
	return false
}

func (a *agentsFeature) promptForScreen(target any) *agentPromptState {
	for _, state := range a.prompts {
		if state.confirmation != nil && target == state.confirmation || state.question != nil && target == state.question {
			return state
		}
	}
	return nil
}

func (m *App) openAgentConfirmationPrompt(state *agentPromptState) {
	focus := state.confirmation.InitialFocus()
	if state.request.operation == conversation.ModelSwitchOperation {
		m.openAgentPromptFrame(state, state.confirmation, "Change of model", focus, ui.ConfirmPromptQuestion)
		return
	}
	severity := ui.ConfirmPromptWarning
	if state.request.risk == "destructive" || state.request.risk == "blocked" {
		severity = ui.ConfirmPromptDanger
	}
	m.openAgentPromptFrame(state, state.confirmation, "Confirmation", focus, severity)
}

func (m *App) openAgentQuestionPrompt(state *agentPromptState) {
	m.openAgentPromptFrame(state, state.question, "Questions", state.question.InitialFocus(), ui.ConfirmPromptQuestion)
}

// Both placements mount the same retained screen. Navigation never rebuilds
// answers, permission choices or the read position from a second projection.
func (m *App) openAgentPromptFrame(state *agentPromptState, screen ui.Component, title string, focus ui.ComponentID, severity ui.ConfirmPromptSeverity) {
	state.setFloating(true)
	w, h := fitFloatingSize(m.width, m.height, 96, 24, 48, 12)
	frame := ui.NewWindowFrameWidget(m.Theme, ui.NewID(ui.RootID, "agent-prompt-frame"), ui.FrameDialog, title+": "+m.promptOwnerLabel(state.request.agentID), screen, nil, false, w, h)
	if state.question != nil {
		frame.Frame().SetSheetSpaced()
	}
	frame.Frame().SetIcon(severity.Icon(m.rootHost.Tokens().NerdFont()))
	switch severity {
	case ui.ConfirmPromptDanger:
		frame.Frame().SetBorderAccent(ui.ColorError)
	case ui.ConfirmPromptWarning:
		frame.Frame().SetBorderAccent(ui.ColorWarning)
	}
	frame.Host().Focus(focus)
	fw := wm.NewFloatingWindow(string(ui.OverlayAgentPrompt), title, frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true), wm.WithMinSize(minInt(48, w), minInt(12, h)), wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(fw)
	m.overlayHost.Open(ui.OverlayAgentPrompt, fw, ui.ModalDialogPolicy(), func() {})
}

func (m *App) handleAgentPromptKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.agents.prompt != nil {
		return m.forwardEventToWindowContent(m.overlayHost.Window(ui.OverlayAgentPrompt), msg)
	}
	return nil
}

// inspectPromptAgent is navigation, not an answer or permission decision. Keep
// the exact request alive and move its existing screen into its family's deck.
func (m *App) inspectPromptAgent(state *agentPromptState) {
	if state == nil || m.ws.AgentMgr().Node(state.request.agentID) == nil || state.projection == nil {
		return
	}
	state.inspected = true
	if m.agents.prompt == state {
		m.agents.prompt = nil
		m.overlayHost.Close(ui.OverlayAgentPrompt)
	}
	m.restoreAgent(state.request.agentID)
	if !state.inline {
		m.openInlineAgentPrompt(state, true)
	}
	// Preserve unrelated windows and their drafts. If one would obscure the
	// destination, raise the agent's normal tab in its own foreground pane.
	if m.Win != nil && m.windowManager != nil {
		if m.Win.IsFloating(m.Win.ActiveGroup()) {
			m.syncPaneWindows()
			m.windowManager.FocusWindow(string(paneWindowID(m.Win.ActiveGroup())))
		} else {
			for _, fw := range m.windowManager.Windows() {
				if fw.Visible() && fw.Focusable() {
					if tab := m.Win.ActiveTab(); tab != nil {
						m.openTabInWindow(tab.ID)
					}
					break
				}
			}
		}
	}
	m.syncAgentPromptBlocking()
	m.forceFrame()
}

func (m *App) inspectedPromptVisible() bool {
	for _, state := range m.agents.prompts {
		if state.inspected && state.inline && m.agentPromptInlineEligible(state.request.agentID) {
			return true
		}
	}
	return false
}

// openAutoReviewSetup opens the Auto Review Agent settings so the user can turn
// on automatic review. The request stays pending and reopens when the settings
// window closes; opening setup never answers the request and never enables YOLO.
func (m *App) openAutoReviewSetup(state *agentPromptState) {
	if state == nil {
		return
	}
	if m.agents.prompt == state {
		m.overlayHost.Close(ui.OverlayAgentPrompt)
		m.agents.prompt = nil
	}
	// A docked prompt closed its panel on the click; let it re-present.
	state.inline = false
	if cmd := m.openApplicationAgent("role/auto-review"); cmd != nil {
		m.editor.commands = append(m.editor.commands, cmd)
	}
}

// promptOwnerLabel names the chat that asks, as the list of chats does, or the
// subagent in it. The internal agent ID is not user text.
func (m *App) promptOwnerLabel(agentID string) string {
	if label := m.chatLabel(m.ws.AgentMgr().Node(agentID)); label != "" {
		return label
	}
	return "Agent"
}

func (m *App) resolvePromptConfirmation(target *confirmation.Screen, choice string) {
	state := m.agents.promptForScreen(target)
	if state == nil {
		return
	}
	if choice == confirmation.ChoiceAutoReview {
		m.openAutoReviewSetup(state)
		return
	}
	m.resolveAgentPromptConfirmation(state.request, choice)
	m.removeAgentPrompt(state)
	m.openNextAgentPrompt()
}

func (m *App) cancelPromptConfirmation(target *confirmation.Screen) {
	state := m.agents.promptForScreen(target)
	if state == nil {
		return
	}
	if state.request.access != nil {
		m.resolvePromptConfirmation(target, confirmation.ChoiceDeny)
		return
	}
	m.requestStopAgent(state.request.agentID)
}

func (m *App) resolveAgentPromptConfirmation(req agentPromptRequest, choice string) {
	if req.access != nil {
		d := *req.access
		if choice != confirmation.ChoiceAllow {
			if d.Pending == "" {
				return
			}
			d.Action = "deny"
		}
		m.runDetachedAsyncCmd(m.sendAccessDecision(d))
		return
	}
	if m.ws.ResolveConfirmation(req.agentID, req.blockID, choice) {
		m.syncAgentStatusInventory()
	} else if m.Feedback != nil {
		m.Feedback.NotifyError("Could not send your permission choice.")
	}
}

func (m *App) resolveAgentQuestion(target *question.Screen, result question.Result, cancelled bool) {
	if _, ok := m.ws.(shellport.QuestionReceipt); ok {
		cmd, err := m.prepareQuestionReply(target, result, cancelled, "")
		if err != nil {
			if m.Feedback != nil {
				m.Feedback.NotifyFailure("Could not send your answer", err)
			}
			return
		}
		// Tab-close callers cannot return a command. Deliver the same detached
		// owner-fenced receipt asynchronously; never Send on Update itself.
		bus := m.eventBus
		go func() { bus.Send(cmd()) }()
		return
	}
	state := m.agents.promptForScreen(target)
	if state == nil {
		return
	}
	req := state.request
	if !m.ws.ResolveQuestion(req.agentID, req.blockID, result.Answers, result.Questions, result.References, cancelled) {
		if m.Feedback != nil {
			m.Feedback.NotifyError("Crude did not accept your answer.")
		}
		return
	}
	m.removeAgentPrompt(state)
	m.openNextAgentPrompt()
}

// toggleQuestion puts the open question of an agent aside, or shows it again. What
// the person wrote in it stays.
func (m *App) toggleQuestion(agentID string) {
	state := m.openQuestionPrompt(agentID)
	if state == nil {
		return
	}
	state.hidden = state.inline
	if state.hidden {
		state.inline = false
		m.closeProjectionPanel(state.projection, state.panelID())
	}
	m.openNextAgentPrompt()
	if state.inline {
		m.focusPendingDeck()
	}
	m.forceFrame()
}

// questionEnter lets Enter on an empty draft go to the open question above it.
func (m *App) questionEnter(msg tea.KeyPressMsg) bool {
	if msg.Code != tea.KeyEnter || msg.Mod != 0 || m.composer.input.HasDraftText() || len(m.composer.input.ReferencedIDs()) != 0 {
		return false
	}
	if state := m.openQuestionPrompt(m.activeAgentTabID()); state == nil || !state.inline {
		return false
	}
	m.focusPendingDeck()
	return true
}

func (m *App) openQuestionPrompt(agentID string) *agentPromptState {
	for _, state := range m.agents.prompts {
		if state.request.open && state.request.agentID == agentID {
			return state
		}
	}
	return nil
}

func (m *App) removeAgentPrompt(state *agentPromptState) {
	if state == nil {
		return
	}
	if m.agents.prompt == state {
		m.agents.prompt = nil
		m.overlayHost.Close(ui.OverlayAgentPrompt)
	}
	if state.inline && state.projection != nil {
		m.closeProjectionPanel(state.projection, state.panelID())
	}
	for i, candidate := range m.agents.prompts {
		if candidate == state {
			copy(m.agents.prompts[i:], m.agents.prompts[i+1:])
			m.agents.prompts[len(m.agents.prompts)-1] = nil
			m.agents.prompts = m.agents.prompts[:len(m.agents.prompts)-1]
			break
		}
	}
	m.sayAgentPrompt("") // the next one
}

func (m *App) dismissAgentPromptFor(agentID string) {
	m.dismissAgentPromptBlock(agentID, "")
}

func (m *App) dismissAgentPromptBlock(agentID, blockID string) {
	for _, state := range append([]*agentPromptState(nil), m.agents.prompts...) {
		// The end of a turn closes what it waits for. An open question stays.
		if state.request.agentID == agentID && (blockID == "" && !state.request.open || state.request.blockID == blockID) {
			m.removeAgentPrompt(state)
		}
	}
	m.openNextAgentPrompt()
}

func (m *App) closeAgentPromptTab(id string) {
	for _, state := range m.agents.prompts {
		if state.panelID() != id {
			continue
		}
		if state.question != nil {
			m.resolveAgentQuestion(state.question, question.Result{}, true)
		} else if state.request.operation == conversation.ModelSwitchOperation {
			m.resolveModelSwitch(state, conversation.ModelSwitchCancel, false)
		} else {
			m.resolvePromptConfirmation(state.confirmation, "deny")
		}
		return
	}
}
