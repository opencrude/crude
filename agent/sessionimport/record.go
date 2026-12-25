package sessionimport

import (
	"encoding/json"
	"time"
)

// Session is one session of another agent, as its files hold it.
type Session struct {
	// Source is the id of the source in sources.json, such as "codex".
	Source string `json:"source"`
	// SourceName names a source that sources.json does not list, such as
	// an agent program that replayed the session over ACP.
	SourceName string `json:"source_name,omitempty"`
	// ID is the agent's own id of the session.
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// Workspace is the folder that the agent worked in, or empty when the
	// source does not record it.
	Workspace string `json:"workspace,omitempty"`
	// Created and Updated are zero when the source does not record them.
	Created time.Time `json:"created,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
	// Files are the source files that were read, for the person's
	// reference and for the checksums of a repeated import.
	Files []string `json:"files,omitempty"`
	// Parent is the session that started this one, for a subagent session.
	Parent   string    `json:"parent,omitempty"`
	Children []Child   `json:"children,omitempty"`
	Messages []Message `json:"messages"`
	// Incomplete lists what the source does not hold in full, in plain
	// words, such as a tool output that the agent cut and did not keep.
	Incomplete []string `json:"incomplete,omitempty"`
	// Raw keeps the session-level records that are not mapped above.
	Raw []json.RawMessage `json:"raw,omitempty"`
}

// Child is a session that this session started, such as a subagent.
type Child struct {
	// ToolID is the tool call that started the child, when it is known.
	ToolID string `json:"tool_id,omitempty"`
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
}

// Role is who wrote a message.
type Role string

// The roles of a message.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	// RoleTool holds the results of tool calls.
	RoleTool Role = "tool"
	// RoleSystem holds instructions and notices that the agent added.
	RoleSystem Role = "system"
)

// Message is one message of a session.
type Message struct {
	// ID and Parent are the agent's own ids, when it records them.
	ID     string `json:"id,omitempty"`
	Parent string `json:"parent,omitempty"`
	Role   Role   `json:"role"`
	// Time is zero when the source does not record it.
	Time     time.Time `json:"time,omitzero"`
	Provider string    `json:"provider,omitempty"`
	Model    string    `json:"model,omitempty"`
	Parts    []Part    `json:"parts"`
	Usage    *Usage    `json:"usage,omitempty"`
	// Meta marks a message that the agent added for itself, such as
	// environment details or a system reminder, rather than one that the
	// person wrote or the model answered.
	Meta bool `json:"meta,omitempty"`
	// Raw keeps the source records of the message as they are.
	Raw []json.RawMessage `json:"raw,omitempty"`
}

// PartKind is the kind of a message part.
type PartKind string

// The kinds of a message part.
const (
	PartText     PartKind = "text"
	PartThinking PartKind = "thinking"
	// PartImage, PartAudio and PartFile carry their bytes in Data when the
	// source holds them, and their location in URI when it holds only that.
	PartImage PartKind = "image"
	PartAudio PartKind = "audio"
	PartFile  PartKind = "file"
	// PartToolCall starts a tool call; PartToolResult ends it. ToolID links
	// the two.
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
	PartPlan       PartKind = "plan"
)

// Part is one part of a message.
type Part struct {
	Kind PartKind `json:"kind"`
	Text string   `json:"text,omitempty"`

	MimeType string `json:"mime_type,omitempty"`
	Data     []byte `json:"data,omitempty"`
	Name     string `json:"name,omitempty"`
	URI      string `json:"uri,omitempty"`

	ToolID   string `json:"tool_id,omitempty"`
	ToolName string `json:"tool_name,omitempty"`
	// Input is the tool input as JSON.
	Input  json.RawMessage `json:"input,omitempty"`
	Failed bool            `json:"failed,omitempty"`
	// Shown is the text that the agent gave the model for a tool result,
	// when it differs from the complete result in Text, for example a
	// shortened preview.
	Shown string `json:"shown,omitempty"`
	// Diffs are the file changes of a tool call, whole.
	Diffs []Diff `json:"diffs,omitempty"`

	Plan []PlanEntry `json:"plan,omitempty"`
}

// Diff is a change to one file.
type Diff struct {
	Path string `json:"path"`
	// Old is nil for a new file.
	Old *string `json:"old,omitempty"`
	New string  `json:"new"`
}

// PlanEntry is one step of a plan.
type PlanEntry struct {
	Step string `json:"step"`
	// Status is pending, in_progress or completed.
	Status string `json:"status,omitempty"`
}

// Usage is the token use and cost of one model response, as the source
// recorded it. A nil field is unknown.
type Usage struct {
	Input       *int64   `json:"input,omitempty"`
	Output      *int64   `json:"output,omitempty"`
	CachedRead  *int64   `json:"cached_read,omitempty"`
	CachedWrite *int64   `json:"cached_write,omitempty"`
	Reasoning   *int64   `json:"reasoning,omitempty"`
	Cost        *float64 `json:"cost,omitempty"`
	// Currency is the currency of Cost, such as "USD".
	Currency string `json:"currency,omitempty"`
}

// Text returns the text parts of a message, joined.
func (m Message) Text() string {
	var out []byte
	for _, part := range m.Parts {
		if part.Kind != PartText || part.Text == "" {
			continue
		}
		if len(out) > 0 {
			out = append(out, '\n')
		}
		out = append(out, part.Text...)
	}
	return string(out)
}
