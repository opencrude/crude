package harness

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"crude/agent/sessionimport"

	acp "github.com/coder/acp-go-sdk"
)

// historyRecord turns a replayed agent session into a source record, the
// same record that Crude reads from an agent's own files. It keeps all that
// the agent sent: message boundaries and ids, every content block with its
// data, tool calls with their complete results and raw output, plans, and
// each update as the agent wrote it. ACP gives no message times, so they
// stay unknown.
type historyRecord struct {
	session *sessionimport.Session
	// open is the index of the message that the next chunk of the same
	// role and id goes into, or -1.
	open   int
	openID string
	calls  map[string]*historyCall
}

// historyCall is a tool call and the message that holds its result.
type historyCall struct {
	call, part int // message and part of the call
	result     int // message of the result
	title      string
	kind       string
	input      json.RawMessage
	content    []acp.ToolCallContent
	rawOutput  json.RawMessage
	status     acp.ToolCallStatus
}

func newHistoryRecord(source, sourceName, id, cwd string) *historyRecord {
	return &historyRecord{
		session: &sessionimport.Session{Source: source, SourceName: sourceName, ID: id, Workspace: cwd, Messages: []sessionimport.Message{}},
		open:    -1,
		calls:   map[string]*historyCall{},
	}
}

func raw(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

// add records one update.
func (r *historyRecord) add(update acp.SessionUpdate) {
	evidence := raw(update)
	switch {
	case update.UserMessageChunk != nil:
		c := update.UserMessageChunk
		r.chunk(sessionimport.RoleUser, messageID(c.MessageId), c.Content, false, evidence)
	case update.AgentMessageChunk != nil:
		c := update.AgentMessageChunk
		r.chunk(sessionimport.RoleAssistant, messageID(c.MessageId), c.Content, false, evidence)
	case update.AgentThoughtChunk != nil:
		c := update.AgentThoughtChunk
		r.chunk(sessionimport.RoleAssistant, messageID(c.MessageId), c.Content, true, evidence)
	case update.ToolCall != nil:
		r.toolCall(update.ToolCall, evidence)
	case update.ToolCallUpdate != nil:
		r.toolUpdate(update.ToolCallUpdate, evidence)
	case update.Plan != nil:
		r.plan(update.Plan.Entries, evidence)
	case update.SessionInfoUpdate != nil:
		info := update.SessionInfoUpdate
		if title, ok := info.Title.Value(); ok {
			r.session.Title = strings.TrimSpace(title)
		}
		if at, ok := info.UpdatedAt.Value(); ok {
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
				r.session.Updated = t
			}
		}
		r.session.Raw = append(r.session.Raw, evidence)
	default:
		// Usage, modes, commands, settings, notices, compaction and updates
		// that Crude does not know stay as the agent sent them.
		if evidence != nil {
			r.session.Raw = append(r.session.Raw, evidence)
		}
	}
}

func messageID(id *acp.MessageId) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

// target returns the message that a chunk of role and id goes into. A chunk
// without an id continues the open message of its role; a new id starts a
// new message.
func (r *historyRecord) target(role sessionimport.Role, id string) *sessionimport.Message {
	if r.open >= 0 {
		open := &r.session.Messages[r.open]
		if open.Role == role && (id == "" || id == r.openID || r.openID == "") {
			if id != "" && open.ID == "" {
				open.ID, r.openID = id, id
			}
			return open
		}
	}
	r.session.Messages = append(r.session.Messages, sessionimport.Message{ID: id, Role: role})
	r.open, r.openID = len(r.session.Messages)-1, id
	return &r.session.Messages[r.open]
}

func (r *historyRecord) chunk(role sessionimport.Role, id string, block acp.ContentBlock, thought bool, evidence json.RawMessage) {
	message := r.target(role, id)
	part := blockPart(block)
	if thought && part.Kind == sessionimport.PartText {
		part.Kind = sessionimport.PartThinking
	}
	// Text that streams in chunks joins the text part before it.
	if n := len(message.Parts); n > 0 && (part.Kind == sessionimport.PartText || part.Kind == sessionimport.PartThinking) && message.Parts[n-1].Kind == part.Kind {
		message.Parts[n-1].Text += part.Text
	} else {
		message.Parts = append(message.Parts, part)
	}
	if part.Kind != sessionimport.PartText && part.Kind != sessionimport.PartThinking || block.Text == nil {
		// Keep the block as the agent sent it: annotations and _meta too.
		message.Raw = append(message.Raw, evidence)
	}
}

