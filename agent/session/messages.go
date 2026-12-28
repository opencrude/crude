package session

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/types/command"
	"crude/types/conversation"
	"crude/types/toolresult"
)

func childAgentIDFromResult(text string) string {
	var payload map[string]any
	if json.Unmarshal([]byte(text), &payload) == nil {
		if value, _ := payload["agent_id"].(string); value != "" {
			return value
		}
	}
	return ""
}

type displayMetaTracker struct {
	metas           map[string]*sessiondb.DisplayMeta
	recovery        *recoveryRunState
	pendingPermTag  string
	pendingPermTool string
	routeProviders  map[string]string
}

func (t *displayMetaTracker) observeRoute(p *provider.Provider) {
	if t.routeProviders == nil {
		t.routeProviders = make(map[string]string)
	}
	t.routeProviders[p.ReplayScope()] = p.ID
}

// producer preserves the request's model and account rather than using the
// route installed at turn settlement. The replay scope identifies the exact
// connection that produced the request, even if its account has since changed.
func (t *displayMetaTracker) producer(message provider.ChatMessage, fallback conversation.TurnIdentity) conversation.TurnIdentity {
	if message.ReplaySourceModel == "" || message.ReplayScope == "" {
		return fallback
	}
	if t != nil {
		if id := t.routeProviders[message.ReplayScope]; id != "" {
			fallback.ProviderID = id
		} else if message.ReplayAccount != fallback.AccountID {
			fallback.ProviderID = ""
		}
	}
	fallback.ModelID = message.ReplaySourceModel
	fallback.AccountID = message.ReplayAccount
	return fallback
}

func (t *displayMetaTracker) updateToolCall(toolID, internalID, name, args string) {
	key := toolCallKey(toolID, internalID)
	m, ok := t.metas[key]
	if !ok {
		m = &sessiondb.DisplayMeta{}
		t.metas[key] = m
	}
	snapshot := ensureToolSnapshot(m)
	if name == "write_stdin" {
		args, snapshot.ToolInput = tools.StdinOperands(args)
	}
	m.ToolName = name
	m.ToolArgs = args
	m.ToolStatus = "calling"
	snapshot.Role = "tool"
	snapshot.ToolID = toolID
	snapshot.ToolName = name
	snapshot.ToolArgs = args
	snapshot.ToolStatus = "calling"
	snapshot.ToolPreviewPhase = "preparing"
	if t.pendingPermTag != "" && (t.pendingPermTool == "" || t.pendingPermTool == name) {
		m.PermTag = t.pendingPermTag
		snapshot.PermTag = t.pendingPermTag
		t.pendingPermTag = ""
		t.pendingPermTool = ""
	}
}

func (t *displayMetaTracker) updateToolResult(toolID, internalID, name, result, status string, durMs int64, estTokens, linesAdded, linesRemoved int) {
	key := toolCallKey(toolID, internalID)
	m, ok := t.metas[key]
	if !ok {
		m = &sessiondb.DisplayMeta{}
		t.metas[key] = m
	}
	m.ToolStatus = status
	if name != "" {
		m.ToolName = name
	}
	m.DurationMs = durMs
	m.EstTokens = estTokens
	m.LinesAdded = linesAdded
	m.LinesRemoved = linesRemoved
	snapshot := ensureToolSnapshot(m)
	snapshot.Role = "tool"
	snapshot.ToolID = toolID
	if name != "" {
		snapshot.ToolName = name
	}
	snapshot.Content = result
	snapshot.ToolStatus = status
	snapshot.ToolPreviewPhase = "done"
	if status == "error" {
		snapshot.ToolPreviewPhase = "error"
	}
	snapshot.ToolDuration = time.Duration(durMs) * time.Millisecond
	snapshot.ToolEstTokens = estTokens
	snapshot.ToolLinesAdded = linesAdded
	snapshot.ToolLinesRemoved = linesRemoved
	if snapshot.ToolName == "agent_start" {
		snapshot.SubPaneID = childAgentIDFromResult(result)
	}
}

func (t *displayMetaTracker) updateToolProgress(toolID, internalID, name, phase, detail, label string, linesAdded, linesRemoved, estTokens int) {
	key := toolCallKey(toolID, internalID)
	m, ok := t.metas[key]
	if !ok {
		m = &sessiondb.DisplayMeta{}
		t.metas[key] = m
	}
	snapshot := ensureToolSnapshot(m)
	snapshot.Role = "tool"
	snapshot.ToolID = toolID
	if name != "" {
		snapshot.ToolName = name
	}
	snapshot.ToolProgressPhase = phase
	snapshot.ToolProgressMessage = detail
	if label != "" {
		snapshot.ToolProgressLabel = label
	}
	snapshot.ToolLinesAdded = linesAdded
	snapshot.ToolLinesRemoved = linesRemoved
	snapshot.ToolEstTokens = estTokens
}

