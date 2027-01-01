package viewmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/screens/launcher"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
)

type capabilityOperation struct {
	target *settingsui.Model
	cancel context.CancelFunc
}

type capabilityPollMsg struct {
	generation uint64
	sequence   uint64
}

type capabilityContextMsg struct {
	generation uint64
	owner      *workspace.Session
	agentID    string
	draft      string
	revision   uint64
	epoch      uint64
	reference  sessiondb.Reference
	result     settingsui.CapabilityResultMsg
}

type capabilitySnapshotMsg struct {
	generation uint64
	sequence   uint64
	snapshot   captypes.Snapshot
	err        error
}

func (m *App) capabilitySnapshotCmd() tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	if owner == nil {
		return nil
	}
	if m.capabilities.snapshotCancel != nil {
		m.capabilities.snapshotCancel()
	}
	m.capabilities.snapshotSequence++
	sequence := m.capabilities.snapshotSequence
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	m.capabilities.snapshotCancel = cancel
	return func() tea.Msg {
		defer cancel()
		snapshot, err := owner.CapabilitySnapshot(ctx)
		return capabilitySnapshotMsg{generation: generation, sequence: sequence, snapshot: snapshot, err: err}
	}
}

func (m *App) applyCapabilitySnapshot(message capabilitySnapshotMsg) {
	if message.generation != m.workspaces.switchGen.Load() || message.sequence != m.capabilities.snapshotSequence {
		return
	}
	m.capabilities.snapshotCancel = nil
	// An explicit refresh supersedes periodic observations already in flight.
	if m.launcher.capabilityCancel != nil {
		m.launcher.capabilityCancel()
		m.launcher.capabilityCancel = nil
	}
	m.launcher.capabilitySequence++
	m.applyObservedCapabilitySnapshot(message.snapshot, message.err, true)
}

func (m *App) applyObservedCapabilitySnapshot(snapshot captypes.Snapshot, err error, projectLauncher bool) {
	if err != nil {
		if snapshot.Generation == 0 {
			snapshot = m.capabilities.snapshot
		}
		snapshot.Error = err.Error()
	} else if snapshot.Generation == 0 {
		return
	}
	if snapshot.Generation < m.capabilities.snapshot.Generation {
		return
	}
	if reflect.DeepEqual(snapshot, m.capabilities.snapshot) {
		// A new home screen still needs the retained snapshot even when shared
		// runtime state did not change while the previous home was unmounted.
		if projectLauncher {
			m.projectLauncherCapabilities(snapshot)
		}
		return
	}
	m.capabilities.snapshot = snapshot
	m.capabilities.activity = observedTools(snapshot)
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	if m.workspaceHubShown() {
		m.syncToolPage()
	}
	m.syncComposerMentions()
	if m.capabilities.picker != nil {
		m.capabilities.picker.screen.SetSnapshot(snapshot)
		m.invalidateCapabilityPicker()
	}
	if projectLauncher && m.launcher.screen != nil {
		m.projectLauncherCapabilities(m.capabilities.snapshot)
	}
	for _, body := range m.settings.pages {
		body.Model().SetCapabilitySnapshot(m.capabilities.snapshot)
		m.markSettingsChanged(body)
	}
}

func (m *App) projectLauncherCapabilities(snapshot captypes.Snapshot) {
	if m.launcher.screen == nil {
		return
	}
	bindings := make([]captypes.AgentBinding, 0, len(snapshot.Bindings))
	for _, binding := range snapshot.Bindings {
		if m.ws.AgentTurnActive(binding.AgentID) {
			bindings = append(bindings, binding)
		}
	}
	snapshot.Bindings = bindings
	m.launcher.screen.SetCapabilities(snapshot)
	m.rootHost.MarkLayout()
}

type launcherCapabilitiesMsg struct {
	screen              *launcher.Screen
	workspace, sequence uint64
	snapshot            captypes.Snapshot
	err                 error
}

