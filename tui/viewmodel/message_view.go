package viewmodel

import (
	"slices"

	"crude/agent/provider"
	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/types/command"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/workspace/transcript"
)

// ChatMessagesFromViews projects workspace hydration data into frontend-owned
// message objects. Rendering caches intentionally start empty.
func ChatMessagesFromViews(views []conversation.Message) []conversation.ChatMessage {
	messages := make([]conversation.ChatMessage, 0, len(views))
	for _, view := range views {
		messages = append(messages, chatMessageFromCanonical(view))
	}
	return messages
}

func chatMessageFromCanonical(view conversation.Message) conversation.ChatMessage {
	return conversation.ChatMessage{
		InternalID:      view.InternalID,
		Role:            view.Role,
		Origin:          view.Origin,
		Content:         view.Content,
		Collaboration:   cloneCollaboration(view.Collaboration),
		Recovery:        cloneRecovery(view.Recovery),
		ReferenceLabels: append([]string(nil), view.ReferenceLabels...),
		Attachments:     slices.Clone(view.Attachments),
		Time:            view.Time,
		TurnGeneration:  view.TurnGeneration,
		ProviderID:      view.ProviderID,
		AccountID:       view.AccountID,
		ModelID:         view.ModelID, ExecutionID: view.ExecutionID,
		ToolName:               view.ToolName,
		ToolArgs:               view.ToolArgs,
		ToolCommand:            view.ToolCommand,
		ToolInput:              view.ToolInput,
		ToolScope:              view.ToolScope,
		ToolID:                 view.ToolID,
		ToolRoundID:            view.ToolRoundID,
		ToolStatus:             view.ToolStatus,
		ToolOutcome:            view.ToolOutcome,
		ToolIndex:              view.ToolIndex,
		ToolProgressPhase:      view.ToolProgressPhase,
		ToolProgressMessage:    view.ToolProgressMessage,
		ToolProgressLabel:      view.ToolProgressLabel,
		ToolPreviewPhase:       view.ToolPreviewPhase,
		ToolEstTokens:          view.ToolEstTokens,
		ToolLivedAdded:         view.ToolLinesAdded,
		ToolLivedRemoved:       view.ToolLinesRemoved,
		ToolStartTime:          view.ToolStartTime,
		ToolDuration:           view.ToolDuration,
		ThinkingActive:         view.ThinkingActive,
		ThinkingInterrupted:    view.ThinkingInterrupted,
		ThinkingDuration:       view.ThinkingDuration,
		ThinkingDisplay:        view.ThinkingDisplay,
		LifecyclePhase:         view.LifecyclePhase,
		LifecycleProgress:      view.LifecycleProgress,
		LifecycleProvider:      view.LifecycleProvider,
		LifecycleUploadedBytes: view.LifecycleUploadedBytes,
		LifecycleTotalBytes:    view.LifecycleTotalBytes,
		LifecycleBeforeTokens:  view.LifecycleBeforeTokens,
		LifecycleAfterTokens:   view.LifecycleAfterTokens,
		LifecycleOperationID:   view.LifecycleOperationID,
		LifecycleTrigger:       view.LifecycleTrigger,
		LifecycleStageName:     view.LifecycleStageName,
		LifecycleStageIndex:    view.LifecycleStageIndex,
		LifecycleCompleted:     view.LifecycleCompleted,
		LifecycleStageCount:    view.LifecycleStageCount,
		LifecycleRetryAttempt:  view.LifecycleRetryAttempt,
		LifecycleRetryAt:       view.LifecycleRetryAt,
		LifecycleRetryLimit:    view.LifecycleRetryLimit,
		LifecycleContextWindow: view.LifecycleContextWindow,
		HistoryPathCount:       view.HistoryPathCount,
		HistoryTargetSnapshot:  view.HistoryTargetSnapshot,
		HistorySafetySnapshot:  view.HistorySafetySnapshot,
		Incomplete:             view.Incomplete,
		IncompleteReason:       view.IncompleteReason,
		SubPaneID:              view.SubPaneID,
		PermTag:                view.PermTag,
		PendingSteering:        view.PendingSteering,
	}
}

