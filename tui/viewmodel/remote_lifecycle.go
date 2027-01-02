package viewmodel

import (
	"context"
	"sync"
	"time"

	"crude/internal/damagedsession"
	"crude/tui/viewstate"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/sessionimport"
	"crude/core/shellport"
	"crude/tui/editor"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
)

type remoteSessionReadyMsg struct {
	owner     shellport.Workspace
	sequence  uint64
	result    *workspace.NewSessionResult
	local     *workspace.SessionLifecycleResult
	sessionID string
	forked    bool
	// foreign is a session of another agent that the new chat holds.
	foreign *sessionimport.Entry
	// imported names the agent program of an imported session.
	imported string
	// Keep the receiving split through both the receipt and replica delivery.
	destination paneMenuOwner
	// plan hands a reviewed revision to this exact new session.
	plan *planSettledMsg
	// ask places the new session beside the code that Ask Crude asked about.
	ask *askRequest
	// newAgent carries the role and privacy of an explicit new agent.
	newAgent newAgentRequest
	// errand marks the workspace's Errand. It opens minimized and never takes
	// the user's selection; work for it waits in App.errandOrders, not initial.
	errand bool
	// errandPolicy is the generation of Errand's policy at an automatic open of
	// Errand. Zero is an open that a person or waiting work asked for.
	errandPolicy uint64
}

// sessionLifecycleBusy reports whether a user's session request must wait for
// the one lifecycle slot. The automatic open of the workspace Errand is
// background work and yields: the user's latest request is kept and starts
// when that open settles. On a slow link the open takes seconds, and a click
// in that time must not be lost. Any other holder keeps the slot (kept=false).
func (m *App) sessionLifecycleBusy(start func() tea.Cmd) (busy, kept bool) {
	if !m.sessions.lifecyclePending && !m.workspaces.attachPending {
		return false, false
	}
	if m.errand.ensureInFlight && !m.workspaces.attachPending {
		m.sessions.noteSessionRequested()
		m.sessions.lifecycleAfterErrand = start
		return true, true
	}
	return true, false
}

// openPlanDestination creates a session, or reopens the exact destination of
// an earlier handoff that still needs confirmation.
func (m *App) openPlanDestination(plan planSettledMsg) tea.Cmd {
	if plan.owner != m.ws || plan.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.openPlanDestination(plan) }); busy {
		if !kept {
			m.Feedback.NotifyInfo("A session is still opening. Try again when it is ready.")
		}
		return nil
	}
	return m.sessionCommand(remoteSessionReadyMsg{sessionID: plan.settle.DestinationSessionID, plan: &plan})
}

func (m *App) remoteSessionCommand(sessionID string) tea.Cmd {
	return m.remoteLifecycleCommand(sessionID, newAgentRequest{})
}

// remoteLifecycleCommand opens a saved session, or creates a new one with
// the requested role and privacy when sessionID is empty.
func (m *App) remoteLifecycleCommand(sessionID string, request newAgentRequest) tea.Cmd {
	var destination paneMenuOwner
	if sessionID != "" && m.emptyPaneActive() && m.ensureMainPanes().group(m.Win.ActiveGroup()).restore != nil {
		destination = m.paneOwner(0, m.Win.ActiveGroup())
	}
	return m.startRemoteLifecycle(sessionID, request, destination)
}

func (m *App) startRemoteLifecycle(sessionID string, request newAgentRequest, destination paneMenuOwner) tea.Cmd {
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.startRemoteLifecycle(sessionID, request, destination) }); busy {
		if !kept {
			// Never drop a click silently: the open in progress is visible.
			m.Feedback.NotifyInfo("A session is already starting. Wait until it opens.")
		}
		return nil
	}
	return m.sessionCommand(remoteSessionReadyMsg{sessionID: sessionID, newAgent: request, destination: destination})
}