func (t *displayMetaTracker) setPendingPermTag(tool, tag string) {
	t.pendingPermTag = tag
	t.pendingPermTool = tool
}

func (t *displayMetaTracker) setPermTag(toolID, internalID, tool, tag string) {
	key := toolCallKey(toolID, internalID)
	if toolID != "" {
		m, ok := t.metas[key]
		if !ok {
			m = &sessiondb.DisplayMeta{}
			t.metas[key] = m
		}
		m.PermTag = tag
		ensureToolSnapshot(m).PermTag = tag
		return
	}
	t.setPendingPermTag(tool, tag)
}

func ensureToolSnapshot(meta *sessiondb.DisplayMeta) *conversation.Message {
	meta.SnapshotVersion = sessiondb.ConversationSnapshotVersion
	if len(meta.Snapshots) == 0 {
		meta.Snapshots = []conversation.Message{{Role: "tool"}}
	}
	return &meta.Snapshots[0]
}

func canonicalizeDisplayMeta(message provider.ChatMessage, meta sessiondb.DisplayMeta, rawToolArgs string, index int, now time.Time) sessiondb.DisplayMeta {
	observed := meta.Observed
	meta.Observed = sessiondb.DisplayTimes{}
	meta.SnapshotVersion = sessiondb.ConversationSnapshotVersion
	internalID := fmt.Sprintf("persisted-%d", index)
	if message.InternalID != "" {
		internalID = message.InternalID
	}
	if message.EffectiveOrigin() == provider.OriginTurnStopped {
		meta.Snapshots = []conversation.Message{{InternalID: internalID, Role: conversation.RoleStatus, LifecyclePhase: "stopped", LifecycleOperationID: internalID, Time: now, TurnGeneration: meta.TurnGeneration}}
		return meta
	}
	// Context-only messages (turn context, runtime continuity, enrichment) are
	// provider input, never transcript rows. A resumed interrupted run rebuilds
	// its history from the recovery archive, which holds them, so deriving a
	// snapshot from their role would paint them as human messages.
	if meta.ContextOnly {
		meta.Snapshots = nil
		return meta
	}
	switch message.Role {
	case "tool":
		// A reply is assistant text the user read while the agent worked, so
		// it reopens as that text, never a tool row. The call holds the text;
		// a session without the call's arguments has it in the result. A stop
		// that came before the result does not take back what was shown. A
		// failed call (such as an unknown tool) stays a failed tool row.
		text, shown := replyText(message, meta.ToolName, rawToolArgs)
		if shown {
			meta.Snapshots = nil
			if text != "" {
				meta.Snapshots = []conversation.Message{{
					InternalID: "reply:" + toolResultKey(message), Role: "assistant", Content: text, Time: atAppearance(observed.Tool, now),
					ExecutionID: meta.ExecutionID, TurnGeneration: meta.TurnGeneration, ProviderID: meta.ProviderID, AccountID: meta.AccountID, ModelID: meta.ModelID,
				}}
			}
			break
		}
		snapshot := ensureToolSnapshot(&meta)
		applyTurnIdentity(snapshot, meta)
		snapshot.InternalID = internalID
		snapshot.Role = "tool"
		// A recovery archive deliberately excludes display-only fields. Reuse
		// the already committed, settled display snapshot in that case; do not
		// reconstruct user evidence from model text with its private hints.
		if message.DisplayContent != "" {
			snapshot.Content = message.DisplayContent
		} else if snapshot.ToolOutcome.State == "" {
			snapshot.Content = message.Content.String()
		}
		if len(message.Attachments) > 0 {
			// Attachments the result names (a question answer's images) are
			// located in its display text; they open from the transcript.
			snapshot.Attachments = slices.Clone(message.Attachments)
		}
		snapshot.ToolOutcome = toolresult.Outcome{}
		if message.ToolOutcome != nil {
			snapshot.ToolOutcome = *message.ToolOutcome
		}
		snapshot.Time = atAppearance(observed.Tool, now)
		snapshot.ToolID = message.ToolCallID
		snapshot.ToolStatus = persistedToolStatus(message, meta.ToolStatus)
		if snapshot.ToolStatus == "" {
			snapshot.ToolStatus = "success"
		}
		snapshot.ToolPreviewPhase = snapshot.ToolOutcome.PreviewPhase(snapshot.ToolStatus == "error")
		if snapshot.ToolName == "" {
			snapshot.ToolName = meta.ToolName
		}
		if snapshot.ToolArgs == "" {
			snapshot.ToolArgs = meta.ToolArgs
		}
		applyCanonicalToolOperands(snapshot, rawToolArgs)
		if snapshot.ToolName == "agent_start" {
			snapshot.SubPaneID = childAgentIDFromResult(snapshot.Content)
		}
		meta.Snapshots = []conversation.Message{*snapshot}
	case "assistant":
		meta.Snapshots = nil
		if message.ReasoningContent != "" || message.Reasoning != "" {
			content := message.ReasoningContent
			if content == "" {
				content = message.Reasoning
			}
			thinking := conversation.Message{
				InternalID: internalID + "-thinking", Role: "thinking", Content: content,
				Time: atAppearance(observed.Thinking, now), ThinkingDuration: message.ReasoningDuration,
				ThinkingDisplay: message.ReasoningDisplay,
			}
			applyTurnIdentity(&thinking, meta)
			meta.Snapshots = append(meta.Snapshots, thinking)
		}
		if message.Content.String() != "" {
			assistant := conversation.Message{
				InternalID: internalID + "-assistant", Role: "assistant", Content: message.Content.String(), Time: atAppearance(observed.Text, now),
			}
			applyTurnIdentity(&assistant, meta)
			meta.Snapshots = append(meta.Snapshots, assistant)
		}
	case "user":
		content := meta.DisplayContent
		if content == "" {
			content = message.DisplayContent
		}
		if content == "" {
			content = message.Content.String()
		}
		role := "user"
		if meta.DisplayRole == "assignment" {
			role = "assignment"
		}
		meta.Snapshots = []conversation.Message{{
			InternalID: internalID, Role: role, Content: content,
			Origin: message.EffectiveOrigin(), Collaboration: cloneCollaborationAttribution(message.Collaboration),
			ReferenceLabels: append([]string(nil), meta.ReferenceLabels...), Attachments: slices.Clone(meta.Attachments), Time: atAppearance(observed.Text, now),
		}}
	default:
		meta.Snapshots = []conversation.Message{{
			InternalID: internalID, Role: message.Role, Content: message.Content.String(), Time: now,
		}}
	}
	return meta
}

