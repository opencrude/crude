package transcript

import (
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/recovery"
)

// Conversation is the canonical live message state for one agent or thinking
// pane. It deliberately contains no rendering or interaction state.
type Conversation struct {
	brief            string
	messages         []*conversation.Message
	byID             map[string]*conversation.Message
	toolTimelines    map[*conversation.Message]*toolTimeline
	nextID           uint64
	version          uint64
	sourceGeneration uint64
	turnIdentity     conversation.TurnIdentity
	lastRecovery     recovery.Status
	changeJournal    []conversationChange
	pendingChange    conversationChange
	// Only the currently growing row owns spare capacity, never every archived
	// message. Builder.String publishes immutable prefixes without copying them.
	textMessage *conversation.Message
	textBuilder strings.Builder
	// The current provider response's accepted assistant row survives lifecycle
	// transitions (including recovery settlement) until a new request begins.
	responseID      string
	responseMessage *conversation.Message
}

// New returns an empty transcript owned by its caller.
func New() *Conversation {
	return &Conversation{
		byID:          make(map[string]*conversation.Message),
		toolTimelines: make(map[*conversation.Message]*toolTimeline),
	}
}

// Version returns the revision of the last accepted mutation.
func (c *Conversation) Version() uint64 {
	if c == nil {
		return 0
	}
	return c.version
}

// SourceGeneration distinguishes accepted replacement snapshots from ordinary
// deltas. Protocol revisions may repeat when a new core replaces this mirror;
// presentation caches must compare both without changing the wire cursor.
func (c *Conversation) SourceGeneration() uint64 {
	if c == nil {
		return 0
	}
	return c.sourceGeneration
}

// BeginTurn installs the immutable identity for messages created by one
// admitted backend turn. Older events cannot move attribution backward.
func (c *Conversation) BeginTurn(identity conversation.TurnIdentity) bool {
	if c == nil || identity.Generation == 0 || identity.ModelID == "" {
		return false
	}
	if identity.Generation < c.turnIdentity.Generation {
		return false
	}
	if identity.Generation == c.turnIdentity.Generation && c.turnIdentity.ModelID != "" {
		return c.turnIdentity == identity
	}
	c.turnIdentity = identity
	c.responseID, c.responseMessage = "", nil
	return true
}

// SwitchConnection replaces the active turn's connection (provider, account,
// model) within the same generation, so messages after a parent's
// request-boundary model change are attributed to the model that produced them.
func (c *Conversation) SwitchConnection(identity conversation.TurnIdentity) bool {
	if c == nil || identity.ModelID == "" || identity.Generation == 0 || identity.Generation != c.turnIdentity.Generation {
		return false
	}
	c.turnIdentity = identity
	if status := c.activeTurnStatus(""); status != nil && status.LifecyclePhase == "retrying" {
		c.ClearTurnStatus()
	}
	return true
}

func (c *Conversation) attributeTurn(message *conversation.Message) {
	if c == nil || message == nil || message.ModelID != "" {
		return
	}
	message.TurnGeneration = c.turnIdentity.Generation
	message.ProviderID = c.turnIdentity.ProviderID
	message.AccountID = c.turnIdentity.AccountID
	message.ModelID = c.turnIdentity.ModelID
	message.ExecutionID = c.turnIdentity.ExecutionID
}

// LastPromptID returns the durable input of a restored turn without copying
// the transcript. Steering and cancelled drafts never start a history scope.
func (c *Conversation) LastPromptID() string {
	if c == nil {
		return ""
	}
	for _, msg := range slices.Backward(c.messages) {
		if msg.Role != conversation.RoleUser || msg.PendingSteering || msg.LifecyclePhase == conversation.InputCancelled || msg.Origin == provider.OriginHumanSteering {
			continue
		}
		if msg.Collaboration != nil {
			return msg.Collaboration.HistoryMessageID
		}
		if msg.Origin == "" || msg.Origin == provider.OriginHuman {
			return msg.InternalID
		}
		return ""
	}
	return ""
}

// Messages returns detached copies of the transcript messages.
func (c *Conversation) Messages() []conversation.Message {
	if c == nil {
		return nil
	}
	out := make([]conversation.Message, len(c.messages))
	for i, message := range c.messages {
		out[i] = conversation.CloneMessage(*message)
	}
	return out
}

