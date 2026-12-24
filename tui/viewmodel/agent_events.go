package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/internal/metrics"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// memoryContextPaths collects IDE context for the memory system: the
// active editor file first, then other open editor tabs. The backend uses
// these to boost recall of memories scoped to the same paths.
func (m *App) memoryContextPaths() []string {
	if m.EditorState == nil {
		return nil
	}
	var paths []string
	if m.EditorState.ActiveView != "" {
		paths = append(paths, m.EditorState.ActiveView)
	}
	for path := range m.EditorState.Tabs {
		if path == m.EditorState.ActiveView {
			continue
		}
		if len(paths) >= 8 {
			break
		}
		paths = append(paths, path)
	}
	return paths
}

// SetCommandExampleContext sets shell-local context before the first frame.
func (m *App) SetCommandExampleContext(text string) { m.chat.commandExampleContext = text }

type inputAdmissionMsg struct {
	workspace       shellport.Workspace
	workspaceGen    uint64
	session         *workspace.Session
	intent          *session.InputAdmissionIntent
	agentID         string
	draftRevision   uint64
	draftEpoch      uint64
	input           provider.UserInput
	referenceLabels []string
	references      []sessiondb.Reference
	result          session.InputAdmissionResult
	composerWindow  *wm.FloatingWindow
	draftEditor     *ui.TextArea
	draftState      ui.TextAreaState
	submitted       time.Time
	skipHistory     bool
}

func (m *App) submitPreparedInput(sessionID string, input provider.UserInput, draftRevision uint64) tea.Cmd {
	owner := m.ws
	if owner == nil || m.agents.privacyPending == sessionID && sessionID != "" {
		return nil
	}
	n := owner.AgentMgr().Node(sessionID)
	if n == nil || n.State == nil {
		return nil
	}
	if input.EffectiveOrigin() == provider.OriginHuman && m.agentInputWaitsForPrompt(sessionID) {
		return nil
	}
	if m.chat.commandExampleContext != "" && input.EffectiveOrigin() == provider.OriginHuman {
		input.ContextParts = append(append([]string(nil), input.ContextParts...), m.chat.commandExampleContext)
	}
	if draftRevision != 0 && input.Text == m.composer.input.Value() {
		input.AttachmentSpans = m.composer.input.ReferenceTargets()
	}
	input.ActivePaths = m.memoryContextPaths()
	intent, err := owner.PrepareAgentInputAdmission(sessionID, input, draftRevision)
	if err != nil {
		if m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not send the message", err)
		}
		return nil
	}
	frontend := owner.SessionsByAgent()[sessionID]
	skipHistory := !frontend.RetainPrompts()
	labels := m.referenceLabels(input.ReferenceIDs)
	var references []sessiondb.Reference
	if frontend != nil && frontend.RefStore != nil {
		for _, id := range input.ReferenceIDs {
			if ref, ok := frontend.RefStore.Reference(id); ok {
				references = append(references, ref)
			}
		}
	}
	if m.composer.admissions == nil {
		m.composer.admissions = make(map[*session.InputAdmissionIntent]struct{})
	}
	m.composer.admissions[intent] = struct{}{}
	workspaceGen := m.workspaces.switchGen.Load()
	draftEpoch := m.composer.input.DraftEpoch()
	submitted := time.Now()
	if draftRevision != 0 {
		m.composer.input.MarkSending(draftRevision)
	}
	return func() tea.Msg {
		result := owner.CommitAgentInputAdmission(context.Background(), intent)
		return inputAdmissionMsg{workspace: owner, workspaceGen: workspaceGen, session: frontend, intent: intent,
			agentID: sessionID, draftRevision: intent.DraftRevision, draftEpoch: draftEpoch,
			input: input, referenceLabels: labels, references: references, result: result, submitted: submitted, skipHistory: skipHistory}
	}
}

