package sessionimport

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/fileuri"
)

// The cases of the review of PR 20, on the AgentsView readers: message
// boundaries, an image, a complete 64 KiB result with a unique tail, and the
// structured metadata beside the text that a tool showed.

var redPNGData = "iVBORw0KGgoAAAANSUhEUgAAAAQAAAAECAIAAAAmkwkpAAAAEElEQVR4nGP4z8AARwzEcQCukw/x0F8jngAAAABJRU5ErkJggg=="

// bigOutput is a tool output of 64 KiB whose last bytes are unique, so that
// a cut anywhere shows.
var bigOutput = strings.Repeat("x", 65530) + "THEEND"

func readOnly(t *testing.T, catalog *Catalog, source string) *Session {
	t.Helper()
	page, err := catalog.Page(context.Background(), Query{Sources: []string{source}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Problems) > 0 || len(page.Entries) != 1 {
		t.Fatalf("page %+v", page)
	}
	session, err := catalog.Read(context.Background(), page.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func writeLines(t *testing.T, path string, records ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func homeCatalog(home string) *Catalog {
	return NewCatalog(Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
}

func TestReviewCasesHoldOnTheReaders(t *testing.T) {
	home := t.TempDir()
	claude := func(uuid, parent, kind string, message map[string]any, extra map[string]any) map[string]any {
		r := map[string]any{"uuid": uuid, "parentUuid": parent, "type": kind, "sessionId": "review", "cwd": "/work",
			"timestamp": "2026-12-01T10:00:0" + fmt.Sprint(len(uuid)) + "Z", "message": message}
		maps.Copy(r, extra)
		return r
	}
	writeLines(t, filepath.Join(home, ".claude", "projects", "-work", "review.jsonl"),
		claude("u1", "", "user", map[string]any{"role": "user", "content": "First."}, nil),
		claude("u22", "u1", "user", map[string]any{"role": "user", "content": "Second."}, nil),
		claude("a333", "u22", "assistant", map[string]any{"role": "assistant", "id": "msg_1", "model": "m",
			"content": []any{map[string]any{"type": "text", "text": "Part one."}}}, nil),
		claude("a4444", "a333", "assistant", map[string]any{"role": "assistant", "id": "msg_1", "model": "m",
			"content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "big"}}},
			"usage":   map[string]any{"input_tokens": 1, "output_tokens": 2}}, nil),
		claude("r55555", "a4444", "user", map[string]any{"role": "user",
			"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": bigOutput}}},
			map[string]any{"toolUseResult": map[string]any{"stdout": bigOutput, "exitCode": 0, "custom": map[string]any{"kept": true}}}),
		claude("i666666", "r55555", "user", map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": redPNGData}},
			map[string]any{"type": "text", "text": "See."}}}, nil),
	)
	s := readOnly(t, homeCatalog(home), "claude-code")
	var texts []string
	var result, metadata bool
	var image []byte
	for _, m := range s.Messages {
		if text := m.Text(); text != "" {
			texts = append(texts, string(m.Role)+":"+text)
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case PartToolResult:
				result = p.Text == bigOutput
				for _, raw := range m.Raw {
					metadata = metadata || bytes.Contains(raw, []byte(`"custom":{"kept":true}`))
				}
			case PartImage:
				image = p.Data
			}
		}
	}
	if strings.Join(texts, "|") != "user:First.|user:Second.|assistant:Part one.|user:See." {
		t.Errorf("message boundaries: %q", texts)
	}
	if !result {
		t.Error("the 64 KiB result was not kept whole")
	}
	if !metadata {
		t.Error("the tool's structured metadata was not kept beside its text")
	}
	if want, _ := base64.StdEncoding.DecodeString(redPNGData); !bytes.Equal(image, want) {
		t.Errorf("image %d bytes", len(image))
	}
}

