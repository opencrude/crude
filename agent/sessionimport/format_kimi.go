package sessionimport

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// kimiReader reads Kimi Code's sessions: sessions/<folder>/<session>/ with
// state.json (folder and times) and agents/<agent>/wire.jsonl, the log of
// the agent's context and steps. A command whose output is large keeps it
// whole in agents/<agent>/tasks/<task>/output.log and names the task in the
// tool result.
type kimiReader struct{}

func init() { register("kimi-wire", kimiReader{}) }

func (kimiReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	folders, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		if !folder.IsDir() || strings.HasPrefix(folder.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, folder.Name())
		sessions, err := os.ReadDir(dir)
		if err != nil {
			problem(dir, err.Error())
			continue
		}
		for _, s := range sessions {
			if !s.IsDir() {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			wire := filepath.Join(dir, s.Name(), "agents", "main", "wire.jsonl")
			updated, size := fileTime(wire)
			if size == 0 && updated.IsZero() {
				continue
			}
			emit(Entry{ID: s.Name(), Updated: updated, Size: size, Locator: filepath.Join(dir, s.Name())})
		}
	}
	return nil
}

func (kimiReader) head(ctx context.Context, entry *Entry) error {
	if data, err := os.ReadFile(filepath.Join(entry.Locator, "state.json")); err == nil {
		if state, err := decode(data); err == nil {
			entry.Workspace = str(state, "cwd")
			if t := str(state, "title"); t != "" {
				entry.Title = title(t)
			}
		}
	}
	if entry.Title != "" {
		return nil
	}
	_, err := eachLine(ctx, filepath.Join(entry.Locator, "agents", "main", "wire.jsonl"), func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		if str(record, "type") == "context.append_message" {
			message := obj(record, "message")
			if str(message, "role") == "user" && str(obj(message, "origin"), "kind") == "user" {
				entry.Title = title(Message{Parts: kimiContent(message["content"])}.Text())
				return errStop
			}
		}
		return nil
	})
	return err
}

var kimiTask = regexp.MustCompile(`(?m)^task_id: (\S+)$`)

