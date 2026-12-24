package sessionimport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// claudeReader reads Claude Code's projects folder: one folder for each
// working folder, holding <session>.jsonl and a <session> folder with the
// complete outputs of large tool results (tool-results) and the sessions of
// subagents (subagents).
type claudeReader struct{}

func init() { register("claude-jsonl", claudeReader{}) }

func (claudeReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	projects, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		dir := filepath.Join(root, project.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			problem(dir, err.Error())
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".jsonl") {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			path := filepath.Join(dir, file.Name())
			updated, size := fileTime(path)
			emit(Entry{ID: strings.TrimSuffix(file.Name(), ".jsonl"), Updated: updated, Size: size, Locator: path})
		}
	}
	return nil
}

func (claudeReader) head(ctx context.Context, entry *Entry) error {
	_, err := eachLine(ctx, entry.Locator, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		if entry.Workspace == "" {
			entry.Workspace = str(record, "cwd")
		}
		switch str(record, "type") {
		case "summary", "ai-title":
			if text := str(record, "summary"); text != "" {
				entry.Title = title(text)
			}
		case "user":
			if entry.Title == "" && record["isMeta"] != true && record["isSidechain"] != true {
				if text := claudeUserText(obj(record, "message")); text != "" {
					entry.Title = title(text)
				}
			}
		}
		if entry.Title != "" && entry.Workspace != "" {
			return errStop
		}
		return nil
	})
	return err
}