// RecentDialogue returns the last visible exchanges without copying tool
// results, hidden context, pending notes or the rest of a dense transcript.
func (c *Conversation) RecentDialogue(limit int) []conversation.Message {
	var rows []conversation.Message
	if c == nil || limit <= 0 {
		return nil
	}
	for _, msg := range slices.Backward(c.messages) {
		if msg.Content == "" || msg.ToolName != "" || msg.PendingSteering || msg.LifecyclePhase == conversation.InputCancelled || (msg.Role != conversation.RoleUser && msg.Role != conversation.RoleAssistant) {
			continue
		}
		rows = append(rows, conversation.Message{Role: msg.Role, Content: msg.Content})
		if len(rows) == limit {
			break
		}
	}
	slices.Reverse(rows)
	return rows
}

// Empty inspects presence without exporting the conversation.
func (c *Conversation) Empty() bool { return c == nil || len(c.messages) == 0 }

// Len returns the number of retained messages without exporting them.
func (c *Conversation) Len() int {
	if c == nil {
		return 0
	}
	return len(c.messages)
}

// TurnIdentity returns the attribution of the current provider turn.
func (c *Conversation) TurnIdentity() conversation.TurnIdentity {
	return c.turnIdentity
}

// TailThinking reports whether the last row is still receiving reasoning.
func (c *Conversation) TailThinking() bool {
	if c.Empty() {
		return false
	}
	last := c.lastNonPending()
	return last != nil && last.ThinkingActive
}

// Message returns a detached copy of one current record.
func (c *Conversation) Message(id string) (conversation.Message, bool) {
	if c == nil {
		return conversation.Message{}, false
	}
	message := c.byID[id]
	if message == nil {
		return conversation.Message{}, false
	}
	return conversation.CloneMessage(*message), true
}

// AppendMessage stores a copy of a message and returns its internal id.
func (c *Conversation) AppendMessage(message conversation.Message) string {
	if c == nil {
		return ""
	}
	copy := conversation.CloneMessage(message)
	if message.Recovery != nil && (c.lastRecovery.ID == "" || !message.Recovery.UpdatedAt.Before(c.lastRecovery.UpdatedAt)) {
		c.lastRecovery = *message.Recovery
	}
	c.noteBrief(&message)
	if copy.InternalID == "" || c.byID[copy.InternalID] != nil {
		copy.InternalID = c.nextMessageID()
	}
	c.insertMessage(&copy)
	c.index(&copy)
	c.commitChange(&copy)
	return copy.InternalID
}

// AppendMessageIfAbsent stores a message only when its id is not present yet.
func (c *Conversation) AppendMessageIfAbsent(message conversation.Message) bool {
	if c == nil || message.InternalID == "" || c.byID[message.InternalID] != nil {
		return false
	}
	c.AppendMessage(message)
	return true
}

// noteBrief keeps the first accepted human intent.
func (c *Conversation) noteBrief(message *conversation.Message) {
	if c.brief != "" || message.Role != conversation.RoleUser || message.PendingSteering || message.LifecyclePhase == conversation.InputCancelled ||
		message.Collaboration != nil ||
		message.Origin != "" && message.Origin != provider.OriginHuman && message.Origin != provider.OriginHumanSteering {
		return
	}
	for _, ch := range message.Content {
		if ch == '\n' || len(c.brief) >= 240 {
			break
		}
		c.brief += string(ch)
	}
}

// Brief retains the first accepted human intent without per-frame transcript scans.
func (c *Conversation) Brief() string {
	if c == nil {
		return ""
	}
	return c.brief
}

// insertMessage keeps pending input and operations below live output.
// A waiting operation follows the input queue, so admitting its first
// prompt cannot strand a waiting status in the middle of a response.
func (c *Conversation) insertMessage(message *conversation.Message) {
	c.pendingChange.structural = true
	insertAt := len(c.messages)
	if message.PendingSteering {
		for insertAt > 0 && c.messages[insertAt-1].LifecyclePhase == conversation.CompactionQueued {
			insertAt--
		}
	} else if !message.WaitingAtTail() {
		for insertAt > 0 && c.messages[insertAt-1].WaitingAtTail() {
			insertAt--
		}
		if message.Role != conversation.RoleStatus && insertAt > 0 &&
			c.messages[insertAt-1].Role == conversation.RoleStatus && c.messages[insertAt-1].LifecycleOperationID == "" {
			insertAt--
		}
	}
	c.messages = append(c.messages, nil)
	copy(c.messages[insertAt+1:], c.messages[insertAt:])
	c.messages[insertAt] = message
}