// sessionCommand owns one lifecycle slot through publication. A connected
// core installs on its actor. A local shell must install on Update instead.
func (m *App) sessionCommand(msg remoteSessionReadyMsg) tea.Cmd {
	m.sessions.lifecycleSequence++
	m.sessions.lifecyclePending = true
	msg.sequence, msg.owner = m.sessions.lifecycleSequence, m.ws
	if msg.plan != nil {
		msg.plan.sequence = msg.sequence
	}
	if !msg.errand {
		m.sessions.noteSessionRequested()
		if log := msg.owner.Logger(); log != nil {
			log.Info("SESSION", "open_requested", "sequence", msg.sequence, "new", msg.sessionID == "" && msg.foreign == nil)
		}
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		id := msg.sessionID
		if msg.foreign != nil {
			var err error
			if id, err = pickUpSession(ctx, msg.owner, *msg.foreign); err != nil {
				msg.result = &workspace.NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err)}
				if sourceChanged(err) {
					msg.result.Reason = historySourceName(msg.foreign.Source) + " is writing to this chat. Wait until it stops, then open the chat again."
				}
				return msg
			}
			msg.sessionID = id
		}
		if !msg.forked && msg.plan == nil && (id == "last" || id == "true") {
			metas := msg.owner.ListSessions()
			if len(metas) == 0 {
				msg.result = &workspace.NewSessionResult{Error: "No saved session is available in this project."}
				return msg
			}
			id = metas[0].ID
		}
		if local := shellport.LocalSessionOwner(msg.owner); local != nil && !msg.newAgent.incognito {
			if err := local.EnsureSessionResources(ctx); err != nil {
				msg.result = &workspace.NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err)}
				return msg
			}
			return localSessionPreparedMsg{msg, id}
		}
		switch {
		case msg.errand:
			if msg.errandPolicy != 0 {
				msg.result = msg.owner.EnsureAutomaticErrandSession(msg.errandPolicy)
			} else {
				msg.result = msg.owner.EnsureErrandSession()
			}
		case msg.forked:
			msg.result = msg.owner.ForkAgentSession(id)
		case id != "":
			msg.result = msg.owner.OpenAgentSession(id)
		default:
			msg.result = msg.owner.NewSelectedSession(msg.newAgent.lead.selection(), msg.newAgent.incognito)
		}
		return msg
	})
}

type localSessionPreparedMsg struct {
	remoteSessionReadyMsg
	id string
}

func (m *App) openLocalSession(prepared localSessionPreparedMsg) tea.Cmd {
	msg := prepared.remoteSessionReadyMsg
	if msg.owner != m.ws || msg.sequence != m.sessions.lifecycleSequence || !m.sessions.lifecyclePending ||
		m.sessions.localOpening != nil || m.asyncIOStopped.Load() {
		return nil
	}
	local := shellport.LocalSessionOwner(msg.owner)
	var op *workspace.InvocationLifecycleOperation
	var err error
	switch {
	case msg.errand:
		if msg.errandPolicy != 0 {
			op, err = local.PrepareAutomaticErrandSession(msg.errandPolicy)
		} else {
			op, err = local.PrepareErrandSession()
		}
	case msg.forked:
		op, err = local.PrepareInvocationFork(prepared.id)
	case prepared.id == "":
		op, err = local.PrepareSelectedSession(msg.newAgent.lead.selection(), msg.newAgent.incognito)
	default:
		op, err = local.PrepareInvocationSession(prepared.id, workspace.InvocationSelection{})
	}
	if err != nil {
		msg.result = local.ApplyAgentSession(workspace.SessionLifecycleResult{Err: err})
		return m.applyRemoteSession(msg)
	}
	msg.local = new(workspace.SessionLifecycleResult)
	m.sessions.localOpening = msg.local
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		*msg.local = op.Run(ctx)
		return msg
	})
}

// forkSessionCommand continues the selected conversation in a new session, in
// its own tab. The owner refuses while anything in the source is mid-flight.
func (m *App) forkSessionCommand() tea.Cmd {
	source := m.ActiveSession
	if source == nil {
		m.Feedback.NotifyError("No session is selected")
		return nil
	}
	return m.forkSession(source.SessionID)
}

