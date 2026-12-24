package sessionimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
)

// cursorReader reads Cursor's chats from its global state database
// (User/globalStorage/state.vscdb). The table cursorDiskKV holds one
// composerData:<chat> document for each chat, which lists its messages, and
// one bubbleId:<chat>:<message> document for each message. Older chats list
// their messages inline in composerData.
type cursorReader struct{}

func init() { register("cursor-vscdb", cursorReader{}) }

func (cursorReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	db, done, err := snapshot(ctx, root)
	if err != nil {
		return err
	}
	defer done()
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM cursorDiskKV WHERE key LIKE 'composerData:%'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			problem(root, err.Error())
			continue
		}
		doc, err := decode(value)
		if err != nil {
			problem(root+"#"+key, "the chat record is damaged")
			continue
		}
		id := strings.TrimPrefix(key, "composerData:")
		headers := list(doc, "fullConversationHeadersOnly")
		if len(headers) == 0 && len(list(doc, "conversation")) == 0 {
			continue
		}
		emit(Entry{ID: id, Title: title(str(doc, "name")), Updated: parseTime(firstOf(doc["lastUpdatedAt"], doc["createdAt"])), Locator: root + "#" + id})
	}
	return rows.Err()
}

func (cursorReader) head(context.Context, *Entry) error { return nil }

func (cursorReader) read(ctx context.Context, entry Entry) (*Session, error) {
	path, id, _ := strings.Cut(entry.Locator, "#")
	db, done, err := snapshot(ctx, path)
	if err != nil {
		return nil, err
	}
	defer done()
	value, err := cursorValue(ctx, db, "composerData:"+id)
	if err != nil {
		return nil, err
	}
	doc, err := decode(value)
	if err != nil {
		return nil, err
	}
	session := &Session{ID: id, Title: title(str(doc, "name")), Files: []string{path},
		Created: parseTime(doc["createdAt"]), Updated: parseTime(doc["lastUpdatedAt"]), Raw: []json.RawMessage{value}}
	model := str(obj(doc, "modelConfig"), "modelName")
	var bubbles []map[string]any
	missing := 0
	if headers := list(doc, "fullConversationHeadersOnly"); len(headers) > 0 {
		for _, item := range headers {
			header, _ := item.(map[string]any)
			value, err := cursorValue(ctx, db, "bubbleId:"+id+":"+str(header, "bubbleId"))
			if err != nil {
				missing++
				continue
			}
			bubble, err := decode(value)
			if err != nil {
				missing++
				continue
			}
			bubbles = append(bubbles, bubble)
		}
	} else {
		for _, item := range list(doc, "conversation") {
			if bubble, ok := item.(map[string]any); ok {
				bubbles = append(bubbles, bubble)
			}
		}
	}
	if missing > 0 {
		session.Incomplete = append(session.Incomplete, "Cursor's database is missing "+itoa(missing)+" messages of this chat.")
	}
	for _, bubble := range bubbles {
		m := Message{ID: str(bubble, "bubbleId"), Time: parseTime(firstOf(bubble["createdAt"], obj(bubble, "timingInfo")["clientStartTime"])), Raw: []json.RawMessage{raw(bubble)}}
		if info := obj(bubble, "modelInfo"); info != nil {
			m.Model = str(info, "modelName")
		}
		var parts []Part
		if thinking := obj(bubble, "thinking"); str(thinking, "text") != "" {
			parts = append(parts, Part{Kind: PartThinking, Text: str(thinking, "text")})
		}
		if text := str(bubble, "text"); text != "" {
			parts = append(parts, Part{Kind: PartText, Text: text})
		}
		for _, item := range list(bubble, "images") {
			image, _ := item.(map[string]any)
			parts = append(parts, Part{Kind: PartImage, URI: str(image, "path"), Name: str(image, "name")})
		}
		var result *Part
		if tool := obj(bubble, "toolFormerData"); tool != nil {
			callID := str(tool, "toolCallId")
			input := json.RawMessage(nil)
			if args := str(tool, "rawArgs"); json.Valid([]byte(args)) {
				input = json.RawMessage(args)
			} else if args != "" {
				input = raw(args)
			}
			parts = append(parts, Part{Kind: PartToolCall, ToolID: callID, ToolName: str(tool, "name"), Input: input})
			if out, ok := tool["result"].(string); ok {
				result = &Part{Kind: PartToolResult, ToolID: callID, ToolName: str(tool, "name"), Text: out, Failed: str(tool, "status") == "error"}
			}
		}
		switch bubble["type"] {
		case json.Number("1"):
			m.Role = RoleUser
		default:
			m.Role = RoleAssistant
			if m.Model == "" {
				m.Model = model
			}
			if tokens := obj(bubble, "tokenCount"); tokens != nil {
				m.Usage = &Usage{Input: number(tokens, "inputTokens"), Output: number(tokens, "outputTokens")}
			}
		}
		m.Parts = parts
		session.Messages = append(session.Messages, m)
		if result != nil {
			session.Messages = append(session.Messages, Message{Role: RoleTool, Time: m.Time, Parts: []Part{*result}})
		}
	}
	if session.Title == "" {
		for _, m := range session.Messages {
			if m.Role == RoleUser {
				session.Title = title(m.Text())
				break
			}
		}
	}
	session.Incomplete = append(session.Incomplete, "Cursor does not record the project folder of a chat in this database.")
	return session, nil
}

func cursorValue(ctx context.Context, db *sql.DB, key string) ([]byte, error) {
	var value []byte
	err := db.QueryRowContext(ctx, `SELECT value FROM cursorDiskKV WHERE key = ?`, key).Scan(&value)
	return value, err
}

func itoa(n int) string { return strconv.Itoa(n) }