func chatMessagesFromConversation(transcript *transcript.Conversation) ([]conversation.ChatMessage, uint64) {
	if transcript == nil {
		return nil, 0
	}
	views := transcript.Messages()
	messages := make([]conversation.ChatMessage, 0, len(views))
	for _, view := range views {
		messages = append(messages, chatMessageFromCanonical(view))
	}
	return messages, transcript.Version()
}

// syncConversationChanges advances a retained projection by the source's exact
// change journal: only changed rows are converted and compared, so a streamed
// token or tool update is independent of transcript length. It reports false
// when only a complete export can be exact (a new source, a generation change
// or a journal gap); the caller then performs SyncMessages.
func syncConversationChanges(renderer *chatprojection.Renderer, transcript *transcript.Conversation) bool {
	return syncConversationChangesWithHistory(renderer, transcript, nil)
}

func syncConversationChangesWithHistory(renderer *chatprojection.Renderer, transcript *transcript.Conversation, earlier []conversation.ChatMessage) bool {
	base := renderer.SourceVersion()
	if base == 0 || renderer.SourceGeneration() != transcript.SourceGeneration() {
		return false
	}
	delta := transcript.ChangesSince(base)
	if delta.Reset {
		return false
	}
	changed := make([]conversation.ChatMessage, 0, len(delta.Upserts)+len(delta.Appends))
	for _, message := range delta.Upserts {
		changed = append(changed, chatMessageFromCanonical(message))
	}
	for _, appended := range delta.Appends {
		message, ok := transcript.Message(appended.InternalID)
		if !ok {
			return false
		}
		changed = append(changed, chatMessageFromCanonical(message))
	}
	order := delta.Order
	if order != nil && len(earlier) != 0 {
		prefix := make([]string, 0, len(earlier)+len(order))
		for _, message := range earlier {
			prefix = append(prefix, message.InternalID)
		}
		order = append(prefix, order...)
	}
	return renderer.SyncChanges(changed, delta.Removed, order, delta.Revision, transcript.SourceGeneration())
}

func workspaceMessageFromChat(message conversation.ChatMessage) conversation.Message {
	return conversation.Message{
		InternalID:      message.InternalID,
		Role:            message.Role,
		Origin:          message.Origin,
		Content:         message.Content,
		Collaboration:   cloneCollaboration(message.Collaboration),
		Recovery:        cloneRecovery(message.Recovery),
		ReferenceLabels: append([]string(nil), message.ReferenceLabels...),
		Attachments:     slices.Clone(message.Attachments),
		Time:            message.Time,
		TurnGeneration:  message.TurnGeneration,
		ProviderID:      message.ProviderID,
		AccountID:       message.AccountID,
		ModelID:         message.ModelID, ExecutionID: message.ExecutionID,
		ToolName:               message.ToolName,
		ToolArgs:               message.ToolArgs,
		ToolCommand:            message.ToolCommand,
		ToolInput:              message.ToolInput,
		ToolScope:              message.ToolScope,
		ToolID:                 message.ToolID,
		ToolRoundID:            message.ToolRoundID,
		ToolStatus:             message.ToolStatus,
		ToolOutcome:            message.ToolOutcome,
		ToolIndex:              message.ToolIndex,
		ToolProgressPhase:      message.ToolProgressPhase,
		ToolProgressMessage:    message.ToolProgressMessage,
		ToolProgressLabel:      message.ToolProgressLabel,
		ToolPreviewPhase:       message.ToolPreviewPhase,
		ToolEstTokens:          message.ToolEstTokens,
		ToolLinesAdded:         message.ToolLivedAdded,
		ToolLinesRemoved:       message.ToolLivedRemoved,
		ToolStartTime:          message.ToolStartTime,
		ToolDuration:           message.ToolDuration,
		ThinkingActive:         message.ThinkingActive,
		ThinkingInterrupted:    message.ThinkingInterrupted,
		ThinkingDuration:       message.ThinkingDuration,
		ThinkingDisplay:        message.ThinkingDisplay,
		LifecyclePhase:         message.LifecyclePhase,
		LifecycleProgress:      message.LifecycleProgress,
		LifecycleProvider:      message.LifecycleProvider,
		LifecycleUploadedBytes: message.LifecycleUploadedBytes,
		LifecycleTotalBytes:    message.LifecycleTotalBytes,
		LifecycleBeforeTokens:  message.LifecycleBeforeTokens,
		LifecycleAfterTokens:   message.LifecycleAfterTokens,
		LifecycleOperationID:   message.LifecycleOperationID,
		LifecycleTrigger:       message.LifecycleTrigger,
		LifecycleStageName:     message.LifecycleStageName,
		LifecycleStageIndex:    message.LifecycleStageIndex,
		LifecycleCompleted:     message.LifecycleCompleted,
		LifecycleStageCount:    message.LifecycleStageCount,
		LifecycleRetryAttempt:  message.LifecycleRetryAttempt,
		LifecycleRetryAt:       message.LifecycleRetryAt,
		LifecycleRetryLimit:    message.LifecycleRetryLimit,
		LifecycleContextWindow: message.LifecycleContextWindow,
		HistoryPathCount:       message.HistoryPathCount,
		HistoryTargetSnapshot:  message.HistoryTargetSnapshot,
		HistorySafetySnapshot:  message.HistorySafetySnapshot,
		Incomplete:             message.Incomplete,
		IncompleteReason:       message.IncompleteReason,
		SubPaneID:              message.SubPaneID,
		PermTag:                message.PermTag,
		PendingSteering:        message.PendingSteering,
	}
}

