package sessionimport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// piReader reads Pi's sessions: sessions/--<folder>--/<time>_<id>.jsonl, a
// tree of entries (each names its parent) whose "message" entries hold the
// conversation. A long tool output keeps its last part in the session and
// names a file in the system's temporary folder for the rest.
type piReader struct{}

func init() { register("pi-jsonl", piReader{}) }

func (piReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	folders, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		dir := filepath.Join(root, folder.Name())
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
			id := strings.TrimSuffix(file.Name(), ".jsonl")
			if _, after, ok := strings.Cut(id, "_"); ok {
				id = after
			}
			emit(Entry{ID: id, Updated: updated, Size: size, Locator: path})
		}
	}
	return nil
}

func (piReader) head(ctx context.Context, entry *Entry) error {
	_, err := eachLine(ctx, entry.Locator, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		switch str(record, "type") {
		case "session":
			entry.Workspace = str(record, "cwd")
		case "session_info":
			if name := str(record, "name"); name != "" {
				entry.Title = title(name)
			}
		case "message":
			message := obj(record, "message")
			if entry.Title == "" && str(message, "role") == "user" {
				entry.Title = title(Message{Parts: piContent(message["content"])}.Text())
				return errStop
			}
		}
		return nil
	})
	return err
}

func (piReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path := entry.Locator
	session := &Session{ID: entry.ID, Files: []string{path}}
	provider, model := "", ""
	bad, err := eachLine(ctx, path, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		at := parseTime(record["timestamp"])
		if !at.IsZero() {
			if session.Created.IsZero() {
				session.Created = at
			}
			session.Updated = at
		}
		switch str(record, "type") {
		case "session":
			session.ID = str(record, "id")
			session.Workspace = str(record, "cwd")
			if parent := str(record, "parentSession"); parent != "" {
				session.Parent = parent
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "model_change":
			provider, model = str(record, "provider"), str(record, "modelId")
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "session_info":
			if name := str(record, "name"); name != "" {
				session.Title = title(name)
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "message":
			message := obj(record, "message")
			m := Message{ID: str(record, "id"), Parent: str(record, "parentId"), Time: at, Raw: []json.RawMessage{append([]byte(nil), line...)}}
			if t := parseTime(message["timestamp"]); !t.IsZero() {
				m.Time = t
			}
			parts := piContent(message["content"])
			switch str(message, "role") {
			case "user":
				m.Role = RoleUser
			case "assistant":
				m.Role = RoleAssistant
				m.Provider, m.Model = str(message, "provider"), str(message, "model")
				if m.Provider == "" {
					m.Provider, m.Model = provider, model
				}
				if usage := obj(message, "usage"); usage != nil {
					m.Usage = &Usage{Input: number(usage, "input"), Output: number(usage, "output"),
						CachedRead: number(usage, "cacheRead"), CachedWrite: number(usage, "cacheWrite")}
					if cost, ok := obj(usage, "cost")["total"].(json.Number); ok {
						if v, err := cost.Float64(); err == nil {
							m.Usage.Cost, m.Usage.Currency = &v, "USD"
						}
					}
				}
			case "toolResult":
				m.Role = RoleTool
				result := Part{Kind: PartToolResult, ToolID: str(message, "toolCallId"), ToolName: str(message, "toolName"),
					Failed: message["isError"] == true}
				var media []Part
				for _, part := range parts {
					if part.Kind == PartText {
						if result.Text != "" {
							result.Text += "\n"
						}
						result.Text += part.Text
					} else {
						media = append(media, part)
					}
				}
				if saved := str(obj(message, "details"), "fullOutputPath"); saved != "" {
					if data, err := piOutput(saved); err == nil {
						result.Shown, result.Text = result.Text, string(data)
					} else {
						session.Incomplete = append(session.Incomplete, "Pi kept only the last part of the output of tool call "+result.ToolID+" and its complete output file is gone; Crude kept that part.")
					}
				}
				parts = append([]Part{result}, media...)
			default:
				m.Role, m.Meta = RoleSystem, true
			}
			m.Parts = parts
			session.Messages = append(session.Messages, m)
		default:
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if bad > 0 {
		session.Incomplete = append(session.Incomplete, badLines(path, bad))
	}
	if session.Title == "" {
		for _, m := range session.Messages {
			if m.Role == RoleUser {
				session.Title = title(m.Text())
				break
			}
		}
	}
	return session, nil
}

// piOutput reads a complete tool output that Pi saved in the system's
// temporary folder. Only Pi's own file names there are read.
func piOutput(path string) ([]byte, error) {
	if !strings.HasPrefix(filepath.Base(path), "pi-") {
		return nil, os.ErrNotExist
	}
	return within(os.TempDir(), path)
}

func piContent(content any) []Part {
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
			case "image":
				data, _ := base64.StdEncoding.DecodeString(str(block, "data"))
				parts = append(parts, Part{Kind: PartImage, MimeType: str(block, "mimeType"), Data: data})
			case "toolCall":
				parts = append(parts, Part{Kind: PartToolCall, ToolID: str(block, "id"), ToolName: str(block, "name"), Input: raw(block["arguments"])})
			}
		}
		return parts
	}
	return nil
}
