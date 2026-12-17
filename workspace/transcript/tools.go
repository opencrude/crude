package transcript

import (
	"slices"
	"time"

	"crude/agent/tools"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/toolresult"
)

const toolPhaseMinDwell = 120 * time.Millisecond

type toolTransition struct {
	preview string
	status  string
}

type toolTimeline struct {
	since time.Time
	queue []toolTransition
}

// MarkStreamingToolsCancelled settles unfinished rows without losing accepted results.
func (c *Conversation) MarkStreamingToolsCancelled() {
	if c == nil {
		return
	}
	changed := false
	for _, message := range c.messages {
		// Dwell is presentation-only: a result already received before stop is
		// authoritative even if its terminal phase is still behind queued frames.
		// Do not let an old queued streaming frame reactivate a stopped turn.
		timeline := c.toolTimelines[message]
		terminal := toolTransition{}
		if timeline != nil {
			for _, transition := range timeline.queue {
				if transition.preview == "done" || transition.preview == "error" {
					terminal = transition
				}
			}
			delete(c.toolTimelines, message)
		}
		if terminal.preview != "" {
			message.ToolStatus, message.ToolPreviewPhase = terminal.status, terminal.preview
		} else if message.ToolStatus == "streaming" || message.ToolStatus == "calling" {
			message.ToolStatus, message.ToolPreviewPhase = "cancelled", "done"
		} else if timeline == nil {
			continue
		}
		message.ToolProgressPhase = ""
		message.ToolProgressMessage = ""
		c.changed(message)
		changed = true
	}
	c.bumpIf(changed)
}

// UpdateToolStreaming updates the exact tool preview without cloning an existing row.
func (c *Conversation) UpdateToolStreaming(toolID, internalID, name string, data map[string]any) {
	if c == nil {
		return
	}
	target, _ := data["target"].(string)
	estTokens := conversationInt(data["tool_est_tokens"])
	contentLines := conversationInt(data["content_lines_int"])
	oldLines := conversationInt(data["old_lines_int"])
	newLines := conversationInt(data["new_lines_int"])
	hasStreamingDetail := target != "" || contentLines > 0 || oldLines > 0 || newLines > 0 || estTokens > 0

	message := c.findTool(internalID, toolID)
	if message != nil && (message.ToolStatus == "success" || message.ToolStatus == "error" || message.ToolStatus == "cancelled") {
		return // Late evidence for this exact call cannot reopen or clone it.
	}
	if message == nil {
		message = c.promoteTurnStatusToTool(toolID, internalID, name)
	}
	if message != nil && message.ToolStatus != "success" && message.ToolStatus != "error" && message.ToolStatus != "cancelled" {
		c.attributeTurn(message)
		c.startToolTimeline(message)
		message.Role = conversation.RoleTool
		message.ToolName = name
		message.ToolStatus = "streaming"
		if content, ok := data["content"].(string); ok {
			message.Content = content
		}
		if command, ok := data["command"].(string); ok && command != "" {
			message.ToolCommand = command
		}
		applyToolInput(message, name, data)
		if value, ok := data["tool_est_tokens"]; ok {
			message.ToolEstTokens = conversationInt(value)
		}
		if value, ok := data["lived_added"]; ok {
			message.ToolLinesAdded = conversationInt(value)
		}
		if value, ok := data["lived_removed"]; ok {
			message.ToolLinesRemoved = conversationInt(value)
		}
		if target != "" {
			message.ToolProgressLabel = target
		}
		if contentLines > 0 {
			message.ToolLinesAdded = contentLines
		}
		if oldLines > 0 {
			message.ToolLinesRemoved = oldLines
		}
		if newLines > 0 {
			message.ToolLinesAdded = newLines
		}
		if hasStreamingDetail {
			c.scheduleToolTransition(message, "streaming", "streaming")
		}
		message.ToolProgressPhase = "streaming"
		message.ToolProgressMessage = ""
		c.bindToolID(message, toolID)
		c.bindInternalID(message, internalID)
		c.commitChange(message)
		return
	}

	message = &conversation.Message{
		InternalID:        c.availableID(internalID),
		Role:              conversation.RoleTool,
		Time:              time.Now(),
		ToolName:          name,
		ToolCommand:       conversationString(data["command"]),
		ToolID:            toolID,
		ToolStatus:        "streaming",
		ToolIndex:         len(c.messages),
		ToolProgressPhase: "streaming",
		ToolPreviewPhase:  "preparing",
		ToolProgressLabel: target,
		ToolEstTokens:     estTokens,
		ToolLinesAdded:    contentLines,
		ToolLinesRemoved:  oldLines,
		ToolStartTime:     time.Now(),
	}
	c.attributeTurn(message)
	applyToolInput(message, name, data)
	if newLines > 0 {
		message.ToolLinesAdded = newLines
	}
	c.insertMessage(message)
	c.index(message)
	c.bindInternalID(message, internalID)
	c.startToolTimeline(message)
	if hasStreamingDetail {
		c.scheduleToolTransition(message, "streaming", "streaming")
	}
	c.commitChange(message)
}