// forkSession forks exactly the session the user chose, also when the request
// waits for the automatic Errand open and the selection changes meanwhile.
func (m *App) forkSession(id string) tea.Cmd {
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.forkSession(id) }); busy {
		if !kept {
			m.Feedback.NotifyInfo("Wait for the session to open, then fork it.")
		}
		return nil
	}
	return m.sessionCommand(remoteSessionReadyMsg{sessionID: id, forked: true})
}

// noteSessionRequested starts the wait that userSessionStarting reports.
func (s *sessionsFeature) noteSessionRequested() {
	if s.requestedAt.IsZero() {
		s.requestedAt = time.Now()
		s.waitNoticed = false
	}
}

// userSessionStarting reports a session the user asked for that is still
// opening, including a request that waits for the automatic Errand open.
func (m *App) userSessionStarting() bool {
	return m.sessions.lifecyclePending && !m.errand.ensureInFlight || m.sessions.lifecycleAfterErrand != nil
}

// noticeSlowSessionStart tells the user to wait when a requested session takes
// longer than a moment and the launcher, which shows its own progress, is not
// visible. The rule covers every entry point: palette, sidebar and panes.
func (m *App) noticeSlowSessionStart(now time.Time) {
	if !m.userSessionStarting() {
		m.sessions.requestedAt = time.Time{}
		return
	}
	if m.sessions.requestedAt.IsZero() || now.Sub(m.sessions.requestedAt) < time.Second ||
		m.sessions.waitNoticed || m.launcherHostVisible() {
		return
	}
	m.sessions.waitNoticed = true
	m.Feedback.NotifyInfo("Starting the session…")
}

