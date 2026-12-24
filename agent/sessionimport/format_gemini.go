package sessionimport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// geminiReader reads Gemini CLI's chats: tmp/<project>/chats/session-*.jsonl,
// a log where a record with an id that came before replaces it, "$set"
// changes session fields and "$patch" changes messages, or session-*.json, a
// single document of older versions. tmp/<project>/.project_root holds the
// project folder.
type geminiReader struct{}

func init() { register("gemini-chat", geminiReader{}) }

func (geminiReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	projects, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		dir := filepath.Join(root, project.Name(), "chats")
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if file.IsDir() || !strings.HasPrefix(name, "session-") || (!strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".json")) {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			path := filepath.Join(dir, name)
			updated, size := fileTime(path)
			emit(Entry{ID: strings.TrimSuffix(strings.TrimSuffix(name, ".jsonl"), ".json"), Updated: updated, Size: size, Locator: path})
		}
	}
	return nil
}

func (r geminiReader) head(ctx context.Context, entry *Entry) error {
	session, err := r.read(ctx, *entry)
	if err != nil {
		return err
	}
	entry.ID, entry.Title, entry.Workspace = session.ID, session.Title, session.Workspace
	return nil
}

// geminiDoc is a session as Gemini CLI keeps it once its log is replayed.
type geminiDoc struct {
	fields   map[string]any
	order    []string
	messages map[string]map[string]any
	raw      []json.RawMessage
}

func (d *geminiDoc) put(message map[string]any) {
	id := str(message, "id")
	if id == "" {
		id = "#" + strconv.Itoa(len(d.order))
	}
	if _, ok := d.messages[id]; !ok {
		d.order = append(d.order, id)
	}
	d.messages[id] = message
}