// UpdateToolCall promotes the preview to a live invocation for the same call.
func (c *Conversation) UpdateToolCall(toolID, internalID, name, argsCompact string) {
	if c == nil {
		return
	}
	message := c.findTool(internalID, toolID)
	if message != nil && (message.ToolStatus == "success" || message.ToolStatus == "error" || message.ToolStatus == "cancelled") {
		return
	}
	if message == nil {
		message = c.promoteTurnStatusToTool(toolID, internalID, name)
	}
	if message != nil && message.ToolStatus != "success" && message.ToolStatus != "error" && message.ToolStatus != "cancelled" {
		c.attributeTurn(message)
		c.startToolTimeline(message)
		message.Role = conversation.RoleTool
		message.ToolName = name
		message.ToolStatus = "calling"
		message.ToolArgs = argsCompact
		message.Content = name + " " + argsCompact
		c.scheduleToolTransition(message, "streaming", "calling")
		message.ToolProgressPhase = ""
		message.ToolProgressMessage = ""
		if message.ToolProgressLabel == "" {
			message.ToolProgressLabel = argsCompact
		}
		c.bindToolID(message, toolID)
		c.bindInternalID(message, internalID)
		c.commitChange(message)
		return
	}

	message = &conversation.Message{
		InternalID:        c.availableID(internalID),
		Role:              conversation.RoleTool,
		Content:           name + " " + argsCompact,
		Time:              time.Now(),
		ToolName:          name,
		ToolID:            toolID,
		ToolArgs:          argsCompact,
		ToolStatus:        "calling",
		ToolIndex:         len(c.messages),
		ToolPreviewPhase:  "preparing",
		ToolProgressLabel: argsCompact,
		ToolStartTime:     time.Now(),
	}
	c.attributeTurn(message)
	c.insertMessage(message)
	c.index(message)
	c.bindInternalID(message, internalID)
	c.startToolTimeline(message)
	c.scheduleToolTransition(message, "streaming", "calling")
	c.commitChange(message)
}

// AttachSubPaneToTool links a child to the exact parent agent_start call.
// Simultaneous launches may finish or send start events in any order; neither
// the latest call nor a guessed description is a safe correlation key.
func (c *Conversation) AttachSubPaneToTool(toolID, paneID, label string) bool {
	if c == nil || toolID == "" || paneID == "" {
		return false
	}
	message := c.findTool("", toolID)
	if message == nil || message.ToolID != toolID || message.Role != conversation.RoleTool || message.ToolName != "agent_start" || message.SubPaneID != "" ||
		message.ToolStatus == "error" || message.ToolStatus == "cancelled" {
		return false
	}
	message.SubPaneID = paneID
	message.ToolProgressLabel = label
	c.commitChange(message)
	return true
}

// SetToolCommand snapshots the exact command separately from the compact title
// summary so projection can wrap it without losing information.
func (c *Conversation) SetToolCommand(toolID, internalID, command string) {
	if c == nil || command == "" {
		return
	}
	if message := c.findTool(internalID, toolID); message != nil {
		message.ToolCommand = command
		c.commitChange(message)
	}
}