func (c *Conversation) lastNonPending() *conversation.Message {
	for _, v := range slices.Backward(c.messages) {
		if !v.WaitingAtTail() {
			return v
		}
	}
	return nil
}

// A completed reply or an answer from outside this turn is immutable,
// even when it happens to be the last assistant row during streaming.
func (c *Conversation) openAssistant(m *conversation.Message) bool {
	return m != nil && m.Role == conversation.RoleAssistant && m.TurnGeneration == c.turnIdentity.Generation && !m.TextComplete && !strings.HasPrefix(m.InternalID, replyPrefix)
}

// AcceptsStreamText reports whether streamed text for a message of role may
// enter the conversation. Text always continues the open message of its role;
// starting a new message needs a visible character. Providers stream
// separator newlines between output items, including late deltas of an
// answer item that closed before the tool calls that follow it. A message made
// only of them would be a blank row that splits the surrounding activity.
func (c *Conversation) AcceptsStreamText(role, text string) bool {
	if c == nil || text == "" {
		return false
	}
	if strings.TrimSpace(text) != "" {
		return true
	}
	for _, message := range slices.Backward(c.messages) {

		if message.WaitingAtTail() || message.Role == conversation.RoleStatus && message.LifecycleOperationID == "" {
			continue // queued steering and transient turn status are not content
		}
		if role == conversation.RoleAssistant {
			return c.openAssistant(message)
		}
		return message.Role == role && (role != conversation.RoleThinking || message.ThinkingActive)
	}
	return false
}

// ActiveThinking returns the current live thought without exporting the dense
// transcript. Promoted thoughts live in their owning pane's Conversation.
func (c *Conversation) ActiveThinking() (conversation.Message, bool) {
	if c != nil {
		if last := c.lastNonPending(); last != nil && last.Role == conversation.RoleThinking && last.ThinkingActive {
			return conversation.CloneMessage(*last), true
		}
	}
	return conversation.Message{}, false
}

// SetLatestThinkingKind settles presentation metadata without moving the
// accepted trace. A provisional thought keeps its original transcript slot,
// stable ID, and full body when post-response accounting becomes available.
func (c *Conversation) SetLatestThinkingKind(kind reasoning.Kind) bool {
	if c == nil || kind == reasoning.Unknown || kind == reasoning.Provisional {
		return false
	}
	for _, message := range slices.Backward(c.messages) {

		if message.WaitingAtTail() {
			continue
		}
		if message.TurnGeneration != c.turnIdentity.Generation {
			break
		}
		if message.Role != conversation.RoleThinking {
			continue
		}
		if message.ThinkingDisplay.Kind != reasoning.Provisional {
			return false
		}
		message.ThinkingDisplay.Kind = kind
		c.commitChange(message)
		return true
	}
	return false
}

// AppendPendingSteering stores a steering note that waits for confirmation.
func (c *Conversation) AppendPendingSteering(message conversation.Message) string {
	message.PendingSteering = true
	return c.AppendMessage(message)
}

// CancelQueuedInput settles only the named unadmitted input. If the receipt
// arrives later, its append-if-absent cannot recreate a waiting row.
func (c *Conversation) CancelQueuedInput(row conversation.Message) {
	if c == nil || row.InternalID == "" || row.Role != conversation.RoleUser || row.LifecyclePhase != conversation.InputCancelled {
		return
	}
	message := c.byID[row.InternalID]
	if message == nil {
		c.AppendMessage(row)
		return
	}
	if message.Role != conversation.RoleUser || !message.PendingSteering {
		return
	}
	message.PendingSteering = false
	message.LifecyclePhase, message.Time = row.LifecyclePhase, row.Time
	if len(row.Attachments) != 0 {
		message.Attachments = slices.Clone(row.Attachments)
	}
	c.commitChange(message)
}

// ConsumePendingSteering resolves one backend-confirmed note while retaining its
// user message.
func (c *Conversation) ConsumePendingSteering(id string) bool {
	if c == nil || id == "" {
		return false
	}
	message := c.byID[id]
	if message == nil || !message.PendingSteering {
		return false
	}
	message.PendingSteering = false
	// The note is now part of the next request. Keep the live turn indicator
	// below it even if that indicator existed before the note was submitted.
	if status := c.activeTurnStatus(""); status != nil {
		c.moveBeforePending(status)
	}
	c.commitChange(message)
	return true
}