func (m *App) applyRemoteSession(msg remoteSessionReadyMsg) tea.Cmd {
	if msg.owner != m.ws || msg.sequence != m.sessions.lifecycleSequence {
		return nil
	}
	if msg.local != nil {
		if m.sessions.localOpening != msg.local || m.asyncIOStopped.Load() {
			return nil
		}
		m.sessions.localOpening = nil
		msg.result = shellport.LocalSessionOwner(msg.owner).ApplyAgentSession(*msg.local)
	}
	if !msg.errand {
		if log := msg.owner.Logger(); log != nil && !m.sessions.requestedAt.IsZero() {
			elapsed := time.Since(m.sessions.requestedAt).Milliseconds()
			if r := msg.result; r != nil && r.Error == "" {
				log.Info("SESSION", "open_received", "sequence", msg.sequence, "elapsed_ms", elapsed,
					"inventory_ready", m.ws.AgentMgr().Node(r.OrchID) != nil)
			} else {
				reason := "no result"
				if r != nil {
					reason = r.Error
				}
				log.Warn("SESSION", "open_failed", "reason", reason, "sequence", msg.sequence, "elapsed_ms", elapsed,
					"busy", r != nil && r.Busy, "needs_account", r != nil && r.NeedsAccount, "needs_model", r != nil && r.NeedsModel)
			}
		}
		m.sessions.requestedAt = time.Time{}
	}
	if msg.plan != nil {
		if !m.sessions.lifecyclePending || msg.plan.generation != m.workspaces.switchGen.Load() {
			return nil
		}
		if msg.result != nil && msg.result.Error == "" {
			if msg.result.SessionID == "" || msg.result.OrchID == "" ||
				(msg.sessionID != "" && msg.sessionID != msg.result.SessionID) {
				m.sessions.lifecyclePending = false
				m.Feedback.NotifyError("Could not identify the new session. Try again from the plan.")
				m.reofferPlanDecision(*msg.plan)
				return nil
			}
			plan := *msg.plan
			plan.settle.DestinationSessionID = msg.result.SessionID
			plan.destinationAgentID = msg.result.OrchID
			return runPlanReviewSettlement(plan)
		}
		m.reofferPlanDecision(*msg.plan)
	}
	m.sessions.lifecyclePending = false
	if msg.errand {
		cmd := m.applyErrandEnsure(msg.result)
		if start := m.sessions.lifecycleAfterErrand; start != nil {
			m.sessions.lifecycleAfterErrand = nil
			cmd = tea.Batch(cmd, start())
		}
		return cmd
	}
	if msg.foreign != nil && msg.sessionID != "" {
		m.agents.foreign.notePickedUp(*msg.foreign, msg.sessionID)
		m.refreshWorkspaceSessions(true)
	}
	if msg.result == nil || msg.result.Error != "" {
		m.workspaces.resumeID = ""
		if msg.newAgent.afterClear {
			issue := statuscenter.OperationIssue{Title: "Conversation cleared", Summary: "Crude could not start the new chat."}
			if msg.newAgent.incognito {
				issue.Summary = "Crude could not start the new Incognito agent."
			}
			if msg.newAgent.draft != nil {
				issue.Summary += " Your prompt moves to the next agent that you start."
			}
			if msg.result != nil {
				issue.Detail = msg.result.Error
				switch {
				case msg.result.NeedsAccount:
					issue.Target = statuscenter.RepairAccounts
				case msg.result.NeedsModel:
					issue.Target = statuscenter.RepairMainAgent
				}
			}
			m.presentOperationIssue(issue)
			return nil
		}
		if msg.result != nil && msg.result.Damaged {
			m.presentOperationIssue(statuscenter.OperationIssue{Title: "Session could not be opened", Summary: damagedsession.Err.UserText(), Detail: msg.result.Error})
			return nil
		}
		if msg.result != nil && msg.result.Missing && msg.sessionID != "" && !msg.forked && msg.plan == nil {
			m.Feedback.NotifyErrorDetail("The saved session was not found. Choose another session or start a new one.", msg.result.Error)
			return nil
		}
		if msg.forked || msg.imported != "" {
			detail, reason := "Core returned no session result.", ""
			if msg.result != nil {
				detail, reason = msg.result.Error, msg.result.Reason
			}
			if msg.imported != "" {
				m.Feedback.NotifyErrorDetail(usertext.Join("Could not import the session from "+msg.imported, reason), detail)
			} else {
				m.Feedback.NotifyErrorDetail(usertext.Join("Could not fork the session", reason), detail)
			}
			return nil
		}
		if msg.sessionID == "" && msg.result != nil {
			if msg.result.NeedsAccount || msg.result.NeedsModel {
				if command, ok := m.chooseAgentAccount(msg.newAgent); ok {
					return command
				}
			}
			if msg.result.NeedsAccount {
				return m.openAISetup()
			}
			if account := msg.newAgent.lead.account; msg.result.NeedsModel && account != "" {
				m.openSettingsPage(settingsui.PageAccounts, account)
				return nil
			}
			if msg.result.NeedsModel {
				return m.openApplicationMainAgent()
			}
		}
		if msg.sessionID != "" && msg.result != nil && msg.result.NeedsAccount {
			m.showAccountRecovery(msg.sessionID, msg.result.Error)
			return nil
		}
		issue, evidence := statuscenter.OperationIssue{Title: "Session could not be opened"}, ""
		if msg.sessionID == "" && msg.foreign == nil {
			issue.Title = "Session could not be created"
		}
		if msg.result != nil {
			issue.Summary, issue.Detail = msg.result.Reason, msg.result.Error
			if issue.Summary != "" {
				issue.Detail, evidence = "", issue.Detail
			}
		}
		m.presentOperationIssueWithEvidence(issue, evidence)
		return nil
	}
	msg.newAgent.draft.deliver(msg.result.OrchID)
	m.receiveOrchestrator(msg.result.OrchID, msg.destination)
	if msg.local != nil && m.Feedback != nil {
		if err := msg.owner.LastRegistryError(); err != nil {
			m.Feedback.NotifyErrorDetail(usertext.Join("The session is open. Crude could not update the session list", usertext.Reason(err)), usertext.Detail(err))
		}
	}
	m.runDetachedAsyncCmd(m.placeCarriedDraft())
	if text := msg.newAgent.first; text != "" {
		if m.launcher.screen != nil && m.launcher.screen.Prompt() == text {
			m.launcher.screen.SetPrompt("")
		}
		m.runDetachedAsyncCmd(m.submitFirstInput(msg.result.OrchID, provider.InputWithRefs(text, nil)))
	}
	if msg.newAgent.incognito {
		m.reportIncognito()
	}
	if !msg.forked && msg.sessionID != "" && m.ActiveSession != nil && m.ActiveSession.SessionID == msg.sessionID {
		if err := m.ActiveSessionConnectionIssue(); err != nil {
			m.showAccountRecovery(msg.sessionID, err.Error())
		}
	}
	if msg.ask != nil {
		// The tab exists now, or appears when a connected core's agent
		// reaches this shell; addOrchestrator then finishes the placement.
		if m.ask.arrivals == nil {
			m.ask.arrivals = make(map[string]*askRequest)
		}
		m.ask.arrivals[msg.result.OrchID] = msg.ask
		return m.finishAskChat(msg.result.OrchID)
	}
	if msg.forked {
		m.Feedback.NotifyInfo("Opened the new session. The original is unchanged.")
	}
	if msg.imported != "" {
		m.Feedback.NotifyInfo("Opened the session from " + msg.imported + ". Your next message continues it in " + msg.imported + ".")
	}
	return nil
}