func (m *App) submitComposerInput(sessionID, text string) tea.Cmd {
	screen := m.sessionComposer()
	window := m.overlayHost.Window(ui.OverlayComposer)
	if screen == nil || window == nil {
		return nil
	}
	var editor *ui.TextArea
	for _, child := range screen.Children() {
		if provider, ok := child.(ui.TextEditorProvider); ok {
			editor, _ = provider.TextEditor().(*ui.TextArea)
			break
		}
	}
	if editor == nil {
		return nil
	}
	command := m.submitTextEditorInput(sessionID, provider.PlainInput(text), editor)
	if command == nil {
		return nil
	}
	return func() tea.Msg {
		message := command()
		if admission, ok := message.(inputAdmissionMsg); ok {
			admission.composerWindow = window
			return admission
		}
		return message
	}
}

// submitTextEditorInput gives auxiliary editors the same admission owner as the
// main composer. Only an unchanged submitted draft is consumed on acceptance.
func (m *App) submitTextEditorInput(agentID string, input provider.UserInput, editor *ui.TextArea) tea.Cmd {
	state := editor.EditState()
	command := m.submitPreparedInput(agentID, input, 0)
	if command == nil {
		return nil
	}
	return func() tea.Msg {
		message := command()
		if admission, ok := message.(inputAdmissionMsg); ok {
			admission.draftEditor, admission.draftState = editor, state
			return admission
		}
		return message
	}
}

// inputAdmissionPending reports a submission from this shell that the core
// has not yet acknowledged for agentID.
func (c *composerFeature) inputAdmissionPending(agentID string) bool {
	for intent := range c.admissions {
		if intent != nil && intent.AgentID == agentID {
			return true
		}
	}
	return false
}

func (m *App) applyInputAdmission(msg inputAdmissionMsg) tea.Cmd {
	if !msg.submitted.IsZero() {
		promptAdmission.Since(msg.submitted)
	}
	if msg.composerWindow == nil && msg.draftRevision != 0 {
		m.composer.input.ClearSending(msg.draftRevision)
	}
	if _, pending := m.composer.admissions[msg.intent]; !pending || msg.intent == nil {
		return nil
	}
	if msg.workspace == nil || msg.workspace != m.ws || msg.workspaceGen != m.workspaces.switchGen.Load() ||
		msg.session == nil || m.ws.SessionsByAgent()[msg.agentID] != msg.session {
		delete(m.composer.admissions, msg.intent)
		return nil
	}
	switch msg.result.Status {
	case workspace.InputAdmissionAccepted, workspace.InputAdmissionPreservationPending, workspace.InputAdmissionQueued, workspace.InputAdmissionSteered:
		receipt := msg.result.Receipt
		queued := msg.result.Status == workspace.InputAdmissionQueued
		steered := msg.result.Status == workspace.InputAdmissionSteered
		if receipt.SessionID != msg.session.SessionID || receipt.AgentID != msg.agentID || receipt.InputID != msg.intent.InputID ||
			receipt.DraftRevision != msg.draftRevision || receipt.OwnerEpoch != msg.intent.OwnerEpoch || receipt.AcceptedAt.IsZero() ||
			// Queued input has no context revision yet; steering instead carries
			// the immutable journal event and exact run that accepted it.
			steered && (receipt.EventID == "" || receipt.RunID == "" || receipt.OwnerEpoch == 0) ||
			!queued && !steered && (!msg.intent.MatchesTurnGeneration(receipt.TurnGeneration) || receipt.ContextRevision == 0) {
			return nil
		}
		delete(m.composer.admissions, msg.intent)
		if !m.ws.ApplyAgentInputAdmission(msg.intent, msg.result, msg.input, msg.referenceLabels) {
			return nil
		}
		m.syncAgentMessages(msg.agentID, true)
		if msg.draftEditor == nil && msg.composerWindow == nil && m.ActiveSession == msg.session && m.AgentView.ActiveID() == msg.agentID &&
			m.composer.input.DraftEpoch() == msg.draftEpoch && m.composer.input.ClearInputAtRevision(msg.draftRevision) {
			m.persistComposerDraftIfChanged()
		}
		if msg.draftEditor != nil && msg.draftEditor.EditState() == msg.draftState {
			msg.draftEditor.Clear()
			if msg.composerWindow != nil && m.overlayHost.Window(ui.OverlayComposer) == msg.composerWindow {
				m.overlayHost.Close(ui.OverlayComposer)
			}
		}
		var historyCmd tea.Cmd
		if !msg.skipHistory && msg.session.RetainPrompts() {
			historyCmd = m.recordSessionPrompt(msg.session.SessionID, msg.input.Text, msg.references, msg.input.AttachmentSpans...)
		}
		if msg.result.Status == workspace.InputAdmissionPreservationPending && m.Feedback != nil {
			m.Feedback.NotifyInfo("Message saved to the conversation. The agent did not run.")
		}
		// The replicated row owns Waiting. A receipt can outlive Stop or
		// admission, so it must not make a separate promise in the footer.
		return historyCmd
	case workspace.InputAdmissionRejected:
		delete(m.composer.admissions, msg.intent)
		if m.Feedback != nil {
			if _, uncertain := errors.AsType[*coreclient.UncertainError](msg.result.Err); uncertain {
				m.Feedback.NotifyErrorDetail("Crude could not confirm that the message was sent. Check the conversation before you send it again.",
					usertext.Detail(msg.result.Err))
			} else {
				m.Feedback.NotifyFailure("Could not send the message", msg.result.Err)
			}
		}
	}
	return nil
}