// SettlePendingSteeringMessages settles matching notes in place. A locally
// accepted send belongs to conversation context even when its execution ends.
func (c *Conversation) SettlePendingSteeringMessages(ids []string) []conversation.Message {
	if c == nil || len(ids) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	var settled []conversation.Message
	for _, message := range c.messages {
		_, selected := wanted[message.InternalID]
		if selected && message.Role == conversation.RoleUser {
			message.PendingSteering = false
			c.changed(message)
			settled = append(settled, conversation.CloneMessage(*message))
		}
	}
	if len(settled) > 0 {
		c.commitChange(nil)
	}
	return settled
}

// SettlePendingSteeringIDs returns the number of named notes it settled.
func (c *Conversation) SettlePendingSteeringIDs(ids []string) int {
	return len(c.SettlePendingSteeringMessages(ids))
}

// PendingSteeringCount counts notes that still await admission.
func (c *Conversation) PendingSteeringCount() int {
	if c == nil {
		return 0
	}
	count := 0
	for _, message := range c.messages {
		if message.PendingSteering {
			count++
		}
	}
	return count
}

// AppendToken extends the accepted assistant row without creating another row.
func (c *Conversation) AppendToken(token string) {
	if c == nil || token == "" || len(c.messages) == 0 {
		return
	}
	last := c.lastNonPending()
	if !c.openAssistant(last) {
		return
	}
	offset := len(last.Content)
	c.appendText(last, token)
	c.responseMessage = last
	c.commitText(last, offset)
}

// EndText marks the streamed text so far as whole. The model can work on for
// seconds before the next content shows it, and it can still write more.
func (c *Conversation) EndText() {
	if c == nil {
		return
	}
	if last := c.lastNonPending(); c.openAssistant(last) && last.TextEnd != len(last.Content) {
		last.TextEnd = len(last.Content)
		c.commitChange(last)
	}
}

// BeginResponse fences later tokens to a new provider response.
func (c *Conversation) BeginResponse(id string) {
	if c != nil && (id == "" || id != c.responseID) {
		c.responseID, c.responseMessage = id, nil
	}
}

func (c *Conversation) appendText(message *conversation.Message, text string) {
	if c.textMessage != message {
		c.textBuilder = strings.Builder{}
		c.textBuilder.WriteString(message.Content)
		c.textMessage = message
	}
	c.textBuilder.WriteString(text)
	message.Content = c.textBuilder.String()
}

// AppendThinking appends unclassified reasoning text.
func (c *Conversation) AppendThinking(content string) {
	c.AppendReasoning(reasoning.Delta{Text: content})
}

// AppendReasoning extends the active reasoning row or starts one for a new block.
func (c *Conversation) AppendReasoning(delta reasoning.Delta) {
	if c == nil || delta.Text == "" || delta.Kind == reasoning.Encrypted {
		return
	}
	c.ClearTurnStatus()
	if len(c.messages) > 0 {
		last := c.lastNonPending()
		if last == nil {
			return
		}
		if last.Role == conversation.RoleThinking && last.ThinkingActive {
			offset := len(last.Content)
			display := last.ThinkingDisplay
			if offset == 0 || display.Kind == reasoning.Provisional && delta.Kind != reasoning.Provisional && delta.Kind != reasoning.Unknown {
				display.Kind = delta.Kind
			} else if display.Kind != delta.Kind {
				display.Kind = reasoning.Unknown
			}
			if delta.BlockID != "" && display.BlockID != delta.BlockID && offset != 0 {
				c.appendText(last, "\n\n")
			}
			if delta.BlockID != "" && last.ThinkingDisplay.BlockID != delta.BlockID {
				display.Start = len(last.Content)
				display.BlockID = delta.BlockID
			}
			last.ThinkingDisplay = display
			c.appendText(last, delta.Text)
			c.commitText(last, offset)
			return
		}
	}
	for _, message := range c.messages {
		if message.ThinkingActive {
			c.changed(message)
			message.ThinkingActive = false
		}
	}
	display := reasoning.Display{}
	content := display.Append("", delta)
	c.AppendMessage(conversation.Message{
		Role:            conversation.RoleThinking,
		Content:         content,
		ThinkingDisplay: display,
		Time:            time.Now(),
		ThinkingActive:  true,
		ExecutionID:     c.turnIdentity.ExecutionID, TurnGeneration: c.turnIdentity.Generation,
		AccountID:  c.turnIdentity.AccountID,
		ProviderID: c.turnIdentity.ProviderID,
		ModelID:    c.turnIdentity.ModelID,
	})
}

