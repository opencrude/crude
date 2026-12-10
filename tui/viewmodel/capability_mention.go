package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/input"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace/promptrefs"
)

type mentionStoredMsg struct {
	target     composerTarget
	store      promptrefs.SessionStore
	generation uint64
	selection  input.MentionSelection
	ref        sessiondb.Reference
	err        error
}

func (m *App) syncComposerMentions() {
	if !m.composer.input.MentionActive() {
		return
	}
	var disabled []string
	if owner := m.ActiveSession; owner != nil && owner.Settings != nil {
		disabled = owner.Settings.Effective.SessionDisabledCapabilities
	}
	snapshot := m.capabilities.snapshot
	m.composer.input.SetMentionCatalog(snapshot.Entries, disabled, snapshot.Generation != 0)
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
}

func (m *App) storeMention(selection input.MentionSelection) tea.Cmd {
	target := m.sessionDraft()
	if target.agentID == "" || target.store() == nil || !m.composerLive(target) {
		target.model.CompleteMention(selection, sessiondb.Reference{})
		return nil
	}
	request, err := sessiondb.NewCapabilityMention(selection.Entry.MentionTarget(), selection.Entry.Name)
	if err != nil {
		target.model.CompleteMention(selection, sessiondb.Reference{})
		m.Feedback.NotifyError("Could not add the mention. Pick the item again.")
		return nil
	}
	result := mentionStoredMsg{target: target, store: target.store(), generation: m.workspaces.switchGen.Load(), selection: selection}
	return func() tea.Msg {
		result.ref, result.err = result.store.CreateReference(request)
		return result
	}
}

func (m *App) applyStoredMention(msg mentionStoredMsg) {
	current := msg.generation == m.workspaces.switchGen.Load() && m.composerLive(msg.target) &&
		msg.target.store() == msg.store && m.activeAgentTabID() == msg.target.agentID && m.focusTarget() == FocusInput
	if current {
		accepted := msg.target.model.CompleteMention(msg.selection, msg.ref)
		if m.rootHost != nil {
			m.rootHost.MarkLayout()
		}
		if accepted {
			m.composerChanged(msg.target)
			return
		}
		if msg.err != nil && msg.selection.Revision == msg.target.model.DraftRevision() {
			m.Feedback.NotifyErrorDetail("Could not add the mention. Pick the item again.", usertext.Detail(msg.err))
		}
	}
	if msg.ref.Active() {
		m.runDetachedAsyncCmd(func() tea.Msg {
			_ = msg.store.DeleteReference(msg.ref.ID)
			return nil
		})
	}
}

func (m *App) openCapabilityMention(ref sessiondb.Reference) tea.Cmd {
	target, err := ref.CapabilityMention()
	if err != nil {
		m.Feedback.NotifyError("This capability is no longer available. Open Settings to check it.")
		return nil
	}
	return m.resolveCapabilityReveal(target.Kind, target.ID, target.Revision)
}

type capabilityRevealMsg struct {
	generation, sequence uint64
	recipient            string
	kind                 captypes.Kind
	id, revision         string
	snapshot             captypes.Snapshot
	err                  error
}

func (m *App) resolveCapabilityReveal(kind captypes.Kind, id, revision string) tea.Cmd {
	if m.ws == nil {
		return nil
	}
	owner := m.ws
	m.capabilities.revealSequence++
	result := capabilityRevealMsg{generation: m.workspaces.switchGen.Load(), sequence: m.capabilities.revealSequence,
		recipient: m.activeAgentTabID(), kind: kind, id: id, revision: revision}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		result.snapshot, result.err = owner.CapabilityRuntimeSnapshot(ctx)
		return result
	})
}

func (m *App) applyCapabilityReveal(msg capabilityRevealMsg) tea.Cmd {
	if msg.generation != m.workspaces.switchGen.Load() || msg.sequence != m.capabilities.revealSequence ||
		msg.recipient != m.activeAgentTabID() {
		return nil
	}
	if msg.err == nil {
		m.applyObservedCapabilitySnapshot(msg.snapshot, nil, false)
		for _, entry := range m.capabilities.snapshot.Entries {
			if entry.Kind == msg.kind && entry.ID == msg.id && entry.MentionRevision == msg.revision {
				scope := setting.Scope(entry.Origin)
				if scope == "" {
					scope = setting.ScopeApplication
				}
				win := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
				if win == nil {
					m.openSettings(scope)
				} else if body := m.settingsSurface(win); body != nil && body.Model().Scope() != scope {
					m.Feedback.NotifyError("Close Settings, then open the capability again.")
					return nil
				}
				return m.openCapabilityManager(entry.Kind, "", entry.ID)
			}
		}
	}
	m.Feedback.NotifyError("This capability is no longer available. Open Settings to check it.")
	return nil
}
