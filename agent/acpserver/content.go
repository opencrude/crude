package acpserver

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/tools"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// maxToolOutput bounds the tool output that one update carries. The full
// output stays in the Crude session.
const maxToolOutput = 64 << 10

// promptText turns ACP content blocks into the text of one Crude input.
// Crude reads files by itself, so a resource link names the path and an
// embedded resource gives its text.
func promptText(blocks []acp.ContentBlock) string {
	var out strings.Builder
	add := func(text string) {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteString("\n")
		}
		out.WriteString(text)
	}
	for _, block := range blocks {
		switch {
		case block.Text != nil:
			if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") && !strings.HasPrefix(block.Text.Text, "\n") {
				out.WriteString(" ")
			}
			out.WriteString(block.Text.Text)
		case block.ResourceLink != nil:
			add("Attached file: " + resourcePath(block.ResourceLink.Uri))
		case block.Resource != nil && block.Resource.Resource.TextResourceContents != nil:
			resource := block.Resource.Resource.TextResourceContents
			add(fmt.Sprintf("Contents of %s:\n```\n%s\n```", resourcePath(resource.Uri), strings.TrimRight(resource.Text, "\n")))
		case block.Resource != nil && block.Resource.Resource.BlobResourceContents != nil:
			add("Attached file: " + resourcePath(block.Resource.Resource.BlobResourceContents.Uri))
		case block.Image != nil:
			add("[An image was attached. Crude did not receive it.]")
		case block.Audio != nil:
			add("[An audio clip was attached. Crude did not receive it.]")
		}
	}
	return strings.TrimSpace(out.String())
}

// resourcePath gives a file URI as a local path and any other URI as is.
func resourcePath(uri string) string {
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" {
		return uri
	}
	path := parsed.Path
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}

// systemText returns the text of a system prompt that a client adds.
func systemText(prompt *acp.SystemPrompt) string {
	if prompt == nil {
		return ""
	}
	return promptText(prompt.Content)
}

// toolKind classifies a Crude tool for the client's display.
func toolKind(name string) acp.ToolKind {
	if kind, ok := strings.CutPrefix(name, tools.ExternalToolPrefix); ok {
		switch acp.ToolKind(kind) {
		case acp.ToolKindRead, acp.ToolKindEdit, acp.ToolKindDelete, acp.ToolKindMove, acp.ToolKindSearch,
			acp.ToolKindExecute, acp.ToolKindThink, acp.ToolKindFetch, acp.ToolKindSwitchMode:
			return acp.ToolKind(kind)
		}
		return acp.ToolKindOther
	}
	switch name {
	case "glob_files", "grep_files", "search_history", "capability_search":
		return acp.ToolKindSearch
	case "move_file":
		return acp.ToolKindMove
	case "web_fetch", "web_search":
		return acp.ToolKindFetch
	case "update_plan", "get_plan":
		return acp.ToolKindThink
	}
	metadata, ok := tools.NativeMetadata(name)
	if !ok {
		return acp.ToolKindOther
	}
	switch metadata.Effect {
	case captypes.EffectRead:
		return acp.ToolKindRead
	case captypes.EffectWrite:
		return acp.ToolKindEdit
	case captypes.EffectDelete:
		return acp.ToolKindDelete
	case captypes.EffectExecute:
		return acp.ToolKindExecute
	}
	return acp.ToolKindOther
}

// toolStatus maps a Crude tool row status to an ACP status.
func toolStatus(status string) acp.ToolCallStatus {
	switch status {
	case conversation.ToolStatusSuccess:
		return acp.ToolCallStatusCompleted
	case conversation.ToolStatusError, conversation.ToolStatusCancelled:
		return acp.ToolCallStatusFailed
	case conversation.ToolStatusCalling:
		return acp.ToolCallStatusInProgress
	}
	return acp.ToolCallStatusPending
}

// storedToolStatus settles a stored row. A row saved while its call ran has
// no live state left, so its result decides the status.
func storedToolStatus(m conversation.Message) string {
	switch m.ToolStatus {
	case conversation.ToolStatusSuccess, conversation.ToolStatusError, conversation.ToolStatusCancelled:
		return m.ToolStatus
	}
	if m.ToolOutcome.State != "" {
		return m.ToolOutcome.Status(false)
	}
	if m.Incomplete || m.Content == "" {
		return conversation.ToolStatusCancelled
	}
	return conversation.ToolStatusSuccess
}

func toolTitle(m conversation.Message) string {
	title := agentstate.ToolLabel(m.ToolName, m.ToolArgs)
	if m.ToolArgs != "" && !strings.Contains(title, m.ToolArgs) && len(m.ToolArgs) <= 120 {
		title += ": " + m.ToolArgs
	}
	return title
}

// toolLocations names the file that a file tool works on, when its summary
// is a path.
func toolLocations(root string, m conversation.Message) []acp.ToolCallLocation {
	switch toolKind(m.ToolName) {
	case acp.ToolKindRead, acp.ToolKindEdit, acp.ToolKindDelete, acp.ToolKindMove:
	default:
		return nil
	}
	path := strings.TrimSpace(m.ToolArgs)
	if path == "" || strings.ContainsAny(path, "\n\t:") && !filepath.IsAbs(path) || strings.Contains(path, ": ") {
		return nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return []acp.ToolCallLocation{{Path: path}}
}

func toolOutput(m conversation.Message) []acp.ToolCallContent {
	text := m.Content
	if text == "" {
		return nil
	}
	if len(text) > maxToolOutput {
		cut := maxToolOutput
		for cut > 0 && text[cut]&0xC0 == 0x80 {
			cut--
		}
		text = text[:cut] + "\n[Output shortened. The full output is in the Crude session.]"
	}
	return []acp.ToolCallContent{acp.ToolContent(acp.TextBlock(text))}
}

// unixTime reads a stored time that may be in seconds, milliseconds or
// nanoseconds since 1970.
func unixTime(value int64) time.Time {
	switch {
	case value <= 0:
		return time.Time{}
	case value > 1e15:
		return time.Unix(0, value)
	case value > 1e12:
		return time.UnixMilli(value)
	}
	return time.Unix(value, 0)
}