// EnsureAssistant opens an assistant row if the current tail is not one.
func (c *Conversation) EnsureAssistant() {
	if c == nil {
		return
	}
	c.ClearTurnStatus()
	if c.openAssistant(c.lastNonPending()) {
		return
	}
	c.AppendMessage(conversation.Message{
		Role: conversation.RoleAssistant, Time: time.Now(),
		ExecutionID: c.turnIdentity.ExecutionID, TurnGeneration: c.turnIdentity.Generation,
		AccountID:  c.turnIdentity.AccountID,
		ProviderID: c.turnIdentity.ProviderID, ModelID: c.turnIdentity.ModelID,
	})
}

// MarkAllThinkingDone settles all retained reasoning blocks after a normal completion.
func (c *Conversation) MarkAllThinkingDone() {
	if c == nil {
		return
	}
	changed := false
	for _, message := range c.messages {
		if message.Role == conversation.RoleThinking && (message.ThinkingActive || message.ThinkingInterrupted) {
			if message.ThinkingActive {
				message.ThinkingDuration = time.Since(message.Time)
			}
			message.ThinkingActive = false
			message.ThinkingInterrupted = false
			c.changed(message)
			changed = true
		}
	}
	c.bumpIf(changed)
}

// MarkAllThinkingInterrupted settles active reasoning without reporting it as completed.
func (c *Conversation) MarkAllThinkingInterrupted() {
	if c == nil {
		return
	}
	changed := false
	for _, message := range c.messages {
		if message.Role != conversation.RoleThinking {
			continue
		}
		if message.ThinkingActive {
			message.ThinkingInterrupted = true
			message.ThinkingDuration = time.Since(message.Time)
		}
		if message.ThinkingActive || message.ThinkingInterrupted {
			message.ThinkingActive = false
			c.changed(message)
			changed = true
		}
	}
	c.bumpIf(changed)
}

// MarkError retains an error row without deleting already accepted output.
func (c *Conversation) MarkError(reason string) {
	if c == nil {
		return
	}
	c.ClearTurnStatus()
	if len(c.messages) > 0 {
		message := c.messages[len(c.messages)-1]
		if c.openAssistant(message) && message.Content != "" {
			message.Incomplete = true
			message.IncompleteReason = reason
			c.commitChange(message)
		}
	}
	c.AppendMessage(conversation.Message{
		Role: conversation.RoleError, Content: reason, Time: time.Now(),
		ExecutionID: c.turnIdentity.ExecutionID, TurnGeneration: c.turnIdentity.Generation,
		AccountID:  c.turnIdentity.AccountID,
		ProviderID: c.turnIdentity.ProviderID, ModelID: c.turnIdentity.ModelID,
	})
}

// Finish settles the turn without appending an already accepted response twice.
func (c *Conversation) Finish(content, reason, boundaryID string) {
	if c == nil {
		return
	}
	c.ClearTurnStatus()
	if reason == "cancelled" {
		c.AppendMessage(conversation.Message{InternalID: boundaryID, Role: conversation.RoleStatus, LifecyclePhase: "stopped", LifecycleOperationID: boundaryID, Time: time.Now(), TurnGeneration: c.turnIdentity.Generation})
		return
	}
	incomplete := reason != "" && reason != "completed"
	if content != "" && !incomplete {
		// Completion acknowledges accepted text, not the presentation's current
		// streaming flag. Recovery settlement can clear that flag or add a status
		// row between the final token and done. Only this request's accepted
		// assistant row is acknowledged; never deduplicate historical prose or
		// append a continuation's suffix to a row which already contains it.
		if last := c.responseMessage; last != nil && c.byID[last.InternalID] == last &&
			last.Role == conversation.RoleAssistant && last.TurnGeneration == c.turnIdentity.Generation {
			return
		}
		if last := c.lastNonPending(); last != nil && last.Role == conversation.RoleAssistant &&
			last.TurnGeneration == c.turnIdentity.Generation && last.Content == "" {
			last.Content = content
			c.commitChange(last)
			return
		}
		c.AppendMessage(conversation.Message{
			Role: conversation.RoleAssistant, Content: content, Time: time.Now(),
			ExecutionID: c.turnIdentity.ExecutionID, TurnGeneration: c.turnIdentity.Generation,
			AccountID:  c.turnIdentity.AccountID,
			ProviderID: c.turnIdentity.ProviderID, ModelID: c.turnIdentity.ModelID,
		})
		return
	}
	if !incomplete {
		return
	}
	label := reason
	for _, message := range slices.Backward(c.messages) {

		if message.Role == conversation.RoleUser {
			break
		}
		if c.openAssistant(message) || message.Role == conversation.RoleThinking {
			message.Incomplete = true
			message.IncompleteReason = label
			c.commitChange(message)
			return
		}
	}
	c.AppendMessage(conversation.Message{
		Role: conversation.RoleAssistant, Incomplete: true, IncompleteReason: label, Time: time.Now(),
		ExecutionID: c.turnIdentity.ExecutionID, TurnGeneration: c.turnIdentity.Generation,
		AccountID:  c.turnIdentity.AccountID,
		ProviderID: c.turnIdentity.ProviderID, ModelID: c.turnIdentity.ModelID,
	})
}

