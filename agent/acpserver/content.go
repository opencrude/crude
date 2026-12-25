package acpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/core/coreprotocol"
	"crude/types/attachment"
	captypes "crude/types/capability"
	"crude/types/conversation"
	"crude/types/usertext"
	"crude/workspace/agentstate"
)

// attachFunc keeps the bytes of a prompt's picture or file with the session and
// returns the label that stands for it in the text.
type attachFunc func(kind sessiondb.Kind, title, mime string, data []byte) (string, error)

// promptText turns ACP content blocks into the text of one Crude input.
// Crude reads files by itself, so a resource link names the path and an
// embedded resource gives its text. attach takes the content that is not text.
func promptText(blocks []acp.ContentBlock, attach attachFunc) (string, error) {
	var out strings.Builder
	space := func(next string) {
		if text := out.String(); text != "" && !strings.HasSuffix(text, "\n") && !strings.HasPrefix(next, "\n") {
			out.WriteString(" ")
		}
		out.WriteString(next)
	}
	line := func(text string) {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteString("\n")
		}
		out.WriteString(text)
	}
	file := func(kind sessiondb.Kind, title, mime, encoded string) error {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return acp.NewInvalidParams(map[string]string{"error": title + " is not valid base64."})
		}
		label, err := attach(kind, title, mime, data)
		if err != nil {
			return err
		}
		space(label)
		return nil
	}
	for _, block := range blocks {
		var err error
		switch {
		case block.Text != nil:
			space(block.Text.Text)
		case block.ResourceLink != nil:
			line("Attached file: " + resourcePath(block.ResourceLink.Uri))
		case block.Resource != nil && block.Resource.Resource.TextResourceContents != nil:
			resource := block.Resource.Resource.TextResourceContents
			line(fmt.Sprintf("Contents of %s:\n```\n%s\n```", resourcePath(resource.Uri), strings.TrimRight(resource.Text, "\n")))
		case block.Resource != nil && block.Resource.Resource.BlobResourceContents != nil:
			resource := block.Resource.Resource.BlobResourceContents
			path, mime := resourcePath(resource.Uri), ""
			if resource.MimeType != nil {
				mime = *resource.MimeType
			}
			if filepath.IsAbs(path) || attach == nil {
				line("Attached file: " + path)
				continue
			}
			kind := sessiondb.KindSelectedFile
			if strings.HasPrefix(mime, "image/") {
				kind = sessiondb.KindPastedImage
			}
			name := path[strings.LastIndexAny(path, "/\\:")+1:]
			if name == "" {
				name = "Attached file"
			}
			err = file(kind, name, mime, resource.Blob)
		case block.Image != nil && attach != nil:
			err = file(sessiondb.KindPastedImage, "Image", block.Image.MimeType, block.Image.Data)
		case block.Audio != nil && attach != nil:
			err = file(sessiondb.KindSelectedFile, "Audio"+audioExtension(block.Audio.MimeType), block.Audio.MimeType, block.Audio.Data)
		}
		if err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(out.String()), nil
}

// audioExtension is the file extension of an audio type: "audio/x-wav" is a
// ".wav" file.
func audioExtension(mime string) string {
	_, kind, _ := strings.Cut(strings.ToLower(mime), "/")
	kind, _, _ = strings.Cut(kind, ";")
	kind = strings.TrimPrefix(strings.TrimSpace(kind), "x-")
	switch kind {
	case "mpeg":
		kind = "mp3"
	case "mp4":
		kind = "m4a"
	case "wave", "":
		kind = "wav"
	}
	return "." + kind
}

// promptInput is one prompt as Crude takes it: its text and what the text's
// labels stand for.
type promptInput struct {
	text  string
	ids   []string
	spans []attachment.Target
}

// readPrompt reads the blocks of a prompt and keeps its pictures and files with
// the session, as the composer does.
func (l *live) readPrompt(ctx context.Context, blocks []acp.ContentBlock) (promptInput, error) {
	var in promptInput
	var targets []attachment.Target
	text, err := promptText(blocks, func(kind sessiondb.Kind, title, mime string, data []byte) (string, error) {
		create := &coreprotocol.ReferenceCreateRequest{Kind: kind, Title: title, Mime: mime}
		if kind == sessiondb.KindSelectedFile {
			create.Label = sessiondb.NamedReferenceLabel(title)
		}
		digest := sha256.Sum256(data)
		saved, err := l.srv.client.UploadReference(ctx, l.sp.id, coreprotocol.ReferenceUploadCommand{
			SessionID: l.id, Purpose: coreprotocol.ReferenceUploadCreate, Create: create,
			Size: int64(len(data)), Digest: hex.EncodeToString(digest[:]),
		}, bytes.NewReader(data))
		if err != nil {
			return "", acp.NewInvalidParams(map[string]string{"error": "Crude cannot take the attachment " + title + ": " + usertext.Reason(err)})
		}
		in.ids = append(in.ids, saved.Reference.ID)
		targets = append(targets, attachment.Target{ReferenceID: saved.Reference.ID, Label: saved.Reference.Label})
		return saved.Reference.Label, nil
	})
	if err != nil {
		return promptInput{}, err
	}
	if text == "" {
		return promptInput{}, acp.NewInvalidParams(map[string]string{"error": "The prompt is empty."})
	}
	in.text, in.spans = text, attachment.Locate(text, targets)
	return in, nil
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
	text, _ := promptText(prompt.Content, nil)
	return text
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