// claudeUserText returns the text that the person typed in a user message,
// or empty for a message of tool results.
func claudeUserText(message map[string]any) string {
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, item := range content {
			block, _ := item.(map[string]any)
			if str(block, "type") == "text" {
				parts = append(parts, str(block, "text"))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func (claudeReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path := entry.Locator
	projectDir := filepath.Dir(path)
	sessionDir := strings.TrimSuffix(path, ".jsonl")
	session := &Session{ID: entry.ID, Files: []string{path}}
	var current *Message
	flush := func() {
		if current != nil {
			session.Messages = append(session.Messages, *current)
			current = nil
		}
	}
	var missing []string
	bad, err := eachLine(ctx, path, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		at := parseTime(record["timestamp"])
		if !at.IsZero() {
			if session.Created.IsZero() || at.Before(session.Created) {
				session.Created = at
			}
			if at.After(session.Updated) {
				session.Updated = at
			}
		}
		if session.Workspace == "" {
			session.Workspace = str(record, "cwd")
		}
		message := obj(record, "message")
		switch str(record, "type") {
		case "summary", "ai-title":
			if text := str(record, "summary"); text != "" {
				session.Title = title(text)
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "assistant":
			id := str(message, "id")
			if current == nil || current.Role != RoleAssistant || id == "" || current.ID != id {
				flush()
				current = &Message{ID: id, Parent: str(record, "parentUuid"), Role: RoleAssistant, Time: at, Model: str(message, "model"),
					Meta: record["isSidechain"] == true}
			}
			current.Raw = append(current.Raw, json.RawMessage(append([]byte(nil), line...)))
			if usage := claudeUsage(obj(message, "usage")); usage != nil {
				current.Usage = usage
			}
			current.Parts = append(current.Parts, claudeBlocks(message["content"])...)
		case "user":
			flush()
			m := Message{ID: str(record, "uuid"), Parent: str(record, "parentUuid"), Role: RoleUser, Time: at,
				Meta: record["isMeta"] == true || record["isSidechain"] == true,
				Raw:  []json.RawMessage{append([]byte(nil), line...)}}
			parts := claudeBlocks(message["content"])
			results := false
			for i := range parts {
				if parts[i].Kind != PartToolResult {
					continue
				}
				results = true
				result := obj(record, "toolUseResult")
				if saved := str(result, "persistedOutputPath"); saved != "" {
					data, err := within(projectDir, saved)
					if err != nil {
						missing = append(missing, "The complete output of tool call "+parts[i].ToolID+" ("+filepath.Base(saved)+") is not in Claude Code's folder; Crude kept the part that the session shows.")
						continue
					}
					parts[i].Shown = parts[i].Text
					parts[i].Text = string(data)
				}
			}
			if results {
				m.Role = RoleTool
			}
			m.Parts = parts
			session.Messages = append(session.Messages, m)
		case "system":
			flush()
			if text := str(record, "content"); text != "" {
				session.Messages = append(session.Messages, Message{ID: str(record, "uuid"), Parent: str(record, "parentUuid"), Role: RoleSystem, Time: at, Meta: true,
					Parts: []Part{{Kind: PartText, Text: text}}, Raw: []json.RawMessage{append([]byte(nil), line...)}})
			} else {
				session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
			}
		default:
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		}
		return nil
	})
	flush()
	if err != nil {
		return nil, err
	}
	if bad > 0 {
		session.Incomplete = append(session.Incomplete, badLines(path, bad))
	}
	session.Incomplete = append(session.Incomplete, missing...)
	if session.Title == "" {
		for _, m := range session.Messages {
			if m.Role == RoleUser && !m.Meta {
				session.Title = title(m.Text())
				break
			}
		}
	}
	if agents, err := os.ReadDir(filepath.Join(sessionDir, "subagents")); err == nil {
		for _, agent := range agents {
			if strings.HasSuffix(agent.Name(), ".jsonl") {
				session.Children = append(session.Children, Child{ID: strings.TrimSuffix(agent.Name(), ".jsonl")})
				session.Files = append(session.Files, filepath.Join(sessionDir, "subagents", agent.Name()))
			}
		}
	}
	return session, nil
}

func claudeBlocks(content any) []Part {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []Part{{Kind: PartText, Text: c}}
	case []any:
		var parts []Part
		for _, item := range c {
			block, _ := item.(map[string]any)
			switch str(block, "type") {
			case "text":
				parts = append(parts, Part{Kind: PartText, Text: str(block, "text")})
			case "thinking":
				parts = append(parts, Part{Kind: PartThinking, Text: str(block, "thinking")})
			case "redacted_thinking":
				parts = append(parts, Part{Kind: PartThinking, Text: "", Name: "redacted"})
			case "image", "document":
				parts = append(parts, claudeMedia(block))
			case "tool_use", "server_tool_use":
				parts = append(parts, Part{Kind: PartToolCall, ToolID: str(block, "id"), ToolName: str(block, "name"), Input: raw(block["input"])})
			case "tool_result":
				text, media := claudeResult(block["content"])
				parts = append(parts, Part{Kind: PartToolResult, ToolID: str(block, "tool_use_id"), Text: text, Failed: block["is_error"] == true})
				parts = append(parts, media...)
			}
		}
		return parts
	}
	return nil
}

func claudeMedia(block map[string]any) Part {
	kind := PartImage
	if str(block, "type") == "document" {
		kind = PartFile
	}
	source := obj(block, "source")
	part := Part{Kind: kind, MimeType: str(source, "media_type")}
	switch str(source, "type") {
	case "base64":
		if data, err := base64.StdEncoding.DecodeString(str(source, "data")); err == nil {
			part.Data = data
		}
	case "url":
		part.URI = str(source, "url")
	case "text":
		part.Data = []byte(str(source, "data"))
	}
	return part
}

func claudeResult(content any) (string, []Part) {
	switch c := content.(type) {
	case string:
		return c, nil
	case []any:
		var texts []string
		var media []Part
		for _, item := range c {
			block, _ := item.(map[string]any)
			switch str(block, "type") {
			case "text":
				texts = append(texts, str(block, "text"))
			case "image", "document":
				media = append(media, claudeMedia(block))
			}
		}
		return strings.Join(texts, "\n"), media
	}
	return "", nil
}

func claudeUsage(usage map[string]any) *Usage {
	if usage == nil {
		return nil
	}
	return &Usage{
		Input:       number(usage, "input_tokens"),
		Output:      number(usage, "output_tokens"),
		CachedRead:  number(usage, "cache_read_input_tokens"),
		CachedWrite: number(usage, "cache_creation_input_tokens"),
	}
}