func (m *App) submitSteering(sessionID, text string, refIDs []string) tea.Cmd {
	n := m.ws.AgentMgr().Node(sessionID)
	if n == nil || n.State == nil {
		return nil
	}
	if m.agentInputWaitsForPrompt(sessionID) {
		return nil
	}
	if _, connected := m.ws.(shellport.Connection); connected {
		// This explicit helper still refuses an already-idle target. An Enter
		// gesture on a running replica uses the same admission as ordinary Send;
		// only the core can decide whether that run is still accepting notes.
		if (!n.State.IsActive() || n.State.Completed || n.State.Cancelling) && !m.agentCompacting(sessionID) {
			m.Feedback.NotifyError("Could not send the note. This turn no longer accepts notes.")
			return nil
		}
		return m.submitPreparedInput(sessionID, provider.InputWithRefs(text, refIDs), m.composer.input.DraftRevision())
	}
	input := provider.InputWithRefs(text, refIDs)
	if text == m.composer.input.Value() {
		input.AttachmentSpans = m.composer.input.ReferenceTargets()
	}
	input.InternalID = fmt.Sprintf("steering-%016x", rand.Uint64())
	if m.ws == nil {
		return nil
	}
	if !m.ws.SteerAgent(sessionID, input) {
		// A manual compaction has no run to take notes: send it as ordinary
		// input, which the owner queues durably until compaction finishes.
		if m.agentCompacting(sessionID) {
			return m.submitPreparedInput(sessionID, provider.InputWithRefs(text, refIDs), m.composer.input.DraftRevision())
		}
		if m.Feedback != nil {
			m.Feedback.NotifyError("Could not send the note. This turn no longer accepts notes.")
		}
		return nil
	}

	m.composer.input.ClearInputAtRevision(m.composer.input.DraftRevision())
	m.persistComposerDraftIfChanged()
	m.syncAgentMessages(sessionID, true)
	return m.recordInputPrompt(input)
}

func (m *App) agentInputWaitsForPrompt(agentID string) bool {
	if !m.familyHasAgentPrompt(m.ws.SessionForAgent(agentID), agentID) {
		return false
	}
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Answer the agent's request before you send a message.")
	}
	return true
}

func (m *App) referenceLabels(refIDs []string) []string {
	store := m.RefStore()
	if store == nil || len(refIDs) == 0 {
		return nil
	}
	labels := make([]string, 0, len(refIDs))
	seen := make(map[string]bool, len(refIDs))
	for _, id := range refIDs {
		if id == "" || seen[id] {
			continue
		}
		ref, ok := store.Reference(id)
		if !ok || !ref.Active() || ref.DisplayName() == "" {
			continue
		}
		seen[id] = true
		labels = append(labels, ref.DisplayName())
	}
	return labels
}