// SetToolRound groups the exact call under its provider request.
func (c *Conversation) SetToolRound(toolID, internalID, roundID string) {
	if message := c.findTool(internalID, toolID); message != nil && roundID != "" && message.ToolRoundID != roundID {
		message.ToolRoundID = roundID
		c.commitChange(message)
	}
}

// MarkToolNotExecuted retains a refusal without leaving an active tool row.
func (c *Conversation) MarkToolNotExecuted(toolID, internalID string) {
	if msg := c.findTool(internalID, toolID); msg != nil {
		msg.ToolStatus, msg.ToolPreviewPhase = "interrupted", conversation.ToolPreviewDone
		delete(c.toolTimelines, msg)
		c.commitChange(msg)
	}
}

// SetToolInput snapshots the exact primary operand and optional scope for
// tools whose compact title may truncate what matters (grep/search/fetch).
func (c *Conversation) SetToolInput(toolID, internalID, input, scope string) {
	if c == nil || input == "" {
		return
	}
	if message := c.findTool(internalID, toolID); message != nil {
		message.ToolInput = input
		message.ToolScope = scope
		c.commitChange(message)
	}
}

func applyToolInput(message *conversation.Message, name string, data map[string]any) {
	if message == nil {
		return
	}
	if tools.RetainsStructuredToolInput(name) {
		if input := conversationString(data["args"]); input != "" {
			message.ToolInput = input
		}
		return
	}
	switch name {
	case "grep_files":
		message.ToolInput = conversationString(data["pattern"])
		message.ToolScope = conversationString(data["path"])
	case "web_search", "arxiv_search":
		message.ToolInput = conversationString(data["query"])
	case "web_fetch":
		message.ToolInput = conversationString(data["url"])
	}
}

// UpdateToolProgress updates progress on the existing invocation row.
func (c *Conversation) UpdateToolProgress(toolID, internalID, name, phase, detail, path string, linesAdded, linesRemoved, estTokens int) {
	message := c.findTool(internalID, toolID)
	if message == nil || (message.ToolStatus != "calling" && message.ToolStatus != "streaming" && message.ToolStatus != "success") {
		return
	}
	message.ToolProgressPhase = phase
	message.ToolProgressMessage = detail
	if path != "" {
		message.ToolProgressLabel = path
	}
	c.bindToolID(message, toolID)
	switch phase {
	case "done":
		message.ToolLinesAdded = linesAdded
		message.ToolLinesRemoved = linesRemoved
		c.scheduleToolTransition(message, "done", "success")
		message.ToolDuration = elapsed(message.ToolStartTime)
		if estTokens > 0 {
			message.ToolEstTokens = estTokens
		}
	case "error":
		c.scheduleToolTransition(message, "error", "error")
		if linesAdded > 0 {
			message.ToolLinesAdded = linesAdded
		}
		if linesRemoved > 0 {
			message.ToolLinesRemoved = linesRemoved
		}
		if estTokens > 0 {
			message.ToolEstTokens = estTokens
		}
	default:
		c.scheduleToolTransition(message, "streaming", message.ToolStatus)
	}
	c.commitChange(message)
}

// ToolResult records the execution owner's completion facts for one tool row.
type ToolResult struct {
	Failed                           bool
	Tokens, LinesAdded, LinesRemoved int
	Outcome                          *toolresult.Outcome
	Duration                         *time.Duration
}

// UpdateToolResult updates the retained row and its publication together.
func (c *Conversation) UpdateToolResult(toolID, internalID, result string, facts ToolResult) {
	message := c.findTool(internalID, toolID)
	if message == nil {
		return
	}
	if facts.Outcome != nil {
		message.ToolOutcome = *facts.Outcome
	}
	duration := elapsed(message.ToolStartTime)
	if facts.Duration != nil {
		duration = *facts.Duration
	}
	// Stop settles unfinished calls as cancelled for immediate presentation, but
	// a real backend result that was already in flight remains authoritative
	// evidence. Admit it without recreating the dwell timeline or active state.
	status, phase := message.ToolOutcome.Status(facts.Failed), message.ToolOutcome.PreviewPhase(facts.Failed)
	if message.ToolStatus == "cancelled" {
		message.ToolStatus, message.ToolPreviewPhase = status, phase
		message.ToolProgressPhase, message.ToolProgressMessage = "", ""
		message.ToolDuration = duration
		if result != "" {
			message.Content = result
		}
		delete(c.toolTimelines, message)
		c.commitChange(message)
		return
	}
	c.scheduleToolTransition(message, phase, status)
	message.ToolDuration = duration
	if facts.Tokens > 0 {
		message.ToolEstTokens = facts.Tokens
	}
	if facts.LinesAdded > 0 || facts.LinesRemoved > 0 {
		message.ToolLinesAdded = facts.LinesAdded
		message.ToolLinesRemoved = facts.LinesRemoved
	}
	if result != "" {
		message.Content = result
	} else {
		message.Content = message.ToolName + " " + message.ToolArgs
	}
	c.commitChange(message)
}

