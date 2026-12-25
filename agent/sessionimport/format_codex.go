package sessionimport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
)

// codexReader reads Codex's rollout files: sessions/YYYY/MM/DD/rollout-*.jsonl.
// A rollout holds the model's items (response_item), the session's events
// (event_msg) and its settings (session_meta, turn_context). The model sees a
// shortened command output; the event that ends the command keeps the
// complete output, and Crude takes that one.
type codexReader struct{}

func init() { register("codex-rollout", codexReader{}) }

func (codexReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			problem(path, err.Error())
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		updated, size := fileTime(path)
		emit(Entry{ID: codexFileID(d.Name()), Updated: updated, Size: size, Locator: path})
		return nil
	})
}

// codexFileID reads the session id at the end of a rollout file name:
// rollout-2026-12-24T20-09-03-<id>.jsonl. An id is a UUID of 36 characters.
func codexFileID(name string) string {
	name = strings.TrimSuffix(name, ".jsonl")
	if len(name) > 36 {
		return name[len(name)-36:]
	}
	return name
}

func (codexReader) head(ctx context.Context, entry *Entry) error {
	_, err := eachLine(ctx, entry.Locator, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		payload := obj(record, "payload")
		switch str(record, "type") {
		case "session_meta":
			entry.Workspace = str(payload, "cwd")
			if id := str(payload, "id"); id != "" {
				entry.ID = id
			}
		case "response_item":
			if str(payload, "type") == "message" && str(payload, "role") == "user" {
				if text := codexText(payload); text != "" && !codexContext(text) {
					entry.Title = title(text)
					return errStop
				}
			}
		}
		return nil
	})
	return err
}