func (m *App) launcherCapabilitiesCmd(now time.Time) tea.Cmd {
	// Settings and the composer also observe this workspace. An active
	// agent removes the launcher screen; only its optional projection depends
	// on that screen, never scheduling the shared runtime observation.
	if m.ws == nil || m.launcher.capabilityCancel != nil || now.Sub(m.launcher.capabilityAt) < 2*time.Second {
		return nil
	}
	m.launcher.capabilityAt = now
	m.launcher.capabilitySequence++
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	m.launcher.capabilityCancel = cancel
	owner, screen, generation, sequence := m.ws, m.launcher.screen, m.workspaces.switchGen.Load(), m.launcher.capabilitySequence
	return func() tea.Msg {
		defer cancel()
		snapshot, err := owner.CapabilityRuntimeSnapshot(ctx)
		return launcherCapabilitiesMsg{screen: screen, workspace: generation, sequence: sequence, snapshot: snapshot, err: err}
	}
}

func (m *App) capabilityObservationVisible() bool {
	// The Workspace count also needs live connections while a file is active.
	if m.footerScreen != nil && !m.footerScreen.Bounds().Empty() {
		return true
	}
	if m.launcherHostVisible() || m.activeSettingsPage() != nil || m.activeSettingsDeck() != nil || m.capabilities.picker != nil {
		return true
	}
	return m.composer.input.MentionActive() || m.activeAgentTabID() != "" || m.workspaceHubShown()
}

func (m *App) applyLauncherCapabilities(msg launcherCapabilitiesMsg) {
	if msg.workspace != m.workspaces.switchGen.Load() || msg.sequence != m.launcher.capabilitySequence {
		return
	}
	m.launcher.capabilityCancel = nil
	if msg.snapshot.Generation == 0 && msg.err == nil {
		return
	}
	m.applyObservedCapabilitySnapshot(msg.snapshot, msg.err, msg.screen == m.launcher.screen)
}

func (m *App) openCapabilityManager(kind captypes.Kind, query, id string) tea.Cmd {
	return m.openScopedCapability(m.settingsScope(), kind, query, id)
}

func (m *App) openScopedCapability(scope setting.Scope, kind captypes.Kind, query, id string) tea.Cmd {
	body, created := m.openSettingsAt(scope, settingsui.CapabilityPage(kind), "")
	if body == nil || !created && query == "" && id == "" {
		return nil
	}
	if !created && body.Unfinished() {
		return nil
	}
	result := body.OpenCapabilities(kind, query, id)
	m.markSettingsChanged(body)
	body.FocusForm()
	return tea.Batch(result.Cmd, m.capabilitySnapshotCmd())
}

func (m *App) openSearchMethodsSettings() tea.Cmd {
	body, _ := m.openSettingsAt(setting.ScopeApplication, settingsui.PageMCP, "")
	if body == nil || body.Unfinished() {
		return nil
	}
	result := body.OpenWebSearchMethods()
	m.markSettingsChanged(body)
	return tea.Batch(result.Cmd, m.capabilitySnapshotCmd())
}

