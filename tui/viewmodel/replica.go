package viewmodel

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/core/shellport"
	"crude/types/statuscenter"
	"crude/types/voicelink"
	"crude/workspace"
)

// applyReplicaChanges is the sole connected-state installation path. Core
// reductions are presentation evidence, never ingress for another reducer.
func (m *App) applyReplicaChanges(msg shellport.ReplicaChangesMsg) tea.Cmd {
	if msg.Owner != m.ws {
		return nil
	}
	replica, ok := m.ws.(shellport.Replica)
	if !ok {
		return nil
	}
	// A replica installs conversation batches rather than replaying local
	// Done events. Never read an old answer aloud just because a tab reopened.
	voiceOwner := m.activeAgentTabID()
	if m.voice.running() {
		voiceOwner = m.voice.agentID
	}
	var previous uint64
	var wasActive bool
	if n := m.ws.AgentMgr().Node(voiceOwner); n != nil && n.State != nil {
		previous = n.State.TurnIdentity.Generation
		wasActive = n.IsActive()
	}
	applied := replica.ApplyReplicaChanges(msg)
	for id, seed := range applied.Conversations {
		if len(seed.Messages) < initialChatProjectionThreshold {
			continue
		}
		node := m.ws.AgentMgr().Node(id)
		if node == nil || node.State == nil || node.State.Messages == nil {
			continue
		}
		m.ensureAgentProjection(id)
		if p := m.subPaneProjections.Existing(id); p != nil {
			m.queueInitialChatProjection(id, p, node.State.Messages, false, seed)
		}
	}
	m.plans.reviewChanged()
	var commands []tea.Cmd
	focus := ""
	var arrival *workspaceResourceTarget
	if applied.Initial {
		arrival, m.workspaces.resourceArrival = m.workspaces.resourceArrival, nil
		if arrival == nil {
			focus = m.initialAgentFocus(applied.Attached)
			if focus == "" {
				commands = append(commands, m.returnToChat())
			}
		}
	}
	for _, id := range applied.Attached {
		activate := id == focus
		errand := workspace.SessionIsErrand(m.ws.SessionsByAgent()[id])
		if errand {
			// The workspace agent is permanent background inventory. It must
			// never replace the launcher or the user's selected tab.
			activate = false
		}
		if destination, pending := m.agents.pendingOrchestrators[id]; pending {
			m.receiveOrchestrator(id, destination)
		} else {
			m.addOrchestrator(id, activate)
		}
		commands = append(commands, m.takePendingFirstInput(id))
	}
	for id, destination := range m.agents.pendingOrchestrators {
		if m.ws.AgentMgr().Node(id) != nil {
			m.receiveOrchestrator(id, destination)
			commands = append(commands, m.takePendingFirstInput(id))
		}
	}
	if arrival != nil && arrival.kind == runningAgents {
		commands = append(commands, m.revealWorkspaceResources(arrival))
	}
	// Retire removed owners before installing notices for replacement sessions.
	if applied.SessionsChanged {
		for session := range m.sessions.projections.items {
			if m.ws.SessionsByID()[session.SessionID] != session {
				m.sessions.projections.Remove(session)
				m.jobsChanged()
			}
		}
	}
	for _, id := range applied.Attached {
		m.syncAccessPrompt(id)
	}
	for _, notice := range applied.Notices {
		commands = append(commands, m.presentAgentNotice(notice))
	}
	for _, reduction := range applied.Reductions {
		commands = append(commands, m.presentAgentReduction(reduction))
	}
	if voiceOwner != "" && !applied.Initial {
		if n := m.ws.AgentMgr().Node(voiceOwner); n != nil && n.State != nil {
			done := !n.IsActive() && (n.IsCompleted() || m.ws.AgentActivity(voiceOwner).Status.Phase == statuscenter.AgentCompleted)
			if m.voice.activity == voicelink.ActivityConverse || m.voice.activity == "" && m.voice.reading != "" || done && (wasActive || n.State.TurnIdentity.Generation > previous) {
				commands = append(commands, m.followVoiceReply(voiceOwner, done))
			}
		} else if m.voice.agentID == voiceOwner {
			m.stopVoice()
		}
	}
	commands = append(commands, m.sendHeldSpeech())
	m.endOrphanedVoiceJob()
	for _, follow := range applied.Follow {
		switch change := follow.(type) {
		case shellport.GitSnapshotChangedMsg:
			if change.Owner != m.ws || m.git.panel == nil {
				continue
			}
			if m.git.repository != "" {
				m.requestGitSnapshot(time.Now())
				continue
			}
			if change.Stale {
				m.git.panel.SetStatusStale(true)
				m.projectGitAllChanges(true)
			}
			if !change.Stale {
				m.presentGitSnapshot(change.Snapshot)
			}
		case shellport.BoardSnapshotFreshnessMsg:
			if change.Owner == m.ws && (change.Stale || m.boardBrowser != nil) {
				m.ensureBoardBrowser().UpdateTopicStatus(change.Stale, change.Snapshot)
			}
		default:
			_, command := m.update(follow)
			commands = append(commands, command)
		}
	}
	if m.ActiveSession != nil && m.ws.SessionsByID()[m.ActiveSession.SessionID] != m.ActiveSession {
		m.ActiveSession = nil
	}
	if applied.SessionsChanged {
		m.finishUnusedAgentCloses()
		for id, draft := range m.composer.draftOwners {
			session := m.ws.SessionsByID()[id]
			if session == nil && draft.private {
				delete(m.composer.draftOwners, id)
				continue
			}
			if session != nil && session.Incognito != draft.private {
				draft.private = session.Incognito
				draft.epoch++
				draft.persisted = nil
				draft.inFlight = nil
				draft.queued = nil
				draft.loading = false
				m.agents.foldRevision++ // the old persisted tab choice must disappear
				if draft.private && draft.record != nil && m.composer.draftClient != nil {
					draft.record = m.composer.draftClient.privateBoundary(draft.record)
					commands = append(commands, m.forgetPrivateDraft(draft.record))
				}
			}
		}
	}
	if applied.RegistryChanged {
		// The tabs show the titles, also while no list of chats is on the screen.
		m.workspaces.sessions.stale = true
		m.refreshWorkspaceSessions(false)
	}
	m.syncAgentWindowTabs()
	m.refreshActivityList()
	m.drainLSPDiagnostics()
	if applied.SessionsChanged && m.ActiveSession != nil {
		// Background session/reference publications cannot rebuild a retained
		// editable deck. Opening or explicit save/reset owns draft installation.
		projection := m.activeSessionProjection()
		if !projection.editingSettings() {
			m.refreshSessionSettingsProjection(m.ActiveSession)
		}
	}
	return tea.Batch(commands...)
}

