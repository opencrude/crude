//go:build !js

package sessionimport

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.kenn.io/agentsview/parser"
)

// convert turns what an AgentsView reader read into a Session. The reader
// keeps each message's source records; they become the message's Raw, and
// the attachments that they carry become parts. Tool results that the reader
// attaches to the call become a tool message after it, and answers that a
// format splits into one record for each item are joined into one message.
func convert(source Source, spec ReaderSpec, result parser.ParseResult, others int) *Session {
	ps := result.Session
	session := &Session{
		Source:    source.ID,
		ID:        sourceSessionID(spec.Reader, ps),
		Title:     strings.TrimSpace(ps.SessionName),
		Workspace: firstNonEmpty(ps.Cwd, ps.StartCwd),
		Created:   ps.StartedAt,
		Updated:   ps.EndedAt,
		Parent:    stripReaderPrefix(spec.Reader, ps.ParentSessionID),
	}
	if path, _, _ := strings.Cut(ps.File.Path, "#"); path != "" {
		session.Files = []string{path}
	}
	for _, record := range ps.SourceRecords {
		session.Raw = append(session.Raw, rawRecord(record))
	}
	session.Incomplete = append(session.Incomplete, ps.Gaps...)
	if ps.IsTruncated {
		session.Incomplete = append(session.Incomplete, source.Name+"'s store is missing part of this session.")
	}
	if ps.MalformedLines > 0 {
		session.Incomplete = append(session.Incomplete, damagedRecords(ps.MalformedLines))
	}
	if others > 0 {
		session.Incomplete = append(session.Incomplete, fmt.Sprintf("The session file also holds %d other branches of this conversation; Crude imports the main one.", others))
	}
	for _, pm := range result.Messages {
		for _, m := range convertMessage(pm) {
			appendMessage(session, m)
		}
		for _, call := range pm.ToolCalls {
			if call.SubagentSessionID != "" {
				session.Children = append(session.Children, Child{ToolID: call.ToolUseID, ID: stripReaderPrefix(spec.Reader, call.SubagentSessionID)})
			}
		}
	}
	if session.Title == "" {
		for _, m := range session.Messages {
			if m.Role == RoleUser && !m.Meta {
				if text := m.Text(); text != "" {
					session.Title = title(text)
					break
				}
			}
		}
	}
	return session
}

// appendMessage adds a message, joining an answer to the answer before it
// when a format writes one answer as several records: text, then a tool call.
func appendMessage(session *Session, m Message) {
	if n := len(session.Messages); n > 0 {
		last := &session.Messages[n-1]
		if last.Role == RoleAssistant && m.Role == RoleAssistant && !last.Meta && !m.Meta &&
			(last.ID == "" || m.ID == "" || last.ID == m.ID) && (last.Usage == nil || m.Usage == nil) &&
			!hasKind(last.Parts, PartToolCall) {
			last.ID = firstNonEmpty(last.ID, m.ID)
			last.Parent = firstNonEmpty(last.Parent, m.Parent)
			last.Model = firstNonEmpty(last.Model, m.Model)
			last.Provider = firstNonEmpty(last.Provider, m.Provider)
			if last.Time.IsZero() {
				last.Time = m.Time
			}
			if last.Usage == nil {
				last.Usage = m.Usage
			}
			last.Parts = append(last.Parts, m.Parts...)
			last.Raw = append(last.Raw, m.Raw...)
			return
		}
	}
	session.Messages = append(session.Messages, m)
}

func hasKind(parts []Part, kind PartKind) bool {
	for _, p := range parts {
		if p.Kind == kind {
			return true
		}
	}
	return false
}

// convertMessage returns the message and, for the results that the reader
// attaches to its tool calls, a tool message after it.
func convertMessage(pm parser.ParsedMessage) []Message {
	m := Message{
		ID:       pm.SourceUUID,
		Parent:   pm.SourceParentUUID,
		Time:     pm.Timestamp,
		Model:    pm.Model,
		Provider: pm.ModelProvider,
		Meta:     pm.IsSystem,
		Usage:    usageOf(pm.TokenUsage),
	}
	switch pm.Role {
	case parser.RoleAssistant:
		m.Role = RoleAssistant
	case parser.RoleSystem:
		m.Role, m.Meta = RoleSystem, true
	case parser.RoleTool:
		m.Role = RoleTool
	default:
		m.Role = RoleUser
	}
	for _, record := range pm.SourceRecords {
		m.Raw = append(m.Raw, rawRecord(record))
	}
	text, thinking := messageText(pm)
	if thinking != "" {
		m.Parts = append(m.Parts, Part{Kind: PartThinking, Text: thinking})
	}
	if text != "" {
		m.Parts = append(m.Parts, Part{Kind: PartText, Text: text})
	}
	media := recordMedia(m.Raw)
	var results []Part
	for _, r := range pm.ToolResults {
		results = append(results, Part{
			Kind: PartToolResult, ToolID: r.ToolUseID, Text: r.DecodedContent(), Shown: r.Shown,
			Failed: r.Status == "errored",
		})
	}
	for _, call := range pm.ToolCalls {
		part := Part{Kind: PartToolCall, ToolID: call.ToolUseID, ToolName: call.ToolName, Input: toolInput(call.InputJSON)}
		for _, d := range call.Diffs {
			part.Diffs = append(part.Diffs, Diff{Path: d.Path, Old: d.Old, New: d.New})
		}
		m.Parts = append(m.Parts, part)
	}
	// A message that holds only tool results is the tools' answer.
	if len(results) > 0 && text == "" && thinking == "" && len(pm.ToolCalls) == 0 {
		m.Role = RoleTool
		m.Parts = append(m.Parts, results...)
		m.Parts = append(m.Parts, media...)
		return []Message{m}
	}
	m.Parts = append(m.Parts, media...)
	out := []Message{m}
	var tool *Message
	addResult := func(part Part, raw string) {
		if tool == nil {
			tool = &Message{Role: RoleTool, Time: pm.Timestamp}
		}
		tool.Parts = append(tool.Parts, part)
		if raw != "" {
			tool.Raw = append(tool.Raw, rawRecord(raw))
		}
	}
	for _, part := range results {
		addResult(part, "")
	}
	for _, call := range pm.ToolCalls {
		for _, ev := range call.ResultEvents {
			if ev.Status == "started" || (ev.Content == "" && ev.Status != "errored") {
				continue
			}
			addResult(Part{
				Kind: PartToolResult, ToolID: call.ToolUseID, ToolName: call.ToolName, Text: ev.Content, Shown: ev.Shown,
				Failed: ev.Status == "errored",
			}, ev.SourceRecord)
			if !ev.Timestamp.IsZero() {
				tool.Time = ev.Timestamp
			}
		}
	}
	if tool != nil {
		tool.Parts = append(tool.Parts, recordMedia(tool.Raw)...)
		out = append(out, *tool)
	}
	return out
}