func (c *Conversation) nextMessageID() string {
	for {
		c.nextID++
		id := "msg-" + formatUint(c.nextID)
		if c.byID[id] == nil {
			return id
		}
	}
}

func (c *Conversation) availableID(candidate string) string {
	if candidate == "" || c.byID[candidate] != nil {
		return c.nextMessageID()
	}
	return candidate
}

func (c *Conversation) index(message *conversation.Message) {
	if c.byID == nil {
		c.byID = make(map[string]*conversation.Message)
	}
	c.byID[message.InternalID] = message
	if message.ToolID != "" {
		c.byID[message.ToolID] = message
	}
}

func (c *Conversation) messageIndex(target *conversation.Message) int {
	for index, message := range c.messages {
		if message == target {
			return index
		}
	}
	return len(c.messages)
}

func (c *Conversation) bumpIf(changed bool) {
	if changed {
		c.commitChange(nil)
	}
}

func elapsed(start time.Time) time.Duration {
	if start.IsZero() {
		return 0
	}
	return time.Since(start)
}

func formatUint(value uint64) string {
	if value == 0 {
		return "0"
	}
	var buffer [20]byte
	index := len(buffer)
	for value > 0 {
		index--
		buffer[index] = byte('0' + value%10)
		value /= 10
	}
	return string(buffer[index:])
}

// AssistantText returns the assistant's words in turn generation, in order
// (all), and the words of its last message (last). It reads from the end.
func (c *Conversation) AssistantText(generation uint64) (all, last string) {
	if c == nil || generation == 0 {
		return "", ""
	}
	var parts []string
	for _, message := range slices.Backward(c.messages) {
		if message.TurnGeneration != 0 && message.TurnGeneration < generation {
			break
		}
		if message.TurnGeneration != generation || message.Role != conversation.RoleAssistant || message.Content == "" {
			continue
		}
		parts = append(parts, message.Content)
	}
	if len(parts) == 0 {
		return "", ""
	}
	slices.Reverse(parts)
	return strings.Join(parts, "\n\n"), parts[len(parts)-1]
}

// Reply is one message of the assistant in a turn.
type Reply struct {
	ID, Text string
	Turn     uint64
	// Whole means that the text ended. A cut reply is Incomplete.
	Whole, Incomplete bool
}

// MoreOfReply returns what message id got after offset, and if that text ended.
func (c *Conversation) MoreOfReply(id string, offset int) (string, bool) {
	if c == nil || c.byID[id] == nil || len(c.byID[id].Content) <= offset {
		return "", true
	}
	return c.byID[id].Content[offset:], c.textEnded(c.byID[id])
}

func (c *Conversation) textEnded(m *conversation.Message) bool {
	return m.TextEnd == len(m.Content) || c.TextComplete(m.InternalID)
}

// RepliesAfter returns the assistant's messages after message id, in order.
// It reads from the end and never goes back before turn generation.
func (c *Conversation) RepliesAfter(generation uint64, id string) []Reply {
	if c == nil {
		return nil
	}
	var replies []Reply
	for _, message := range slices.Backward(c.messages) {
		if message.InternalID == id || message.TurnGeneration != 0 && message.TurnGeneration < generation {
			break
		}
		if message.TurnGeneration == 0 || message.Role != conversation.RoleAssistant || message.Content == "" {
			continue
		}
		replies = append(replies, Reply{ID: message.InternalID, Text: message.Content, Turn: message.TurnGeneration, Whole: c.textEnded(message), Incomplete: message.Incomplete})
	}
	slices.Reverse(replies)
	return replies
}