func (m *App) handleAgentEvent(evt AgentEventMsg) tea.Cmd {
	return m.handleAgentDomainEvent(agentstate.Event{Type: evt.Type, Data: evt.Data, AgentID: evt.AgentID})
}

func (m *App) handleAgentEnvelope(evt turnloop.AgentEvent) tea.Cmd {
	return m.handleAgentDomainEvent(agentstate.Event{Type: evt.Type, Data: evt.Data, AgentID: evt.AgentID, Identity: evt.Identity})
}

func (m *App) handleAgentDomainEvent(evt agentstate.Event) tea.Cmd {
	// Service notices are already recorded by canonical ingress. Presentation
	// never writes their status back to the owner.
	if notice, ok := workspace.NoticeFromEvent(evt); ok {
		return m.presentAgentNotice(notice)
	}
	return m.presentAgentReduction(m.ws.ApplyAgentEvent(evt))
}

// presentAgentNotice shows one typed service notice. Local ingress and core
// subscriptions share it, so every attached shell presents notices alike.
func (m *App) presentAgentNotice(notice workspace.AgentNotice) tea.Cmd {
	switch notice.Type {
	case workspace.NoticeAttachmentExcluded, workspace.NoticeResponseContinuationUnavailable:
		return nil
	case workspace.NoticeMemorySaved:
		if notice.SummaryChanged {
			if _, remote := m.ws.(shellport.Replica); !remote {
				m.workspaces.sessions.stale = true
			}
		}
		if notice.Count > 0 {
			return m.refreshMemoryBrowser()
		}
	case workspace.NoticeAsyncCommandStatus:
		m.updateSessionBackgroundJobs(notice.AgentID, notice.Commands, time.Now())
		m.syncAgentWindowTabs()
	}
	return nil
}

// presentAgentReduction consumes committed domain changes. It may change local
// tabs, geometry, dialogs and feedback, but never replays the semantic event.
func (m *App) presentAgentReduction(change workspace.AgentReduction) tea.Cmd {
	if !change.Accepted {
		return nil
	}
	if change.EvidenceOnly {
		// Delivery settlement changes only existing evidence. It is not an
		// inventory/navigation event and must never activate or hydrate a draft.
		for _, id := range change.ChangedAgents {
			m.syncAgentMessages(id, false)
		}
		return nil
	}
	for _, id := range change.ChangedAgents {
		m.ensureAgentProjection(id)
		m.syncAgentMessages(id, change.Effects.Done != nil || change.Effects.Error != nil)
	}
	m.applyAgentEffects(change.AgentID, change.Effects)
	if change.ChildCompleted {
		if node := m.ws.AgentMgr().Node(change.AgentID); node != nil {
			m.publishSubAgentTerminalStatus(node.ID, node.Label, node.Category, node.State.Status)
		}
		m.archiveSubAgentTab(change.AgentID)
	}
	if change.Effects.Done != nil || change.Effects.Error != nil {
		m.dismissAgentPromptFor(change.AgentID)
		m.handleSubPaneCompletion(change.AgentID)
		m.endGuest(change.AgentID)
	}
	m.syncAgentWindowTabs()
	if done := change.Effects.Done; done != nil {
		var generation uint64
		if node := m.ws.AgentMgr().Node(done.AgentID); node != nil && node.State != nil {
			generation = node.State.TurnIdentity.Generation
		}
		return func() tea.Msg {
			return agentResultFeedbackMsg{agentID: done.AgentID, reason: done.Reason, generation: generation}
		}
	}
	return nil
}