// replyText is the text a reply call showed, and whether it was shown.
func replyText(message provider.ChatMessage, tool, rawArgs string) (string, bool) {
	if tool != "reply" {
		return "", false
	}
	text := tools.ExtractArg(rawArgs, "content")
	if !message.ToolError {
		if text == "" {
			text = message.Content.String()
		}
		return text, true
	}
	return text, text != "" && message.ToolOutcome != nil && message.ToolOutcome.State == toolresult.Cancelled
}

// toolOutcomeFromEvent reads only the execution owner's typed result facts.
func toolOutcomeFromEvent(data map[string]any) toolresult.Outcome {
	outcome, _ := data["outcome"].(toolresult.Outcome)
	return outcome
}

func cloneCollaborationAttribution(input *provider.CollaborationAttribution) *provider.CollaborationAttribution {
	if input == nil {
		return nil
	}
	result := *input
	result.RecipientIDs = append([]string(nil), input.RecipientIDs...)
	result.RecipientNames = append([]string(nil), input.RecipientNames...)
	result.Command = command.Clone(input.Command)
	return &result
}

func applyTurnIdentity(snapshot *conversation.Message, meta sessiondb.DisplayMeta) {
	if snapshot == nil {
		return
	}
	snapshot.TurnGeneration = meta.TurnGeneration
	snapshot.ProviderID = meta.ProviderID
	snapshot.AccountID = meta.AccountID
	snapshot.ModelID = meta.ModelID
	snapshot.ExecutionID = meta.ExecutionID
}

func applyCanonicalToolOperands(snapshot *conversation.Message, rawArgs string) {
	if snapshot == nil || rawArgs == "" {
		return
	}
	if snapshot.ToolName == "write_stdin" {
		snapshot.ToolArgs, snapshot.ToolInput = tools.StdinOperands(rawArgs)
		return
	}
	if tools.RetainsStructuredToolInput(snapshot.ToolName) {
		snapshot.ToolInput = rawArgs
		return
	}
	var params map[string]any
	if json.Unmarshal([]byte(rawArgs), &params) != nil {
		return
	}
	stringParam := func(key string) string {
		value, _ := params[key].(string)
		return value
	}
	switch snapshot.ToolName {
	case "multi_tool_use.parallel":
		snapshot.ToolInput = rawArgs
	case "exec_command":
		snapshot.ToolCommand = stringParam("cmd")
	case "execute_command", "async_execute_command":
		snapshot.ToolCommand = stringParam("command")
	case "grep_files":
		snapshot.ToolInput = stringParam("pattern")
		snapshot.ToolScope = stringParam("path")
	case "web_search", "arxiv_search":
		snapshot.ToolInput = stringParam("query")
	case "web_fetch":
		snapshot.ToolInput = stringParam("url")
	}
}

// Tool result metadata belongs to Crude's operation, not a reusable provider ID.
func toolCallKey(toolID, internalID string) string {
	if internalID != "" {
		return internalID
	}
	return toolID
}