func (kimiReader) read(ctx context.Context, entry Entry) (*Session, error) {
	dir := entry.Locator
	agentDir := filepath.Join(dir, "agents", "main")
	wire := filepath.Join(agentDir, "wire.jsonl")
	session := &Session{ID: entry.ID, Files: []string{wire}}
	if data, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		session.Files = append(session.Files, filepath.Join(dir, "state.json"))
		if state, err := decode(data); err == nil {
			session.ID = str(state, "id")
			session.Workspace = str(state, "cwd")
			session.Created, session.Updated = parseTime(state["createdAt"]), parseTime(state["updatedAt"])
			if t := str(state, "title"); t != "" {
				session.Title = title(t)
			}
			session.Raw = append(session.Raw, json.RawMessage(data))
		}
	}
	provider, model := "", ""
	var current *Message
	flush := func() {
		if current != nil {
			session.Messages = append(session.Messages, *current)
			current = nil
		}
	}
	bad, err := eachLine(ctx, wire, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		at := parseTime(record["time"])
		switch str(record, "type") {
		case "profile.bind":
			if alias := str(record, "modelAlias"); alias != "" && model == "" {
				model = alias
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "context.append_message":
			flush()
			message := obj(record, "message")
			m := Message{ID: str(message, "id"), Time: at, Raw: []json.RawMessage{append([]byte(nil), line...)}, Parts: kimiContent(message["content"])}
			switch str(message, "role") {
			case "user":
				m.Role = RoleUser
				m.Meta = str(obj(message, "origin"), "kind") != "user"
			case "assistant":
				m.Role = RoleAssistant
			default:
				m.Role, m.Meta = RoleSystem, true
			}
			session.Messages = append(session.Messages, m)
		case "context.append_loop_event":
			event := obj(record, "event")
			switch str(event, "type") {
			case "content.part":
				if current == nil || current.Role != RoleAssistant {
					flush()
					current = &Message{Role: RoleAssistant, Time: at, Provider: provider, Model: model}
				}
				current.Raw = append(current.Raw, json.RawMessage(append([]byte(nil), line...)))
				current.Parts = append(current.Parts, kimiContent([]any{event["part"]})...)
			case "tool.call":
				if current == nil || current.Role != RoleAssistant {
					flush()
					current = &Message{Role: RoleAssistant, Time: at, Provider: provider, Model: model}
				}
				current.Raw = append(current.Raw, json.RawMessage(append([]byte(nil), line...)))
				input := raw(event["args"])
				if text, ok := event["argsRaw"].(string); ok && json.Valid([]byte(text)) {
					input = json.RawMessage(text)
				}
				current.Parts = append(current.Parts, Part{Kind: PartToolCall, ToolID: str(event, "toolCallId"), ToolName: str(event, "name"), Input: input})
			case "tool.result":
				flush()
				result := obj(event, "result")
				part := Part{Kind: PartToolResult, ToolID: str(event, "toolCallId"), Text: kimiOutput(result["output"]), Failed: result["isError"] == true}
				if match := kimiTask.FindStringSubmatch(part.Text); match != nil {
					if data, err := within(agentDir, filepath.Join("tasks", match[1], "output.log")); err == nil {
						part.Shown, part.Text = part.Text, string(data)
					} else {
						session.Incomplete = append(session.Incomplete, "Kimi Code saved the output of tool call "+part.ToolID+" as task "+match[1]+", and that file is gone; Crude kept the tool result text.")
					}
				}
				session.Messages = append(session.Messages, Message{Role: RoleTool, Time: at, Parts: []Part{part}, Raw: []json.RawMessage{append([]byte(nil), line...)}})
			case "step.end":
				// A step ends after its tool results, so its usage and its
				// response id belong to the step's answer, the last
				// assistant message.
				target := current
				if target == nil || target.Role != RoleAssistant {
					target = nil
					for i := len(session.Messages) - 1; i >= 0 && session.Messages[i].Role != RoleUser; i-- {
						if session.Messages[i].Role == RoleAssistant {
							target = &session.Messages[i]
							break
						}
					}
				}
				if target != nil {
					usage := obj(event, "usage")
					target.Usage = &Usage{Input: number(usage, "inputOther"), Output: number(usage, "output"),
						CachedRead: number(usage, "inputCacheRead"), CachedWrite: number(usage, "inputCacheCreation")}
					if target.ID == "" {
						target.ID = str(event, "messageId")
					}
					target.Raw = append(target.Raw, json.RawMessage(append([]byte(nil), line...)))
				} else {
					session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
				}
			default:
				session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
			}
		case "turn.ended":
			reply := obj(record, "replyModel")
			if p, m := str(reply, "provider"), str(reply, "model"); m != "" {
				// The model of a turn is known when it ends; give it to the
				// turn's answers that had only the alias.
				for i := len(session.Messages) - 1; i >= 0 && session.Messages[i].Role != RoleUser; i-- {
					if session.Messages[i].Role == RoleAssistant {
						session.Messages[i].Provider, session.Messages[i].Model = p, m
					}
				}
				if current != nil {
					current.Provider, current.Model = p, m
				}
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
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
		session.Incomplete = append(session.Incomplete, badLines(wire, bad))
	}
	if session.Title == "" {
		for _, m := range session.Messages {
			if m.Role == RoleUser && !m.Meta {
				session.Title = title(m.Text())
				break
			}
		}
	}
	return session, nil
}

func kimiOutput(output any) string {
	switch o := output.(type) {
	case string:
		return o
	case []any:
		return Message{Parts: kimiContent(o)}.Text()
	}
	return string(raw(output))
}

func kimiContent(content any) []Part {
	switch c := content.(type) {
	case string:
		return []Part{{Kind: PartText, Text: c}}
	case []any:
		var parts []Part
		for _, item := range c {
			block, _ := item.(map[string]any)
			switch str(block, "type") {
			case "text":
				parts = append(parts, Part{Kind: PartText, Text: str(block, "text")})
			case "think", "thinking":
				text := str(block, "think")
				if text == "" {
					text = str(block, "thinking")
				}
				parts = append(parts, Part{Kind: PartThinking, Text: text})
			case "image_url", "image":
				url := str(obj(block, "image_url"), "url")
				if url == "" {
					url = str(block, "url")
				}
				parts = append(parts, imageURLPart(url))
			}
		}
		return parts
	}
	return nil
}