// submitFirstInput sends a new session's first message now, or once its
// session reaches this connected shell.
func (m *App) submitFirstInput(agentID string, input provider.UserInput) tea.Cmd {
	if m.ws.AgentMgr().Node(agentID) != nil {
		return m.submitPreparedInput(agentID, input, 0)
	}
	if m.composer.firstInputs == nil {
		m.composer.firstInputs = make(map[string][]provider.UserInput)
	}
	m.composer.firstInputs[agentID] = append(m.composer.firstInputs[agentID], input)
	return nil
}

// takePendingFirstInput sends the first message held for an activated tab.
func (m *App) takePendingFirstInput(agentID string) tea.Cmd {
	inputs := m.composer.firstInputs[agentID]
	if len(inputs) == 0 || m.ws.AgentMgr().Node(agentID) == nil {
		return nil
	}
	delete(m.composer.firstInputs, agentID)
	commands := make([]tea.Cmd, 0, len(inputs))
	for _, input := range inputs {
		commands = append(commands, m.submitPreparedInput(agentID, input, 0))
	}
	return tea.Sequence(commands...)
}

type remoteWorkspaceReadyMsg struct {
	owner         shellport.Workspace
	sequence      uint64
	next          shellport.Workspace
	resumeID      string
	err           error
	draftRevision uint64
	draftEpoch    uint64
	intent        *remoteWorkspaceSwitchIntent
	memory        *viewMemoryArrival
}

// attachRemoteWorkspace validates and prepares the destination without
// re-rooting or tearing down shared state. Until acknowledgement the old
// attachment remains intact. One exact intent survives asynchronous editor
// publication and each dirty decision without closing any existing views.
func (m *App) attachRemoteWorkspace(root, resumeID string) tea.Cmd {
	return m.attachWorkspaceDestination(root, resumeID, nil)
}

func (m *App) attachWorkspaceDestination(root, resumeID string, target *workspaceResourceTarget) tea.Cmd {
	if m.history.operation != nil || m.history.safetyOperation != nil {
		m.showOperationFailure("Could not switch workspaces", "Check the result in Local History before you switch.")
		return nil
	}
	m.workspaces.pruneRemotePreparations()
	if m.workspaces.switchIntent != nil || m.asyncIOStopped.Load() {
		return nil
	}
	if m.workspaceRootMatches(root) {
		if resumeID == "" && m.fileOnly() {
			return m.openEntryFolder()
		}
		if resumeID != "" {
			return m.remoteSessionCommand(resumeID)
		}
		return nil
	}
	if reason := m.settingsLeaveReason(); reason != "" {
		m.showOperationFailure("Could not switch workspaces", reason)
		return nil
	}
	_, ok := m.ws.(shellport.Connection)
	if !ok || m.workspaces.attachPending {
		return nil
	}
	if m.editor.dirtyPromptPath != "" {
		m.showOperationFailure("Could not switch workspaces", "Choose what to do with the unsaved file first.")
		return nil
	}
	if len(m.workspaces.switchPreparations) >= 4 {
		m.showOperationFailure("Could not switch workspaces", "Crude is still closing earlier connections. Try again in a moment.")
		return nil
	}
	m.workspaces.attachSequence++
	m.workspaces.switchIntent = &remoteWorkspaceSwitchIntent{owner: m.ws, sequence: m.workspaces.attachSequence, root: root, resumeID: resumeID, target: target, keepShared: make(map[*editor.Editor]workspaceSwitchEditorSeal)}
	m.workspaces.attachPending = true
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	return m.continueRemoteWorkspaceSwitch()
}