// blockPart keeps one content block whole: an image or audio clip with its
// bytes, a resource with its text or bytes, a link with its address.
func blockPart(block acp.ContentBlock) sessionimport.Part {
	switch {
	case block.Text != nil:
		return sessionimport.Part{Kind: sessionimport.PartText, Text: block.Text.Text}
	case block.Image != nil:
		part := sessionimport.Part{Kind: sessionimport.PartImage, MimeType: block.Image.MimeType}
		if block.Image.Uri != nil {
			part.URI = *block.Image.Uri
		}
		part.Data, part.Text = decodeData(block.Image.Data)
		return part
	case block.Audio != nil:
		part := sessionimport.Part{Kind: sessionimport.PartAudio, MimeType: block.Audio.MimeType}
		part.Data, part.Text = decodeData(block.Audio.Data)
		return part
	case block.ResourceLink != nil:
		link := block.ResourceLink
		part := sessionimport.Part{Kind: sessionimport.PartFile, Name: link.Name, URI: link.Uri}
		if link.Title != nil && *link.Title != "" {
			part.Name = *link.Title
		}
		if link.MimeType != nil {
			part.MimeType = *link.MimeType
		}
		return part
	case block.Resource != nil:
		resource := block.Resource.Resource
		switch {
		case resource.TextResourceContents != nil:
			text := resource.TextResourceContents
			part := sessionimport.Part{Kind: sessionimport.PartFile, URI: text.Uri, Name: text.Uri, Text: text.Text}
			if text.MimeType != nil {
				part.MimeType = *text.MimeType
			}
			return part
		case resource.BlobResourceContents != nil:
			blob := resource.BlobResourceContents
			part := sessionimport.Part{Kind: sessionimport.PartFile, URI: blob.Uri, Name: blob.Uri}
			if blob.MimeType != nil {
				part.MimeType = *blob.MimeType
			}
			part.Data, part.Text = decodeData(blob.Blob)
			return part
		}
	}
	return sessionimport.Part{Kind: sessionimport.PartFile, Text: string(raw(block))}
}