// thinkingBlock is how the readers mark thinking inside a message's text.
var thinkingBlock = regexp.MustCompile(`(?s)\[Thinking\]\n(.*?)\n\[/Thinking\]`)

// messageText returns what the message says, without the descriptions of
// its tool calls and the thinking that the readers add to the text, and the
// thinking alone.
func messageText(pm parser.ParsedMessage) (text, thinking string) {
	thinking = pm.ThinkingText
	if pm.DialogueText != nil {
		return strings.TrimSpace(*pm.DialogueText), thinking
	}
	text = pm.Content
	for _, call := range pm.ToolCalls {
		if call.Rendering != "" {
			text = strings.Replace(text, call.Rendering, "", 1)
		}
	}
	var found []string
	text = thinkingBlock.ReplaceAllStringFunc(text, func(block string) string {
		found = append(found, thinkingBlock.FindStringSubmatch(block)[1])
		return ""
	})
	if thinking == "" {
		thinking = strings.Join(found, "\n\n")
	}
	return strings.TrimSpace(text), thinking
}

// toolInput returns a tool call's input as JSON; text that is not JSON is
// kept as a JSON string.
func toolInput(input string) json.RawMessage {
	if input == "" {
		return nil
	}
	if json.Valid([]byte(input)) {
		return json.RawMessage(input)
	}
	quoted, _ := json.Marshal(input)
	return quoted
}

// rawRecord keeps a source record as JSON; a record that is not JSON, such as
// a damaged line or a text transcript, is kept as a JSON string.
func rawRecord(record string) json.RawMessage {
	if json.Valid([]byte(record)) {
		return json.RawMessage(record)
	}
	quoted, _ := json.Marshal(record)
	return quoted
}

// usageOf reads the token use that the readers record in Anthropic's names.
func usageOf(raw []byte) *Usage {
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	number := func(key string) *int64 {
		v, ok := fields[key]
		if !ok {
			return nil
		}
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			return nil
		}
		return &n
	}
	u := &Usage{
		Input:       number("input_tokens"),
		Output:      number("output_tokens"),
		CachedRead:  number("cache_read_input_tokens"),
		CachedWrite: number("cache_creation_input_tokens"),
		Reasoning:   number("reasoning_tokens"),
	}
	if micro := number("recorded_cost_microdollars"); micro != nil {
		cost := float64(*micro) / 1e6
		u.Cost, u.Currency = &cost, "USD"
	}
	if u.Input == nil && u.Output == nil && u.CachedRead == nil && u.CachedWrite == nil && u.Reasoning == nil && u.Cost == nil {
		return nil
	}
	return u
}

// readerPrefixes are the prefixes that the readers put before an agent's own
// session ids.
var readerPrefixes = map[string]string{
	"codex": "codex:", "cursor": "cursor:", "cursor-ide": "cursor-ide:", "gemini": "gemini:",
	"opencode": "opencode:", "kimi": "kimi:", "factory": "factory:", "pi": "pi:",
}

func stripReaderPrefix(reader, id string) string {
	return strings.TrimPrefix(id, readerPrefixes[reader])
}

// sourceSessionID returns the agent's own id of a session, the id that the
// agent takes to resume it.
func sourceSessionID(reader string, ps parser.ParsedSession) string {
	id := stripReaderPrefix(reader, ps.ID)
	switch reader {
	case "claude":
		return firstNonEmpty(ps.SourceSessionID, id)
	case "kimi":
		// <folder>:<agent>:<session>
		if _, session, ok := strings.CutLast(id, ":"); ok {
			return session
		}
	}
	return id
}

func damagedRecords(n int) string {
	if n == 1 {
		return "One record of this session is damaged and was not read."
	}
	return fmt.Sprintf("%d records of this session are damaged and were not read.", n)
}

// title returns the first line of a text, for a listing.
func title(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	return text
}