// codexContext reports a user message that Codex wrote itself: the
// environment, the project instructions or a skill list.
func codexContext(text string) bool {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"<environment_context>", "<user_instructions>", "<skills_instructions>", "# AGENTS.md", "<turn_aborted>", "<user_shell_command>"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func codexText(payload map[string]any) string {
	var parts []string
	for _, item := range list(payload, "content") {
		block, _ := item.(map[string]any)
		switch str(block, "type") {
		case "input_text", "output_text", "text":
			parts = append(parts, str(block, "text"))
		}
	}
	return strings.Join(parts, "\n")
}

func (codexReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path := entry.Locator
	session := &Session{ID: entry.ID, Files: []string{path}}
	// The complete output of each command, by call id.
	outputs := make(map[string]string)
	provider, model := "", ""
	var current *Message
	flush := func() {
		if current != nil {
			session.Messages = append(session.Messages, *current)
			current = nil
		}
	}
	assistant := func(at any, line []byte) *Message {
		if current == nil || current.Role != RoleAssistant {
			flush()
			current = &Message{Role: RoleAssistant, Time: parseTime(at), Provider: provider, Model: model}
		}
		current.Raw = append(current.Raw, json.RawMessage(append([]byte(nil), line...)))
		return current
	}
	lastAssistant := func() *Message {
		if current != nil && current.Role == RoleAssistant {
			return current
		}
		for i := len(session.Messages) - 1; i >= 0; i-- {
			if session.Messages[i].Role == RoleAssistant {
				return &session.Messages[i]
			}
		}
		return nil
	}
	bad, err := eachLine(ctx, path, func(line []byte) error {
		record, err := decode(line)
		if err != nil {
			return nil
		}
		at := record["timestamp"]
		if t := parseTime(at); !t.IsZero() {
			if session.Created.IsZero() {
				session.Created = t
			}
			session.Updated = t
		}
		payload := obj(record, "payload")
		kind := str(payload, "type")
		switch str(record, "type") {
		case "session_meta":
			if id := str(payload, "id"); id != "" {
				session.ID = id
			}
			session.Workspace = str(payload, "cwd")
			provider = str(payload, "model_provider")
			if parent := str(payload, "forked_from_id"); parent != "" {
				session.Parent = parent
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "turn_context":
			if m := str(payload, "model"); m != "" {
				model = m
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "token_usage_record":
			if m := lastAssistant(); m != nil {
				usage := obj(payload, "usage")
				m.Usage = &Usage{Input: number(usage, "input_tokens"), Output: number(usage, "output_tokens"),
					CachedRead: number(usage, "cached_input_tokens"), CachedWrite: number(usage, "cache_write_input_tokens"),
					Reasoning: number(usage, "reasoning_output_tokens")}
				if m.Model == "" {
					m.Model = str(payload, "model")
				}
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "event_msg":
			switch kind {
			case "item_completed":
				item := obj(payload, "item")
				if str(item, "type") == "CommandExecution" {
					if output, ok := item["aggregated_output"].(string); ok {
						outputs[str(item, "id")] = output
					}
				}
			case "exec_command_end":
				if output, ok := payload["aggregated_output"].(string); ok {
					outputs[str(payload, "call_id")] = output
				}
			case "thread_settings_applied":
				settings := obj(payload, "thread_settings")
				if p := str(settings, "model_provider_id"); p != "" {
					provider = p
				}
				if m := str(settings, "model"); m != "" {
					model = m
				}
			}
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		case "response_item":
			switch kind {
			case "message":
				role := str(payload, "role")
				if role == "assistant" {
					m := assistant(at, line)
					if m.ID == "" {
						m.ID = str(payload, "id")
					}
					m.Parts = append(m.Parts, Part{Kind: PartText, Text: codexText(payload)})
					return nil
				}
				flush()
				m := Message{ID: str(payload, "id"), Role: RoleUser, Time: parseTime(at), Raw: []json.RawMessage{append([]byte(nil), line...)}}
				if role != "user" {
					m.Role, m.Meta = RoleSystem, true
				}
				for _, item := range list(payload, "content") {
					block, _ := item.(map[string]any)
					switch str(block, "type") {
					case "input_text", "output_text", "text":
						m.Parts = append(m.Parts, Part{Kind: PartText, Text: str(block, "text")})
					case "input_image":
						m.Parts = append(m.Parts, imageURLPart(str(block, "image_url")))
					case "input_file":
						m.Parts = append(m.Parts, Part{Kind: PartFile, Name: str(block, "filename"), Data: dataURL(str(block, "file_data"))})
					}
				}
				if m.Role == RoleUser && codexContext(m.Text()) {
					m.Meta = true
				}
				session.Messages = append(session.Messages, m)
			case "reasoning":
				m := assistant(at, line)
				var texts []string
				for _, item := range list(payload, "summary") {
					block, _ := item.(map[string]any)
					texts = append(texts, str(block, "text"))
				}
				for _, item := range list(payload, "content") {
					block, _ := item.(map[string]any)
					texts = append(texts, str(block, "text"))
				}
				if text := strings.Join(texts, "\n\n"); text != "" {
					m.Parts = append(m.Parts, Part{Kind: PartThinking, Text: text})
				}
			case "function_call", "custom_tool_call", "local_shell_call", "web_search_call", "tool_search_call":
				m := assistant(at, line)
				input := codexInput(payload)
				name := str(payload, "name")
				if name == "" {
					name = kind
				}
				id := str(payload, "call_id")
				if id == "" {
					id = str(payload, "id")
				}
				m.Parts = append(m.Parts, Part{Kind: PartToolCall, ToolID: id, ToolName: name, Input: input})
				if name == "update_plan" {
					if plan := codexPlan(input); len(plan) > 0 {
						m.Parts = append(m.Parts, Part{Kind: PartPlan, Plan: plan})
					}
				}
			case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "tool_search_output":
				flush()
				shown := codexOutput(payload["output"])
				session.Messages = append(session.Messages, Message{ID: str(payload, "id"), Role: RoleTool, Time: parseTime(at),
					Parts: []Part{{Kind: PartToolResult, ToolID: str(payload, "call_id"), Text: shown, Failed: codexFailed(payload["output"])}},
					Raw:   []json.RawMessage{append([]byte(nil), line...)}})
			default:
				session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
			}
		case "compacted":
			flush()
			session.Messages = append(session.Messages, Message{Role: RoleSystem, Time: parseTime(at), Meta: true,
				Parts: []Part{{Kind: PartText, Text: str(payload, "message")}}, Raw: []json.RawMessage{append([]byte(nil), line...)}})
		default:
			session.Raw = append(session.Raw, json.RawMessage(append([]byte(nil), line...)))
		}
		return nil
	})
	flush()
	if err != nil {
		return nil, err
	}
	// Give each tool result its complete output. The model saw the
	// shortened text, which stays as Shown.
	for i := range session.Messages {
		for j := range session.Messages[i].Parts {
			part := &session.Messages[i].Parts[j]
			if part.Kind != PartToolResult {
				continue
			}
			if full, ok := outputs[part.ToolID]; ok && full != part.Text {
				part.Shown = part.Text
				part.Text = full
			}
		}
	}
	if bad > 0 {
		session.Incomplete = append(session.Incomplete, badLines(path, bad))
	}
	for _, m := range session.Messages {
		if m.Role == RoleUser && !m.Meta {
			session.Title = title(m.Text())
			break
		}
	}
	return session, nil
}

func codexInput(payload map[string]any) json.RawMessage {
	if arguments, ok := payload["arguments"].(string); ok {
		if json.Valid([]byte(arguments)) {
			return json.RawMessage(arguments)
		}
		return raw(arguments)
	}
	if input, ok := payload["input"].(string); ok {
		return raw(input)
	}
	for _, key := range []string{"action", "arguments", "input"} {
		if v, ok := payload[key]; ok {
			return raw(v)
		}
	}
	return nil
}

func codexOutput(output any) string {
	switch o := output.(type) {
	case string:
		return o
	case map[string]any:
		if content, ok := o["content"].(string); ok {
			return content
		}
		return string(raw(o))
	case []any:
		var texts []string
		for _, item := range o {
			block, _ := item.(map[string]any)
			if text := str(block, "text"); text != "" {
				texts = append(texts, text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return ""
}

func codexFailed(output any) bool {
	o, ok := output.(map[string]any)
	if !ok {
		return false
	}
	success, ok := o["success"].(bool)
	return ok && !success
}

func codexPlan(input json.RawMessage) []PlanEntry {
	var args struct {
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
	}
	if json.Unmarshal(input, &args) != nil {
		return nil
	}
	out := make([]PlanEntry, 0, len(args.Plan))
	for _, step := range args.Plan {
		out = append(out, PlanEntry{Step: step.Step, Status: step.Status})
	}
	return out
}

// imageURLPart keeps an image's bytes from a data URL, or its address.
func imageURLPart(url string) Part {
	part := Part{Kind: PartImage}
	if data := dataURL(url); data != nil {
		part.Data = data
		part.MimeType = dataURLType(url)
		return part
	}
	part.URI = url
	return part
}

func dataURL(url string) []byte {
	header, payload, ok := strings.Cut(url, ",")
	if !ok || !strings.HasPrefix(header, "data:") {
		return nil
	}
	if strings.HasSuffix(header, ";base64") {
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil
		}
		return data
	}
	return []byte(payload)
}

func dataURLType(url string) string {
	header, _, _ := strings.Cut(url, ",")
	header = strings.TrimPrefix(header, "data:")
	header, _, _ = strings.Cut(header, ";")
	return header
}