// Claude Code saves a long tool output in a file beside the session. The
// reader no longer cuts it at 16 MiB.
func TestAClaudeSavedOutputAbove16MiBIsReadWhole(t *testing.T) {
	catalog, root := fixtureCatalog(t, "claude-code")
	saved := filepath.Join(root, "home", ".claude", "projects", "-tmp-fx-claude-proj", "008b1ba5-d343-4ace-81ab-4127bdb0c03f", "tool-results", "b32mkv2g8.txt")
	huge := strings.Repeat("y", 17<<20) + "THEEND"
	if err := os.WriteFile(saved, []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readOnly(t, catalog, "claude-code")
	for _, m := range s.Messages {
		for _, p := range m.Parts {
			if p.Kind == PartToolResult && p.Text == huge {
				return
			}
		}
	}
	t.Fatal("the 17 MiB saved output was not read whole")
}

// The Cursor command line reader skipped a transcript above 10 MiB.
func TestACursorTranscriptAbove10MiBIsReadWhole(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".cursor", "projects", "work", "agent-transcripts", "0b6f8a52-5d2e-4f43-9a1c-6d1f2b3c4d5e.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	answer := strings.Repeat("z", 11<<20) + "THEEND"
	if err := os.WriteFile(path, []byte("user:\nHello.\n\nassistant:\n"+answer+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readOnly(t, homeCatalog(home), "cursor")
	for _, m := range s.Messages {
		if m.Role == RoleAssistant && strings.Contains(m.Text(), answer) {
			return
		}
	}
	t.Fatal("the 11 MiB answer was not read whole")
}

// OpenCode 1.x keeps each tool part's whole document; the reader keeps it
// as the part's record, with the metadata beside the output.
func TestOpenCodeToolPartsAreKeptWhole(t *testing.T) {
	catalog, _ := fixtureCatalog(t, "opencode")
	page, err := catalog.Page(context.Background(), Query{Sources: []string{"opencode"}, Text: "ses_d564c0bcaffeH8MWfcRHXDrQfF"})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("page %+v: %v", page, err)
	}
	s, err := catalog.Read(context.Background(), page.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range s.Messages {
		for _, raw := range m.Raw {
			var part struct {
				Type  string `json:"type"`
				State struct {
					Output   string          `json:"output"`
					Metadata json.RawMessage `json:"metadata"`
				} `json:"state"`
			}
			if json.Unmarshal(raw, &part) == nil && part.Type == "tool" && len(part.State.Metadata) > 2 {
				return
			}
		}
	}
	t.Fatal("no tool part kept its metadata")
}

// OpenCode 2 keeps messages as session_message rows: a user row with its
// attached files and an assistant row with its tool items.
func TestOpenCode2RowsAreRead(t *testing.T) {
	catalog, root := fixtureCatalog(t, "opencode")
	path := filepath.Join(root, "home", ".local", "share", "opencode", "opencode.db")
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	user, _ := json.Marshal(map[string]any{"text": "Look at this.", "files": []any{map[string]any{"name": "red.png", "mime": "image/png", "data": redPNGData}}})
	assistant, _ := json.Marshal(map[string]any{"model": map[string]any{"id": "stub-model"}, "content": []any{
		map[string]any{"type": "text", "text": "Running."},
		map[string]any{"type": "tool", "id": "call_v2", "name": "bash", "time": map[string]any{"ran": 1798143100001, "completed": 1798143100002},
			"state": map[string]any{"status": "completed", "input": map[string]any{"command": "big"},
				"content": []any{map[string]any{"type": "text", "text": bigOutput}}, "metadata": map[string]any{"exit": 0}}},
	}})
	for _, statement := range []string{
		`INSERT INTO session (id, project_id, slug, directory, title, version, time_created, time_updated)
		SELECT 'ses_v2', project_id, 'v2', directory, 'Version two', version, 1798143100000, 1798143100003 FROM session LIMIT 1`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('m1', 'ses_v2', 'user', 1, 1798143100000, 1798143100000, '` + string(user) + `')`,
		`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES ('m2', 'ses_v2', 'assistant', 2, 1798143100001, 1798143100002, '` + string(assistant) + `')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	page, err := catalog.Page(context.Background(), Query{Sources: []string{"opencode"}, Text: "version two"})
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("page %+v: %v", page, err)
	}
	s, err := catalog.Read(context.Background(), page.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	var image, output bool
	for _, m := range s.Messages {
		if len(m.Raw) == 0 && m.Role != RoleTool {
			t.Errorf("message %s keeps no record", m.ID)
		}
		for _, p := range m.Parts {
			image = image || (p.Kind == PartImage && bytes.HasPrefix(p.Data, redPNG))
			output = output || (p.Kind == PartToolResult && p.Text == bigOutput)
		}
	}
	if !image || !output {
		t.Fatalf("image %v, whole output %v: %+v", image, output, s.Messages)
	}
}