func toolResultKey(message provider.ChatMessage) string {
	if message.ToolOutcome != nil {
		return toolCallKey(message.ToolCallID, message.ToolOutcome.CallID)
	}
	return message.ToolCallID
}

func toolCallArgsIndex(messages []provider.ChatMessage) map[string]string {
	index := make(map[string]string)
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			if call.ID != "" {
				index[call.ID] = call.Function.Arguments
			}
			if call.InternalID != "" {
				index[call.InternalID] = call.Function.Arguments
			}
		}
	}
	return index
}

func isProviderControlMessage(message provider.ChatMessage) bool {
	return message.EffectiveVisibility() == provider.VisibilityContextOnly && message.EffectiveOrigin() != provider.OriginTurnStopped
}

func (t *displayMetaTracker) get(toolID string) sessiondb.DisplayMeta {
	if m, ok := t.metas[toolID]; ok {
		return *m
	}
	return sessiondb.DisplayMeta{}
}

func (s *Session) HasMessages() bool {
	s.msgsMu.Lock()
	hasMessages := s.archive.head.Count > 0 || len(s.msgs) > 0 || len(s.activeContext) > 0
	s.msgsMu.Unlock()
	return hasMessages
}

func (s *Session) MessagesWithMeta() []sessiondb.MessageWithMeta {
	messages, err := s.messagesWithMeta()
	if err != nil && s.logger != nil {
		s.logger.Warn("SESSION", "read_transcript_failed", "error", err.Error())
	}
	return messages
}

// Callers that need a complete history must distinguish a read failure
// from an empty conversation.
func (s *Session) messagesWithMeta() ([]sessiondb.MessageWithMeta, error) {
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	if s.archive.tailOnly {
		rows, err := sessiondb.LoadTranscript(s.db, s.sessionID, sessiondb.TranscriptMessages)
		if err != nil {
			return nil, err
		}
		return sessiondb.HydrateTranscript(rows)
	}
	if len(s.msgs) == 0 {
		return nil, nil
	}
	out := make([]sessiondb.MessageWithMeta, len(s.msgs))
	for i, m := range s.msgs {
		out[i].Msg = m
		out[i].FirstAcceptedAt = s.firstAcceptedAt[m.InternalID]
		out[i].Turn = 0
		if i < len(s.msgTurns) {
			out[i].Turn = s.msgTurns[i]
		}
		if i < len(s.displayMetas) {
			out[i].Meta = s.displayMetas[i]
		} else {
			out[i].Meta = sessiondb.DisplayMeta{DisplayRole: m.Role}
		}
		if i < len(s.createdAts) {
			out[i].CreatedAt = s.createdAts[i]
		}
	}
	return out, nil
}

func sanitizeMessages(msgs []provider.ChatMessage) []provider.ChatMessage {
	msgs = backfillMissingToolResults(msgs)
	for len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.Role == "tool" {
			hasParent := false
			for i := len(msgs) - 2; i >= 0; i-- {
				if msgs[i].Role == "assistant" && len(msgs[i].ToolCalls) > 0 {
					for _, tc := range msgs[i].ToolCalls {
						if tc.ID == last.ToolCallID {
							hasParent = true
							break
						}
					}
					break
				}
			}
			if !hasParent {
				msgs = msgs[:len(msgs)-1]
				continue
			}
		}
		break
	}
	return msgs
}

func backfillMissingToolResults(msgs []provider.ChatMessage) []provider.ChatMessage {
	var result []provider.ChatMessage
	for i := 0; i < len(msgs); i++ {
		message := msgs[i]
		if message.Role == "tool" {
			// A tool result without an immediately preceding assistant tool
			// exchange is invalid for every supported provider.
			continue
		}
		result = append(result, message)
		if message.Role == "assistant" && len(message.ToolCalls) > 0 {
			present := make(map[string]provider.ChatMessage)
			j := i + 1
			for j < len(msgs) && msgs[j].Role == "tool" {
				if _, duplicate := present[msgs[j].ToolCallID]; !duplicate {
					present[msgs[j].ToolCallID] = msgs[j]
				}
				j++
			}
			for _, call := range message.ToolCalls {
				if toolResult, ok := present[call.ID]; ok {
					result = append(result, toolResult)
					continue
				}
				result = append(result, provider.ChatMessage{
					Role:        "tool",
					ToolCallID:  call.ID,
					Content:     provider.TextContent("[cancelled] Operation cancelled by user"),
					ToolError:   true,
					ToolOutcome: &toolresult.Outcome{State: toolresult.Cancelled, CallID: call.InternalID},
				})
			}
			i = j - 1
		}
	}
	return result
}

// Reply calls remain in the provider transcript; their display snapshots are
// assistant progress messages with stable tool-call identities.