func (r geminiReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path := entry.Locator
	doc := &geminiDoc{fields: map[string]any{}, messages: map[string]map[string]any{}}
	bad := 0
	if strings.HasSuffix(path, ".json") {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		whole, err := decode(data)
		if err != nil {
			return nil, err
		}
		for key, value := range whole {
			if key != "messages" {
				doc.fields[key] = value
			}
		}
		for _, item := range list(whole, "messages") {
			if message, ok := item.(map[string]any); ok {
				doc.put(message)
			}
		}
	} else {
		var err error
		bad, err = eachLine(ctx, path, func(line []byte) error {
			record, err := decode(line)
			if err != nil {
				return nil
			}
			switch {
			case record["$set"] != nil:
				for key, value := range obj(record, "$set") {
					doc.fields[key] = value
				}
			case record["$patch"] != nil:
				for _, item := range list(obj(record, "$patch"), "updates") {
					update, _ := item.(map[string]any)
					if message, ok := doc.messages[str(update, "id")]; ok {
						for key, value := range update {
							message[key] = value
						}
					}
				}
			case record["sessionId"] != nil && record["type"] == nil:
				for key, value := range record {
					doc.fields[key] = value
				}
			case record["type"] != nil:
				doc.put(record)
			default:
				doc.raw = append(doc.raw, json.RawMessage(append([]byte(nil), line...)))
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	session := &Session{ID: str(doc.fields, "sessionId"), Files: []string{path},
		Created: parseTime(doc.fields["startTime"]), Updated: parseTime(doc.fields["lastUpdated"]), Raw: doc.raw}
	if session.ID == "" {
		session.ID = entry.ID
	}
	if text := str(doc.fields, "summary"); text != "" {
		session.Title = title(text)
	}
	projectDir := filepath.Dir(filepath.Dir(path))
	if data, err := os.ReadFile(filepath.Join(projectDir, ".project_root")); err == nil {
		session.Workspace = strings.TrimSpace(string(data))
	}
	session.Raw = append(session.Raw, raw(doc.fields))
	answered := make(map[string]bool)
	for _, id := range doc.order {
		for _, part := range geminiParts(doc.messages[id]["content"]) {
			if part.Kind == PartToolResult {
				answered[part.ToolID] = true
			}
		}
	}
	tmpRoot := filepath.Dir(projectDir)
	for _, id := range doc.order {
		record := doc.messages[id]
		m := Message{ID: str(record, "id"), Time: parseTime(record["timestamp"]), Model: str(record, "model"), Raw: []json.RawMessage{raw(record)}}
		parts := geminiParts(record["content"])
		switch str(record, "type") {
		case "user":
			m.Role = RoleUser
			for _, part := range parts {
				if part.Kind == PartToolResult {
					m.Role = RoleTool
				}
			}
			if strings.HasPrefix(strings.TrimSpace(m.textOf(parts)), "<session_context>") {
				m.Meta = true
			}
		case "gemini":
			m.Role = RoleAssistant
			var thoughts []string
			for _, item := range list(record, "thoughts") {
				thought, _ := item.(map[string]any)
				text := strings.TrimSpace(str(thought, "subject") + "\n" + str(thought, "description"))
				if text != "" {
					thoughts = append(thoughts, text)
				}
			}
			if len(thoughts) > 0 {
				parts = append([]Part{{Kind: PartThinking, Text: strings.Join(thoughts, "\n\n")}}, parts...)
			}
			calls := make(map[string]bool)
			for _, part := range parts {
				if part.Kind == PartToolCall {
					calls[part.ToolID] = true
				}
			}
			var results []Part
			for _, item := range list(record, "toolCalls") {
				call, _ := item.(map[string]any)
				callID := str(call, "id")
				if !calls[callID] {
					parts = append(parts, Part{Kind: PartToolCall, ToolID: callID, ToolName: str(call, "name"), Input: raw(call["args"])})
				}
				if !answered[callID] {
					for _, result := range geminiParts(call["result"]) {
						if result.Kind == PartToolResult {
							results = append(results, result)
						}
					}
				}
			}
			if tokens := obj(record, "tokens"); tokens != nil {
				m.Usage = &Usage{Input: number(tokens, "input"), Output: number(tokens, "output"), CachedRead: number(tokens, "cached"), Reasoning: number(tokens, "thoughts")}
			}
			if len(results) > 0 {
				m.Parts = parts
				session.Messages = append(session.Messages, m)
				m = Message{Role: RoleTool, Time: m.Time}
				parts = results
			}
		default:
			m.Role, m.Meta = RoleSystem, true
			if text, ok := record["content"].(string); ok {
				parts = []Part{{Kind: PartText, Text: text}}
			}
		}
		m.Parts = parts
		session.Messages = append(session.Messages, m)
	}
	// A tool result that Gemini CLI shortened names the file with the
	// complete output. The toolCalls record also keeps the complete text
	// that the person saw (resultDisplay).
	full := make(map[string]string)
	for _, id := range doc.order {
		for _, item := range list(doc.messages[id], "toolCalls") {
			call, _ := item.(map[string]any)
			if display, ok := call["resultDisplay"].(string); ok {
				full[str(call, "id")] = display
			}
		}
	}
	for i := range session.Messages {
		for j := range session.Messages[i].Parts {
			part := &session.Messages[i].Parts[j]
			if part.Kind != PartToolResult {
				continue
			}
			saved := geminiSavedOutput(part.Text)
			switch {
			case saved != "":
				if data, err := within(tmpRoot, saved); err == nil {
					part.Shown, part.Text = part.Text, string(data)
				} else if display, ok := full[part.ToolID]; ok && len(display) > len(part.Text) {
					part.Shown, part.Text = part.Text, display
				} else {
					session.Incomplete = append(session.Incomplete, "Gemini CLI shortened the output of tool call "+part.ToolID+" and its complete output file is gone; Crude kept the shortened output.")
				}
			case full[part.ToolID] != "" && len(full[part.ToolID]) > len(part.Text):
				part.Shown, part.Text = part.Text, full[part.ToolID]
			}
		}
	}
	if bad > 0 {
		session.Incomplete = append(session.Incomplete, badLines(path, bad))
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

func (Message) textOf(parts []Part) string { return Message{Parts: parts}.Text() }

// geminiSavedOutput finds the path in "For full output see: <path>".
func geminiSavedOutput(text string) string {
	const marker = "For full output see: "
	i := strings.Index(text, marker)
	if i < 0 {
		return ""
	}
	rest := text[i+len(marker):]
	if j := strings.IndexAny(rest, "\n\r"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

func geminiParts(content any) []Part {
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
			switch {
			case block["text"] != nil:
				kind := PartText
				if block["thought"] == true {
					kind = PartThinking
				}
				parts = append(parts, Part{Kind: kind, Text: str(block, "text")})
			case block["inlineData"] != nil:
				data := obj(block, "inlineData")
				part := Part{Kind: PartFile, MimeType: str(data, "mimeType")}
				if strings.HasPrefix(part.MimeType, "image/") {
					part.Kind = PartImage
				} else if strings.HasPrefix(part.MimeType, "audio/") {
					part.Kind = PartAudio
				}
				part.Data, _ = base64.StdEncoding.DecodeString(str(data, "data"))
				parts = append(parts, part)
			case block["fileData"] != nil:
				data := obj(block, "fileData")
				parts = append(parts, Part{Kind: PartFile, MimeType: str(data, "mimeType"), URI: str(data, "fileUri")})
			case block["functionCall"] != nil:
				call := obj(block, "functionCall")
				parts = append(parts, Part{Kind: PartToolCall, ToolID: str(call, "id"), ToolName: str(call, "name"), Input: raw(call["args"])})
			case block["functionResponse"] != nil:
				response := obj(block, "functionResponse")
				body := obj(response, "response")
				text, ok := body["output"].(string)
				failed := false
				if !ok {
					if errText, isErr := body["error"].(string); isErr {
						text, failed = errText, true
					} else {
						text = string(raw(body))
					}
				}
				parts = append(parts, Part{Kind: PartToolResult, ToolID: str(response, "id"), ToolName: str(response, "name"), Text: text, Failed: failed})
			}
		}
		return parts
	}
	return nil
}