// SetToolReferences locates the retained attachments that a tool result names
// by label (a question answer's images) in its display text, so the
// transcript opens them as it opens prompt attachments.
func (c *Conversation) SetToolReferences(toolID, internalID string, references []attachment.Target) {
	message := c.findTool(internalID, toolID)
	if message == nil {
		return
	}
	message.Attachments = attachment.Locate(message.Content, references)
	c.commitChange(message)
}

func (c *Conversation) startToolTimeline(message *conversation.Message) *toolTimeline {
	if c == nil || message == nil {
		return nil
	}
	if c.toolTimelines == nil {
		c.toolTimelines = make(map[*conversation.Message]*toolTimeline)
	}
	if timeline := c.toolTimelines[message]; timeline != nil {
		return timeline
	}
	if message.ToolStartTime.IsZero() {
		message.ToolStartTime = time.Now()
	}
	message.ToolPreviewPhase = "preparing"
	if message.ToolStatus == "" {
		message.ToolStatus = "streaming"
	}
	timeline := &toolTimeline{since: time.Now()}
	c.toolTimelines[message] = timeline
	return timeline
}

func (c *Conversation) scheduleToolTransition(message *conversation.Message, preview, status string) {
	if preview == "" || message == nil {
		return
	}
	timeline := c.startToolTimeline(message)
	if timeline == nil {
		return
	}
	transition := toolTransition{preview: preview, status: status}
	if len(timeline.queue) > 0 {
		last := timeline.queue[len(timeline.queue)-1]
		if last == transition {
			return
		}
		if last.preview == preview && preview != "done" && preview != "error" {
			timeline.queue[len(timeline.queue)-1] = transition
			return
		}
		if preview == "done" || preview == "error" {
			for len(timeline.queue) > 0 {
				last = timeline.queue[len(timeline.queue)-1]
				if last.preview != "done" && last.preview != "error" {
					break
				}
				timeline.queue = timeline.queue[:len(timeline.queue)-1]
			}
		}
	}
	if len(timeline.queue) == 0 && message.ToolPreviewPhase == preview && message.ToolStatus == status {
		return
	}
	timeline.queue = append(timeline.queue, transition)
}

// AdvanceToolLifecycles paints at most one queued stage per tick. Provider
// chunking and fast local file operations can no longer collapse preparing,
// doing, and terminal states into one unobservable update burst.
func (c *Conversation) AdvanceToolLifecycles(now time.Time) bool {
	if c == nil || len(c.toolTimelines) == 0 {
		return false
	}
	changed := false
	for message, timeline := range c.toolTimelines {
		if len(timeline.queue) == 0 {
			if message.ToolPreviewPhase == "done" || message.ToolPreviewPhase == "error" || message.ToolStatus == "cancelled" {
				delete(c.toolTimelines, message)
			}
			continue
		}
		if now.Sub(timeline.since) < toolPhaseMinDwell {
			continue
		}
		transition := timeline.queue[0]
		timeline.queue = timeline.queue[1:]
		timeline.since = now
		message.ToolPreviewPhase = transition.preview
		if transition.status != "" {
			message.ToolStatus = transition.status
		}
		if transition.preview == "done" || transition.preview == "error" {
			message.ToolProgressPhase = ""
			message.ToolProgressMessage = ""
			if len(timeline.queue) == 0 {
				delete(c.toolTimelines, message)
			}
		}
		c.changed(message)
		changed = true
	}
	if changed {
		c.commitChange(nil)
	}
	return changed
}