func (m *App) capabilityRequestCmd(message settingsui.CapabilityRequestMsg) tea.Cmd {
	if message.Target != nil && m.settingsOwner(message.Target) == nil {
		return nil
	}
	generation := m.workspaces.switchGen.Load()
	result := settingsui.CapabilityResultMsg{Target: message.Target, Action: message.Action, Snapshot: m.capabilities.snapshot, Sequence: message.Sequence, WorkspaceGeneration: generation}
	if operation, exists := m.capabilities.operations[message.Supersedes]; message.Supersedes != 0 && exists && operation.target == message.Target {
		operation.cancel()
		delete(m.capabilities.operations, message.Supersedes)
	}
	if message.Sequence == 0 && message.Supersedes != 0 || message.Action.Operation == "details" && !message.CurrentDetails() {
		return nil
	}
	if message.Action.Operation == "cancel" {
		sequence, _ := strconv.ParseUint(message.Action.Arguments["sequence"], 10, 64)
		if operation, exists := m.capabilities.operations[sequence]; exists && operation.target == message.Target {
			operation.cancel()
			delete(m.capabilities.operations, sequence)
		}
		result.Content = "Cancellation requested for this operation; shared acquisitions may finish for other users."
		return func() tea.Msg { return result }
	}
	if message.Action.Operation == "stage-context" {
		owner, agentID := m.ActiveSession, m.activeAgentTabID()
		if page := m.settingsOwner(message.Target); page != nil {
			recipient := m.settings.recipients[page]
			owner, agentID = recipient.session, recipient.agent
		}
		var response captypes.Result
		if owner == nil || owner.RefStore == nil || agentID == "" || m.ws.SessionForAgent(agentID) != owner || json.Unmarshal([]byte(message.Action.Content), &response) != nil || response.IsError || response.Unknown || len(message.Action.Content) > 1<<20 {
			result.Err = fmt.Errorf("select an owning agent and fetch a successful bounded preview first")
			return func() tea.Msg { return result }
		}
		draft := m.draftModel(owner.SessionID)
		if draft == nil {
			result.Err = fmt.Errorf("open the conversation, then try again")
			return func() tea.Msg { return result }
		}
		textAtRequest, revision, epoch := draft.Value(), draft.DraftRevision(), draft.DraftEpoch()
		var text strings.Builder
		fmt.Fprintf(&text, "Connection: %s\nSource: %s\nFetched preview: %s\n\n", message.Action.ID, message.Action.Arguments["source"], time.Now().UTC().Format(time.RFC3339))
		for _, item := range response.Content {
			if item.Text != "" {
				text.WriteString(item.Text)
				text.WriteString("\n")
			} else if item.Data != "" {
				result.Err = fmt.Errorf("binary MCP context needs an explicit media attachment; this preview is text-only")
				return func() tea.Msg { return result }
			}
		}
		if len(response.Structured) > 0 {
			text.Write(response.Structured)
		}
		request := sessiondb.CreateRequest{Kind: sessiondb.KindMCPContext, Title: message.Action.ID + " · " + message.Action.Arguments["source"], Mime: "text/plain", Content: text.String(), Inline: true}
		return func() tea.Msg {
			reference, err := owner.RefStore.CreateReference(request)
			result.Err = err
			result.Content = "MCP context staged as a source-attributed attachment; nothing was sent."
			return capabilityContextMsg{generation: generation, owner: owner, agentID: agentID, draft: textAtRequest, revision: revision, epoch: epoch, reference: reference, result: result}
		}
	}
	owner := m.ws
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	if m.capabilities.operations == nil {
		m.capabilities.operations = make(map[uint64]capabilityOperation)
	}
	m.capabilities.operations[message.Sequence] = capabilityOperation{target: message.Target, cancel: cancel}
	command := func() tea.Msg {
		defer cancel()
		snapshot, entries, content, err := owner.CapabilityAction(ctx, message.Action)
		return settingsui.CapabilityResultMsg{Target: message.Target, Action: message.Action, Snapshot: snapshot, Entries: entries, Content: content, Err: err, Sequence: message.Sequence, WorkspaceGeneration: generation}
	}
	if message.Action.Operation == "sign-in" || message.Action.Operation == "connect" {
		return tea.Batch(command, m.capabilityPollCmd(generation, message.Sequence))
	}
	return command
}

func (m *App) capabilityPollCmd(generation, sequence uint64) tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return capabilityPollMsg{generation: generation, sequence: sequence} })
}

func (m *App) cancelCapabilityOperations() {
	if m.launcher.capabilityCancel != nil {
		m.launcher.capabilityCancel()
		m.launcher.capabilityCancel = nil
	}
	m.launcher.capabilitySequence++
	m.launcher.capabilityAt = time.Time{}
	if m.capabilities.snapshotCancel != nil {
		m.capabilities.snapshotCancel()
		m.capabilities.snapshotCancel = nil
	}
	m.capabilities.snapshotSequence++
	for sequence, operation := range m.capabilities.operations {
		operation.cancel()
		delete(m.capabilities.operations, sequence)
	}
}

// bindCatalogLayout schedules only immutable reader work. It shares the
// shell's shutdown barrier and the page's ordinary result route.
func (m *App) bindCatalogLayout(body *settingsui.WorkspaceSettingsSurface) {
	body.SetCatalogScheduler(func(work func() *settingsui.CatalogLayout) {
		target, generation := body.Model(), m.workspaces.switchGen.Load()
		m.runDetachedAsyncCmd(func() tea.Msg {
			return settingsui.CapabilityResultMsg{Target: target, WorkspaceGeneration: generation, Layout: work()}
		})
	})
}