// applyAgentEffects projects neutral reducer output into this shell. The
// reducer owns state transitions; it never opens a UI or calls back into it.
func (m *App) applyAgentEffects(agentID string, effects agentstate.Effects) {
	if prompt := effects.Prompt; prompt != nil {
		request := agentPromptRequest{agentID: agentID, blockID: prompt.BlockID,
			question: prompt.Question, operation: prompt.Operation, tool: prompt.Tool,
			target: prompt.Target, risk: prompt.Risk, reason: prompt.Reason, investigationPath: prompt.InvestigationPath, choices: prompt.Choices, directory: prompt.Directory,
			suggestion: prompt.Suggestion, autoReview: prompt.AutoReview, questionsJSON: prompt.QuestionsJSON}
		if prompt.IsQuestion {
			request.kind = agentPromptQuestions
			m.enqueueAgentQuestions(request)
		} else {
			request.kind = agentPromptConfirmation
			m.enqueueAgentConfirmation(request)
		}
	}
	if effects.DismissPrompt {
		m.dismissAgentPromptBlock(agentID, effects.DismissBlockID)
	}
}

func (m *App) nextThinkingPaneID(agentID string) string {
	for {
		m.thinking.paneSequence++
		paneID := fmt.Sprintf("thinking-%s-%d", agentID, m.thinking.paneSequence)
		if !m.ws.PaneMgr().Has(paneID) && !m.subPaneProjections.Has(paneID) {
			return paneID
		}
	}
}

func (m *App) handleSubPaneCompletion(agentID string) {
	n := m.ws.AgentMgr().Node(agentID)
	if n == nil {
		return
	}
	if n.State != nil && m.thinkingPaneID(n.State) != "" {
		m.dropThinkingPresentation(n.State)
		m.syncAgentMessages(agentID, false)
		return
	}

	if n.Parent != nil {
		m.subPaneProjections.InvalidateSubPane(n.Parent.ID, agentID)
	}
}

type agentResultFeedbackMsg struct {
	agentID    string
	reason     string
	generation uint64
}

func (m *App) handleAgentResultFeedback(msg agentResultFeedbackMsg) {
	node := m.ws.AgentMgr().Node(msg.agentID)
	if node == nil || node.Parent != nil || msg.reason == "" || msg.reason == "cancelled" {
		return // child terminal feedback is richer in sub_agent_completed
	}
	if msg.generation != 0 && (node.State == nil || node.State.TurnIdentity.Generation != msg.generation) {
		return // a later turn owns the selected agent now
	}
	label := m.agentLabel(node)
	if label == "" {
		label = "Main Agent"
	}
	severity := statuscenter.SeverityInfo
	message := label + " completed"
	if msg.reason != "completed" {
		severity, message = statuscenter.SeverityError, label+" "+msg.reason
	}
	m.Feedback.NotifyAgentTransient(msg.agentID, message, severity)
	if msg.reason == "completed" {
		m.offerPlanReview(msg.agentID, msg.generation)
	}
	m.forceFrame()
}

func (m *App) publishSubAgentTerminalStatus(agentID, name, category, status string) {
	if name == "" {
		if node := m.ws.AgentMgr().Node(agentID); node != nil {
			name = workspace.AgentDisplayLabel(node)
		}
	}
	if name == "" {
		name = agentID
	}
	identity := name
	if role := workspace.CategoryDisplayName(category); role != "" {
		identity += " · " + role
	}
	outcome, severity := "failed", statuscenter.SeverityError
	switch status {
	case "completed":
		outcome, severity = "completed", statuscenter.SeverityInfo
	case "cancelled":
		outcome, severity = "cancelled", statuscenter.SeverityInfo
	case "crashed":
		outcome = "crashed"
	case "failed_timeout":
		outcome = "timed out"
	case "failed_quota":
		outcome = "quota exceeded"
	case "failed_policy":
		outcome = "blocked by policy"
	}
	m.Feedback.NotifyAgentTransient(agentID, identity+" "+outcome, severity)
	m.forceFrame()
}

// agentCompacting reports a visible context compaction on the exact agent.
func (m *App) agentCompacting(agentID string) bool {
	node := m.ws.AgentMgr().Node(agentID)
	return node != nil && node.State != nil && node.State.ActiveCompaction.Phase != ""
}

var promptAdmission = metrics.NewLatency(metrics.Meta{Name: "ui.prompt", Group: metrics.GroupUI, Title: "Send to accepted",
	Help: "From Enter in the composer until Crude saved the prompt and showed it.",
	Warn: 150_000, Crit: 500_000})
