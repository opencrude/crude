package viewmodel

import (
	"slices"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/transcript"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace"
)

// Shell-local panes borrow the exact owner's canonical Conversation. The
// message ID holds the pane at its transcript position without copying text
// into a second store or changing what goes to the model or the session DB.
type thinkingPresentationKey struct {
	session *workspace.Session
	agent   *agentstate.State
	thought string
}

func (m *App) thinkingKey(agent *agentstate.State) thinkingPresentationKey {
	return thinkingPresentationKey{session: m.ws.SessionForAgent(agent.ID), agent: agent}
}
func (m *App) thinkingPaneID(agent *agentstate.State) string {
	if agent == nil {
		return ""
	}
	key := m.thinkingKey(agent)
	for owner, pane := range m.thinking.presentations {
		if owner.session == key.session && owner.agent == agent && !pane.Done {
			return pane.ID
		}
	}
	return ""
}

// Get looks up an inline pane, including thinking panes owned by this shell.
func (m *App) Get(id string) *subpane.SubPane {
	for _, pane := range m.thinking.presentations {
		if pane.ID == id {
			return pane
		}
	}
	return m.ws.PaneMgr().Get(id)
}

// dropThinkingPresentation ends the agent's live pane. Expanded done panes
// stay until the user collapses them.
func (m *App) dropThinkingPresentation(agent *agentstate.State) {
	if agent == nil {
		return
	}
	for key, pane := range m.thinking.presentations {
		if key.agent == agent && !pane.Done {
			m.dropThinkingPane(key)
		}
	}
}

func (m *App) dropThinkingPane(key thinkingPresentationKey) {
	pane := m.thinking.presentations[key]
	if pane == nil {
		return
	}
	delete(m.thinking.presentations, key)
	m.subPaneProjections.Remove(pane.ID)
	m.restoreThinkingRows(m.subPaneProjections, pane.ID)
}

// clearThinkingPresentationOwner releases shell state for an exact removed
// agent. Workspace switches can instead discard the entire local registry.
func (m *App) clearThinkingPresentationOwner(agent *agentstate.State) {
	for key := range m.thinking.presentations {
		if key.agent == agent {
			m.dropThinkingPane(key)
		}
	}
}

func (m *App) restoreThinkingRows(reg *subPaneProjectionRegistry, paneID string) {
	for _, projection := range reg.projections {
		projection.renderer.RemoveThinkingPane(paneID)
	}
	for _, child := range reg.owners {
		m.restoreThinkingRows(child, paneID)
	}
}
func (t *thinkingFeature) present(renderer *chatprojection.Renderer, conversation *transcript.Conversation) {
	var panes map[string]string
	for key, pane := range t.presentations {
		if key.agent.Messages == conversation {
			if panes == nil {
				panes = make(map[string]string)
			}
			panes[key.thought] = pane.ID
		}
	}
	renderer.SetThinkingPanes(panes)
}
func (m *App) syncLocalThinking(reg *subPaneProjectionRegistry, pane *subpane.SubPane) bool {
	t := &m.thinking
	for key, local := range t.presentations {
		if local != pane {
			continue
		}
		p := reg.Get(pane.ID, subpane.PaneThinking)
		p.localThinking = true
		source := key.agent.Messages
		if len(p.renderer.Messages()) > 0 && p.renderer.SourceVersion() == source.Version() && p.renderer.SourceGeneration() == source.SourceGeneration() {
			return true // no change since the last frame
		}
		var thought conversation.Message
		found := false
		if pane.Done {
			thought, found = m.chatCanonicalMessage(key.agent, key.thought)
		} else if active, ok := source.ActiveThinking(); ok && active.InternalID == key.thought {
			thought, found = active, true
		}
		if found {
			p.renderer.SyncMessages([]conversation.ChatMessage{chatMessageFromCanonical(thought)}, source.Version(), source.SourceGeneration())
		}
		return true
	}
	return false
}