func (m *App) applyCapabilityResult(message settingsui.CapabilityResultMsg) tea.Cmd {
	if message.Layout != nil {
		if message.WorkspaceGeneration == m.workspaces.switchGen.Load() {
			if body := m.settingsOwner(message.Target); body != nil && body.ApplyCatalogLayout(message.Layout) {
				m.markSettingsChanged(body)
			}
		}
		return nil
	}
	if operation, exists := m.capabilities.operations[message.Sequence]; exists && operation.target == message.Target {
		operation.cancel()
		delete(m.capabilities.operations, message.Sequence)
	}
	if message.WorkspaceGeneration != m.workspaces.switchGen.Load() {
		return nil
	}
	if message.Snapshot.Generation != 0 && message.Snapshot.Generation >= m.capabilities.snapshot.Generation {
		// An accepted operation supersedes older explicit reads as well as polls.
		if m.capabilities.snapshotCancel != nil {
			m.capabilities.snapshotCancel()
		}
		m.capabilities.snapshotSequence++
		m.applyCapabilitySnapshot(capabilitySnapshotMsg{generation: message.WorkspaceGeneration, sequence: m.capabilities.snapshotSequence, snapshot: message.Snapshot})
	}
	m.refreshActivityList()
	if body := m.settingsOwner(message.Target); body != nil {
		cmd := tea.Batch(m.applyRemoteSettingsMessage(message.Target, message), body.ContinueCapabilities())
		if message.Err == nil && message.Action.Operation == "open-file" {
			open, err := m.openEditorTab(message.Content)
			if err != nil {
				m.Feedback.NotifyFailure("Could not open the file", err)
			}
			return tea.Batch(cmd, open)
		}
		return cmd
	}
	return nil
}

// applyCapabilitySearchTick lets the exact settings model that armed a live
// search decide whether its quiet period still names the current query.
func (m *App) applyCapabilitySearchTick(message settingsui.CapabilitySearchTickMsg) tea.Cmd {
	body := m.settingsOwner(message.Target)
	if body == nil {
		return nil
	}
	command := body.CapabilitySearchTick(message)
	m.markSettingsChanged(body)
	return command
}

func (m *App) openFooterMenu() {
	segments := m.footerStatusSegments()
	items := make([]ui.ContextMenuItem, 0, len(segments))
	for _, segment := range segments {
		if segment.Action == "" {
			continue
		}
		// Use the footer's projection and dispatch path so overflow cannot
		// lose a destination or acquire different toggle/refresh behavior.
		message := shellfooter.ActionMsg{Action: segment.Action, TargetID: segment.TargetID}
		items = append(items, ui.ContextMenuItem{Label: segment.Text, Action: func() {
			m.runDetachedAsyncCmd(func() tea.Msg { return message })
		}})
	}
	if m.width <= 60 {
		items = append(items, ui.ContextMenuItem{Label: "Details", Mark: m.menuMark(ui.DetailsIcon), Action: func() { m.menus.command = m.toggleDetails(false) }})
	}
	menu := &ui.ContextMenuState{Title: "Views", Sections: []ui.ContextMenuSection{{Items: items}}}
	if anchor, ok := m.footerSegmentRect("footer-more"); ok {
		m.openMenuFor(anchor, menu)
		return
	}
	m.openMenuFor(ui.Rect{}, menu)
}

// footerSegmentRect is the screen rect of the footer item for action.
func (m *App) footerSegmentRect(action string) (ui.Rect, bool) {
	if m.rootHost == nil || m.footerScreen == nil {
		return ui.Rect{}, false
	}
	footer, ok := m.rootHost.ScreenRect(shellfooter.ScreenID)
	if !ok || footer.Empty() {
		return ui.Rect{}, false
	}
	segment, ok := m.footerScreen.SegmentBounds(action)
	if !ok {
		return ui.Rect{}, false
	}
	segment.X += footer.X
	segment.Y += footer.Y
	return segment, true
}

func (m *App) capabilityContextCurrent(msg capabilityContextMsg) bool {
	if msg.generation != m.workspaces.switchGen.Load() || msg.owner == nil || msg.result.Err != nil || m.ws.SessionForAgent(msg.agentID) != msg.owner {
		return false
	}
	if msg.result.Target != nil {
		page := m.settingsOwner(msg.result.Target)
		if page == nil || m.settings.recipients[page] != (settingsRecipient{msg.owner, msg.agentID}) {
			return false
		}
	} else if msg.owner != m.ActiveSession || msg.agentID != m.activeAgentTabID() {
		return false
	}
	draft := m.draftModel(msg.owner.SessionID)
	return draft != nil && draft.DraftRevision() == msg.revision && draft.DraftEpoch() == msg.epoch && draft.Value() == msg.draft
}