func cloneCollaboration(input *provider.CollaborationAttribution) *provider.CollaborationAttribution {
	if input == nil {
		return nil
	}
	result := *input
	result.RecipientIDs = append([]string(nil), input.RecipientIDs...)
	result.RecipientNames = append([]string(nil), input.RecipientNames...)
	result.Command = command.Clone(input.Command)
	return &result
}

func cloneRecovery(status *recovery.Status) *recovery.Status {
	if status == nil {
		return nil
	}
	copy := *status
	return &copy
}

func (m *App) syncAgentMessages(agentID string, scroll bool) {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil {
		return
	}
	sp := m.ws.PaneMgr().Get(agentID)
	if sp == nil {
		return
	}
	proj := m.subPaneProjections.Existing(agentID)
	if proj == nil {
		return
	}
	if node.State.Messages == nil {
		return
	}
	if m.queueInitialChatProjection(agentID, proj, node.State.Messages, scroll, shellport.ConversationSeed{}) {
		return
	}
	m.subPaneProjections.SyncFromWorkspace(agentID, node.State.Messages, scroll)
	m.presentAgentThoughts(agentID)
}

// presentAgentThoughts installs the thinking panes the agent's transcript
// shows now, based on the canonical kind and the renderer's disclosure state.
func (m *App) presentAgentThoughts(agentID string) {
	node := m.ws.AgentMgr().Node(agentID)
	proj := m.subPaneProjections.Existing(agentID)
	if node == nil || node.State == nil || node.State.Messages == nil || proj == nil {
		return
	}
	m.reconcileThinkingPresentation(node.State, proj.renderer)
}

func (m *App) syncPaneMessages(paneID string, scroll bool) {
	sp := m.ws.PaneMgr().Get(paneID)
	if sp == nil {
		return
	}
	proj := m.subPaneProjections.Existing(paneID)
	if proj == nil {
		return
	}
	if sp.Messages == nil {
		return
	}
	m.subPaneProjections.SyncFromWorkspace(paneID, sp.Messages, scroll)
}

func (m *App) appendAgentMessage(agentID string, message conversation.ChatMessage) {
	if m.ws.AppendAgentMessages(agentID, []conversation.Message{workspaceMessageFromChat(message)}, false) {
		m.syncAgentMessages(agentID, true)
	}
}

func (m *App) appendActiveMessage(message conversation.ChatMessage) {
	m.appendAgentMessage(m.AgentView.ActiveID(), message)
}

func (m *App) hydrateActiveMessages(messages []conversation.ChatMessage) {
	agentID := m.AgentView.ActiveID()
	canonical := make([]conversation.Message, 0, len(messages))
	for _, message := range messages {
		canonical = append(canonical, workspaceMessageFromChat(message))
	}
	// Hydrated streams are stopped. Normalize before publishing, and export
	// the transcript once rather than copying every growing prefix.
	if m.ws.AppendAgentMessages(agentID, canonical, true) {
		m.syncAgentMessages(agentID, true)
	}
}
