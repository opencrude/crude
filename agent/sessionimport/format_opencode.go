package sessionimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// opencodeReader reads OpenCode's data folder. OpenCode 1.x keeps sessions
// in opencode.db (tables session, message and part, each row's data a JSON
// document); older versions kept the same documents as files under storage/.
// A tool output that OpenCode shortened names the file in tool-output/ that
// holds it whole.
type opencodeReader struct{}

func init() { register("opencode-sqlite", opencodeReader{}) }

const opencodeDB = "opencode.db"

func (opencodeReader) entries(ctx context.Context, root string, emit func(Entry), problem func(string, string)) error {
	dbPath := filepath.Join(root, opencodeDB)
	if _, err := os.Stat(dbPath); err == nil {
		db, done, err := snapshot(ctx, dbPath)
		if err != nil {
			problem(dbPath, err.Error())
		} else {
			defer done()
			rows, err := db.QueryContext(ctx, `SELECT id, title, directory, time_updated FROM session`)
			if err != nil {
				problem(dbPath, err.Error())
			} else {
				defer rows.Close()
				for rows.Next() {
					var id, title, directory string
					var updated int64
					if err := rows.Scan(&id, &title, &directory, &updated); err != nil {
						problem(dbPath, err.Error())
						continue
					}
					emit(Entry{ID: id, Title: title, Workspace: directory, Updated: unixTime(updated), Locator: dbPath + "#" + id})
				}
				if err := rows.Err(); err != nil {
					problem(dbPath, err.Error())
				}
			}
		}
	}
	info := filepath.Join(root, "storage", "session", "info")
	files, err := os.ReadDir(info)
	if err != nil {
		return nil
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(info, file.Name())
		updated, size := fileTime(path)
		emit(Entry{ID: strings.TrimSuffix(file.Name(), ".json"), Updated: updated, Size: size, Locator: path})
	}
	return nil
}

func (r opencodeReader) head(ctx context.Context, entry *Entry) error {
	if strings.Contains(entry.Locator, "#") {
		return nil
	}
	data, err := os.ReadFile(entry.Locator)
	if err != nil {
		return err
	}
	doc, err := decode(data)
	if err != nil {
		return err
	}
	entry.Title, entry.Workspace = str(doc, "title"), str(doc, "directory")
	return nil
}

// opencodeRow is one document with its row id and times.
type opencodeRow struct {
	id      string
	created int64
	doc     map[string]any
	raw     json.RawMessage
}