// initialAgentFocus picks the agent an attaching shell shows first: the one
// this client last had selected, else the first one it did not minimize.
// Agents this client minimized never open by themselves; when every agent is
// minimized the shell stays on the workspace home.
func (m *App) initialAgentFocus(attached []string) string {
	candidate := func(id string) bool {
		return m.ws.AgentMgr().Node(id) != nil && !m.AgentView.IsHidden(id) && !workspace.SessionIsErrand(m.ws.SessionsByAgent()[id])
	}
	if remembered := m.savedViews.agent; remembered != "" && slices.Contains(attached, remembered) && candidate(remembered) {
		return remembered
	}
	for _, id := range attached {
		if candidate(id) {
			return id
		}
	}
	return ""
}

// SetReturnToChat makes this shell open the chat again that this client had on
// the screen. A phone stops the page of an app at any time, so its shell goes
// on where the person was; a new terminal window starts at the home.
func (m *App) SetReturnToChat() { m.savedViews.returnToChat = true }

func (m *App) returnToChat() tea.Cmd {
	again := m.savedViews.returnToChat && m.savedViews.agentShown && !m.AgentView.IsHidden(m.savedViews.agent)
	m.savedViews.returnToChat = false
	id, ok := session.OfRootAgent(m.savedViews.agent)
	if !again || !ok {
		return nil
	}
	return m.remoteSessionCommand(id)
}

// CloseWorkspaceAttachment releases this shell only, including after switching.
func (m *App) CloseWorkspaceAttachment() error {
	m.cancelRemoteWorkspaceSwitch(false)
	if connection, ok := m.ws.(shellport.Connection); ok {
		return connection.Close()
	}
	return nil
}