func (m *App) prepareRemoteWorkspaceAttachment(intent *remoteWorkspaceSwitchIntent) tea.Cmd {
	flush, err := m.prepareRemoteDraftFlush()
	if err != nil {
		m.cancelRemoteWorkspaceSwitch(false)
		m.showWorkspaceSwitchError(err)
		return nil
	}
	intent.editors = make(map[*editor.Editor]workspaceSwitchEditorSeal)
	for _, tab := range m.EditorState.Tabs {
		if tab != nil && tab.Editor != nil && tab.Editor.IsOpen() {
			intent.editors[tab.Editor] = switchEditorSeal(tab.Editor)
		}
	}
	intent.session, intent.draftEpoch = m.ActiveSession, m.composer.draftEpoch
	intent.drafts = make(map[string]workspaceSwitchDraftSeal)
	for session, owner := range m.composer.draftOwners {
		seal := workspaceSwitchDraftSeal{owner: owner}
		if owner.input != nil {
			seal.revision, seal.epoch = owner.input.DraftRevision(), owner.input.DraftEpoch()
		}
		intent.drafts[session] = seal
	}
	intent.attaching = true
	sequence, owner := intent.sequence, intent.owner
	root, resumeID := intent.root, intent.resumeID
	prepare := intent.prepare
	if prepare == nil {
		connection := owner.(shellport.Connection)
		prepare = func(ctx context.Context) (shellport.Workspace, error) { return connection.AttachWorkspace(ctx, root) }
	}
	draftRevision, draftEpoch := m.composer.input.DraftRevision(), m.composer.input.DraftEpoch()
	// This client's choices for the workspace it leaves are stored before the
	// destination's are read; both are captured or bound here, on Update.
	saveMemory, client := m.viewMemoryWrite(), m.composer.draftClient
	intent.agentTabs, intent.paneTabs = m.savedViews.marked.agents, m.savedViews.marked.panes
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	preparation := &remoteWorkspacePreparation{ctx: ctx, owner: owner, cancel: cancel, released: make(chan struct{}), done: make(chan struct{})}
	intent.preparation = preparation
	if m.workspaces.switchPreparations == nil {
		m.workspaces.switchPreparations = make(map[*remoteWorkspacePreparation]struct{})
	}
	m.workspaces.switchPreparations[preparation] = struct{}{}
	context.AfterFunc(ctx, preparation.abandon)
	m.workspaces.attachCancel, m.workspaces.attachPending = cancel, true
	run := func() remoteWorkspaceReadyMsg {
		defer close(preparation.done)
		var next shellport.Workspace
		err := ctx.Err()
		if err == nil {
			next, err = prepare(ctx)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = flush()
		}
		var memory *viewMemoryArrival
		if err == nil && client != nil {
			// A failed save of the old view must not block the switch.
			_ = saveMemory()
			store := viewstate.NewStore(client.store, client.attachment, draftWorkspaceID(next), sharedOpenWork(next))
			loaded, loadErr := store.Load()
			memory = &viewMemoryArrival{store: store, memory: loaded, err: loadErr}
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && m.asyncIOStopped.Load() {
			err = context.Canceled
		}
		if err == nil && !preparation.publish(next) {
			err = context.Canceled
		}
		if err != nil {
			cancel()
			if close := closePreparedWorkspace(next, owner, owner); close != nil {
				close()
			}
			next = nil
		}
		return remoteWorkspaceReadyMsg{owner: owner, sequence: sequence, next: next, resumeID: resumeID, err: err, draftRevision: draftRevision, draftEpoch: draftEpoch, intent: intent, memory: memory}
	}
	var once sync.Once
	var result remoteWorkspaceReadyMsg
	preparation.start = func() tea.Msg {
		once.Do(func() { result = run() })
		return result
	}
	return preparation.start
}

// prepareRemoteDraftFlush captures all values on Update. Background work sees
// immutable drafts and per-record locks, not mutable App/Input/session maps.
func (m *App) prepareRemoteDraftFlush() (func() error, error) {
	client := m.composer.draftClient
	if client == nil {
		return func() error { return nil }, nil
	}
	type write struct {
		record *composerDraftRecord
		raw    []byte
	}
	var writes []write
	if current := m.composerSession(); current != nil {
		m.composer.draftOwner(current)
	}
	for id, owner := range m.composer.draftOwners {
		if owner.private {
			continue
		}
		model := m.draftModel(id)
		if model == nil || owner.loading && model.DraftRevision() == owner.loadRevision {
			continue
		}
		raw, err := marshalComposerDraft(*model)
		if err != nil {
			return nil, &composerDraftIOError{record: owner.record, err: err}
		}
		writes = append(writes, write{record: owner.record, raw: raw})
	}
	return func() error {
		for _, write := range writes {
			if err := write.record.save(client, write.raw); err != nil {
				return &composerDraftIOError{record: write.record, err: err}
			}
		}
		return nil
	}, nil
}

func (m *App) applyRemoteWorkspace(msg remoteWorkspaceReadyMsg) tea.Cmd {
	if msg.owner != m.ws || msg.sequence != m.workspaces.attachSequence || msg.intent != m.workspaces.switchIntent || !m.workspaces.attachPending {
		return m.closeRemoteWorkspaceReady(msg)
	}
	if msg.err != nil {
		m.cancelRemoteWorkspaceSwitch(false)
		m.showWorkspaceSwitchError(msg.err)
		return m.closeRemoteWorkspaceReady(msg)
	}
	if msg.draftRevision != m.composer.input.DraftRevision() || msg.draftEpoch != m.composer.input.DraftEpoch() || !m.remoteWorkspaceSwitchStillSafe(msg.intent) {
		m.failRemoteWorkspaceSwitch("Work changed while Crude was opening the other workspace. Switch again when you are ready.")
		return m.closeRemoteWorkspaceReady(msg)
	}
	_, ok := msg.next.(shellport.Connection)
	_, replica := msg.next.(shellport.Replica)
	if !ok || !replica || msg.next == msg.owner || msg.intent.target != nil && msg.next.RootPath() != msg.intent.root {
		m.failRemoteWorkspaceSwitch("Crude could not open the other workspace on this connection.")
		return m.closeRemoteWorkspaceReady(msg)
	}
	if msg.intent.preparation == nil || !msg.intent.preparation.claim(msg.next) {
		m.failRemoteWorkspaceSwitch("Crude stopped opening the other workspace. You can try again.")
		return m.closeRemoteWorkspaceReady(msg)
	}
	backendID := msg.intent.backendID
	m.cancelRemoteWorkspaceSwitch(false)
	state := m.beginWorkspaceSwitch()
	m.closeWorkspaceBoundOverlays()
	m.discardTerminalUI()
	old := m.ws.(shellport.Connection)
	m.resetDesktopNotices()
	m.ws = msg.next
	m.syncPromptRecall()
	m.resetWorkspaceErrand()
	if m.remotes != nil && backendID != "" {
		m.remotes.current = backendID
	}
	if client := m.composer.draftClient; client != nil {
		m.composer.draftClient = &composerDraftClient{store: client.store, attachment: client.attachment, workspaceID: draftWorkspaceID(msg.next)}
	}
	m.savedViews.incoming = msg.memory
	m.workspaces.resourceArrival = msg.intent.target
	m.agents.pendingOrchestrators = nil
	m.composer.firstInputs = nil
	m.sessions.lifecycleSequence++
	m.sessions.lifecyclePending = false
	m.sessions.replacingTab = 0
	m.ws.SetEventBus(m.eventBus)
	m.applyThemePreset(themePresetFromSettings(m.ws.LoadAppSettings()))
	// Retire the old attachment's editor state before installing the new view:
	// finishWorkspaceSwitch queues the destination's remembered file opens.
	m.editor.saves = make(map[string]*editorSaveState)
	m.editor.live, m.editor.openRefs, m.editor.commands, m.editor.attachmentCopies = nil, nil, nil, nil
	_ = state
	m.finishWorkspaceSwitch()
	m.reportViewMemoryLoadError()
	m.applyEditorSettings(m.ws.LoadAppSettings().Editor)
	m.applySuggestionSettings(m.ws.LoadAppSettings().Prediction)
	m.applyReadingSettings(m.ws.LoadAppSettings())
	m.ws.(shellport.Replica).StartReplica()
	for _, issue := range m.ws.TakeStartupIssues() {
		m.presentOperationIssue(issue)
	}
	m.onboarding.checking = false
	manager, current, root := shellport.RemoteManager(nil), "", m.ws.RootPath()
	if m.remotes != nil {
		manager, current = m.remotes.manager, m.remotes.current
	}
	closeOld := func() tea.Msg {
		_ = old.Close()
		if manager != nil && current != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := manager.RecordUse(ctx, current, root); err != nil {
				return remoteRecordUseMsg{manager: manager, err: err}
			}
		}
		return nil
	}
	if msg.intent.target != nil {
		// Agent projections are installed by the first workspace publication.
		// Terminals already have their initial inventory; files open in parallel.
		var reveal tea.Cmd
		if msg.intent.target.kind != runningAgents {
			reveal = m.revealWorkspaceResources(msg.intent.target)
		}
		return tea.Batch(closeOld, reveal, m.onboardingCmd())
	}
	if msg.resumeID != "" {
		// The resumed session owns the lifecycle slot; the tick ensures Errand
		// after it settles.
		return tea.Batch(closeOld, m.remoteSessionCommand(msg.resumeID), m.onboardingCmd())
	}
	return tea.Batch(closeOld, m.onboardingCmd())
}