// reconcileThinkingPresentation assigns the active thought to either the strip
// or a pane, and gives each explicitly expanded settled thought its own pane.
// This runs on conversation sync and disclosure, never on a paint tick.
func (m *App) reconcileThinkingPresentation(agent *agentstate.State, renderer *chatprojection.Renderer) {
	active, live := agent.Messages.ActiveThinking()
	live = live && !agent.Cancelling && active.Content != ""
	owner := m.thinkingKey(agent)
	activeKey := owner
	activeKey.thought = active.InternalID
	if live && active.ThinkingDisplay.Kind.HasCompactPreview() {
		if expanded, chosen := renderer.DisclosureChoice(active.InternalID); chosen {
			live = expanded
		} else if m.thinking.presentations[activeKey] == nil {
			width := m.thinkingPreviewWidth(agent.ID)
			live = width > 0 && chatprojection.ThinkingExceedsPreview(active.Content, active.ThinkingDisplay.Start, width)
		}
	}
	expanded := renderer.ExpandedThoughts()
	for key, pane := range m.thinking.presentations {
		if key.agent != agent {
			continue
		}
		keep := live && key.thought == active.InternalID && !pane.Done
		keep = keep || pane.Done && slices.Contains(expanded, key.thought)
		if key.session != owner.session || !keep {
			m.dropThinkingPane(key)
		}
	}
	if live && m.thinking.presentations[activeKey] == nil {
		m.installThinkingPane(activeKey, active)
	}
	for _, id := range expanded {
		key := owner
		key.thought = id
		if m.thinking.presentations[key] == nil {
			if thought, ok := m.chatCanonicalMessage(agent, id); ok && thought.Role == conversation.RoleThinking && !thought.ThinkingActive {
				m.installThinkingPane(key, thought)
			}
		}
	}
	m.thinking.present(renderer, agent.Messages)
}

func (m *App) installThinkingPane(key thinkingPresentationKey, thought conversation.Message) {
	pane := &subpane.SubPane{ID: m.nextThinkingPaneID(key.agent.ID), Type: subpane.PaneThinking,
		Title: "Thinking", Messages: key.agent.Messages, StartTime: thought.Time}
	if !thought.ThinkingActive {
		pane.Done, pane.Title = true, "Thought"
		pane.EndTime = thought.Time.Add(thought.ThinkingDuration)
		if thought.ThinkingInterrupted {
			pane.Status = chatprojection.ThoughtInterrupted
		}
	}
	if m.thinking.presentations == nil {
		m.thinking.presentations = make(map[thinkingPresentationKey]*subpane.SubPane)
	}
	m.thinking.presentations[key] = pane
}

// thinkingPreviewWidth uses the thought owner's geometry where available. A
// background child otherwise uses its parent's embedding width, not the
// selected split's width. Raw thinking does not need geometry at all.
func (m *App) thinkingPreviewWidth(id string) int {
	if m.panes.layout != nil {
		for node := m.ws.AgentMgr().Node(id); node != nil; node = node.Parent {
			view := m.panes.layout.agentViews[node.ID]
			if view == nil {
				continue
			}
			for _, group := range m.panes.layout.groups {
				if group.view == view && group.chat.W > 0 {
					_, width := ui.ContentInset(group.chat.W, m.Theme.Spacing.PadLR)
					return width
				}
			}
			if view.reflowInnerW > 0 {
				return view.reflowInnerW
			}
		}
		if len(m.panes.layout.groups) > 1 {
			return 0
		}
	}
	_, inner := ui.ContentInset(m.mainPaneBounds().W, m.Theme.Spacing.PadLR)
	return inner
}

// tryRenderThought admits one Markdown job for this shell. Open panes retry on
// the shared pending-frame path. No frame waits for the lane and no app keeps
// a queue of obsolete thought revisions.
func (m *App) tryRenderThought(work func()) bool {
	if m.asyncIOStopped.Load() || !m.thinking.renderBusy.CompareAndSwap(false, true) {
		return false
	}
	m.runDetachedAsyncCmd(func() tea.Msg {
		defer m.thinking.renderBusy.Store(false)
		work()
		return nil // the pane adopts the immutable result on its next frame
	})
	return true
}