// SettledToolStatus returns the status that a tool row reaches when its
// queued display stages are painted. A view without a paint tick, such as
// the ACP server, reads a finished call at once.
func (c *Conversation) SettledToolStatus(internalID string) string {
	if c == nil {
		return ""
	}
	message := c.findTool(internalID, "")
	if message == nil {
		return ""
	}
	if timeline := c.toolTimelines[message]; timeline != nil {
		for _, v := range slices.Backward(timeline.queue) {
			if status := v.status; status != "" {
				return status
			}
		}
	}
	return message.ToolStatus
}

// HasPendingToolLifecycles reports whether a tool row still has a scheduled transition.
func (c *Conversation) HasPendingToolLifecycles() bool {
	if c == nil {
		return false
	}
	for _, timeline := range c.toolTimelines {
		if len(timeline.queue) > 0 {
			return true
		}
	}
	return false
}

// SetToolPermTag retains the permission evidence on the exact call.
func (c *Conversation) SetToolPermTag(toolID, internalID, tag string) bool {
	message := c.findTool(internalID, toolID)
	if message == nil {
		return false
	}
	if message.PermTag == tag {
		return true
	}
	message.PermTag = tag
	c.commitChange(message)
	return true
}

func (c *Conversation) findTool(internalID, toolID string) *conversation.Message {
	if c == nil {
		return nil
	}
	if internalID != "" {
		if message := c.byID[internalID]; message != nil && (toolID == "" || message.ToolID == "" || message.ToolID == toolID) {
			return message
		}
		// Provider IDs can repeat on a later call. Adopt an early unbound
		// streaming placeholder only; never route a new operation to an older
		// bound or settled result because its provider ID happens to match.
		if message := c.byID[toolID]; message != nil && message.ToolOutcome.CallID == "" &&
			message.ToolStatus != "success" && message.ToolStatus != "error" && message.ToolStatus != "cancelled" && message.ToolStatus != "interrupted" {
			return message
		}
		return nil
	}
	if toolID != "" {
		return c.byID[toolID]
	}
	return nil
}

// HasToolMessage reports whether the internal or provider call identity resolves to a retained row.
func (c *Conversation) HasToolMessage(toolID, internalID string) bool {
	return c != nil && c.findTool(internalID, toolID) != nil
}

func (c *Conversation) bindToolID(message *conversation.Message, toolID string) {
	if toolID == "" || message.ToolID != "" {
		return
	}
	if existing := c.byID[toolID]; existing == nil || existing == message {
		message.ToolID = toolID
		c.byID[toolID] = message
	}
}

func (c *Conversation) bindInternalID(message *conversation.Message, internalID string) {
	if message == nil || internalID == "" {
		return
	}
	if existing := c.byID[internalID]; existing == nil || existing == message {
		c.byID[internalID] = message
		message.ToolOutcome.CallID = internalID
	}
}

func (c *Conversation) promoteTurnStatusToTool(toolID, internalID, name string) *conversation.Message {
	message := c.activeTurnStatus("")
	if message == nil {
		return nil
	}
	message.Role = conversation.RoleTool
	message.Content = ""
	message.ToolName = name
	message.ToolID = ""
	message.ToolStatus = "streaming"
	message.ToolIndex = c.messageIndex(message)
	message.ToolProgressPhase = "streaming"
	message.ToolPreviewPhase = "preparing"
	message.ToolStartTime = time.Now()
	message.LifecyclePhase = ""
	message.LifecycleProgress = 0
	message.LifecycleProvider = ""
	message.LifecycleUploadedBytes = 0
	message.LifecycleTotalBytes = 0
	message.LifecycleBeforeTokens = 0
	message.LifecycleAfterTokens = 0
	c.attributeTurn(message)
	c.bindInternalID(message, internalID)
	c.bindToolID(message, toolID)
	return message
}

func conversationString(value any) string {
	text, _ := value.(string)
	return text
}

func conversationInt(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case int64:
		return int(number)
	case float64:
		return int(number)
	default:
		return 0
	}
}