// decodeData returns the bytes of base64 data. Data that is not base64 is
// kept as the text that the agent sent.
func decodeData(data string) ([]byte, string) {
	if decoded, err := base64.StdEncoding.DecodeString(data); err == nil {
		return decoded, ""
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(data); err == nil {
		return decoded, ""
	}
	return nil, data
}

func (r *historyRecord) toolCall(call *acp.SessionUpdateToolCall, evidence json.RawMessage) {
	id := string(call.ToolCallId)
	if state, ok := r.calls[id]; ok {
		// A second announcement of the same call updates it.
		state.title, state.kind = call.Title, string(call.Kind)
		if len(call.RawInput) > 0 {
			state.input = call.RawInput
		}
		if len(call.Content) > 0 {
			state.content = call.Content
		}
		if len(call.RawOutput) > 0 {
			state.rawOutput = call.RawOutput
		}
		if call.Status != "" {
			state.status = call.Status
		}
		r.settle(state, evidence)
		return
	}
	message := r.target(sessionimport.RoleAssistant, "")
	message.Parts = append(message.Parts, sessionimport.Part{Kind: sessionimport.PartToolCall, ToolID: id})
	message.Raw = append(message.Raw, evidence)
	state := &historyCall{call: r.open, part: len(message.Parts) - 1, title: call.Title, kind: string(call.Kind),
		input: call.RawInput, content: call.Content, rawOutput: call.RawOutput, status: call.Status}
	r.session.Messages = append(r.session.Messages, sessionimport.Message{Role: sessionimport.RoleTool})
	state.result = len(r.session.Messages) - 1
	r.calls[id] = state
	// The agent's next words are a message of their own, after the result.
	r.open, r.openID = -1, ""
	r.settle(state, nil)
}

func (r *historyRecord) toolUpdate(update *acp.SessionToolCallUpdate, evidence json.RawMessage) {
	id := string(update.ToolCallId)
	state, ok := r.calls[id]
	if !ok {
		// An update of a call that the replay did not announce.
		title, _ := update.Title.Value()
		kind, _ := update.Kind.Value()
		r.toolCall(&acp.SessionUpdateToolCall{ToolCallId: update.ToolCallId, Title: title, Kind: kind}, nil)
		state = r.calls[id]
	}
	if title, ok := update.Title.Value(); ok {
		state.title = title
	}
	if kind, ok := update.Kind.Value(); ok {
		state.kind = string(kind)
	}
	if input, ok := update.RawInput.Value(); ok {
		state.input = input
	}
	if content, ok := update.Content.Value(); ok {
		state.content = content
	}
	if output, ok := update.RawOutput.Value(); ok {
		state.rawOutput = output
	}
	if status, ok := update.Status.Value(); ok {
		state.status = status
	}
	r.settle(state, evidence)
}

// settle writes a call's current state into its call part and its result
// message. The result's text is the complete output: the raw output when it
// holds more than the content that the agent shows, which then is the
// shown text.
func (r *historyRecord) settle(state *historyCall, evidence json.RawMessage) {
	callPart := &r.session.Messages[state.call].Parts[state.part]
	callPart.ToolName = state.kind
	if callPart.ToolName == "" {
		callPart.ToolName = "other"
	}
	callPart.Name = state.title
	callPart.Input = state.input
	result := &r.session.Messages[state.result]
	if evidence != nil {
		result.Raw = append(result.Raw, evidence)
	}
	parts := []sessionimport.Part{{Kind: sessionimport.PartToolResult, ToolID: callPart.ToolID, ToolName: callPart.ToolName,
		Failed: state.status == acp.ToolCallStatusFailed}}
	main := &parts[0]
	var shown []string
	for _, item := range state.content {
		switch {
		case item.Content != nil:
			part := blockPart(item.Content.Content)
			if part.Kind == sessionimport.PartText {
				shown = append(shown, part.Text)
				continue
			}
			parts = append(parts, part)
			main = &parts[0]
		case item.Diff != nil:
			diff := item.Diff
			main.Diffs = append(main.Diffs, sessionimport.Diff{Path: diff.Path, Old: diff.OldText, New: diff.NewText})
		case item.Terminal != nil:
			shown = append(shown, "[Terminal "+string(item.Terminal.TerminalId)+"]")
		}
	}
	text := strings.Join(shown, "\n")
	if output := rawOutputText(state.rawOutput); len(output) > len(text) {
		main.Text, main.Shown = output, text
	} else {
		main.Text = text
	}
	if state.status != acp.ToolCallStatusCompleted && state.status != acp.ToolCallStatusFailed && main.Text == "" && len(main.Diffs) == 0 && len(parts) == 1 {
		// No result yet; the projection marks the call as without a result.
		result.Parts = nil
		return
	}
	result.Parts = parts
}

// rawOutputText reads the text of a tool's raw output: a string, or the
// output field that agents use. Other shapes stay in the evidence.
func rawOutputText(data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(data, &text) == nil {
		return text
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return ""
	}
	for _, key := range []string{"output", "stdout", "content", "result", "text"} {
		if value, ok := object[key]; ok && json.Unmarshal(value, &text) == nil {
			return text
		}
	}
	return ""
}

func (r *historyRecord) plan(entries []acp.PlanEntry, evidence json.RawMessage) {
	plan := make([]sessionimport.PlanEntry, len(entries))
	for i, entry := range entries {
		plan[i] = sessionimport.PlanEntry{Step: entry.Content, Status: string(entry.Status)}
	}
	message := r.target(sessionimport.RoleAssistant, "")
	if n := len(message.Parts); n > 0 && message.Parts[n-1].Kind == sessionimport.PartPlan {
		message.Parts[n-1].Plan = plan
	} else {
		message.Parts = append(message.Parts, sessionimport.Part{Kind: sessionimport.PartPlan, Plan: plan})
	}
	message.Raw = append(message.Raw, evidence)
}

// close removes result messages of calls that never reported a result: the
// projection gives such a call a result that says so.
func (r *historyRecord) close() *sessionimport.Session {
	messages := r.session.Messages[:0]
	for _, message := range r.session.Messages {
		if message.Role == sessionimport.RoleTool && len(message.Parts) == 0 {
			continue
		}
		messages = append(messages, message)
	}
	r.session.Messages = messages
	return r.session
}
