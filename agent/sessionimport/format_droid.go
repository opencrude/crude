package sessionimport

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// droidReader reads Droid's sessions: sessions/<folder>/<id>.jsonl, with
// Anthropic-style messages, and <id>.settings.json beside it with the model
// and token use.
type droidReader struct{}

func init() { register("droid-jsonl", droidReader{}) }

// droidShortened is the output size from which Droid's session file may hold
// only part of a tool output: Droid does not record whether it shortened one.
const droidShortened = 32 << 10

func (droidReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	folders, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		dir := filepath.Join(root, folder.Name())
		if !folder.IsDir() {
			continue
		}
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

func (droidReader) head(ctx context.Context, entry *Entry) error {
	_, err := eachLine(ctx, entry.Locator, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		if str(record, "type") == "session_start" {
			entry.Title, entry.Workspace = title(str(record, "title")), str(record, "cwd")
			return errStop
		}
		return nil
	})
	return err
}

func (droidReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path := entry.Locator
	session := &Session{ID: entry.ID, Files: []string{path}}
	settingsPath := strings.TrimSuffix(path, ".jsonl") + ".settings.json"
	model := ""
	if data, err := os.ReadFile(settingsPath); err == nil {
		session.Files = append(session.Files, settingsPath)
		if settings, err := decode(data); err == nil {
			model = str(settings, "model")
			session.Raw = append(session.Raw, json.RawMessage(data))
		}
	}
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
		case "session_start":
			session.ID = str(record, "id")
			session.Title = title(str(record, "title"))
			session.Workspace = str(record, "cwd")
			if parent := str(record, "parentSessionId"); parent != "" {
				session.Parent = parent
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "message":
			message := obj(record, "message")
			m := Message{ID: str(record, "id"), Parent: str(record, "parentId"), Time: at, Raw: []json.RawMessage{append([]byte(nil), line...)}}
			parts := claudeBlocks(message["content"])
			switch str(message, "role") {
			case "assistant":
				m.Role = RoleAssistant
				m.Model = str(message, "modelId")
				if m.Model == "" {
					m.Model = model
				}
			case "user":
				m.Role = RoleUser
				m.Meta = message["systemNotice"] == true || str(message, "visibility") == "llm_only"
				for _, part := range parts {
					if part.Kind != PartToolResult {
						continue
					}
					m.Role = RoleTool
					if len(part.Text) >= droidShortened {
						session.Incomplete = append(session.Incomplete, fmt.Sprintf("Droid may have kept only part of the output of tool call %s (%d bytes); its session file does not keep more.", part.ToolID, len(part.Text)))
					}
				}
			default:
				m.Role, m.Meta = RoleSystem, true
			}
			m.Parts = parts
			session.Messages = append(session.Messages, m)
		case "agent_turn_figures":
			// The token use of a turn belongs to the turn's last answer.
			figures := obj(obj(record, "figures"), "tokenUsage")
			for i := len(session.Messages) - 1; i >= 0; i-- {
				if session.Messages[i].Role == RoleAssistant {
					session.Messages[i].Usage = &Usage{Input: number(figures, "inputTokens"), Output: number(figures, "outputTokens"),
						CachedRead: number(figures, "cacheReadTokens"), CachedWrite: number(figures, "cacheCreationTokens"), Reasoning: number(figures, "thinkingTokens")}
					break
				}
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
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
	return session, nil
}
