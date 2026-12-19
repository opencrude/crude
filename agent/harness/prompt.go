package harness

import (
	"encoding/base64"
	"fmt"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/turnloop"
)

// DefaultModel is the model id of an ACP account that leaves the model to
// the agent.
const DefaultModel = "default"

// maxHistoryChars bounds the conversation text that a prompt carries for an
// agent that did not see it. The newest part stays.
const maxHistoryChars = 400_000

// maxHistoryToolChars bounds one tool result in that text.
const maxHistoryToolChars = 4_000

// promptBlocks builds the prompt for the messages that the agent session
// does not hold: messages[from:]. The input at the end, which the person or
// Crude wrote for this turn, goes as it is. Everything before it, which the
// agent did not see, goes first as one block of conversation text.
func promptBlocks(messages []provider.ChatMessage, from int, fresh bool, capabilities acp.PromptCapabilities) []acp.ContentBlock {
	if from < 0 || from > len(messages) {
		from = 0
	}
	start := len(messages)
	for start > from && turnloop.ExternalPromptOrigin(messages[start-1]) {
		start--
	}
	var blocks []acp.ContentBlock
	if history := renderHistory(messages[from:start]); history != "" {
		intro := "Other agents or models worked in this conversation since your last turn. This is what happened:"
		if fresh {
			intro = "This conversation started before you joined it. This is what happened so far. Continue from it:"
		}
		blocks = append(blocks, acp.TextBlock(intro+"\n\n<conversation>\n"+history+"\n</conversation>"))
	}
	for _, message := range messages[start:] {
		blocks = append(blocks, messageBlocks(message, capabilities)...)
	}
	if len(blocks) == 0 || start == len(messages) {
		blocks = append(blocks, acp.TextBlock("Continue."))
	}
	return blocks
}

// messageBlocks converts one input message to prompt content.
func messageBlocks(message provider.ChatMessage, capabilities acp.PromptCapabilities) []acp.ContentBlock {
	parts := message.Content.Parts()
	if len(parts) == 0 {
		if text := message.Content.String(); strings.TrimSpace(text) != "" {
			return []acp.ContentBlock{acp.TextBlock(text)}
		}
		return nil
	}
	var blocks []acp.ContentBlock
	for _, part := range parts {
		switch {
		case part.Type == "text" || (part.Text != "" && part.ImageURL == nil && len(part.Data) == 0):
			if part.Text != "" {
				blocks = append(blocks, acp.TextBlock(part.Text))
			}
		case part.ImageURL != nil || (len(part.Data) > 0 && strings.HasPrefix(part.MimeType, "image/")):
			data, mime := imageData(part)
			if data != "" && capabilities.Image {
				blocks = append(blocks, acp.ImageBlock(data, mime))
			} else {
				blocks = append(blocks, acp.TextBlock(attachmentNote(part, "an image")))
			}
		case len(part.Data) > 0 && strings.HasPrefix(part.MimeType, "audio/") && capabilities.Audio:
			blocks = append(blocks, acp.AudioBlock(base64.StdEncoding.EncodeToString(part.Data), part.MimeType))
		case len(part.Data) > 0 && isText(part.MimeType) && capabilities.EmbeddedContext:
			name := part.Filename
			if name == "" {
				name = "attachment"
			}
			mime := part.MimeType
			blocks = append(blocks, acp.ResourceBlock(acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{
				Uri: "attachment:///" + name, Text: string(part.Data), MimeType: &mime,
			}}))
		case len(part.Data) > 0 && isText(part.MimeType):
			blocks = append(blocks, acp.TextBlock(fmt.Sprintf("Attached file %s:\n%s", part.Filename, part.Data)))
		default:
			blocks = append(blocks, acp.TextBlock(attachmentNote(part, "a file")))
		}
	}
	return blocks
}