func (m *App) closeRemoteWorkspaceReady(msg remoteWorkspaceReadyMsg) tea.Cmd {
	if msg.intent != nil && msg.intent.preparation != nil {
		preparation := msg.intent.preparation
		return func() tea.Msg { preparation.abandon(); return nil }
	}
	return closePreparedWorkspace(msg.next, msg.owner, m.ws)
}

// The prepared attachment is the command's only resource. Never close a live
// current/origin owner, and never perform connection teardown on Update.
func closePreparedWorkspace(next, origin, current shellport.Workspace) tea.Cmd {
	if next == nil || next == origin || next == current {
		return nil
	}
	if connection, ok := next.(shellport.Connection); ok {
		return func() tea.Msg { _ = connection.Close(); return nil }
	}
	return nil
}

// draftWorkspaceID is the client-profile namespace of an attachment: remote
// backends namespace their IDs so two hosts never share a record.
func draftWorkspaceID(ws shellport.Workspace) string {
	if namespaced, ok := ws.(interface{ DraftWorkspaceID() string }); ok {
		return namespaced.DraftWorkspaceID()
	}
	if connection, ok := ws.(shellport.Connection); ok {
		return connection.WorkspaceID()
	}
	return ""
}

// continueStartupRestore opens the next session that an update restart
// reopens, once no other session is opening. Only one session opens at a
// time, so the queue waits for each to land. A workspace switch drops it.
func (m *App) continueStartupRestore() tea.Cmd {
	if len(m.sessions.restoreQueue) == 0 {
		return nil
	}
	if m.sessions.restoreGen != m.workspaces.switchGen.Load() {
		m.sessions.restoreQueue = nil
		return nil
	}
	if m.sessions.lifecyclePending || m.workspaces.attachPending {
		return nil
	}
	id := m.sessions.restoreQueue[0]
	m.sessions.restoreQueue = m.sessions.restoreQueue[1:]
	return m.launcherResumeSession(id, nil)
}