func (r opencodeReader) read(ctx context.Context, entry Entry) (*Session, error) {
	var root string
	var sessionDoc map[string]any
	var messages []opencodeRow
	parts := make(map[string][]opencodeRow)
	var children []Child
	session := &Session{ID: entry.ID}
	if dbPath, id, ok := strings.Cut(entry.Locator, "#"); ok {
		root = filepath.Dir(dbPath)
		session.Files = []string{dbPath}
		db, done, err := snapshot(ctx, dbPath)
		if err != nil {
			return nil, err
		}
		defer done()
		sessionDoc, err = opencodeSessionRow(ctx, db, id)
		if err != nil {
			return nil, err
		}
		if messages, err = opencodeRows(ctx, db, `SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY time_created, id`, id); err != nil {
			return nil, err
		}
		all, err := opencodeRows(ctx, db, `SELECT id || char(0) || message_id, time_created, data FROM part WHERE session_id = ? ORDER BY id`, id)
		if err != nil {
			return nil, err
		}
		for _, part := range all {
			partID, messageID, _ := strings.Cut(part.id, "\x00")
			part.id = partID
			parts[messageID] = append(parts[messageID], part)
		}
		rows, err := db.QueryContext(ctx, `SELECT id, title FROM session WHERE parent_id = ? ORDER BY time_created`, id)
		if err == nil {
			for rows.Next() {
				var child Child
				if rows.Scan(&child.ID, &child.Title) == nil {
					children = append(children, child)
				}
			}
			_ = rows.Close()
		}
	} else {
		storage := filepath.Dir(filepath.Dir(filepath.Dir(entry.Locator)))
		root = filepath.Dir(storage)
		session.Files = []string{entry.Locator}
		data, err := os.ReadFile(entry.Locator)
		if err != nil {
			return nil, err
		}
		if sessionDoc, err = decode(data); err != nil {
			return nil, err
		}
		messages = opencodeFiles(filepath.Join(storage, "message", entry.ID))
		for _, m := range messages {
			parts[m.id] = opencodeFiles(filepath.Join(storage, "part", m.id))
		}
	}
	session.Title = str(sessionDoc, "title")
	session.Workspace = str(sessionDoc, "directory")
	session.Parent = str(sessionDoc, "parent_id")
	if session.Parent == "" {
		session.Parent = str(sessionDoc, "parentID")
	}
	times := obj(sessionDoc, "time")
	session.Created = parseTime(firstOf(sessionDoc["time_created"], times["created"]))
	session.Updated = parseTime(firstOf(sessionDoc["time_updated"], times["updated"]))
	session.Children = children
	session.Raw = append(session.Raw, raw(sessionDoc))
	for _, row := range messages {
		doc := row.doc
		m := Message{ID: row.id, Parent: str(doc, "parentID"), Time: unixTime(row.created), Raw: []json.RawMessage{row.raw}}
		if t := obj(doc, "time"); t != nil {
			if at := parseTime(t["created"]); !at.IsZero() {
				m.Time = at
			}
		}
		switch str(doc, "role") {
		case "user":
			m.Role = RoleUser
			model := obj(doc, "model")
			m.Provider, m.Model = str(model, "providerID"), str(model, "modelID")
		case "assistant":
			m.Role = RoleAssistant
			m.Provider, m.Model = str(doc, "providerID"), str(doc, "modelID")
			if tokens := obj(doc, "tokens"); tokens != nil {
				cache := obj(tokens, "cache")
				m.Usage = &Usage{Input: number(tokens, "input"), Output: number(tokens, "output"), Reasoning: number(tokens, "reasoning"),
					CachedRead: number(cache, "read"), CachedWrite: number(cache, "write")}
				if cost, ok := doc["cost"].(json.Number); ok {
					if v, err := cost.Float64(); err == nil {
						m.Usage.Cost, m.Usage.Currency = &v, "USD"
					}
				}
			}
		default:
			m.Role, m.Meta = RoleSystem, true
		}
		var results []Part
		for _, part := range parts[row.id] {
			m.Raw = append(m.Raw, part.raw)
			p := part.doc
			switch str(p, "type") {
			case "text":
				if p["synthetic"] == true && m.Role == RoleUser {
					m.Parts = append(m.Parts, Part{Kind: PartText, Text: str(p, "text"), Name: "synthetic"})
					continue
				}
				m.Parts = append(m.Parts, Part{Kind: PartText, Text: str(p, "text")})
			case "reasoning":
				m.Parts = append(m.Parts, Part{Kind: PartThinking, Text: str(p, "text")})
			case "file":
				file := imageURLPart(str(p, "url"))
				file.Name, file.MimeType = str(p, "filename"), str(p, "mime")
				if !strings.HasPrefix(file.MimeType, "image/") {
					file.Kind = PartFile
				}
				m.Parts = append(m.Parts, file)
			case "tool":
				state := obj(p, "state")
				call := Part{Kind: PartToolCall, ToolID: str(p, "callID"), ToolName: str(p, "tool"), Input: raw(state["input"])}
				if diffs := opencodeDiffs(obj(state, "metadata")); len(diffs) > 0 {
					call.Diffs = diffs
				}
				m.Parts = append(m.Parts, call)
				result := Part{Kind: PartToolResult, ToolID: call.ToolID, ToolName: call.ToolName}
				switch str(state, "status") {
				case "completed":
					result.Text = str(state, "output")
					if saved := opencodeSavedOutput(result.Text); saved != "" {
						if data, err := within(root, saved); err == nil {
							result.Shown, result.Text = result.Text, string(data)
						} else {
							session.Incomplete = append(session.Incomplete, "OpenCode shortened the output of tool call "+call.ToolID+" and its complete output file is gone; Crude kept the shortened output.")
						}
					}
					for _, item := range list(state, "attachments") {
						attachment, _ := item.(map[string]any)
						file := imageURLPart(str(attachment, "url"))
						file.Name, file.MimeType = str(attachment, "filename"), str(attachment, "mime")
						results = append(results, file)
					}
				case "error":
					result.Text, result.Failed = str(state, "error"), true
				default:
					result.Text, result.Failed = "The tool call did not finish.", true
				}
				results = append([]Part{result}, results...)
			case "subtask", "agent":
				m.Parts = append(m.Parts, Part{Kind: PartText, Text: str(p, "prompt"), Name: str(p, "type")})
			}
		}
		session.Messages = append(session.Messages, m)
		if len(results) > 0 {
			session.Messages = append(session.Messages, Message{Role: RoleTool, Time: m.Time, Parts: results})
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
	return session, nil
}

func firstOf(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func opencodeSessionRow(ctx context.Context, db *sql.DB, id string) (map[string]any, error) {
	rows, err := db.QueryContext(ctx, `SELECT * FROM session WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		return nil, fmt.Errorf("OpenCode has no session %s", id)
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	if err := rows.Scan(pointers...); err != nil {
		return nil, err
	}
	doc := make(map[string]any, len(columns))
	for i, column := range columns {
		switch v := values[i].(type) {
		case []byte:
			doc[column] = string(v)
		case int64:
			doc[column] = json.Number(fmt.Sprint(v))
		default:
			doc[column] = v
		}
	}
	return doc, rows.Err()
}

func opencodeRows(ctx context.Context, db *sql.DB, query, id string) ([]opencodeRow, error) {
	rows, err := db.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []opencodeRow
	for rows.Next() {
		var row opencodeRow
		var data string
		if err := rows.Scan(&row.id, &row.created, &data); err != nil {
			return nil, err
		}
		doc, err := decode([]byte(data))
		if err != nil {
			continue
		}
		row.doc, row.raw = doc, json.RawMessage(data)
		out = append(out, row)
	}
	return out, rows.Err()
}

// opencodeFiles reads the documents of a storage folder in id order; OpenCode
// ids sort in creation order.
func opencodeFiles(dir string) []opencodeRow {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []opencodeRow
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			continue
		}
		doc, err := decode(data)
		if err != nil {
			continue
		}
		row := opencodeRow{id: str(doc, "id"), doc: doc, raw: data}
		if t := obj(doc, "time"); t != nil {
			row.created = parseTime(t["created"]).UnixMilli()
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

func opencodeSavedOutput(text string) string {
	const marker = "Full output saved to: "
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

func opencodeDiffs(metadata map[string]any) []Diff {
	var out []Diff
	add := func(m map[string]any) {
		path := str(m, "filepath")
		if path == "" {
			path = str(m, "file")
		}
		before, hasBefore := m["before"].(string)
		after, hasAfter := m["after"].(string)
		if path == "" || !hasAfter {
			return
		}
		d := Diff{Path: path, New: after}
		if hasBefore {
			d.Old = &before
		}
		out = append(out, d)
	}
	if diff := obj(metadata, "filediff"); diff != nil {
		add(diff)
	}
	for _, item := range list(metadata, "files") {
		if m, ok := item.(map[string]any); ok {
			add(m)
		}
	}
	return out
}