func attachmentNote(part provider.ContentPart, kind string) string {
	if part.Filename != "" {
		return fmt.Sprintf("[The person attached %s, %s, that this agent cannot read.]", kind, part.Filename)
	}
	return fmt.Sprintf("[The person attached %s that this agent cannot read.]", kind)
}

func isText(mime string) bool {
	return strings.HasPrefix(mime, "text/") || mime == "application/json" || strings.HasSuffix(mime, "+json") ||
		strings.HasSuffix(mime, "+xml") || mime == "application/xml"
}

// imageData returns base64 image bytes and their type.
func imageData(part provider.ContentPart) (string, string) {
	if len(part.Data) > 0 {
		return base64.StdEncoding.EncodeToString(part.Data), part.MimeType
	}
	url := part.ImageURL.URL
	header, data, ok := strings.Cut(url, ",")
	if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(header, ";base64") {
		return "", ""
	}
	return data, strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
}

// renderHistory writes messages as plain conversation text.
func renderHistory(messages []provider.ChatMessage) string {
	var entries []string
	names := make(map[string]string)
	for _, message := range messages {
		if message.Role == "system" {
			continue
		}
		switch message.Role {
		case "user":
			text := strings.TrimSpace(contentText(message))
			if text == "" {
				continue
			}
			label := "User"
			switch message.EffectiveOrigin() {
			case provider.OriginRuntimeContext, provider.OriginContinuation, provider.OriginTurnStopped,
				provider.OriginCheckpoint, provider.OriginCompactionRequest:
				label = "Crude"
			case provider.OriginPeer, provider.OriginAssignment:
				label = "Agent message"
			}
			entries = append(entries, label+": "+text)
		case "assistant":
			if text := strings.TrimSpace(message.Content.String()); text != "" {
				entries = append(entries, "Assistant: "+text)
			}
			for _, call := range message.ToolCalls {
				names[call.ID] = call.Function.Name
				entries = append(entries, fmt.Sprintf("Assistant used tool %s: %s", call.Function.Name, shorten(call.Function.Arguments, 600)))
			}
		case "tool":
			text := shorten(strings.TrimSpace(message.Content.String()), maxHistoryToolChars)
			name := names[message.ToolCallID]
			if name == "" {
				name = "tool"
			}
			status := "result"
			if message.ToolError {
				status = "error"
			}
			entries = append(entries, fmt.Sprintf("Tool %s %s: %s", name, status, text))
		}
	}
	text := strings.Join(entries, "\n\n")
	if len(text) > maxHistoryChars {
		cut := len(text) - maxHistoryChars
		if i := strings.Index(text[cut:], "\n\n"); i >= 0 {
			cut += i + 2
		}
		text = "[Earlier conversation left out.]\n\n" + text[cut:]
	}
	return text
}

func contentText(message provider.ChatMessage) string {
	parts := message.Content.Parts()
	if len(parts) == 0 {
		return message.Content.String()
	}
	var out []string
	for _, part := range parts {
		switch {
		case part.Text != "":
			out = append(out, part.Text)
		case part.ImageURL != nil || strings.HasPrefix(part.MimeType, "image/"):
			out = append(out, "[image]")
		case part.Filename != "":
			out = append(out, "[file "+part.Filename+"]")
		}
	}
	return strings.Join(out, "\n")
}

func shorten(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + "… (cut)"
}

// blockText returns the text of a content block of an agent's output.
func blockText(block acp.ContentBlock) string {
	switch {
	case block.Text != nil:
		return block.Text.Text
	case block.ResourceLink != nil:
		link := block.ResourceLink
		name := link.Name
		if link.Title != nil && *link.Title != "" {
			name = *link.Title
		}
		return fmt.Sprintf("[%s](%s)", name, link.Uri)
	case block.Resource != nil:
		if text := block.Resource.Resource.TextResourceContents; text != nil {
			return text.Text
		}
		return ""
	case block.Image != nil:
		return "[image]"
	case block.Audio != nil:
		return "[audio]"
	}
	return ""
}
