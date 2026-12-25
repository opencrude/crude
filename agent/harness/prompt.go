package harness

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
)

// DefaultModel is the model id of an ACP account that leaves the model to
// the agent.
const DefaultModel = "default"

// promptHistory says how the conversation that an agent did not see goes
// into its prompt.
type promptHistory struct {
	// window is the agent's context window in tokens, as it last reported
	// it, or 0 when it reported none.
	window int
	// spill saves the complete conversation text and returns its path, for
	// a conversation that does not fit the window.
	spill func(text string) (string, error)
}

// bytesPerToken is how many bytes of English text one token holds, about.
const bytesPerToken = 4

// promptBlocks builds the prompt for the messages that the agent session
// does not hold: messages[from:]. The input at the end, which the person or
// Crude wrote for this turn, goes as it is. Everything before it, which the
// agent did not see, goes first as the complete conversation, with its
// images, audio and files where the agent takes them. Nothing of it is cut.
// Only when the agent reported a context window that the conversation does
// not fit, the complete conversation goes as a file that the agent can read,
// and the newest part that fits half the window goes in the prompt.
func promptBlocks(messages []provider.ChatMessage, from int, fresh bool, capabilities acp.PromptCapabilities, history promptHistory) []acp.ContentBlock {
	if from < 0 || from > len(messages) {
		from = 0
	}
	start := len(messages)
	for start > from && turnloop.ExternalPromptOrigin(messages[start-1]) {
		start--
	}
	var blocks []acp.ContentBlock
	if text, attachments := renderHistory(messages[from:start]); text != "" {
		intro := "Other agents or models worked in this conversation since your last turn. This is what happened:"
		if fresh {
			intro = "This conversation started before you joined it. This is what happened so far. Continue from it:"
		}
		blocks = append(blocks, historyBlocks(intro, text, history)...)
		for i, message := range attachments {
			for _, block := range messageBlocks(message, capabilities) {
				if block.Text == nil {
					blocks = append(blocks, acp.TextBlock(fmt.Sprintf("[Attachment %d of the conversation above:]", i+1)), block)
				}
			}
		}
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
	if emptyContext(message) {
		return nil
	}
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

// emptyContext reports the note that Crude keeps for a turn with nothing to
// tell. It marks the turn as prepared and says nothing to an agent.
func emptyContext(message provider.ChatMessage) bool {
	return message.EffectiveOrigin() == provider.OriginRuntimeContext && prompt.IsEmptyTurnContext(message.Content.String())
}

func attachmentNote(part provider.ContentPart, kind string) string {
	if part.Filename != "" {
		kind += ", " + part.Filename + ","
	}
	return fmt.Sprintf("[The person attached %s that this message cannot show. When the message names its path, open the file there; Crude's read_file shows a picture.]", kind)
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

// historyBlocks returns the conversation text as prompt blocks: whole, or,
// when it does not fit the agent's reported window, as a link to the
// complete text and its newest part.
func historyBlocks(intro, text string, history promptHistory) []acp.ContentBlock {
	whole := intro + "\n\n<conversation>\n" + text + "\n</conversation>"
	if history.window <= 0 || history.spill == nil || len(whole) <= history.window*bytesPerToken {
		return []acp.ContentBlock{acp.TextBlock(whole)}
	}
	path, err := history.spill(text)
	if err != nil {
		// The agent gets all of it in the prompt; it can compact it.
		return []acp.ContentBlock{acp.TextBlock(whole)}
	}
	budget := history.window * bytesPerToken / 2
	cut := max(0, len(text)-budget)
	if i := strings.Index(text[cut:], "\n\n"); i >= 0 && cut > 0 {
		cut += i + 2
	}
	size := int64(len(text))
	uri := "file://" + filepath.ToSlash(path)
	mime := "text/markdown"
	return []acp.ContentBlock{
		acp.TextBlock(fmt.Sprintf("%s\n\nThe whole conversation is longer than your context window. It is in the file %s (%d bytes); read it for anything older than the part below.\n\n<conversation part=\"newest\">\n%s\n</conversation>", intro, path, size, text[cut:])),
		{ResourceLink: &acp.ContentBlockResourceLink{Type: "resource_link", Name: "conversation.md", Uri: uri, MimeType: &mime, Size: &size}},
	}
}

// renderHistory writes messages as plain conversation text, complete. It
// also returns the user messages with images, audio or files, so that the
// prompt can carry those too.
func renderHistory(messages []provider.ChatMessage) (string, []provider.ChatMessage) {
	var entries []string
	var attachments []provider.ChatMessage
	names := make(map[string]string)
	for _, message := range messages {
		if message.Role == "system" || emptyContext(message) {
			continue
		}
		switch message.Role {
		case "user":
			text := strings.TrimSpace(contentText(message))
			if text == "" {
				continue
			}
			for _, part := range message.Content.Parts() {
				if len(part.Data) > 0 || part.ImageURL != nil {
					attachments = append(attachments, message)
					text += fmt.Sprintf(" [attachment %d below]", len(attachments))
					break
				}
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
				entries = append(entries, fmt.Sprintf("Assistant used tool %s: %s", call.Function.Name, call.Function.Arguments))
			}
		case "tool":
			text := strings.TrimSpace(message.Content.String())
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
	return strings.Join(entries, "\n\n"), attachments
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
